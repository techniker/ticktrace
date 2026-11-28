package store

import (
	"context"
	"fmt"
	"io/fs"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/hostclock"
	"sixtopia.net/ticktrace/internal/ntp"
	"sixtopia.net/ticktrace/internal/scheduler"
)

// newTestStore opens the test database (skipping when it is not configured)
// and truncates every table so each test starts from a clean state.
func newTestStore(t *testing.T) *Store {
	t.Helper()
	url := os.Getenv("TICKTRACE_TEST_DB_URL")
	if url == "" {
		t.Skip("TICKTRACE_TEST_DB_URL not set")
	}
	ctx := context.Background()
	s, err := Open(ctx, url)
	require.NoError(t, err)
	t.Cleanup(s.Close)
	_, err = s.pool.Exec(ctx, `TRUNCATE server, ntp_request, ntp_sample, ntp_cycle, host_clock RESTART IDENTITY CASCADE`)
	require.NoError(t, err)
	return s
}

func addTestServer(t *testing.T, s *Store, host string, ref bool) int64 {
	t.Helper()
	id, err := s.AddServer(context.Background(), Server{Host: host, Port: 123, Label: host, IsReference: ref, Enabled: true, IntervalS: 64, BackoffMult: 1})
	require.NoError(t, err)
	return id
}

func rec(t1, delay int64, precision int8) ntp.RequestRecord {
	return ntp.RequestRecord{
		T1: t1, T2: t1 + 1000, T3: t1 + 2000, T4: t1 + 3000,
		OffsetNs: -123456, DelayNs: delay, LI: 0, Stratum: 2, Poll: 6, Precision: precision,
		RootDelayNs: 1_000_000, RootDispNs: 2_000_000, RefID: [4]byte{10, 1, 2, 3},
		TxSrc: ntp.TSKernel, RxSrc: ntp.TSUser, HasHeader: true, HasTimes: true,
	}
}

func count(t *testing.T, s *Store, q string, args ...any) int {
	t.Helper()
	var n int
	require.NoError(t, s.pool.QueryRow(context.Background(), q, args...).Scan(&n))
	return n
}

func TestAddServerSecondReferenceFails(t *testing.T) {
	s := newTestStore(t)
	addTestServer(t, s, "a.example", true)
	_, err := s.AddServer(context.Background(), Server{Host: "b.example", Port: 123, Label: "b", IsReference: true, IntervalS: 64, BackoffMult: 1})
	require.ErrorIs(t, err, ErrReferenceExists)
	// A non-reference is still fine.
	addTestServer(t, s, "c.example", false)
}

func TestAddServerDuplicate(t *testing.T) {
	s := newTestStore(t)
	addTestServer(t, s, "a.example", false)
	_, err := s.AddServer(context.Background(), Server{Host: "a.example", Port: 123, Label: "dup", IntervalS: 64, BackoffMult: 1})
	require.ErrorIs(t, err, ErrServerExists)
	require.NotErrorIs(t, err, ErrReferenceExists)
}

func TestServerCRUD(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	list, err := s.ListServers(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	require.Equal(t, Server{ID: id, Host: "a.example", Port: 123, Label: "a.example", Enabled: true, IntervalS: 64, BackoffMult: 1, State: "active"}, list[0])

	require.NoError(t, s.SetEnabled(ctx, id, false))
	list, _ = s.ListServers(ctx)
	require.False(t, list[0].Enabled)

	require.NoError(t, s.RemoveServer(ctx, id))
	list, err = s.ListServers(ctx)
	require.NoError(t, err)
	require.Empty(t, list)
}

func TestUpdateKoDRefused(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)

	require.NoError(t, s.UpdateKoD(ctx, id, ntp.KoDState{BackoffMult: 4}))
	list, _ := s.ListServers(ctx)
	require.Equal(t, 4, list[0].BackoffMult)
	require.Equal(t, "active", list[0].State)

	require.NoError(t, s.UpdateKoD(ctx, id, ntp.KoDState{BackoffMult: 4, Refused: true}))
	list, _ = s.ListServers(ctx)
	require.Equal(t, 4, list[0].BackoffMult)
	require.Equal(t, "refused", list[0].State)
}

func TestInsertCycleWritesRequestsAndSample(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	base := time.Date(2026, 11, 23, 12, 0, 0, 123456789, time.UTC).UnixNano()

	cr := ntp.CycleResult{
		Addr: netip.MustParseAddrPort("203.0.113.5:123"),
		Requests: []ntp.RequestRecord{
			rec(base, 5_000_000, -20),
			rec(base+2e9, 4_000_000, -20),
			rec(base+4e9, 3_000_001, -20), // odd delay: ceil matters
			rec(base+6e9, 6_000_000, -20),
		},
		Best: 2,
	}
	require.NoError(t, s.InsertCycle(ctx, id, 7, 0, cr, ntp.RejectNone))

	require.Equal(t, 4, count(t, s, `SELECT count(*) FROM ntp_request WHERE server_id=$1`, id))
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM ntp_request WHERE selected`))
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM ntp_request WHERE selected AND t_ns=$1 AND seq=2`, base+4e9))
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM ntp_sample`))
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM ntp_cycle WHERE has_sample AND reason='' AND kiss='' AND epoch=7`))

	var tNs, unc, delay, off int64
	var tsz time.Time
	var addr netip.Addr
	var tx, rx string
	require.NoError(t, s.pool.QueryRow(ctx,
		`SELECT t, t_ns, uncertainty_ns, delay_ns, offset_ns, addr, tx_src, rx_src FROM ntp_sample`).
		Scan(&tsz, &tNs, &unc, &delay, &off, &addr, &tx, &rx))
	require.Equal(t, base+4e9, tNs)
	require.Equal(t, cr.Requests[2].UncertaintyNs(), unc)
	require.Equal(t, int64(1_500_001), unc) // ceil(3_000_001/2); floor (953ns) not in play
	require.Equal(t, int64(3_000_001), delay)
	require.Equal(t, int64(-123456), off)
	require.Equal(t, netip.MustParseAddr("203.0.113.5"), addr)
	require.Equal(t, "kernel", tx)
	require.Equal(t, "user", rx)
	require.True(t, tsz.Equal(time.Unix(0, base+4e9).UTC().Truncate(time.Microsecond)), "timestamptz is microsecond-resolution; exactness lives in t_ns")

	// Request rows carry exact int64 fields.
	var t1, t4 int64
	var rtx string
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT t1, t4, tx_src FROM ntp_request WHERE seq=0`).Scan(&t1, &t4, &rtx))
	require.Equal(t, base, t1)
	require.Equal(t, base+3000, t4)
	require.Equal(t, "kernel", rtx)
}

func TestInsertCycleUncertaintyPrecisionFloor(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	base := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC).UnixNano()
	addr := netip.MustParseAddrPort("203.0.113.5:123")

	// Delay (100 ns) far below the precision tolerance (2^-20 s ≈ 953 ns):
	// the floor governs, and a naive ceil(δ/2)=50 would be wrong.
	floored := rec(base, 100, -20)
	// Delay well above the tolerance: ceil(δ/2).
	plain := rec(base+10e9, 7_000_001, -20)

	require.NoError(t, s.InsertCycle(ctx, id, 1, 0, ntp.CycleResult{Addr: addr, Requests: []ntp.RequestRecord{floored}, Best: 0}, ""))
	require.NoError(t, s.InsertCycle(ctx, id, 2, 0, ntp.CycleResult{Addr: addr, Requests: []ntp.RequestRecord{plain}, Best: 0}, ""))

	require.NotEqual(t, (floored.DelayNs+1)/2, floored.UncertaintyNs(), "test premise: floor must matter")
	require.Equal(t, (plain.DelayNs+1)/2, plain.UncertaintyNs(), "test premise: floor must not matter")

	rows, err := s.Samples(ctx, id, 0, base+100e9)
	require.NoError(t, err)
	require.Len(t, rows, 2)
	require.Equal(t, floored.UncertaintyNs(), rows[0].UncertaintyNs)
	require.Equal(t, int64(477), rows[0].UncertaintyNs)
	require.Equal(t, int64(100), rows[0].DelayNs, "delay stays raw")
	require.Equal(t, plain.UncertaintyNs(), rows[1].UncertaintyNs)
	require.Equal(t, int64(3_500_001), rows[1].UncertaintyNs)
}

func TestInsertCycleNoSample(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)

	// A cycle with no requests is stamped with its epoch start, not
	// the insert time (it may be written late from the buffer).
	const epoch = int64(28_125_000) // starts at Unix 1.8e9 s
	require.NoError(t, s.InsertCycle(ctx, id, epoch, 0, ntp.CycleResult{Best: -1}, ntp.RejectDNS))

	require.Equal(t, 0, count(t, s, `SELECT count(*) FROM ntp_sample`))
	require.Equal(t, 0, count(t, s, `SELECT count(*) FROM ntp_request`))
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM ntp_cycle WHERE reason='dns' AND NOT has_sample`))

	var got time.Time
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT t FROM ntp_cycle WHERE server_id=$1`, id).Scan(&got))
	want := time.Unix(0, scheduler.Start(epoch)).Truncate(time.Microsecond)
	require.True(t, want.Equal(got), "cycle t = %s, want %s", got, want)
}

func TestInsertCycleFailedRequestsAndKiss(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	base := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC).UnixNano()

	timeout := ntp.RequestRecord{T1: base, Reject: ntp.RejectTimeout, TxSrc: ntp.TSKernel}
	// A kiss record as produced by ntp: reply decoded (T4 set), no T2/T3,
	// Kiss set and Reject empty.
	kiss := ntp.RequestRecord{T1: base + 2e9, T4: base + 2e9 + 5000, Stratum: 0, LI: 3, Poll: 6, Precision: -20,
		RefID: [4]byte{'R', 'A', 'T', 'E'}, Kiss: "RATE", TxSrc: ntp.TSKernel, RxSrc: ntp.TSUser, HasHeader: true}
	cr := ntp.CycleResult{
		Addr:     netip.MustParseAddrPort("203.0.113.5:123"),
		Requests: []ntp.RequestRecord{timeout, kiss},
		Best:     -1,
		Kiss:     "RATE",
	}
	require.NoError(t, s.InsertCycle(ctx, id, 1, 0, cr, ntp.RejectNone))

	require.Equal(t, 0, count(t, s, `SELECT count(*) FROM ntp_request WHERE selected`))
	require.Equal(t, 0, count(t, s, `SELECT count(*) FROM ntp_sample`))
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM ntp_request WHERE reject='timeout'`))
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM ntp_request WHERE kiss='RATE' AND reject='' AND seq=1`))
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM ntp_cycle WHERE kiss='RATE' AND reason='' AND NOT has_sample AND t=$1`, time.Unix(0, base).UTC()))

	// Kiss row: no offset/delay/T2/T3, but the decoded header and T4 remain.
	var nulls int
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT count(*) FROM ntp_request WHERE seq=1 AND t2 IS NULL AND t3 IS NULL
		AND offset_ns IS NULL AND delay_ns IS NULL AND t4 IS NOT NULL AND stratum=0 AND li=3 AND refid IS NOT NULL AND rx_src='user'`).Scan(&nulls))
	require.Equal(t, 1, nulls)
}

func TestInsertCycleTimeoutRowHasNulls(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	base := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC).UnixNano()
	cr := ntp.CycleResult{
		Addr:     netip.MustParseAddrPort("203.0.113.5:123"),
		Requests: []ntp.RequestRecord{{T1: base, Reject: ntp.RejectTimeout, TxSrc: ntp.TSKernel}},
		Best:     -1,
	}
	require.NoError(t, s.InsertCycle(ctx, id, 9, 0, cr, ntp.RejectTimeout))

	var null int
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT count(*) FROM ntp_request WHERE
		t2 IS NULL AND t3 IS NULL AND t4 IS NULL AND offset_ns IS NULL AND delay_ns IS NULL AND li IS NULL
		AND stratum IS NULL AND poll IS NULL AND precision IS NULL AND root_delay_ns IS NULL
		AND root_disp_ns IS NULL AND refid IS NULL AND unsync IS NULL AND rx_src IS NULL`).Scan(&null))
	require.Equal(t, 1, null)

	var t1, tNs, epoch int64
	var seq int16
	var reject, tx string
	var addr *netip.Addr
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT t1, t_ns, epoch, seq, reject, tx_src, addr FROM ntp_request`).
		Scan(&t1, &tNs, &epoch, &seq, &reject, &tx, &addr))
	require.Equal(t, base, t1)
	require.Equal(t, base, tNs)
	require.Equal(t, int64(9), epoch)
	require.Equal(t, int16(0), seq)
	require.Equal(t, "timeout", reject)
	require.Equal(t, "kernel", tx)
	require.NotNil(t, addr)
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM ntp_cycle WHERE reason='timeout' AND NOT has_sample`))
}

func TestSamplesRangeOrdered(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	other := addTestServer(t, s, "b.example", false)
	base := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC).UnixNano()
	addr := netip.MustParseAddrPort("203.0.113.5:123")

	// Insert out of order; includes another server's row.
	for i, off := range []int64{30, 10, 40, 20, 0} {
		r := rec(base+off*1e9, 1_000_000, -20)
		r.Stratum = 1
		r.RefID = [4]byte{'G', 'P', 'S', 0}
		sid := id
		if i == 2 {
			sid = other
		}
		require.NoError(t, s.InsertCycle(ctx, sid, int64(i), 0, ntp.CycleResult{Addr: addr, Requests: []ntp.RequestRecord{r}, Best: 0}, ""))
	}

	rows, err := s.Samples(ctx, id, base+10e9, base+30e9)
	require.NoError(t, err)
	require.Len(t, rows, 2) // 10 and 20; 30 excluded (half-open), 0 before, 40 other server
	require.Equal(t, base+10e9, rows[0].TNs)
	require.Equal(t, base+20e9, rows[1].TNs)
	require.Equal(t, "GPS", rows[0].RefID)
	require.Equal(t, uint8(1), rows[0].Stratum)
	require.Equal(t, "kernel", rows[0].TxSrc)

	all, err := s.Samples(ctx, id, 0, base+1000e9)
	require.NoError(t, err)
	require.Len(t, all, 4)
	for i := 1; i < len(all); i++ {
		require.Less(t, all[i-1].TNs, all[i].TNs)
	}
}

func TestSampleRefIDStratum2Dotted(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	base := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC).UnixNano()
	require.NoError(t, s.InsertCycle(ctx, id, 1, 0, ntp.CycleResult{Addr: netip.MustParseAddrPort("[2001:db8::1]:123"), Requests: []ntp.RequestRecord{rec(base, 1e6, -20)}, Best: 0}, ""))
	rows, err := s.Samples(ctx, id, 0, base+1)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, "10.1.2.3", rows[0].RefID)
}

func TestLatestTimestampSources(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	tx, rx, err := s.LatestTimestampSources(ctx)
	require.NoError(t, err)
	require.Equal(t, "", tx)
	require.Equal(t, "", rx)

	id := addTestServer(t, s, "a.example", false)
	base := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC).UnixNano()
	addr := netip.MustParseAddrPort("203.0.113.5:123")
	older := rec(base, 1e6, -20)
	older.TxSrc, older.RxSrc = ntp.TSUser, ntp.TSUser
	newer := rec(base+1e9, 1e6, -20)
	require.NoError(t, s.InsertCycle(ctx, id, 2, 0, ntp.CycleResult{Addr: addr, Requests: []ntp.RequestRecord{newer}, Best: 0}, ""))
	require.NoError(t, s.InsertCycle(ctx, id, 1, 0, ntp.CycleResult{Addr: addr, Requests: []ntp.RequestRecord{older}, Best: 0}, ""))
	tx, rx, err = s.LatestTimestampSources(ctx)
	require.NoError(t, err)
	require.Equal(t, "kernel", tx)
	require.Equal(t, "user", rx)
}

func TestHostClockRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	_, ok, err := s.LatestHostClock(ctx)
	require.NoError(t, err)
	require.False(t, ok)

	at := time.Date(2026, 11, 23, 12, 0, 0, 987654321, time.UTC).UnixNano()
	r1 := hostclock.Reading{AtNs: at, Status: 0x2001, Synced: true, MaxErrorUs: 500, EstErrorUs: 12, OffsetNs: -4567, FreqPPB: 12.345678901234, TAI: 37}
	r2 := r1
	r2.AtNs = at + 1e9
	r2.OffsetNs = 8901
	require.NoError(t, s.InsertHostClock(ctx, r1))
	require.NoError(t, s.InsertHostClock(ctx, r2))
	got, ok, err := s.LatestHostClock(ctx)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, r2, got)
}

func TestPing(t *testing.T) {
	s := newTestStore(t)
	require.NoError(t, s.Ping(context.Background()))
}

func TestSamplesSubMicrosecondBounds(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	base := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC).UnixNano()
	r := rec(base+999, 1e6, -20) // 999 ns past a whole microsecond
	require.NoError(t, s.InsertCycle(ctx, id, 1, 0, ntp.CycleResult{Addr: netip.MustParseAddrPort("203.0.113.5:123"), Requests: []ntp.RequestRecord{r}, Best: 0}, ""))

	rows, err := s.Samples(ctx, id, base, base+999)
	require.NoError(t, err)
	require.Empty(t, rows, "upper bound is exclusive at ns resolution")
	rows, err = s.Samples(ctx, id, base+999, base+1000)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, base+999, rows[0].TNs)
	rows, err = s.Samples(ctx, id, base+1000, base+5000)
	require.NoError(t, err)
	require.Empty(t, rows)
}

func TestMigrationsDownThenUp(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	db := stdlib.OpenDBFromPool(s.pool)
	defer db.Close()
	p, err := goose.NewProvider(goose.DialectPostgres, db, mustSub())
	require.NoError(t, err)
	_, err = p.DownTo(ctx, 0)
	require.NoError(t, err)
	var n int
	var n0 string
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema='public' AND table_name IN ('server','ntp_request','ntp_sample','ntp_cycle','host_clock','snmp_target','snmp_poll','snmp_metric','snmp_state','ntp_req_rate','snmp_latest','comparison','setting','ntp_sample_1m','ntp_sample_1h','comparison_1m','comparison_1h')`).Scan(&n))
	require.Equal(t, 0, n)
	_, err = p.Up(ctx)
	require.NoError(t, err)
	// From nothing, every migration applies once, in ascending order (the
	// strict provider would refuse anything else): 0001 to the newest.
	ents, err := fs.ReadDir(mustSub(), ".")
	require.NoError(t, err)
	vrows, err := s.pool.Query(ctx, `SELECT version_id FROM goose_db_version WHERE version_id > 0 AND is_applied ORDER BY id`)
	require.NoError(t, err)
	applied, err := pgx.CollectRows(vrows, pgx.RowTo[int64])
	require.NoError(t, err)
	want := make([]int64, len(ents))
	for i := range want {
		want[i] = int64(i + 1)
	}
	require.GreaterOrEqual(t, len(want), 12)
	require.Equal(t, want, applied)
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_name='snmp_target' AND column_name IN ('hide_position','hide_identifiers')`).Scan(&n))
	require.Equal(t, 2, n)

	// 0004 alone: down drops hide_identifiers, up restores it with default true.
	_, err = p.DownTo(ctx, 3)
	require.NoError(t, err)
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_name='snmp_target' AND column_name='hide_identifiers'`).Scan(&n))
	require.Equal(t, 0, n)
	_, err = p.Up(ctx)
	require.NoError(t, err)
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT column_default FROM information_schema.columns WHERE table_name='snmp_target' AND column_name='hide_identifiers'`).Scan(&n0))
	require.Equal(t, "true", n0)

	// 0005 alone: down drops comparison and setting, up recreates them.
	_, err = p.DownTo(ctx, 4)
	require.NoError(t, err)
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema='public' AND table_name IN ('comparison','setting')`).Scan(&n))
	require.Equal(t, 0, n)
	_, err = p.Up(ctx)
	require.NoError(t, err)
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema='public' AND table_name IN ('comparison','setting')`).Scan(&n))
	require.Equal(t, 2, n)

	// 0006 alone: down drops the four views (and policies), up recreates them
	// with their refresh policies.
	const views = `('ntp_sample_1m','ntp_sample_1h','comparison_1m','comparison_1h')`
	_, err = p.DownTo(ctx, 5)
	require.NoError(t, err)
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT count(*) FROM timescaledb_information.continuous_aggregates WHERE view_name IN `+views).Scan(&n))
	require.Equal(t, 0, n)
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT count(*) FROM timescaledb_information.jobs WHERE proc_name='policy_refresh_continuous_aggregate'`).Scan(&n))
	require.Equal(t, 0, n)
	_, err = p.Up(ctx)
	require.NoError(t, err)
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT count(*) FROM timescaledb_information.continuous_aggregates WHERE view_name IN `+views+` AND NOT materialized_only`).Scan(&n))
	require.Equal(t, 4, n)
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT count(*) FROM timescaledb_information.jobs WHERE proc_name='policy_refresh_continuous_aggregate'`).Scan(&n))
	require.Equal(t, 4, n)

	// 0013 alone: interval_s (seconds) <-> interval_mult (epochs); a
	// sub-epoch interval becomes 64 s on the way down. Up again maps the
	// multiplier back to seconds. ntp_cycle.interval_s and
	// comparison.samples come and go.
	_, err = s.pool.Exec(ctx, `INSERT INTO server (host, label, interval_s) VALUES ('fast.example', 'fast', 1), ('slow.example', 'slow', 256)`)
	require.NoError(t, err)
	_, err = p.DownTo(ctx, 12)
	require.NoError(t, err)
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE (table_name='server' AND column_name='interval_s') OR (table_name='ntp_cycle' AND column_name='interval_s') OR (table_name='comparison' AND column_name='samples')`).Scan(&n))
	require.Equal(t, 0, n)
	var fastM, slowM int
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT (SELECT interval_mult FROM server WHERE host='fast.example'), (SELECT interval_mult FROM server WHERE host='slow.example')`).Scan(&fastM, &slowM))
	require.Equal(t, []int{1, 4}, []int{fastM, slowM})
	_, err = s.pool.Exec(ctx, `INSERT INTO server (host, label, interval_mult) VALUES ('bad.example', 'bad', 3)`)
	require.Error(t, err, "the old check is back")
	_, err = p.Up(ctx)
	require.NoError(t, err)
	var fastS, slowS int
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT (SELECT interval_s FROM server WHERE host='fast.example'), (SELECT interval_s FROM server WHERE host='slow.example')`).Scan(&fastS, &slowS))
	require.Equal(t, []int{64, 256}, []int{fastS, slowS})
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_name='server' AND column_name='interval_mult'`).Scan(&n))
	require.Equal(t, 0, n)
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE (table_name='ntp_cycle' AND column_name='interval_s') OR (table_name='comparison' AND column_name='samples')`).Scan(&n))
	require.Equal(t, 2, n)
	_, err = s.pool.Exec(ctx, `INSERT INTO server (host, label, interval_s) VALUES ('bad.example', 'bad', 3)`)
	require.Error(t, err)

	// 0014 alone: down drops the three device API tables, up recreates
	// them (and the hypertable); applying the up statements a second time
	// changes nothing.
	const apiTables = `('device_api_target','device_api_latest','device_api_metric')`
	_, err = p.DownTo(ctx, 13)
	require.NoError(t, err)
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema='public' AND table_name IN `+apiTables).Scan(&n))
	require.Equal(t, 0, n)
	_, err = p.Up(ctx)
	require.NoError(t, err)
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema='public' AND table_name IN `+apiTables).Scan(&n))
	require.Equal(t, 3, n)
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT count(*) FROM timescaledb_information.hypertables WHERE hypertable_name='device_api_metric'`).Scan(&n))
	require.Equal(t, 1, n)
	up, err := fs.ReadFile(mustSub(), "0014_device_api.sql")
	require.NoError(t, err)
	upSQL := string(up)
	upSQL = upSQL[:strings.Index(upSQL, "-- +goose Down")]
	_, err = s.pool.Exec(ctx, upSQL)
	require.NoError(t, err, "0014 up is idempotent")

	// 0015 alone: down drops the signal environment tables and the group
	// column, up recreates them; the up statements are idempotent.
	const gnssTables = `('gnss_obs','gnss_history_file','gnss_baseline','gnss_env_state','gnss_event','gnss_env_map')`
	_, err = p.DownTo(ctx, 14)
	require.NoError(t, err)
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema='public' AND table_name IN `+gnssTables).Scan(&n))
	require.Equal(t, 0, n)
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns WHERE table_name='device_api_target' AND column_name='public_signal_env'`).Scan(&n))
	require.Equal(t, 0, n)
	_, err = p.Up(ctx)
	require.NoError(t, err)
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema='public' AND table_name IN `+gnssTables).Scan(&n))
	require.Equal(t, 6, n)
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT count(*) FROM timescaledb_information.hypertables WHERE hypertable_name='gnss_obs'`).Scan(&n))
	require.Equal(t, 1, n)
	up, err = fs.ReadFile(mustSub(), "0015_gnss_env.sql")
	require.NoError(t, err)
	upSQL = string(up)
	upSQL = upSQL[:strings.Index(upSQL, "-- +goose Down")]
	_, err = s.pool.Exec(ctx, upSQL)
	require.NoError(t, err, "0015 up is idempotent")
}

func TestInsertCycleRejectedRowsStoreNullsNotZeros(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	base := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC).UnixNano()

	// bogus_origin as produced by ntp: header decoded, T2/T3/offset/delay
	// never computed (zero in the record, absent in reality).
	bogus := ntp.RequestRecord{T1: base, T4: base + 4000, LI: 0, Stratum: 2, Poll: 6, Precision: -20,
		RootDelayNs: 1000, RootDispNs: 2000, RefID: [4]byte{10, 0, 0, 1}, Reject: ntp.RejectBogusOrigin,
		TxSrc: ntp.TSKernel, RxSrc: ntp.TSKernel, HasHeader: true}
	// malformed: a datagram arrived (T4 set) but nothing could be decoded.
	malformed := ntp.RequestRecord{T1: base + 2e9, T4: base + 2e9 + 3000, Reject: ntp.RejectMalformed,
		TxSrc: ntp.TSKernel, RxSrc: ntp.TSKernel}
	cr := ntp.CycleResult{
		Addr:     netip.MustParseAddrPort("203.0.113.5:123"),
		Requests: []ntp.RequestRecord{bogus, malformed},
		Best:     -1,
	}
	require.NoError(t, s.InsertCycle(ctx, id, 1, 0, cr, ntp.RejectMalformed))

	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM ntp_request WHERE seq=0 AND reject='bogus_origin'
		AND t2 IS NULL AND t3 IS NULL AND offset_ns IS NULL AND delay_ns IS NULL
		AND t4=$1 AND stratum=2 AND li=0 AND poll=6 AND precision=-20 AND root_delay_ns=1000
		AND root_disp_ns=2000 AND refid IS NOT NULL AND unsync IS NOT NULL AND rx_src='kernel'`, base+4000),
		"bogus_origin: header kept, times NULL")
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM ntp_request WHERE seq=1 AND reject='malformed'
		AND t2 IS NULL AND t3 IS NULL AND offset_ns IS NULL AND delay_ns IS NULL
		AND li IS NULL AND stratum IS NULL AND poll IS NULL AND precision IS NULL AND root_delay_ns IS NULL
		AND root_disp_ns IS NULL AND refid IS NULL AND unsync IS NULL AND t4=$1 AND rx_src='kernel'`, base+2e9+3000),
		"malformed: header and times NULL, receive time kept")
}

func TestInsertCycleIdempotent(t *testing.T) {
	// A retry after a commit whose acknowledgement was lost must not fail
	// or duplicate rows.
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	base := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC).UnixNano()
	addr := netip.MustParseAddrPort("203.0.113.5:123")
	withSample := ntp.CycleResult{Addr: addr, Requests: []ntp.RequestRecord{rec(base, 1_000_000, -20), rec(base+2e9, 2_000_000, -20)}, Best: 0}
	const dnsEpoch = int64(28_125_000)
	for i := 0; i < 2; i++ {
		require.NoError(t, s.InsertCycle(ctx, id, 5, 0, withSample, ntp.RejectNone), "attempt %d", i)
		require.NoError(t, s.InsertCycle(ctx, id, dnsEpoch, 0, ntp.CycleResult{Best: -1}, ntp.RejectDNS), "attempt %d", i)
	}
	require.Equal(t, 2, count(t, s, `SELECT count(*) FROM ntp_cycle`))
	require.Equal(t, 2, count(t, s, `SELECT count(*) FROM ntp_request`))
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM ntp_sample`))
}

func TestIsPermanent(t *testing.T) {
	require.True(t, IsPermanent(&pgconn.PgError{Code: "23503"}))
	require.True(t, IsPermanent(fmt.Errorf("store: insert cycle: %w", &pgconn.PgError{Code: "23505"})))
	require.False(t, IsPermanent(&pgconn.PgError{Code: "08006"}))
	require.False(t, IsPermanent(&pgconn.PgError{Code: "57014"}))
	require.False(t, IsPermanent(context.DeadlineExceeded))
	require.False(t, IsPermanent(nil))
}

func TestInsertCycleForRemovedServerIsPermanent(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	require.NoError(t, s.RemoveServer(ctx, id))
	err := s.InsertCycle(ctx, id, 1, 0, ntp.CycleResult{Best: -1}, ntp.RejectDNS)
	require.Error(t, err)
	require.True(t, IsPermanent(err), "FK violation: %v", err)
}

func TestEnableClearsRefusal(t *testing.T) {
	// DENY/RSTR: probing waits for the admin to re-enable the server.
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	require.NoError(t, s.UpdateKoD(ctx, id, ntp.KoDState{BackoffMult: 8, Refused: true}))

	require.NoError(t, s.SetEnabled(ctx, id, false))
	list, _ := s.ListServers(ctx)
	require.Equal(t, "refused", list[0].State, "disable keeps the refusal")

	require.NoError(t, s.SetEnabled(ctx, id, true))
	list, _ = s.ListServers(ctx)
	require.True(t, list[0].Enabled)
	require.Equal(t, "active", list[0].State, "enable clears the refusal")
	require.Equal(t, 8, list[0].BackoffMult, "the RATE backoff is kept")
}

func TestLastCycleEpoch(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	id, err := s.AddServer(ctx, Server{Label: "a", Host: "192.0.2.1", Port: 123, Enabled: true, IntervalS: 64, BackoffMult: 1})
	require.NoError(t, err)
	_, ok, err := s.LastCycleEpoch(ctx, id)
	require.NoError(t, err)
	require.False(t, ok)
	require.NoError(t, s.InsertCycle(ctx, id, 41, 0, ntp.CycleResult{Best: -1}, ntp.RejectDNS))
	require.NoError(t, s.InsertCycle(ctx, id, 40, 0, ntp.CycleResult{Best: -1}, ntp.RejectDNS))
	k, ok, err := s.LastCycleEpoch(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, int64(41), k)
}
