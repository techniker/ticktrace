package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Series names one retention-managed data series: a hypertable, or the pair of
// continuous aggregates of one resolution (agg_1m, agg_1h).
type Series string

// The retention series.
const (
	SeriesNTPRequest Series = "ntp_request"
	SeriesNTPSample  Series = "ntp_sample"
	SeriesNTPCycle   Series = "ntp_cycle"
	SeriesComparison Series = "comparison"
	SeriesHostClock  Series = "host_clock"
	SeriesSNMPPoll   Series = "snmp_poll"
	SeriesSNMPMetric Series = "snmp_metric"
	SeriesSNMPState  Series = "snmp_state"
	SeriesNTPReqRate Series = "ntp_req_rate"
	// SeriesDeviceAPIMetric is the numeric series of the meinbergOS API.
	SeriesDeviceAPIMetric Series = "device_api_metric"
	// SeriesGNSSObs is the per-satellite observations of the signal
	// environment analysis (polls and the unit's sky history).
	SeriesGNSSObs  Series = "gnss_obs"
	SeriesAgg1m    Series = "agg_1m"
	SeriesAgg1h    Series = "agg_1h"
	SeriesAuditLog Series = "audit_log"
)

const (
	retentionDay = 24 * time.Hour
	// compressAfter is the age after which chunks of every hypertable are compressed.
	compressAfter = 7 * retentionDay
	settingPrefix = "retention."
	// MinAuditRetention is the shortest retention of the audit log, so the
	// trail of authentication events and admin changes cannot be shortened
	// to a few days.
	MinAuditRetention = 90 * retentionDay
)

// DefaultRetention holds the retention period of every series. The zero value
// means forever: the series has no retention policy.
var DefaultRetention = map[Series]time.Duration{
	SeriesNTPRequest:      7 * retentionDay,
	SeriesNTPSample:       90 * retentionDay,
	SeriesNTPCycle:        90 * retentionDay,
	SeriesComparison:      90 * retentionDay,
	SeriesHostClock:       90 * retentionDay,
	SeriesSNMPPoll:        90 * retentionDay,
	SeriesSNMPMetric:      90 * retentionDay,
	SeriesSNMPState:       90 * retentionDay,
	SeriesNTPReqRate:      90 * retentionDay,
	SeriesDeviceAPIMetric: 90 * retentionDay,
	SeriesGNSSObs:         90 * retentionDay,
	SeriesAgg1m:           365 * retentionDay,
	SeriesAgg1h:           0,
	SeriesAuditLog:        365 * retentionDay,
}

// seriesRelations maps a series to the relations (tables or continuous
// aggregates) its policy applies to. Only these fixed names reach SQL text.
var seriesRelations = map[Series][]string{
	SeriesNTPRequest:      {"ntp_request"},
	SeriesNTPSample:       {"ntp_sample"},
	SeriesNTPCycle:        {"ntp_cycle"},
	SeriesComparison:      {"comparison"},
	SeriesHostClock:       {"host_clock"},
	SeriesSNMPPoll:        {"snmp_poll"},
	SeriesSNMPMetric:      {"snmp_metric"},
	SeriesSNMPState:       {"snmp_state"},
	SeriesNTPReqRate:      {"ntp_req_rate"},
	SeriesDeviceAPIMetric: {"device_api_metric"},
	SeriesGNSSObs:         {"gnss_obs"},
	SeriesAgg1m:           {"ntp_sample_1m", "comparison_1m"},
	SeriesAgg1h:           {"ntp_sample_1h", "comparison_1h"},
	SeriesAuditLog:        {"audit_log"},
}

// seriesOrder fixes the iteration order, so applying policies is deterministic.
var seriesOrder = []Series{SeriesNTPRequest, SeriesNTPSample, SeriesNTPCycle, SeriesComparison,
	SeriesHostClock, SeriesSNMPPoll, SeriesSNMPMetric, SeriesSNMPState, SeriesNTPReqRate,
	SeriesDeviceAPIMetric, SeriesGNSSObs, SeriesAgg1m, SeriesAgg1h, SeriesAuditLog}

// compressionSettings is the per-hypertable compression configuration:
// segmentby groups rows of one series, orderby sorts inside a segment.
//
// TimescaleDB 2.32.1 accepts any choice but warns when a column of a unique
// index is neither segmentby nor orderby, because upserts into compressed data
// then decompress far more than needed. So:
//   - ntp_sample, PRIMARY KEY (server_id, t): segmentby server_id, orderby t DESC
//     already covers the key.
//   - ntp_cycle, UNIQUE (server_id, epoch, t): orderby adds epoch before t.
//   - comparison, UNIQUE (server_id, mode, epoch, t): mode joins segmentby
//     (there are exactly two values), orderby adds epoch before t.
//   - snmp_metric, snmp_state and device_api_metric: queries and the existing series indexes are
//     by (server_id, key, idx), so these three are segmentby; one segment is
//     one metric series and compresses very well.
//   - ntp_request, snmp_poll, ntp_req_rate: segmentby server_id.
//   - gnss_obs, UNIQUE (server_id, t, system, sv): segmentby server_id,
//     orderby t, system and sv (the analysis reads time ranges of a server).
//   - host_clock has no server_id (one row stream of the monitor host): no
//     segmentby.
//   - audit_log is read newest first across all actors: no segmentby.
var compressionSettings = []struct{ table, segmentBy, orderBy string }{
	{"ntp_request", "server_id", "t DESC"},
	{"ntp_sample", "server_id", "t DESC"},
	{"ntp_cycle", "server_id", "epoch DESC, t DESC"},
	{"comparison", "server_id, mode", "epoch DESC, t DESC"},
	{"host_clock", "", "t DESC"},
	{"snmp_poll", "server_id", "t DESC"},
	{"snmp_metric", "server_id, key, idx", "t DESC"},
	{"snmp_state", "server_id, key, idx", "t DESC"},
	{"ntp_req_rate", "server_id", "t DESC"},
	{"device_api_metric", "server_id, key, idx", "t DESC"},
	{"gnss_obs", "server_id", "t DESC, system, sv"},
	{"audit_log", "", "t DESC"},
}

// Retention returns the effective retention period of every series: the
// setting "retention.<series>" (a Go duration string as written by
// time.Duration.String, for example "2160h0m0s"; "0s" means forever) or the
// default when the setting is absent.
func (s *Store) Retention(ctx context.Context) (map[Series]time.Duration, error) {
	out := make(map[Series]time.Duration, len(DefaultRetention))
	for _, ser := range seriesOrder {
		v, ok, err := s.Setting(ctx, settingPrefix+string(ser))
		if err != nil {
			return nil, err
		}
		if !ok {
			out[ser] = DefaultRetention[ser]
			continue
		}
		d, err := time.ParseDuration(v)
		if err != nil {
			return nil, fmt.Errorf("store: setting %s%s=%q is not a duration: %w", settingPrefix, ser, v, err)
		}
		out[ser] = d
	}
	return out, nil
}

// seriesRule reports why d is not an acceptable retention for ser on its
// own, or "" when it is. The minimums come from the window set (windows.go).
func seriesRule(ser Series, d time.Duration) string {
	switch {
	case d == 0 && ser == SeriesAgg1h:
		return "" // forever is allowed for the 1 h aggregates only
	case d == 0:
		return "forever is only allowed for agg_1h"
	case ser == SeriesAgg1m && d < MinAggRetention:
		return "must be at least 7 days: the 1 h aggregates are rebuilt from the 1 min aggregates of the last 3 days, and a shorter retention would rebuild them from deleted data and erase 1 h history"
	case ser == SeriesAuditLog && d < MinAuditRetention:
		return "must be at least 90 days: the audit trail of logins and admin changes is kept at least that long"
	case ser == SeriesAgg1h && d < MinAggRetention:
		return "must be at least 7 days (or forever): longer than the 3 day refresh window of the 1 h aggregates"
	case ser != SeriesAgg1m && ser != SeriesAgg1h && d < MinRawRetention:
		return "must be at least 2 days: longer than the 26 h refresh window of the 1 min aggregates, which would otherwise be rebuilt from deleted raw data"
	}
	return ""
}

// validateRetention checks every series against its own rule and the pair
// rule agg_1m >= ntp_sample.
func validateRetention(r map[Series]time.Duration) error {
	for _, ser := range seriesOrder {
		if why := seriesRule(ser, r[ser]); why != "" {
			return fmt.Errorf("store: retention of %s %s (got %s)", ser, why, r[ser])
		}
	}
	// The 1 min aggregates summarize the raw samples; dropping them first
	// would lose the history the samples are still there to back.
	if r[SeriesAgg1m] < r[SeriesNTPSample] {
		return fmt.Errorf("store: retention of agg_1m (%s) is shorter than ntp_sample (%s); the aggregates must keep at least as long as the raw samples",
			r[SeriesAgg1m], r[SeriesNTPSample])
	}
	return nil
}

// ValidateRetentionChange reports whether setting series to d is allowed given
// the current retention of all series. It does not modify current.
func ValidateRetentionChange(current map[Series]time.Duration, series Series, d time.Duration) error {
	if _, ok := seriesRelations[series]; !ok {
		return fmt.Errorf("store: unknown series %q", series)
	}
	next := make(map[Series]time.Duration, len(current)+1)
	for k, v := range current {
		next[k] = v
	}
	next[series] = d
	return validateRetention(next)
}

// RetentionUndoTimeout bounds undoing a failed retention change. The undo
// runs detached from the caller's context, which may be the very thing
// that failed (a timeout, a client that went away).
const RetentionUndoTimeout = 30 * time.Second

var (
	// ErrRetentionBusy is returned when another retention change is being
	// applied, by this process or any other on the same database.
	ErrRetentionBusy = errors.New("store: another retention change is running")
	// ErrRetentionInconsistent is returned when applying a retention
	// change failed and undoing it failed too: the retention policies may
	// differ from the stored setting.
	ErrRetentionInconsistent = errors.New("store: retention change failed and could not be fully undone; policies may differ from the setting")
)

// retentionLockKey names the session advisory lock that lets one retention
// change run at a time across every process on the database (the server,
// a second instance, the CLI).
const retentionLockKey = "ticktrace.retention"

// SetRetention validates and stores the retention of a series (d == 0 means
// forever and is only allowed for agg_1h), then applies the policy at once.
// The new value is checked against the effective retention of the other
// series, so an invalid stored value (of this or another series) can be
// overwritten.
//
// One change runs at a time: a second one, from any process, gets
// ErrRetentionBusy at once instead of interleaving with the first. The
// lock is held on a connection of its own for the duration, so the pool
// needs at least two connections (the configuration's minimum).
//
// A series spans several relations whose policies TimescaleDB changes one
// by one, so the stored setting and the policies cannot change in a single
// transaction. The order is therefore: store the setting, then apply. If
// applying fails (possibly after some relations were changed), the previous
// period is applied again and the previous setting restored, so that
// setting and policies agree again and the error means "nothing changed".
//
// If that undo fails too, the error is ErrRetentionInconsistent and nothing
// more is known: the stored setting may be the new value or the previous
// one, and each relation's policy may be either. Setting the retention
// again, or the next start (ApplyPolicies applies the stored settings),
// brings them back in line.
func (s *Store) SetRetention(ctx context.Context, series Series, d time.Duration) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("store: set retention: %w", err)
	}
	defer conn.Release()
	var locked bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtext($1))`, retentionLockKey).Scan(&locked); err != nil {
		return fmt.Errorf("store: set retention: lock: %w", err)
	}
	if !locked {
		return ErrRetentionBusy
	}
	defer func() {
		uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if _, err := conn.Exec(uctx, `SELECT pg_advisory_unlock(hashtext($1))`, retentionLockKey); err != nil {
			// A session lock ends with its connection: do not return a
			// connection that still holds it to the pool.
			_ = conn.Conn().Close(uctx)
		}
	}()
	return s.setRetentionLocked(ctx, series, d)
}

func (s *Store) setRetentionLocked(ctx context.Context, series Series, d time.Duration) error {
	cur, err := s.effectiveRetention(ctx)
	if err != nil {
		return err
	}
	if err := ValidateRetentionChange(cur, series, d); err != nil {
		return err
	}
	key := settingPrefix + string(series)
	prevRaw, prevStored, err := s.Setting(ctx, key)
	if err != nil {
		return err
	}
	if err := s.SetSetting(ctx, key, d.String()); err != nil {
		return err
	}
	applyErr := s.applyRetentionFor(ctx, series, d)
	if applyErr == nil {
		return nil
	}
	uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), RetentionUndoTimeout)
	defer cancel()
	// Restore the setting exactly as it was (a previously invalid or absent
	// value included), and the policies to the period that was in force.
	var undo error
	if prevStored {
		undo = s.SetSetting(uctx, key, prevRaw)
	} else {
		_, undo = s.pool.Exec(uctx, `DELETE FROM setting WHERE key = $1`, key)
	}
	if err := s.applyRetentionFor(uctx, series, cur[series]); err != nil && undo == nil {
		undo = err
	}
	if undo != nil {
		return fmt.Errorf("%w (series %s; apply: %v; undo: %v)", ErrRetentionInconsistent, series, applyErr, undo)
	}
	return applyErr
}

func (s *Store) applyRetentionFor(ctx context.Context, series Series, d time.Duration) error {
	if s.applyRetentionHook != nil {
		return s.applyRetentionHook(ctx, series, d)
	}
	return s.applyRetention(ctx, series, d)
}

// RetentionSetting is the retention state of one series.
type RetentionSetting struct {
	Effective time.Duration // the period in force (0 = forever)
	Stored    bool          // a setting "retention.<series>" exists
	Raw       string        // its stored text
	Invalid   string        // why the stored value is not used; "" if valid or absent
}

// RetentionSettings returns the retention state of every series. A stored
// value that is unreadable or breaks a rule is reported with the reason
// and replaced by the series default in Effective (for the pair rule
// agg_1m >= ntp_sample, both fall back). Database errors fail.
func (s *Store) RetentionSettings(ctx context.Context) (map[Series]RetentionSetting, error) {
	out := make(map[Series]RetentionSetting, len(DefaultRetention))
	for _, ser := range seriesOrder {
		rs := RetentionSetting{Effective: DefaultRetention[ser]}
		v, ok, err := s.Setting(ctx, settingPrefix+string(ser))
		if err != nil {
			return nil, err
		}
		if ok {
			rs.Stored, rs.Raw = true, v
			d, err := time.ParseDuration(v)
			switch {
			case err != nil:
				rs.Invalid = "not a duration"
			case d < 0:
				rs.Invalid = "negative"
			default:
				if why := seriesRule(ser, d); why != "" {
					rs.Invalid = why
				} else {
					rs.Effective = d
				}
			}
		}
		out[ser] = rs
	}
	if a, n := out[SeriesAgg1m], out[SeriesNTPSample]; a.Effective < n.Effective {
		why := fmt.Sprintf("agg_1m (%s) is shorter than ntp_sample (%s)", a.Effective, n.Effective)
		for _, ser := range []Series{SeriesAgg1m, SeriesNTPSample} {
			rs := out[ser]
			rs.Effective = DefaultRetention[ser]
			if rs.Stored && rs.Invalid == "" {
				rs.Invalid = why
			}
			out[ser] = rs
		}
	}
	return out, nil
}

// effectiveRetention returns the period in force of every series, see
// RetentionSettings.
func (s *Store) effectiveRetention(ctx context.Context) (map[Series]time.Duration, error) {
	st, err := s.RetentionSettings(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[Series]time.Duration, len(st))
	for ser, rs := range st {
		out[ser] = rs.Effective
	}
	return out, nil
}

// lenientRetention is the effective retention for startup: every stored
// value that is not used is logged with its reason and the fallback, so
// one bad setting cannot block the other policies.
func (s *Store) lenientRetention(ctx context.Context) (map[Series]time.Duration, error) {
	st, err := s.RetentionSettings(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[Series]time.Duration, len(st))
	for _, ser := range seriesOrder {
		rs := st[ser]
		if rs.Invalid != "" {
			s.logger().Warn("ignoring invalid retention setting, using default",
				"series", string(ser), "setting", settingPrefix+string(ser), "value", rs.Raw,
				"reason", rs.Invalid, "default", DefaultRetention[ser].String())
		}
		out[ser] = rs.Effective
	}
	return out, nil
}

// RowsOlderThan counts the rows (for agg_* series: buckets across both views)
// older than d, which a retention period of d would delete.
func (s *Store) RowsOlderThan(ctx context.Context, series Series, d time.Duration) (int64, error) {
	rels, ok := seriesRelations[series]
	if !ok {
		return 0, fmt.Errorf("store: unknown series %q", series)
	}
	col := "t"
	if series == SeriesAgg1m || series == SeriesAgg1h {
		col = "bucket"
	}
	var total int64
	for _, rel := range rels {
		var n int64
		// rel and col come from the fixed tables above, never from input.
		err := s.pool.QueryRow(ctx,
			`SELECT count(*) FROM `+rel+` WHERE `+col+` < now() - $1::bigint * interval '1 second'`,
			int64(d/time.Second)).Scan(&n)
		if err != nil {
			return 0, fmt.Errorf("store: count rows of %s older than %s: %w", rel, d, err)
		}
		total += n
	}
	return total, nil
}

// PolicyLockTimeout bounds how long one policy statement waits for a table
// lock. ALTER TABLE queues behind every reader of the table and, while it
// waits, blocks every later reader and writer, collector inserts included.
const PolicyLockTimeout = 5 * time.Second

// ApplyPoliciesTimeout is the bound the service gives one ApplyPolicies run.
const ApplyPoliciesTimeout = 2 * time.Minute

// execPolicy runs one policy statement in its own short transaction with
// lock_timeout set, so it fails after PolicyLockTimeout instead of waiting
// (and making others wait) indefinitely.
func (s *Store) execPolicy(ctx context.Context, q string, args ...any) error {
	return s.execPolicyTx(ctx, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, q, args...)
		return err
	})
}

// execPolicyTx runs fn in one short transaction with lock_timeout set.
func (s *Store) execPolicyTx(ctx context.Context, fn func(pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, fmt.Sprintf(`SET LOCAL lock_timeout = '%dms'`, PolicyLockTimeout.Milliseconds())); err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// normList removes the blanks after commas, the form TimescaleDB reports
// segmentby and orderby lists in ("server_id,mode", "epoch DESC,t DESC").
func normList(v string) string { return strings.ReplaceAll(v, ", ", ",") }

// compressionConfigured reports whether table already has compression
// enabled with exactly the wanted segmentby and orderby.
func (s *Store) compressionConfigured(ctx context.Context, table, segmentBy, orderBy string) (bool, error) {
	var seg, ord string
	var enabled bool
	err := s.pool.QueryRow(ctx, `
SELECT h.compression_enabled, COALESCE(c.segmentby, ''), COALESCE(c.orderby, '')
FROM timescaledb_information.hypertables h
LEFT JOIN timescaledb_information.hypertable_compression_settings c ON c.hypertable = h.hypertable_name::regclass
WHERE h.hypertable_schema = current_schema() AND h.hypertable_name = $1`, table).Scan(&enabled, &seg, &ord)
	if err != nil {
		return false, err
	}
	return enabled && normList(seg) == normList(segmentBy) && normList(ord) == normList(orderBy), nil
}

// ApplyPolicies makes the database match the settings: it enables compression
// and the 7-day compression policy on every hypertable and installs the
// retention policy of every series. It is idempotent and safe to run at each
// startup: compression already configured as wanted is not altered again,
// unchanged policies are left alone, and a changed retention value replaces
// the old policy. Every statement waits at most PolicyLockTimeout for its
// locks. A failure on one table does not stop the others; all errors are
// returned joined.
func (s *Store) ApplyPolicies(ctx context.Context) error {
	var errs []error
	for _, c := range compressionSettings {
		if err := s.applyCompression(ctx, c.table, c.segmentBy, c.orderBy); err != nil {
			if ctx.Err() != nil {
				return errors.Join(append(errs, err)...)
			}
			errs = append(errs, err)
		}
	}
	// Compression above does not depend on settings. Retention values that
	// are invalid fall back to their defaults (see lenientRetention).
	r, err := s.lenientRetention(ctx)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, ser := range seriesOrder {
		if err := s.applyRetention(ctx, ser, r[ser]); err != nil {
			if ctx.Err() != nil {
				return errors.Join(append(errs, err)...)
			}
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// applyCompression enables compression on table unless it is already
// configured as wanted, then installs the compression policy if missing.
func (s *Store) applyCompression(ctx context.Context, table, segmentBy, orderBy string) error {
	ok, err := s.compressionConfigured(ctx, table, segmentBy, orderBy)
	if err != nil {
		return fmt.Errorf("store: read compression settings of %s: %w", table, err)
	}
	if !ok {
		opts := "timescaledb.compress, timescaledb.compress_orderby='" + orderBy + "'"
		if segmentBy != "" {
			opts += ", timescaledb.compress_segmentby='" + segmentBy + "'"
		}
		// table and options are constants of this file.
		if err := s.execPolicy(ctx, `ALTER TABLE `+table+` SET (`+opts+`)`); err != nil {
			return fmt.Errorf("store: enable compression on %s: %w", table, err)
		}
	}
	var exists bool
	if err := s.pool.QueryRow(ctx, `SELECT count(*) > 0 FROM timescaledb_information.jobs
WHERE proc_name = 'policy_compression' AND hypertable_name = $1`, table).Scan(&exists); err != nil {
		return fmt.Errorf("store: read compression policy of %s: %w", table, err)
	}
	if exists {
		return nil
	}
	if err := s.execPolicy(ctx,
		`SELECT add_compression_policy($1::regclass, $2::bigint * interval '1 second', if_not_exists => true)`,
		table, int64(compressAfter/time.Second)); err != nil {
		return fmt.Errorf("store: compression policy on %s: %w", table, err)
	}
	return nil
}

// applyRetention installs the retention policy of one series on each of its
// relations. d == 0 removes the policy. An existing policy with the same
// drop_after is kept, so its schedule is not reset at every startup.
func (s *Store) applyRetention(ctx context.Context, series Series, d time.Duration) error {
	secs := int64(d / time.Second)
	for _, rel := range seriesRelations[series] {
		var same bool
		var exists bool
		err := s.pool.QueryRow(ctx, `
SELECT count(*) > 0, COALESCE(bool_and((config->>'drop_after')::interval = $2::bigint * interval '1 second'), false)
FROM timescaledb_information.jobs
WHERE proc_name = 'policy_retention'
  AND hypertable_name = $1`,
			rel, secs).Scan(&exists, &same)
		if err != nil {
			return fmt.Errorf("store: read retention policy of %s: %w", rel, err)
		}
		if d == 0 {
			if exists {
				if err := s.execPolicy(ctx, `SELECT remove_retention_policy($1::regclass, if_exists => true)`, rel); err != nil {
					return fmt.Errorf("store: remove retention policy of %s: %w", rel, err)
				}
			}
			continue
		}
		if exists && same {
			continue
		}
		// Remove and add in one transaction: a failed add keeps the old policy.
		err = s.execPolicyTx(ctx, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `SELECT remove_retention_policy($1::regclass, if_exists => true)`, rel); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `SELECT add_retention_policy($1::regclass, $2::bigint * interval '1 second')`, rel, secs)
			return err
		})
		if err != nil {
			return fmt.Errorf("store: retention policy of %s: %w", rel, err)
		}
	}
	return nil
}

// RetentionChange checks setting series to d against the current retention
// state (the effective values stand in for invalid stored ones, so only the
// new value is validated and an invalid one can be replaced). It returns
// the period in force and whether the change shortens it, which deletes
// data and needs the operator's confirmation. Nothing is changed.
func RetentionChange(settings map[Series]RetentionSetting, series Series, d time.Duration) (old time.Duration, shortening bool, err error) {
	cur := make(map[Series]time.Duration, len(settings))
	for k, v := range settings {
		cur[k] = v.Effective
	}
	if err := ValidateRetentionChange(cur, series, d); err != nil {
		return 0, false, err
	}
	old = cur[series]
	return old, d != 0 && (old == 0 || d < old), nil
}

// MinRetention is the shortest retention allowed for series (see
// seriesRule); 0 for an unknown series.
func MinRetention(series Series) time.Duration {
	switch series {
	case SeriesAuditLog:
		return MinAuditRetention
	case SeriesAgg1m, SeriesAgg1h:
		return MinAggRetention
	}
	if _, ok := seriesRelations[series]; !ok {
		return 0
	}
	return MinRawRetention
}

// RetentionSeries lists every series in display order.
func RetentionSeries() []Series { return append([]Series(nil), seriesOrder...) }
