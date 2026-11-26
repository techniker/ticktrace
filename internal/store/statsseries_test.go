package store

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/ntp"
	"sixtopia.net/ticktrace/internal/scheduler"
)

func insertEpochSample(t *testing.T, s *Store, server, epoch, offset, delay int64) {
	t.Helper()
	tNs := scheduler.Start(epoch) + 123_456_000 + delay*1000 // distinct microseconds keep (server, t) unique
	_, err := s.pool.Exec(context.Background(), `
INSERT INTO ntp_sample (t, t_ns, server_id, epoch, addr, offset_ns, delay_ns, uncertainty_ns, root_delay_ns, root_disp_ns,
  stratum, li, refid, unsync, tx_src, rx_src)
VALUES ($1, $2::bigint, $3::bigint, $4::bigint, '192.0.2.1', $5::bigint, $6::bigint, 1, 0, 0, 2, 0, '\x0a010203', false, 'kernel', 'kernel')`,
		tsz(tNs), tNs, server, epoch, offset, delay)
	require.NoError(t, err)
}

func insertEpochCycle(t *testing.T, s *Store, server, epoch int64, hasSample bool) {
	t.Helper()
	_, err := s.pool.Exec(context.Background(), `
INSERT INTO ntp_cycle (t, server_id, epoch, reason, kiss, has_sample) VALUES ($1, $2::bigint, $3::bigint, '', '', $4)`,
		tsz(scheduler.Start(epoch)+1), server, epoch, hasSample)
	require.NoError(t, err)
}

func insertEpochComparison(t *testing.T, s *Store, server, epoch int64, mode string, ref, delta *int64) {
	t.Helper()
	tNs := scheduler.Start(epoch)
	var u *int64
	if delta != nil {
		v := int64(1)
		u = &v
	}
	_, err := s.pool.Exec(context.Background(), `
INSERT INTO comparison (t, t_ns, epoch, server_id, mode, ref_server_id, delta_ns, u_ns)
VALUES ($1, $2::bigint, $3::bigint, $4::bigint, $5, $6::bigint, $7::bigint, $8::bigint)`,
		tsz(tNs), tNs, epoch, server, mode, ref, delta, u)
	require.NoError(t, err)
}

func TestSampleEpochOffsets(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	other := addTestServer(t, s, "b.example", false)
	k := scheduler.Index(1_795_000_000_000_000_000)
	insertEpochSample(t, s, id, k, 111, 5)
	insertEpochSample(t, s, id, k, 222, 3) // same epoch, smaller delay wins
	insertEpochSample(t, s, id, k+1, 333, 5)
	insertEpochSample(t, s, id, k+2, 444, 5) // outside [k, k+2)
	insertEpochSample(t, s, other, k, 999, 1)

	got, err := s.SampleEpochOffsets(ctx, id, k, k+2)
	require.NoError(t, err)
	require.Equal(t, []EpochOffset{{k, 222}, {k + 1, 333}}, got)
}

func TestComparisonEpochDeltasExcludesGapsAndOtherModes(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	ref := addTestServer(t, s, "r.example", true)
	k := scheduler.Index(1_795_000_000_000_000_000)
	i64 := func(v int64) *int64 { return &v }
	insertEpochComparison(t, s, id, k, "reference", &ref, i64(10))
	insertEpochComparison(t, s, id, k+1, "reference", &ref, nil) // gap
	insertEpochComparison(t, s, id, k+2, "reference", &ref, i64(-30))
	insertEpochComparison(t, s, id, k+2, "ensemble", nil, i64(7))

	got, err := s.ComparisonEpochDeltas(ctx, id, "reference", k, k+3)
	require.NoError(t, err)
	require.Equal(t, []EpochDelta{{k, &ref, 10}, {k + 2, &ref, -30}}, got)
	got, err = s.ComparisonEpochDeltas(ctx, id, "ensemble", k, k+3)
	require.NoError(t, err)
	require.Equal(t, []EpochDelta{{k + 2, nil, 7}}, got)
}

func TestCyclesRoundTripMultiplier(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	const realistic = int64(1_795_000_000_000_000_000)
	k := scheduler.Index(realistic)
	cr := func(ep int64) ntp.CycleResult {
		return ntp.CycleResult{Best: -1}
	}
	require.NoError(t, s.InsertCycle(ctx, id, k, 64, cr(k), ntp.RejectDNS))
	require.NoError(t, s.InsertCycle(ctx, id, k+4, 256, cr(k+4), ntp.RejectDNS))
	require.NoError(t, s.InsertCycle(ctx, id, k+8, 0, cr(k+8), ntp.RejectDNS)) // unknown -> NULL
	require.NoError(t, s.InsertCycle(ctx, id, k+9, 2, cr(k+9), ntp.RejectDNS)) // sub-epoch: mult NULL
	var nulls, ivNulls int
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT count(*) FROM ntp_cycle WHERE mult IS NULL`).Scan(&nulls))
	require.Equal(t, 2, nulls)
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT count(*) FROM ntp_cycle WHERE interval_s IS NULL`).Scan(&ivNulls))
	require.Equal(t, 1, ivNulls)

	got, err := s.Cycles(ctx, id, k, k+10)
	require.NoError(t, err)
	require.Equal(t, []Cycle{{k, 1, 64}, {k + 4, 4, 256}, {k + 8, 0, 0}, {k + 9, 1, 2}}, got)
	got, err = s.Cycles(ctx, id, k, k+8)
	require.NoError(t, err)
	require.Equal(t, []Cycle{{k, 1, 64}, {k + 4, 4, 256}}, got)

	// History written before interval_s existed reads as mult x 64.
	_, err = s.pool.Exec(ctx, `UPDATE ntp_cycle SET interval_s = NULL WHERE epoch = $1`, k+4)
	require.NoError(t, err)
	got, err = s.Cycles(ctx, id, k+4, k+5)
	require.NoError(t, err)
	require.Equal(t, []Cycle{{k + 4, 4, 256}}, got)

	lo, hi, unknown, err := s.CycleIntervalRange(ctx, id, k, k+10)
	require.NoError(t, err)
	require.Equal(t, 2, lo)
	require.Equal(t, 256, hi)
	require.True(t, unknown, "the k+8 cycle has neither column")
	lo, hi, unknown, err = s.CycleIntervalRange(ctx, id, k+9, k+10)
	require.NoError(t, err)
	require.Equal(t, []int{2, 2}, []int{lo, hi})
	require.False(t, unknown)
}

func TestCyclesIncludeFailedAttempts(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	k := scheduler.Index(1_795_000_000_000_000_000)
	insertEpochCycle(t, s, id, k, true)
	insertEpochCycle(t, s, id, k+4, false)
	insertEpochCycle(t, s, id, k+8, true)
	got, err := s.Cycles(ctx, id, k, k+8)
	require.NoError(t, err)
	require.Equal(t, []Cycle{{k, 0, 0}, {k + 4, 0, 0}}, got)
}

func TestHasSNMPIntBetween(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	const at = int64(1_795_515_115_920_972_544)
	min := int64(time.Minute)
	txt, v := "-0.001079", int64(-1079)
	rec := func(at int64, m SNMPMetricRow) {
		require.NoError(t, s.InsertSNMPPoll(ctx, SNMPPollRecord{ServerID: id, AtNs: at, OK: true, Metrics: []SNMPMetricRow{m}}))
	}
	has := func(lo, hi int64) bool {
		ok, err := s.HasSNMPIntBetween(ctx, id, "k", "0", lo, hi)
		require.NoError(t, err)
		return ok
	}
	rec(at, SNMPMetricRow{Key: "k", Idx: "0", Text: &txt})
	require.False(t, has(at-min, at+min), "text rows alone are not int history")
	rec(at+min, SNMPMetricRow{Key: "k", Idx: "0", Int: &v})
	require.True(t, has(at, at+2*min))
	require.True(t, has(at+min, at+min+1), "lower bound inclusive")
	require.False(t, has(at, at+min), "upper bound exclusive")
	require.False(t, has(at+min+1, at+3*min))
}

func TestEarliestRawRows(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	ref := addTestServer(t, s, "r.example", true)
	k := scheduler.Index(1_795_000_000_000_000_000)
	_, ok, err := s.EarliestSampleNs(ctx, id, 0, scheduler.Start(k+100))
	require.NoError(t, err)
	require.False(t, ok)

	one := int64(1)
	for _, e := range []int64{k - 200*86400/64, k + 5} {
		insertEpochSample(t, s, id, e, 1, 1)
		insertEpochComparison(t, s, id, e, "reference", &ref, &one)
	}
	insertEpochComparison(t, s, id, k-300*86400/64, "reference", &ref, nil) // gap rows do not count
	old := scheduler.Start(k-200*86400/64) + 123_456_000 + 1000
	got, ok, err := s.EarliestSampleNs(ctx, id, 0, scheduler.Start(k+100))
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, old, got)
	got, ok, err = s.EarliestComparisonNs(ctx, id, "reference", 0, scheduler.Start(k+100))
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, scheduler.Start(k-200*86400/64), got)
	_, ok, err = s.EarliestComparisonNs(ctx, id, "ensemble", 0, scheduler.Start(k+100))
	require.NoError(t, err)
	require.False(t, ok)
	_, ok, err = s.EarliestSampleNs(ctx, id, 0, scheduler.Start(k-200*86400/64))
	require.NoError(t, err)
	require.False(t, ok, "upper bound is exclusive")
	got, ok, err = s.EarliestSampleNs(ctx, id, scheduler.Start(k-100*86400/64), scheduler.Start(k+100))
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, scheduler.Start(k+5)+123_456_000+1000, got, "lower bound skips the older row")
}

// planChunks returns the EXPLAIN text and the number of chunk scans in it.
func planChunks(t *testing.T, s *Store, q string, args ...any) (string, int) {
	t.Helper()
	rows, err := s.pool.Query(context.Background(), "EXPLAIN "+q, args...)
	require.NoError(t, err)
	defer rows.Close()
	var plan string
	// Distinct chunks: a compressed chunk appears several times in a plan
	// (columnar scan, its compressed relation, the uncompressed rest).
	chunks := map[string]bool{}
	for rows.Next() {
		var l string
		require.NoError(t, rows.Scan(&l))
		plan += l + "\n"
		if i := strings.Index(l, " on _hyper_"); i >= 0 {
			if m := chunkNameRe.FindString(l[i:]); m != "" {
				chunks[m] = true
			}
		}
	}
	require.NoError(t, rows.Err())
	return plan, len(chunks)
}

// chunkNameRe is a TimescaleDB chunk name without suffixes (_compressed, …).
var chunkNameRe = regexp.MustCompile(`_hyper_\d+_\d+_chunk`)

func TestSeriesQueriesPruneChunks(t *testing.T) {
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	ref := addTestServer(t, s, "r.example", true)
	k := scheduler.Index(1_795_000_000_000_000_000)
	old := k - 200*86400/64 // 200 days back: other chunks
	one := int64(1)
	for _, e := range []int64{old, k} {
		insertEpochSample(t, s, id, e, 1, 1)
		insertEpochCycle(t, s, id, e, true)
		insertEpochComparison(t, s, id, e, "reference", &ref, &one)
	}
	lo, hi := epochTimeBounds(k, k+10)
	for name, c := range map[string]struct {
		q    string
		args []any
	}{
		"samples":    {sampleEpochsSQL, []any{id, lo, hi, k, k + 10}},
		"comparison": {comparisonEpochsSQL, []any{id, "reference", lo, hi, k, k + 10}},
		"cycles":     {cyclesSQL, []any{id, lo, hi, k, k + 10}},
		"earliest samples": {earliestSampleSQL, []any{id, lo, hi,
			scheduler.Start(k), scheduler.Start(k + 10)}},
		"earliest comparison": {earliestComparisonSQL, []any{id, "reference", lo, hi,
			scheduler.Start(k), scheduler.Start(k + 10)}},
	} {
		plan, n := planChunks(t, s, c.q, c.args...)
		t.Log(name, "\n", plan)
		require.Equal(t, 1, n, "%s: only the chunk of the window is scanned", name)
	}
}

func TestLatestSampleAndComparisonNs(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	other := addTestServer(t, s, "b.example", false)
	const realistic = int64(1_795_000_000_000_000_000)
	k := scheduler.Index(realistic)
	since := scheduler.Start(k) - int64(time.Hour)

	_, ok, err := s.LatestSampleNs(ctx, id, since)
	require.NoError(t, err)
	require.False(t, ok)
	_, ok, err = s.LatestComparisonNs(ctx, id, since)
	require.NoError(t, err)
	require.False(t, ok)

	insertEpochSample(t, s, id, k, 1, 5)
	insertEpochSample(t, s, id, k+3, 2, 5)
	insertEpochSample(t, s, other, k+9, 3, 5)
	insertEpochSample(t, s, id, k-100000, 4, 5) // older than since
	ref := other
	insertEpochComparison(t, s, id, k+1, "reference", &ref, nil)
	insertEpochComparison(t, s, id, k+2, "ensemble", nil, nil)

	got, ok, err := s.LatestSampleNs(ctx, id, since)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, scheduler.Start(k+3)+123_456_000+5000, got)
	got, ok, err = s.LatestComparisonNs(ctx, id, since)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, scheduler.Start(k+2), got)

	_, ok, err = s.LatestSampleNs(ctx, id, scheduler.Start(k+4))
	require.NoError(t, err)
	require.False(t, ok)
}

func TestLatestSNMPIntNs(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	other := addTestServer(t, s, "b.example", false)
	const at = int64(1_795_515_115_920_972_544)
	min := int64(time.Minute)
	v, txt := int64(5), "0.5"
	rec := func(server, at int64, key string, m SNMPMetricRow) {
		m.Key, m.Idx = key, "0"
		require.NoError(t, s.InsertSNMPPoll(ctx, SNMPPollRecord{ServerID: server, AtNs: at, OK: true, Metrics: []SNMPMetricRow{m}}))
	}
	since := at - int64(time.Hour)
	_, ok, err := s.LatestSNMPIntNs(ctx, id, "k", "0", since)
	require.NoError(t, err)
	require.False(t, ok)

	rec(id, at, "k", SNMPMetricRow{Int: &v})
	rec(id, at+min, "k", SNMPMetricRow{Int: &v})
	rec(id, at+2*min, "k", SNMPMetricRow{Text: &txt}) // text rows do not count
	rec(id, at+3*min, "other", SNMPMetricRow{Int: &v})
	rec(other, at+4*min, "k", SNMPMetricRow{Int: &v})
	rec(id, at-48*int64(time.Hour), "k", SNMPMetricRow{Int: &v}) // before the lookback
	got, ok, err := s.LatestSNMPIntNs(ctx, id, "k", "0", since)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, at+min, got)
	_, ok, err = s.LatestSNMPIntNs(ctx, id, "k", "0", at+2*min)
	require.NoError(t, err)
	require.False(t, ok)
}
