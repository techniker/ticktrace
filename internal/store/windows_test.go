package store

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The window set must stay coherent when any value changes.
func TestWindowInequalities(t *testing.T) {
	require.Equal(t, 24*time.Hour, LateDataHorizon)
	// Every late row lands inside the 1 min refresh window.
	require.Greater(t, Agg1mRefreshStart, LateDataHorizon+Agg1mRefreshEnd)
	// A 1 h bucket is recomputed only after its 1 min buckets are final.
	require.Greater(t, Agg1hRefreshStart, Agg1mRefreshStart+Agg1hRefreshEnd)
	// No refresh ever runs over dropped source chunks.
	require.Greater(t, MinRawRetention, Agg1mRefreshStart)
	require.Greater(t, MinAggRetention, Agg1hRefreshStart)
	// Compression starts only after the late-data horizon and the refresh window.
	require.Greater(t, compressAfter, Agg1mRefreshStart)
	for ser, d := range DefaultRetention {
		if ser == SeriesAgg1m || ser == SeriesAgg1h {
			require.True(t, d == 0 && ser == SeriesAgg1h || d >= MinAggRetention, ser)
			continue
		}
		require.GreaterOrEqual(t, d, MinRawRetention, ser)
	}
}

// interval renders d as a PostgreSQL interval literal.
func interval(d time.Duration) string { return fmt.Sprintf("%d seconds", int64(d/time.Second)) }

// The refresh policies created by migration 0006 use the window constants.
func TestRefreshPoliciesMatchWindows(t *testing.T) {
	s := newTestStore(t)
	want := map[string][3]time.Duration{
		"ntp_sample_1m": {Agg1mRefreshStart, Agg1mRefreshEnd, Agg1mRefreshSchedule},
		"comparison_1m": {Agg1mRefreshStart, Agg1mRefreshEnd, Agg1mRefreshSchedule},
		"ntp_sample_1h": {Agg1hRefreshStart, Agg1hRefreshEnd, Agg1hRefreshSchedule},
		"comparison_1h": {Agg1hRefreshStart, Agg1hRefreshEnd, Agg1hRefreshSchedule},
	}
	for view, w := range want {
		require.Equal(t, 1, count(t, s, `
SELECT count(*) FROM timescaledb_information.jobs
WHERE proc_name = 'policy_refresh_continuous_aggregate' AND hypertable_name = $1
  AND (config->>'start_offset')::interval = $2::interval
  AND (config->>'end_offset')::interval = $3::interval
  AND schedule_interval = $4::interval`, view, interval(w[0]), interval(w[1]), interval(w[2])), view)
	}
}

// refreshJob runs the refresh policy job of view once, synchronously.
func refreshJob(t *testing.T, s *Store, view string) {
	t.Helper()
	var id int
	require.NoError(t, s.pool.QueryRow(context.Background(), `
SELECT job_id FROM timescaledb_information.jobs
WHERE proc_name = 'policy_refresh_continuous_aggregate' AND hypertable_name = $1`, view).Scan(&id))
	callRefresh(t, s, `CALL run_job($1)`, id)
}

// callRefresh runs a refresh procedure. The background worker runs the
// refresh policies every minute; a collision fails with "concurrent
// refresh" (55P03) and is retried.
func callRefresh(t *testing.T, s *Store, q string, args ...any) {
	t.Helper()
	var err error
	for range 40 {
		if _, err = s.pool.Exec(context.Background(), q, args...); err == nil || !strings.Contains(err.Error(), "55P03") {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	require.NoError(t, err)
}

// setMaterializedOnly switches the real-time union of every view off (true)
// or on, so a test sees only what the refresh policies materialised.
func setMaterializedOnly(t *testing.T, s *Store, v bool) {
	t.Helper()
	for _, view := range []string{"ntp_sample_1m", "comparison_1m", "ntp_sample_1h", "comparison_1h"} {
		_, err := s.pool.Exec(context.Background(), fmt.Sprintf(`ALTER MATERIALIZED VIEW %s SET (timescaledb.materialized_only = %t)`, view, v))
		require.NoError(t, err)
	}
}

// A row written 10 h late (buffer flush, comparer healing) is
// materialised by the regular refresh policies, first 1 min, then 1 h.
func TestLateInsertIsAggregated(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	setMaterializedOnly(t, s, true)
	t.Cleanup(func() { setMaterializedOnly(t, s, false) })

	// Materialise up to now first, so the late row lies below the watermark.
	now := time.Now()
	insertAggSample(t, s, id, now.Add(-2*time.Minute).UnixNano(), 1, 1)
	refreshJob(t, s, "ntp_sample_1m")
	refreshJob(t, s, "ntp_sample_1h")

	late := now.Add(-10 * time.Hour).Truncate(time.Hour)
	insertAggSample(t, s, id, late.Add(time.Second).UnixNano(), 42, 3)
	refreshJob(t, s, "ntp_sample_1m")
	rows, err := s.SampleAgg(ctx, id, "1m", late.UnixNano(), late.Add(time.Minute).UnixNano())
	require.NoError(t, err)
	require.Len(t, rows, 1, "late row missing from the 1 min aggregate")
	require.Equal(t, int64(42), rows[0].MinDelayOffsetNs)

	refreshJob(t, s, "ntp_sample_1h")
	rows, err = s.SampleAgg(ctx, id, "1h", late.UnixNano(), late.Add(time.Hour).UnixNano())
	require.NoError(t, err)
	require.Len(t, rows, 1, "late row missing from the 1 h aggregate")
	require.Equal(t, int64(42), rows[0].MinDelayOffsetNs)
}

// agg_1m below 7 days would let the 1 h refresh rebuild buckets from
// dropped 1 min chunks; it is rejected with the reason.
func TestAgg1mBelowMinimumRejected(t *testing.T) {
	ctx := context.Background()
	s := newPolicyStore(t)
	require.NoError(t, s.SetRetention(ctx, SeriesNTPSample, 2*day))
	err := s.SetRetention(ctx, SeriesAgg1m, 6*day)
	require.ErrorContains(t, err, "at least 7 days")
	require.ErrorContains(t, err, "1 h aggregates")
	_, ok, err := s.Setting(ctx, "retention.agg_1m")
	require.NoError(t, err)
	require.False(t, ok, "a rejected value is not stored")
	require.NoError(t, s.SetRetention(ctx, SeriesAgg1m, 7*day))
}
