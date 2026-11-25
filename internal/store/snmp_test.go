package store

import (
	"context"
	"math"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/snmp/meinberg"
)

func testTarget(id int64) SNMPTarget {
	return SNMPTarget{
		ServerID: id, Enabled: true, Version: "3", Port: 161,
		CommunityEnc: []byte{0, 1, 2, 0xff}, V3User: "mon", V3AuthProto: "SHA", V3AuthPassEnc: []byte{9, 8, 0, 7},
		V3PrivProto: "AES", V3PrivPassEnc: []byte{0xde, 0xad, 0, 0xbe, 0xef},
		ProfileOverride: "ltng", PollIntervalS: 30, HidePosition: true, HideIdentifiers: true,
	}
}

func TestSNMPTargetRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	_, ok, err := s.GetSNMPTarget(ctx, id)
	require.NoError(t, err)
	require.False(t, ok)

	want := testTarget(id)
	require.NoError(t, s.UpsertSNMPTarget(ctx, want))
	got, ok, err := s.GetSNMPTarget(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, want, got)

	const okNs, errNs = int64(1795515115920972544), int64(1795515175920972545)
	require.NoError(t, s.SetSNMPStatus(ctx, id, "ltng", okNs, "boom", errNs))
	want.DetectedProfile, want.LastOKNs, want.LastError, want.LastErrorNs = "ltng", okNs, "boom", errNs
	// Upserting configuration keeps the status fields.
	cfg := testTarget(id)
	cfg.Port, cfg.ProfileOverride, cfg.HidePosition, cfg.HideIdentifiers = 1161, "", false, false
	require.NoError(t, s.UpsertSNMPTarget(ctx, cfg))
	want.Port, want.ProfileOverride, want.HidePosition, want.HideIdentifiers = 1161, "", false, false
	got, _, err = s.GetSNMPTarget(ctx, id)
	require.NoError(t, err)
	require.Equal(t, want, got)

	require.NoError(t, s.SetSNMPEnabled(ctx, id, false))
	list, err := s.ListSNMPTargets(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.False(t, list[0].Enabled)

	require.NoError(t, s.RemoveSNMPTarget(ctx, id))
	_, ok, err = s.GetSNMPTarget(ctx, id)
	require.NoError(t, err)
	require.False(t, ok)
	require.ErrorIs(t, s.RemoveSNMPTarget(ctx, id), pgx.ErrNoRows)
	require.ErrorIs(t, s.SetSNMPEnabled(ctx, id, true), pgx.ErrNoRows)
}

func TestSNMPTargetChecks(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	bad := testTarget(id)
	bad.PollIntervalS = 5
	require.True(t, IsPermanent(s.UpsertSNMPTarget(ctx, bad)))
	bad = testTarget(id)
	bad.ProfileOverride = "nope"
	require.True(t, IsPermanent(s.UpsertSNMPTarget(ctx, bad)))
	bad = testTarget(id)
	bad.Version = "1"
	require.True(t, IsPermanent(s.UpsertSNMPTarget(ctx, bad)))
	require.True(t, IsPermanent(s.UpsertSNMPTarget(ctx, testTarget(id+99))))
}

func TestSNMPTargetCascadeOnServerRemove(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	require.NoError(t, s.UpsertSNMPTarget(ctx, testTarget(id)))
	require.NoError(t, s.InsertSNMPPoll(ctx, SNMPPollRecord{ServerID: id, AtNs: 1795515115920972544, OK: true, Snapshot: []byte(`{}`),
		Metrics: []SNMPMetricRow{{Key: "k", Int: new(int64)}}, States: []SNMPStateRow{{Key: "s", Value: 1}},
		Rate: &meinberg.Rate{AtNs: 1795515115920972544, PerSecond: 1, WindowNs: 1}}))
	require.NoError(t, s.RemoveServer(ctx, id))
	for _, tb := range []string{"snmp_target", "snmp_poll", "snmp_metric", "snmp_state", "ntp_req_rate", "snmp_latest"} {
		require.Equal(t, 0, count(t, s, `SELECT count(*) FROM `+tb), tb)
	}
}

func TestInsertSNMPPollWritesAll(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	const at = int64(1_795_515_115_920_972_544)
	i := int64(-42)
	txt := "hello"
	maxU, big63, zero := uint64(math.MaxUint64), uint64(1)<<63, uint64(0)
	err := s.InsertSNMPPoll(ctx, SNMPPollRecord{
		ServerID: id, AtNs: at, DurationNs: 5000, Profile: "ltng", OK: true,
		Metrics: []SNMPMetricRow{
			{Key: "i", Int: &i}, {Key: "t", Text: &txt},
			{Key: "c", Idx: "1", Uint: &maxU}, {Key: "c", Idx: "2", Uint: &big63}, {Key: "c", Idx: "3", Uint: &zero},
		},
		States:   []SNMPStateRow{{Key: "sync", Idx: "", Value: 2, Label: "synced"}},
		Rate:     &meinberg.Rate{AtNs: at, PerSecond: 12.5, WindowNs: 60e9},
		Snapshot: []byte(`{"a":1}`),
	})
	require.NoError(t, err)
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM snmp_poll WHERE ok AND t_ns=$1 AND duration_ns=5000`, at))
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM snmp_state WHERE value=2 AND label='synced'`))

	for idx, want := range map[string]uint64{"1": maxU, "2": big63, "3": zero} {
		pts, err := s.SNMPMetricSeries(ctx, id, "c", idx, at, at+1)
		require.NoError(t, err)
		require.Len(t, pts, 1)
		require.Equal(t, at, pts[0].AtNs)
		require.NotNil(t, pts[0].Uint)
		require.Equal(t, want, *pts[0].Uint)
		require.Nil(t, pts[0].Int)
		require.Nil(t, pts[0].Text)
	}
	pts, err := s.SNMPMetricSeries(ctx, id, "i", "", at, at+1)
	require.NoError(t, err)
	require.Len(t, pts, 1)
	require.Equal(t, i, *pts[0].Int)
	require.Nil(t, pts[0].Uint)
	pts, err = s.SNMPMetricSeries(ctx, id, "t", "", at, at+1)
	require.NoError(t, err)
	require.Equal(t, txt, *pts[0].Text)

	rates, err := s.ReqRates(ctx, id, at, at+1)
	require.NoError(t, err)
	require.Equal(t, []meinberg.Rate{{AtNs: at, PerSecond: 12.5, WindowNs: 60e9}}, rates)

	gotAt, profile, snap, ok, err := s.LatestSNMPSnapshot(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, at, gotAt)
	require.Equal(t, "ltng", profile)
	require.JSONEq(t, `{"a":1}`, string(snap))

	// A failed poll writes only the poll row.
	require.NoError(t, s.InsertSNMPPoll(ctx, SNMPPollRecord{ServerID: id, AtNs: at + 10, OK: false, Err: "timeout"}))
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM snmp_poll WHERE NOT ok AND error='timeout'`))
	require.Equal(t, 5, count(t, s, `SELECT count(*) FROM snmp_metric`))
	gotAt, _, _, _, _ = s.LatestSNMPSnapshot(ctx, id)
	require.Equal(t, at, gotAt)
}

func TestLatestSnapshotReplaced(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	_, _, _, ok, err := s.LatestSNMPSnapshot(ctx, id)
	require.NoError(t, err)
	require.False(t, ok)
	require.NoError(t, s.InsertSNMPPoll(ctx, SNMPPollRecord{ServerID: id, AtNs: 1795515115920972544, OK: true, Profile: "lt", Snapshot: []byte(`{"v":1}`)}))
	require.NoError(t, s.InsertSNMPPoll(ctx, SNMPPollRecord{ServerID: id, AtNs: 1795515215920972544, OK: true, Profile: "mbgos", Snapshot: []byte(`{"v":2}`)}))
	at, profile, snap, ok, err := s.LatestSNMPSnapshot(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, int64(1795515215920972544), at)
	require.Equal(t, "mbgos", profile)
	require.JSONEq(t, `{"v":2}`, string(snap))
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM snmp_latest`))
}

func TestReqRatesRange(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	base := int64(1_795_515_115_920_972_544)
	for k := int64(0); k < 5; k++ {
		require.NoError(t, s.InsertSNMPPoll(ctx, SNMPPollRecord{ServerID: id, AtNs: base + k*1000, OK: true,
			Rate: &meinberg.Rate{AtNs: base + k*1000, PerSecond: float64(k), WindowNs: 1}}))
	}
	got, err := s.ReqRates(ctx, id, base+1000, base+4000)
	require.NoError(t, err)
	require.Len(t, got, 3)
	require.Equal(t, base+1000, got[0].AtNs)
	require.Equal(t, base+3000, got[2].AtNs)
	got, err = s.ReqRates(ctx, id, base+1000, base+1000)
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestUint64NumericRoundTrip(t *testing.T) {
	for _, v := range []uint64{0, 1, 1 << 63, math.MaxUint64} {
		got, ok, err := numericUint64(uint64Numeric(v))
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, v, got)
	}
}

func TestSNMPTargetHideIdentifiersDefaultsTrue(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	_, err := s.pool.Exec(ctx, `INSERT INTO snmp_target (server_id) VALUES ($1)`, id)
	require.NoError(t, err)
	got, ok, err := s.GetSNMPTarget(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, got.HidePosition)
	require.True(t, got.HideIdentifiers)
	list, err := s.ListSNMPTargets(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.True(t, list[0].HideIdentifiers)
}
