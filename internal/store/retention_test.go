package store

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const day = 24 * time.Hour

var allHypertables = []string{"ntp_request", "ntp_sample", "ntp_cycle", "host_clock", "comparison",
	"snmp_poll", "snmp_metric", "snmp_state", "ntp_req_rate", "device_api_metric", "gnss_obs", "audit_log"}

// newPolicyStore returns a store with clean settings and restores the default
// policies when the test ends, so tests do not leak retention values.
func newPolicyStore(t *testing.T) *Store {
	t.Helper()
	s := newTestStore(t)
	ctx := context.Background()
	_, err := s.pool.Exec(ctx, `TRUNCATE setting`)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = s.pool.Exec(context.Background(), `TRUNCATE setting`)
		_ = s.ApplyPolicies(context.Background())
	})
	return s
}

// jobCount counts policy jobs of proc on a hypertable or continuous aggregate
// (jobs of an aggregate list the view name).
func jobCount(t *testing.T, s *Store, proc, rel string) int {
	t.Helper()
	return count(t, s, `
SELECT count(*) FROM timescaledb_information.jobs
WHERE proc_name = $1
  AND hypertable_name = $2`, proc, rel)
}

// dropAfter returns the drop_after of the retention job of rel in days.
func dropAfter(t *testing.T, s *Store, rel string) int {
	t.Helper()
	var v int
	require.NoError(t, s.pool.QueryRow(context.Background(), `
SELECT (extract(epoch FROM (config->>'drop_after')::interval) / 86400)::int FROM timescaledb_information.jobs
WHERE proc_name = 'policy_retention'
  AND hypertable_name = $1`, rel).Scan(&v))
	return v
}

func TestApplyPoliciesIdempotent(t *testing.T) {
	ctx := context.Background()
	s := newPolicyStore(t)
	require.NoError(t, s.ApplyPolicies(ctx))
	require.NoError(t, s.ApplyPolicies(ctx))
	for _, h := range allHypertables {
		require.Equal(t, 1, jobCount(t, s, "policy_retention", h), "retention %s", h)
		require.Equal(t, 1, jobCount(t, s, "policy_compression", h), "compression %s", h)
	}
	for _, v := range []string{"ntp_sample_1m", "comparison_1m"} {
		require.Equal(t, 1, jobCount(t, s, "policy_retention", v), v)
	}
	require.Equal(t, 7, dropAfter(t, s, "ntp_request"))
	require.Equal(t, 90, dropAfter(t, s, "ntp_sample"))
	require.Equal(t, 365, dropAfter(t, s, "ntp_sample_1m"))
	require.Equal(t, 365, dropAfter(t, s, "comparison_1m"))
	require.Equal(t, 365, dropAfter(t, s, "audit_log"))
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM timescaledb_information.jobs
WHERE proc_name = 'policy_compression' AND hypertable_name = 'ntp_sample' AND (config->>'compress_after')::interval = interval '7 days'`))
}

func TestSetRetentionReplacesPolicy(t *testing.T) {
	ctx := context.Background()
	s := newPolicyStore(t)
	require.NoError(t, s.ApplyPolicies(ctx))
	require.NoError(t, s.SetRetention(ctx, "ntp_cycle", 120*day))
	require.Equal(t, 120, dropAfter(t, s, "ntp_cycle"))
	require.Equal(t, 1, jobCount(t, s, "policy_retention", "ntp_cycle"))
	r, err := s.Retention(ctx)
	require.NoError(t, err)
	require.Equal(t, 120*day, r["ntp_cycle"])
	require.Equal(t, 90*day, r["ntp_sample"])
	// The stored setting survives the next startup.
	require.NoError(t, s.ApplyPolicies(ctx))
	require.Equal(t, 120, dropAfter(t, s, "ntp_cycle"))
	// An aggregate series covers both of its views.
	require.NoError(t, s.SetRetention(ctx, "agg_1m", 400*day))
	require.Equal(t, 400, dropAfter(t, s, "ntp_sample_1m"))
	require.Equal(t, 400, dropAfter(t, s, "comparison_1m"))
}

func TestAgg1hForeverHasNoPolicy(t *testing.T) {
	ctx := context.Background()
	s := newPolicyStore(t)
	require.Equal(t, time.Duration(0), DefaultRetention["agg_1h"])
	require.NoError(t, s.ApplyPolicies(ctx))
	for _, v := range []string{"ntp_sample_1h", "comparison_1h"} {
		require.Equal(t, 0, jobCount(t, s, "policy_retention", v), v)
	}
	// A finite value adds the policy, 0 removes it again.
	require.NoError(t, s.SetRetention(ctx, "agg_1h", 800*day))
	require.Equal(t, 800, dropAfter(t, s, "ntp_sample_1h"))
	require.NoError(t, s.SetRetention(ctx, "agg_1h", 0))
	for _, v := range []string{"ntp_sample_1h", "comparison_1h"} {
		require.Equal(t, 0, jobCount(t, s, "policy_retention", v), v)
	}
	r, err := s.Retention(ctx)
	require.NoError(t, err)
	require.Equal(t, time.Duration(0), r["agg_1h"])
}

func TestSetRetentionValidation(t *testing.T) {
	ctx := context.Background()
	s := newPolicyStore(t)
	require.ErrorContains(t, s.SetRetention(ctx, "ntp_sample", 12*time.Hour), "at least 2 days")
	require.ErrorContains(t, s.SetRetention(ctx, "ntp_sample", 36*time.Hour), "26 h refresh window")
	require.ErrorContains(t, s.SetRetention(ctx, "ntp_sample", 0), "forever is only allowed for agg_1h")
	require.ErrorContains(t, s.SetRetention(ctx, "bogus", 5*day), "unknown series")
	// agg_1m must cover the raw samples it summarizes.
	require.ErrorContains(t, s.SetRetention(ctx, "agg_1m", 30*day), "shorter than ntp_sample")
	require.ErrorContains(t, s.SetRetention(ctx, "ntp_sample", 400*day), "shorter than ntp_sample")
	_, ok, err := s.Setting(ctx, "retention.ntp_sample")
	require.NoError(t, err)
	require.False(t, ok, "a rejected value is not stored")
	require.NoError(t, s.SetRetention(ctx, "agg_1m", 90*day))
}

func TestRowsOlderThan(t *testing.T) {
	ctx := context.Background()
	s := newPolicyStore(t)
	// A freshly added retention policy runs within seconds and would delete the
	// old rows below; remove the policies for the duration of the test (the
	// cleanup of newPolicyStore re-applies them).
	for _, rel := range []string{"ntp_sample", "ntp_sample_1m", "comparison_1m", "ntp_sample_1h", "comparison_1h"} {
		_, err := s.pool.Exec(ctx, `SELECT remove_retention_policy($1::regclass, if_exists => true)`, rel)
		require.NoError(t, err)
	}
	id := addTestServer(t, s, "a.example", false)
	now := time.Now().UnixNano()
	insertAggSample(t, s, id, now-100*int64(day), 1, 1)
	insertAggSample(t, s, id, now-50*int64(day), 1, 1)
	insertAggSample(t, s, id, now-int64(time.Hour), 1, 1)
	n, err := s.RowsOlderThan(ctx, "ntp_sample", 90*day)
	require.NoError(t, err)
	require.Equal(t, int64(1), n)
	n, err = s.RowsOlderThan(ctx, "ntp_sample", 30*day)
	require.NoError(t, err)
	require.Equal(t, int64(2), n)
	n, err = s.RowsOlderThan(ctx, "ntp_sample", 1*day)
	require.NoError(t, err)
	require.Equal(t, int64(2), n)

	// Aggregates count buckets across both views of the series.
	insertAggSample(t, s, id, aggBase-200*int64(day), 1, 1)
	insertAggComparison(t, s, id, aggBase-200*int64(day), "reference", ptr(5), ptr(2))
	refreshAll(t, s)
	n, err = s.RowsOlderThan(ctx, "agg_1m", 100*day)
	require.NoError(t, err)
	require.GreaterOrEqual(t, n, int64(2))
	n, err = s.RowsOlderThan(ctx, "agg_1h", 100*day)
	require.NoError(t, err)
	require.GreaterOrEqual(t, n, int64(2))
	_, err = s.RowsOlderThan(ctx, "bogus", day)
	require.ErrorContains(t, err, "unknown series")
}

func ptr(v int64) *int64 { return &v }

// Compression applies to chunks older than 7 days only. The collector and
// comparer write into recent chunks, so their conflict handling must still
// work after the policies (and the compression settings) are in place, and
// the settings must really let an old chunk be compressed.
func TestRecentWritesWorkAfterApplyPolicies(t *testing.T) {
	ctx := context.Background()
	s := newPolicyStore(t)
	require.NoError(t, s.ApplyPolicies(ctx))
	id := addTestServer(t, s, "a.example", false)
	old := time.Now().Add(-30 * day).UnixNano()
	recent := time.Now().Add(-time.Minute).UnixNano()

	ins := `INSERT INTO ntp_cycle (t, server_id, epoch, has_sample) VALUES ($1, $2::bigint, $3::bigint, true)
ON CONFLICT (server_id, epoch, t) DO NOTHING`
	for _, tn := range []int64{old, recent} {
		_, err := s.pool.Exec(ctx, ins, tsz(tn), id, tn/int64(10*time.Second))
		require.NoError(t, err)
	}
	insertAggComparison(t, s, id, old, "reference", ptr(1), ptr(1))
	insertAggComparison(t, s, id, recent, "reference", ptr(1), ptr(1))
	insertAggSample(t, s, id, old, 1, 1)
	insertAggSample(t, s, id, recent, 1, 1)

	for _, h := range []string{"ntp_cycle", "comparison", "ntp_sample"} {
		_, err := s.pool.Exec(ctx, `
SELECT compress_chunk(c, if_not_compressed => true)
FROM show_chunks($1::regclass, older_than => interval '7 days') c`, h)
		require.NoError(t, err, h)
		// The compression policy job may have got there first; either way no
		// chunk older than 7 days may stay uncompressed, and at least ours is.
		require.Equal(t, 0, count(t, s, `SELECT count(*) FROM timescaledb_information.chunks
WHERE hypertable_name = $1 AND NOT is_compressed AND range_end < now() - interval '7 days'`, h), h)
		require.GreaterOrEqual(t, count(t, s, `SELECT count(*) FROM timescaledb_information.chunks
WHERE hypertable_name = $1 AND is_compressed`, h), 1, h)
	}

	// Duplicate insert into the recent, uncompressed chunk: DO NOTHING.
	tag, err := s.pool.Exec(ctx, ins, tsz(recent), id, recent/int64(10*time.Second))
	require.NoError(t, err)
	require.Equal(t, int64(0), tag.RowsAffected())
	// Comparer-style upsert into the recent chunk replaces the row.
	tag, err = s.pool.Exec(ctx, `
INSERT INTO comparison (t, t_ns, epoch, server_id, mode, delta_ns, u_ns)
VALUES ($1, $2::bigint, $3::bigint, $4::bigint, 'reference', 99, 7)
ON CONFLICT (server_id, mode, epoch, t) DO UPDATE SET delta_ns = EXCLUDED.delta_ns, u_ns = EXCLUDED.u_ns`,
		tsz(recent), recent, recent/int64(10*time.Second), id)
	require.NoError(t, err)
	require.Equal(t, int64(1), tag.RowsAffected())
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM comparison WHERE server_id = $1 AND t = $2 AND delta_ns = 99`, id, tsz(recent)))
	// Running the policies again with compressed chunks present still works.
	require.NoError(t, s.ApplyPolicies(ctx))
}

func TestApplyPoliciesSurvivesBadSettings(t *testing.T) {
	ctx := context.Background()
	s := newPolicyStore(t)
	require.NoError(t, s.SetSetting(ctx, "retention.ntp_cycle", "garbage"))
	require.NoError(t, s.SetSetting(ctx, "retention.snmp_poll", "-5h"))
	require.NoError(t, s.SetSetting(ctx, "retention.host_clock", "12h"))
	require.NoError(t, s.SetSetting(ctx, "retention.snmp_state", "36h"))   // below the 2 day minimum
	require.NoError(t, s.SetSetting(ctx, "retention.ntp_request", "240h")) // valid: 10 days
	// Violating pair: agg_1m shorter than ntp_sample.
	require.NoError(t, s.SetSetting(ctx, "retention.ntp_sample", "4800h"))
	require.NoError(t, s.SetSetting(ctx, "retention.agg_1m", "2400h"))

	require.NoError(t, s.ApplyPolicies(ctx))
	for _, h := range allHypertables {
		require.Equal(t, 1, jobCount(t, s, "policy_compression", h), h)
		require.Equal(t, 1, jobCount(t, s, "policy_retention", h), h)
	}
	require.Equal(t, 90, dropAfter(t, s, "ntp_cycle"))
	require.Equal(t, 90, dropAfter(t, s, "snmp_poll"))
	require.Equal(t, 90, dropAfter(t, s, "host_clock"))
	require.Equal(t, 90, dropAfter(t, s, "snmp_state"))
	require.Equal(t, 10, dropAfter(t, s, "ntp_request"))
	require.Equal(t, 90, dropAfter(t, s, "ntp_sample"))
	require.Equal(t, 365, dropAfter(t, s, "ntp_sample_1m"))
	require.Equal(t, 365, dropAfter(t, s, "comparison_1m"))
	require.Equal(t, 365, dropAfter(t, s, "audit_log"))
	// The strict reader still reports the bad value.
	_, err := s.Retention(ctx)
	require.Error(t, err)
}

func TestSetRetentionFailedApplyKeepsSetting(t *testing.T) {
	ctx := context.Background()
	s := newPolicyStore(t)
	require.NoError(t, s.SetRetention(ctx, "ntp_cycle", 100*day))
	s.applyRetentionHook = func(context.Context, Series, time.Duration) error { return context.DeadlineExceeded }
	require.Error(t, s.SetRetention(ctx, "ntp_cycle", 150*day))
	v, ok, err := s.Setting(ctx, "retention.ntp_cycle")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, (100 * day).String(), v)
}

func TestValidateRetentionChange(t *testing.T) {
	cur := map[Series]time.Duration{}
	for k, v := range DefaultRetention {
		cur[k] = v
	}
	require.NoError(t, ValidateRetentionChange(cur, SeriesNTPRequest, 2*24*time.Hour))
	require.NoError(t, ValidateRetentionChange(cur, SeriesAgg1h, 0))
	require.ErrorContains(t, ValidateRetentionChange(cur, SeriesNTPRequest, time.Hour), "at least 2 days")
	require.ErrorContains(t, ValidateRetentionChange(cur, SeriesNTPRequest, 47*time.Hour), "at least 2 days")
	require.ErrorContains(t, ValidateRetentionChange(cur, SeriesNTPRequest, 0), "forever is only allowed for agg_1h")
	require.ErrorContains(t, ValidateRetentionChange(cur, SeriesAgg1h, 5*24*time.Hour), "at least 7 days")
	require.NoError(t, ValidateRetentionChange(cur, SeriesAgg1h, 7*24*time.Hour))
	require.ErrorContains(t, ValidateRetentionChange(cur, "bogus", 5*24*time.Hour), "unknown series")
	require.ErrorContains(t, ValidateRetentionChange(cur, SeriesAgg1m, 30*24*time.Hour), "shorter than ntp_sample")
	require.ErrorContains(t, ValidateRetentionChange(cur, SeriesAgg1m, 24*time.Hour), "at least 7 days")
	require.Equal(t, DefaultRetention[SeriesAgg1m], cur[SeriesAgg1m], "input map must not be modified")
}

// holdAccessShare opens one transaction that reads the tables and keeps
// their AccessShareLocks until the test ends (as a long-running query
// would). One connection holds them all, so the pool keeps connections for
// the code under test.
func holdAccessShare(t *testing.T, s *Store, tables ...string) {
	t.Helper()
	ctx := context.Background()
	tx, err := s.pool.Begin(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback(context.Background()) })
	for _, table := range tables {
		_, err = tx.Exec(ctx, `SELECT count(*) FROM `+table)
		require.NoError(t, err)
	}
}

// Once compression is configured, ApplyPolicies issues no ALTER TABLE,
// so a reader holding a lock does not make startup wait.
func TestApplyPoliciesSkipsConfiguredCompression(t *testing.T) {
	s := newPolicyStore(t)
	require.NoError(t, s.ApplyPolicies(context.Background()))
	holdAccessShare(t, s, allHypertables...)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	start := time.Now()
	require.NoError(t, s.ApplyPolicies(ctx))
	require.Less(t, time.Since(start), 3*time.Second)
}

// An ALTER that cannot get its lock gives up after the 5 s lock timeout
// instead of hanging, and the other tables are still handled.
func TestApplyPoliciesLockTimeout(t *testing.T) {
	s := newPolicyStore(t)
	ctx := context.Background()
	require.NoError(t, s.ApplyPolicies(ctx))
	// Different settings force the ALTER on host_clock.
	_, err := s.pool.Exec(ctx, `ALTER TABLE host_clock SET (timescaledb.compress, timescaledb.compress_orderby = 't ASC')`)
	require.NoError(t, err)
	_, err = s.pool.Exec(ctx, `SELECT remove_retention_policy('ntp_cycle', if_exists => true)`)
	require.NoError(t, err)
	holdAccessShare(t, s, "host_clock")
	actx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	start := time.Now()
	err = s.ApplyPolicies(actx)
	elapsed := time.Since(start)
	require.ErrorContains(t, err, "host_clock")
	require.ErrorContains(t, err, "lock timeout")
	require.Less(t, elapsed, 10*time.Second)
	require.GreaterOrEqual(t, elapsed, 4*time.Second)
	require.Equal(t, 1, jobCount(t, s, "policy_retention", "ntp_cycle"), "other policies are still applied")
}

// One bad stored value must not lock the retention commands. The
// settings report it with the effective fallback, and SetRetention can
// overwrite it (validation applies to the new value only).
func TestRetentionSettingsRepairInvalid(t *testing.T) {
	ctx := context.Background()
	s := newPolicyStore(t)
	require.NoError(t, s.SetSetting(ctx, "retention.ntp_cycle", "garbage"))
	require.NoError(t, s.SetSetting(ctx, "retention.host_clock", "12h"))
	require.NoError(t, s.SetSetting(ctx, "retention.ntp_request", "240h"))

	st, err := s.RetentionSettings(ctx)
	require.NoError(t, err)
	require.Equal(t, RetentionSetting{Effective: 90 * day, Stored: true, Raw: "garbage", Invalid: "not a duration"}, st[SeriesNTPCycle])
	require.Equal(t, 90*day, st[SeriesHostClock].Effective)
	require.Contains(t, st[SeriesHostClock].Invalid, "at least 2 days")
	require.Equal(t, RetentionSetting{Effective: 10 * day, Stored: true, Raw: "240h"}, st[SeriesNTPRequest])
	require.Equal(t, RetentionSetting{Effective: 90 * day}, st[SeriesNTPSample])

	// Another series can still be changed, and the bad value can be replaced.
	require.NoError(t, s.SetRetention(ctx, SeriesSNMPPoll, 100*day))
	require.NoError(t, s.SetRetention(ctx, SeriesNTPCycle, 120*day))
	require.Equal(t, 120, dropAfter(t, s, "ntp_cycle"))
	st, err = s.RetentionSettings(ctx)
	require.NoError(t, err)
	require.Equal(t, RetentionSetting{Effective: 120 * day, Stored: true, Raw: (120 * day).String()}, st[SeriesNTPCycle])
	// A violated pair rule marks both and falls back for both.
	require.NoError(t, s.SetSetting(ctx, "retention.ntp_sample", "4800h"))
	require.NoError(t, s.SetSetting(ctx, "retention.agg_1m", "2400h"))
	st, err = s.RetentionSettings(ctx)
	require.NoError(t, err)
	require.Equal(t, 90*day, st[SeriesNTPSample].Effective)
	require.Equal(t, 365*day, st[SeriesAgg1m].Effective)
	require.Contains(t, st[SeriesNTPSample].Invalid, "agg_1m")
	require.Contains(t, st[SeriesAgg1m].Invalid, "agg_1m")
	require.NoError(t, s.SetRetention(ctx, SeriesAgg1m, 400*day), "repair against the effective ntp_sample")
}

// A failed apply is undone: the previous period is applied again and the
// previous setting restored, so setting and policies agree and the error
// means "nothing changed". This holds on a context that has itself ended.
func TestSetRetentionFailedApplyIsUndone(t *testing.T) {
	s := newPolicyStore(t)
	require.NoError(t, s.SetRetention(context.Background(), "ntp_cycle", 100*day))

	ctx, cancel := context.WithCancel(context.Background())
	var applied []time.Duration
	var during string
	s.applyRetentionHook = func(hctx context.Context, _ Series, d time.Duration) error {
		applied = append(applied, d)
		if len(applied) == 1 {
			// The setting is stored before the policies change.
			during, _, _ = s.Setting(context.Background(), "retention.ntp_cycle")
			cancel() // the caller goes away half-way
			return context.Canceled
		}
		return hctx.Err() // the undo must run on a context that still works
	}
	err := s.SetRetention(ctx, "ntp_cycle", 30*day)
	require.ErrorIs(t, err, context.Canceled)
	assert.NotErrorIs(t, err, ErrRetentionInconsistent)
	assert.Equal(t, (30 * day).String(), during)
	assert.Equal(t, []time.Duration{30 * day, 100 * day}, applied, "the previous period is applied again")
	v, ok, err := s.Setting(context.Background(), "retention.ntp_cycle")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, (100 * day).String(), v)

	// A series without a stored setting has none afterwards either.
	applied = nil
	err = s.SetRetention(context.Background(), "host_clock", 30*day)
	require.Error(t, err)
	assert.Equal(t, []time.Duration{30 * day, DefaultRetention[SeriesHostClock]}, applied)
	_, ok, err = s.Setting(context.Background(), "retention.host_clock")
	require.NoError(t, err)
	assert.False(t, ok)

	// If the undo fails too, the error says that the two may differ.
	s.applyRetentionHook = func(context.Context, Series, time.Duration) error { return context.DeadlineExceeded }
	err = s.SetRetention(context.Background(), "ntp_cycle", 30*day)
	require.ErrorIs(t, err, ErrRetentionInconsistent)
	assert.Contains(t, err.Error(), "policies may differ from the setting")
}

// One retention change at a time, across connections (and so across
// processes): a second one is refused at once, and the lock is free again
// afterwards, also after a failure.
func TestSetRetentionSerialised(t *testing.T) {
	ctx := context.Background()
	s := newPolicyStore(t)
	entered, release := make(chan struct{}), make(chan struct{})
	s.applyRetentionHook = func(context.Context, Series, time.Duration) error {
		close(entered)
		<-release
		return nil
	}
	done := make(chan error, 1)
	go func() { done <- s.SetRetention(ctx, "ntp_cycle", 100*day) }()
	<-entered
	// Another Store on the same database stands for the CLI or a second instance.
	other, err := Open(ctx, os.Getenv("TICKTRACE_TEST_DB_URL"))
	require.NoError(t, err)
	defer other.Close()
	require.ErrorIs(t, other.SetRetention(ctx, "host_clock", 60*day), ErrRetentionBusy)
	require.ErrorIs(t, s.SetRetention(ctx, "host_clock", 60*day), ErrRetentionBusy)
	_, stored, err := s.Setting(ctx, "retention.host_clock")
	require.NoError(t, err)
	assert.False(t, stored, "a refused change stores nothing")
	close(release)
	require.NoError(t, <-done)

	s.applyRetentionHook = func(context.Context, Series, time.Duration) error { return context.DeadlineExceeded }
	require.ErrorIs(t, s.SetRetention(ctx, "ntp_cycle", 30*day), ErrRetentionInconsistent)
	s.applyRetentionHook = nil
	require.NoError(t, other.SetRetention(ctx, "host_clock", 60*day), "the lock was released")
}
