package store

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

var errBoom = errors.New("boom")

func testAPITarget(id int64) DeviceAPITarget {
	return DeviceAPITarget{
		ServerID: id, Enabled: true, BaseURL: "https://device.example", Username: "monitor",
		PasswordEnc: []byte{1, 0, 2, 0xff}, TLSPinSHA256: "", PollIntervalS: 60,
		PublicReceiver: true, PublicAntenna: true, PublicSystem: true, PublicSkyplot: true,
	}
}

func TestDeviceAPITargetRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	_, ok, err := s.GetDeviceAPITarget(ctx, id)
	require.NoError(t, err)
	require.False(t, ok)

	want := testAPITarget(id)
	require.NoError(t, s.UpsertDeviceAPITarget(ctx, want))
	got, ok, err := s.GetDeviceAPITarget(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, want, got)

	const okNs, errNs = int64(1795515115920972544), int64(1795515175920972545)
	require.NoError(t, s.SetDeviceAPIStatus(ctx, id, okNs, "HTTP 401", "unauthorized", errNs))
	want.LastOKNs, want.LastError, want.LastErrorKind, want.LastErrorNs = okNs, "HTTP 401", "unauthorized", errNs
	// A configuration upsert keeps the status fields.
	cfg := testAPITarget(id)
	cfg.TLSPinSHA256 = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	cfg.PublicAntenna, cfg.PollIntervalS = false, 120
	require.NoError(t, s.UpsertDeviceAPITarget(ctx, cfg))
	want.TLSPinSHA256, want.PublicAntenna, want.PollIntervalS = cfg.TLSPinSHA256, false, 120
	got, _, err = s.GetDeviceAPITarget(ctx, id)
	require.NoError(t, err)
	require.Equal(t, want, got)
	// okNs 0 keeps the last success; an empty error clears it.
	require.NoError(t, s.SetDeviceAPIStatus(ctx, id, 0, "", "", 0))
	got, _, err = s.GetDeviceAPITarget(ctx, id)
	require.NoError(t, err)
	require.Equal(t, okNs, got.LastOKNs)
	require.Empty(t, got.LastError)

	require.NoError(t, s.SetDeviceAPIEnabled(ctx, id, false))
	list, err := s.ListDeviceAPITargets(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.False(t, list[0].Enabled)

	require.NoError(t, s.RemoveDeviceAPITarget(ctx, id))
	_, ok, err = s.GetDeviceAPITarget(ctx, id)
	require.NoError(t, err)
	require.False(t, ok)
	require.ErrorIs(t, s.RemoveDeviceAPITarget(ctx, id), pgx.ErrNoRows)
	require.ErrorIs(t, s.SetDeviceAPIEnabled(ctx, id, true), pgx.ErrNoRows)
}

func TestDeviceAPITargetChecks(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	bad := testAPITarget(id)
	bad.PollIntervalS = 5
	require.True(t, IsPermanent(s.UpsertDeviceAPITarget(ctx, bad)))
	bad = testAPITarget(id)
	bad.TLSPinSHA256 = "ABCDEF"
	require.True(t, IsPermanent(s.UpsertDeviceAPITarget(ctx, bad)))
	require.True(t, IsPermanent(s.UpsertDeviceAPITarget(ctx, testAPITarget(id+99))))
}

func TestModifyDeviceAPITarget(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	err := s.ModifyDeviceAPITarget(ctx, id, func(sv Server, prev *DeviceAPITarget) (DeviceAPITarget, error) {
		require.Nil(t, prev)
		require.Equal(t, "a.example", sv.Host)
		return testAPITarget(0), nil
	})
	require.NoError(t, err)
	err = s.ModifyDeviceAPITarget(ctx, id, func(_ Server, prev *DeviceAPITarget) (DeviceAPITarget, error) {
		require.NotNil(t, prev)
		require.Equal(t, id, prev.ServerID)
		return DeviceAPITarget{}, errBoom
	})
	require.ErrorIs(t, err, errBoom)
	require.ErrorIs(t, s.ModifyDeviceAPITarget(ctx, id+99, func(Server, *DeviceAPITarget) (DeviceAPITarget, error) {
		return testAPITarget(0), nil
	}), pgx.ErrNoRows)
}

func TestDeviceAPIPollAndSeries(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	_, _, ok, err := s.LatestDeviceAPISnapshot(ctx, id)
	require.NoError(t, err)
	require.False(t, ok)
	const t0 = int64(1795515115000000000)
	for i, v := range []float64{1.5, 2.25} {
		require.NoError(t, s.InsertDeviceAPIPoll(ctx, DeviceAPIPollRecord{
			ServerID: id, AtNs: t0 + int64(i)*60e9,
			Metrics: []DeviceAPIMetricRow{{Key: "antenna_temp_c", Value: v},
				{Key: "sats_used", Idx: "gps", Value: float64(6 + i)}, {Key: "sats_used", Idx: "galileo", Value: 7}},
			Snapshot: []byte(`{"n":` + string(rune('1'+i)) + `}`),
		}))
	}
	at, snap, ok, err := s.LatestDeviceAPISnapshot(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, t0+60e9, at)
	require.JSONEq(t, `{"n":2}`, string(snap))

	temp, err := s.DeviceAPIMetricSeries(ctx, id, "antenna_temp_c", "", false, t0, t0+120e9)
	require.NoError(t, err)
	require.Equal(t, []DeviceAPIPoint{{AtNs: t0, Value: 1.5}, {AtNs: t0 + 60e9, Value: 2.25}}, temp)
	gps, err := s.DeviceAPIMetricSeries(ctx, id, "sats_used", "gps", false, t0, t0+120e9)
	require.NoError(t, err)
	require.Len(t, gps, 2)
	all, err := s.DeviceAPIMetricSeries(ctx, id, "sats_used", "", true, t0, t0+60e9)
	require.NoError(t, err)
	require.Equal(t, []DeviceAPIPoint{{AtNs: t0, Idx: "galileo", Value: 7}, {AtNs: t0, Idx: "gps", Value: 6}}, all)
	// to is exclusive.
	none, err := s.DeviceAPIMetricSeries(ctx, id, "antenna_temp_c", "", false, t0+1, t0+60e9)
	require.NoError(t, err)
	require.Empty(t, none)

	// Removing the server removes its target, snapshot and series.
	require.NoError(t, s.UpsertDeviceAPITarget(ctx, testAPITarget(id)))
	require.NoError(t, s.RemoveServer(ctx, id))
	require.Equal(t, 0, count(t, s, `SELECT count(*) FROM device_api_metric WHERE server_id=$1`, id))
	require.Equal(t, 0, count(t, s, `SELECT count(*) FROM device_api_latest WHERE server_id=$1`, id))
	require.Equal(t, 0, count(t, s, `SELECT count(*) FROM device_api_target WHERE server_id=$1`, id))
}
