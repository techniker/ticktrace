package store

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

// Realistic nanosecond clock: minute boundaries are exact in timestamptz.
const aggBase = int64(1_795_000_000_000_000_000) - int64(1_795_000_000_000_000_000)%int64(time.Hour)

func insertAggSample(t *testing.T, s *Store, server, tNs, offset, delay int64) {
	t.Helper()
	_, err := s.pool.Exec(context.Background(), `
INSERT INTO ntp_sample (t, t_ns, server_id, epoch, addr, offset_ns, delay_ns, uncertainty_ns, root_delay_ns, root_disp_ns,
  stratum, li, refid, unsync, tx_src, rx_src)
VALUES ($1, $2::bigint, $3::bigint, $4::bigint, '192.0.2.1', $5::bigint, $6::bigint, 1, 0, 0, 2, 0, '\x0a010203', false, 'kernel', 'kernel')`,
		tsz(tNs), tNs, server, tNs/int64(10*time.Second), offset, delay)
	require.NoError(t, err)
}

func insertAggComparison(t *testing.T, s *Store, server, tNs int64, mode string, delta, u *int64) {
	t.Helper()
	insertAggComparisonRef(t, s, server, tNs, mode, nil, delta, u)
}

func insertAggComparisonRef(t *testing.T, s *Store, server, tNs int64, mode string, ref, delta, u *int64) {
	t.Helper()
	_, err := s.pool.Exec(context.Background(), `
INSERT INTO comparison (t, t_ns, epoch, server_id, mode, ref_server_id, delta_ns, u_ns)
VALUES ($1, $2::bigint, $3::bigint, $4::bigint, $5, $6::bigint, $7::bigint, $8::bigint)`,
		tsz(tNs), tNs, tNs/int64(10*time.Second), server, mode, ref, delta, u)
	require.NoError(t, err)
}

// refreshAll refreshes the 1 m views, then the 1 h views, over the full range.
// refresh_continuous_aggregate is a procedure and cannot run in a transaction,
// so it goes through the pool directly.
func refreshAll(t *testing.T, s *Store) {
	t.Helper()
	for _, v := range []string{"ntp_sample_1m", "comparison_1m", "ntp_sample_1h", "comparison_1h"} {
		callRefresh(t, s, `CALL refresh_continuous_aggregate('`+v+`', NULL, NULL)`)
	}
}

func TestSampleAggMinDelaySemantics(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	m := int64(time.Minute)
	insertAggSample(t, s, id, aggBase+1*int64(time.Second), 100, 9)
	insertAggSample(t, s, id, aggBase+2*int64(time.Second), -50, 1)
	insertAggSample(t, s, id, aggBase+3*int64(time.Second), 200, 5)
	refreshAll(t, s)

	rows, err := s.SampleAgg(ctx, id, "1m", aggBase, aggBase+m)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, AggRow{BucketNs: aggBase, N: 3, MinNs: -50, MaxNs: 200, MeanNs: "83.333333",
		MinDelayOffsetNs: -50, MinDelayNs: 1}, rows[0])

	// Half-open range on the bucket start.
	rows, err = s.SampleAgg(ctx, id, "1m", aggBase+m, aggBase+2*m)
	require.NoError(t, err)
	require.Empty(t, rows)
	_, err = s.SampleAgg(ctx, id, "5m", aggBase, aggBase+m)
	require.Error(t, err)
}

func TestSampleAgg1hFromMinutes(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	m, sec := int64(time.Minute), int64(time.Second)
	// Minute 0: one sample (offset 10, delay 7). Minute 1: three samples,
	// offsets 20, 30, 50 with delays 8, 2, 9 (minimum delay 2 -> offset 30).
	insertAggSample(t, s, id, aggBase+sec, 10, 7)
	insertAggSample(t, s, id, aggBase+m+sec, 20, 8)
	insertAggSample(t, s, id, aggBase+m+2*sec, 30, 2)
	insertAggSample(t, s, id, aggBase+m+3*sec, 50, 9)
	// Next hour: must land in its own bucket.
	insertAggSample(t, s, id, aggBase+int64(time.Hour)+sec, 1, 1)
	refreshAll(t, s)

	rows, err := s.SampleAgg(ctx, id, "1h", aggBase, aggBase+2*int64(time.Hour))
	require.NoError(t, err)
	require.Len(t, rows, 2)
	// Exact mean from stored sums: (10+20+30+50)/4 = 27.5 (minute means would be 10 and 33.33..).
	require.Equal(t, int64(4), rows[0].N)
	require.Equal(t, int64(10), rows[0].MinNs)
	require.Equal(t, int64(50), rows[0].MaxNs)
	require.Equal(t, aggBase, rows[0].BucketNs)
	require.Equal(t, int64(30), rows[0].MinDelayOffsetNs)
	require.Equal(t, int64(2), rows[0].MinDelayNs)
	require.Equal(t, "27.5", rows[0].MeanNs)
	require.Equal(t, aggBase+int64(time.Hour), rows[1].BucketNs)
}

func TestComparisonAggExcludesGaps(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	sec := int64(time.Second)
	i64 := func(v int64) *int64 { return &v }
	insertAggComparison(t, s, id, aggBase+1*sec, "reference", i64(100), i64(50))
	insertAggComparison(t, s, id, aggBase+2*sec, "reference", i64(-20), i64(10)) // minimum u
	insertAggComparison(t, s, id, aggBase+3*sec, "reference", nil, nil)          // gap
	insertAggComparison(t, s, id, aggBase+4*sec, "ensemble", i64(7), i64(3))
	refreshAll(t, s)

	rows, err := s.ComparisonAgg(ctx, id, "reference", "1m", aggBase, aggBase+int64(time.Minute))
	require.NoError(t, err)
	require.Equal(t, []ComparisonAggRow{{AggRow: AggRow{BucketNs: aggBase, N: 2, MinNs: -20, MaxNs: 100, MeanNs: "40",
		MinDelayOffsetNs: -20, MinDelayNs: 10}}}, rows)

	rows, err = s.ComparisonAgg(ctx, id, "reference", "1h", aggBase, aggBase+int64(time.Hour))
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, int64(2), rows[0].N)
	require.Equal(t, int64(-20), rows[0].MinDelayOffsetNs)

	rows, err = s.ComparisonAgg(ctx, id, "ensemble", "1m", aggBase, aggBase+int64(time.Hour))
	require.NoError(t, err)
	require.Len(t, rows, 1)
	require.Equal(t, int64(1), rows[0].N)
}

// The test helper truncates the raw tables between tests; the aggregates
// must not carry data across that.
func TestAggregatesEmptyAfterTruncate(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	refreshAll(t, s)
	rows, err := s.SampleAgg(ctx, id, "1m", aggBase, aggBase+int64(time.Hour))
	require.NoError(t, err)
	require.Empty(t, rows)
}

func TestAggNegativeMeans(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	a := addTestServer(t, s, "a.example", false)
	b := addTestServer(t, s, "b.example", false)
	sec := int64(time.Second)
	insertAggSample(t, s, a, aggBase+sec, -1, 3)
	insertAggSample(t, s, a, aggBase+2*sec, 0, 4)
	insertAggSample(t, s, b, aggBase+sec, -1, 3)
	insertAggSample(t, s, b, aggBase+2*sec, -2, 4)
	insertAggSample(t, s, b, aggBase+3*sec, -2, 5)
	refreshAll(t, s)
	for _, bucket := range []string{"1m", "1h"} {
		rows, err := s.SampleAgg(ctx, a, bucket, aggBase, aggBase+int64(time.Hour))
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, "-0.5", rows[0].MeanNs, bucket)
		rows, err = s.SampleAgg(ctx, b, bucket, aggBase, aggBase+int64(time.Hour))
		require.NoError(t, err)
		require.Len(t, rows, 1)
		require.Equal(t, "-1.666667", rows[0].MeanNs, bucket)
	}
}

// History older than the policy windows must be backfilled by the migration
// itself: samples inserted while the views do not exist show up right after
// migrating up, without an explicit refresh.
func TestMigrationBackfillsHistory(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	db := stdlib.OpenDBFromPool(s.pool)
	defer db.Close()
	p, err := goose.NewProvider(goose.DialectPostgres, db, mustSub())
	require.NoError(t, err)
	_, err = p.DownTo(ctx, 5)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = p.Up(ctx) })

	old := time.Now().Add(-5 * time.Hour).Truncate(time.Hour).UnixNano()
	i64 := func(v int64) *int64 { return &v }
	insertAggSample(t, s, id, old+int64(time.Second), 10, 2)
	insertAggComparison(t, s, id, old+int64(time.Second), "reference", i64(7), i64(1))
	_, err = p.Up(ctx)
	require.NoError(t, err)

	// The views are real-time (materialized_only=false), which would show raw
	// rows even without a backfill; read the materialized data only.
	setMaterializedOnly(t, s, true)
	defer setMaterializedOnly(t, s, false)

	for _, bucket := range []string{"1m", "1h"} {
		rows, err := s.SampleAgg(ctx, id, bucket, old, old+int64(time.Hour))
		require.NoError(t, err)
		require.Len(t, rows, 1, bucket)
		require.Equal(t, int64(10), rows[0].MinDelayOffsetNs)
		crows, err := s.ComparisonAgg(ctx, id, "reference", bucket, old, old+int64(time.Hour))
		require.NoError(t, err)
		require.Len(t, crows, 1, bucket)
		require.Equal(t, int64(7), crows[0].MinNs)
	}
}

// 0006 runs without a transaction, so a failure can leave it half
// applied. Running it again over existing objects must succeed.
// (Later versions are deleted too: goose rejects an applied version above a
// missing one, so they must be rerunnable as well.)
func TestMigration0006Rerunnable(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	_, err := s.pool.Exec(ctx, `DELETE FROM goose_db_version WHERE version_id >= 6`)
	require.NoError(t, err)
	db := stdlib.OpenDBFromPool(s.pool)
	defer db.Close()
	p, err := goose.NewProvider(goose.DialectPostgres, db, mustSub())
	require.NoError(t, err)
	_, err = p.Up(ctx)
	require.NoError(t, err)
	require.Equal(t, 4, count(t, s, `SELECT count(*) FROM timescaledb_information.jobs WHERE proc_name = 'policy_refresh_continuous_aggregate'`))
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM goose_db_version WHERE version_id = 6 AND is_applied`))
}

// A reference change inside a bucket must not splice two references
// into one aggregate: buckets are split per reference server, and mode
// ensemble rows (no reference) form one group.
func TestComparisonAggSplitPerReference(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	a := addTestServer(t, s, "a.example", false)
	r1 := addTestServer(t, s, "r1.example", false)
	r2 := addTestServer(t, s, "r2.example", false)
	sec := int64(time.Second)
	insertAggComparisonRef(t, s, a, aggBase+1*sec, "reference", ptr(r1), ptr(100), ptr(5))
	insertAggComparisonRef(t, s, a, aggBase+2*sec, "reference", ptr(r1), ptr(110), ptr(5))
	insertAggComparisonRef(t, s, a, aggBase+3*sec, "reference", ptr(r2), ptr(-900), ptr(4))
	insertAggComparison(t, s, a, aggBase+4*sec, "ensemble", ptr(7), ptr(3))
	insertAggComparison(t, s, a, aggBase+5*sec, "ensemble", ptr(9), ptr(2))
	refreshAll(t, s)
	for _, bucket := range []string{"1m", "1h"} {
		rows, err := s.ComparisonAgg(ctx, a, "reference", bucket, aggBase, aggBase+int64(time.Hour))
		require.NoError(t, err)
		require.Len(t, rows, 2, bucket)
		byRef := map[int64]ComparisonAggRow{}
		for _, r := range rows {
			require.NotNil(t, r.RefServerID, bucket)
			byRef[*r.RefServerID] = r
		}
		require.Equal(t, int64(2), byRef[r1].N, bucket)
		require.Equal(t, "105", byRef[r1].MeanNs, bucket)
		require.Equal(t, int64(1), byRef[r2].N, bucket)
		require.Equal(t, int64(-900), byRef[r2].MinNs, bucket)

		rows, err = s.ComparisonAgg(ctx, a, "ensemble", bucket, aggBase, aggBase+int64(time.Hour))
		require.NoError(t, err)
		require.Len(t, rows, 1, bucket)
		require.Nil(t, rows[0].RefServerID, bucket)
		require.Equal(t, int64(2), rows[0].N, bucket)
	}
}
