package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"sixtopia.net/ticktrace/internal/scheduler"
)

// EpochOffset is the offset of one server's sample in an epoch.
type EpochOffset struct {
	Epoch    int64
	OffsetNs int64
}

// EpochDelta is the comparison value (Δ) of one epoch. RefServerID is the
// reference of a mode reference row and nil for mode ensemble.
type EpochDelta struct {
	Epoch       int64
	RefServerID *int64
	DeltaNs     int64
}

// epochTimeBounds are the t bounds that let TimescaleDB prune chunks for the
// epochs [fromEpoch, toEpoch). A probe of epoch k happens at or after the
// epoch start and before the next epoch ends, so the upper bound is widened
// by one epoch; the exact epoch predicate decides membership.
func epochTimeBounds(fromEpoch, toEpoch int64) (time.Time, time.Time) {
	return tsz(scheduler.Start(fromEpoch)), tsz(scheduler.Start(toEpoch) + int64(scheduler.Epoch))
}

const sampleEpochsSQL = `
SELECT DISTINCT ON (epoch) epoch, offset_ns FROM ntp_sample
WHERE server_id = $1::bigint AND t >= $2 AND t < $3 AND epoch >= $4::bigint AND epoch < $5::bigint
ORDER BY epoch, delay_ns, t_ns`

const comparisonEpochsSQL = `
SELECT DISTINCT ON (epoch, ref_server_id) epoch, ref_server_id, delta_ns FROM comparison
WHERE server_id = $1::bigint AND mode = $2 AND delta_ns IS NOT NULL
  AND t >= $3 AND t < $4 AND epoch >= $5::bigint AND epoch < $6::bigint
ORDER BY epoch, ref_server_id NULLS FIRST, t_ns DESC`

const cyclesSQL = `
SELECT DISTINCT ON (epoch) epoch, COALESCE(interval_s, mult::int * 64, 0)::int FROM ntp_cycle
WHERE server_id = $1::bigint AND t >= $2 AND t < $3 AND epoch >= $4::bigint AND epoch < $5::bigint
ORDER BY epoch, t DESC`

const cycleIntervalRangeSQL = `
SELECT COALESCE(min(COALESCE(interval_s, mult::int * 64)), 0)::int, COALESCE(max(COALESCE(interval_s, mult::int * 64)), 0)::int,
       COALESCE(bool_or(interval_s IS NULL AND mult IS NULL), false)
FROM ntp_cycle
WHERE server_id = $1::bigint AND t >= $2 AND t < $3 AND epoch >= $4::bigint AND epoch < $5::bigint`

const sampleTimesSQL = `
SELECT t_ns, offset_ns, delay_ns FROM ntp_sample
WHERE server_id = $1::bigint AND t >= $2 AND t < $3 AND t_ns >= $4::bigint AND t_ns < $5::bigint
ORDER BY t_ns`

// SampleEpochOffsets returns the sample offset of a server for every epoch in
// [fromEpoch, toEpoch) that has one, ascending. If an epoch holds several
// samples the one with the smallest delay is returned.
func (s *Store) SampleEpochOffsets(ctx context.Context, serverID, fromEpoch, toEpoch int64) ([]EpochOffset, error) {
	lo, hi := epochTimeBounds(fromEpoch, toEpoch)
	rows, err := s.pool.Query(ctx, sampleEpochsSQL, serverID, lo, hi, fromEpoch, toEpoch)
	if err != nil {
		return nil, fmt.Errorf("store: sample epochs: %w", err)
	}
	defer rows.Close()
	var out []EpochOffset
	for rows.Next() {
		var r EpochOffset
		if err := rows.Scan(&r.Epoch, &r.OffsetNs); err != nil {
			return nil, fmt.Errorf("store: scan sample epoch: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ComparisonEpochDeltas returns the Δ of a server's comparison rows of one
// mode ("reference" or "ensemble") for the epochs in [fromEpoch, toEpoch),
// ascending by epoch then reference. Gap rows (no Δ) are excluded. If an
// epoch holds several rows for the same reference, the newest is returned.
func (s *Store) ComparisonEpochDeltas(ctx context.Context, serverID int64, mode string, fromEpoch, toEpoch int64) ([]EpochDelta, error) {
	lo, hi := epochTimeBounds(fromEpoch, toEpoch)
	rows, err := s.pool.Query(ctx, comparisonEpochsSQL, serverID, mode, lo, hi, fromEpoch, toEpoch)
	if err != nil {
		return nil, fmt.Errorf("store: comparison epochs: %w", err)
	}
	defer rows.Close()
	var out []EpochDelta
	for rows.Next() {
		var r EpochDelta
		if err := rows.Scan(&r.Epoch, &r.RefServerID, &r.DeltaNs); err != nil {
			return nil, fmt.Errorf("store: scan comparison epoch: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Cycle is one attempted probe: its epoch and the interval recorded at
// probe time, 0 for history written before it was recorded. Mult is that
// interval in epochs (scheduler.MultOf: 1 for a sub-epoch interval, which
// is probed in every epoch), IntervalS in seconds.
type Cycle struct {
	Epoch     int64
	Mult      int
	IntervalS int
}

// Cycles returns the probe attempts (one ntp_cycle row each, successful or
// not) of a server in [fromEpoch, toEpoch), ascending and distinct by epoch
// (a sub-epoch server's cycles of one epoch count once, as the newest).
// Their spacing and recorded intervals give the effective epoch spacing.
func (s *Store) Cycles(ctx context.Context, serverID, fromEpoch, toEpoch int64) ([]Cycle, error) {
	lo, hi := epochTimeBounds(fromEpoch, toEpoch)
	rows, err := s.pool.Query(ctx, cyclesSQL, serverID, lo, hi, fromEpoch, toEpoch)
	if err != nil {
		return nil, fmt.Errorf("store: cycles: %w", err)
	}
	defer rows.Close()
	var out []Cycle
	for rows.Next() {
		var c Cycle
		if err := rows.Scan(&c.Epoch, &c.IntervalS); err != nil {
			return nil, fmt.Errorf("store: scan cycle: %w", err)
		}
		if c.IntervalS > 0 {
			c.Mult = scheduler.MultOf(c.IntervalS)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// CycleIntervalRange returns the smallest and largest probing interval in
// seconds recorded for the server's cycles in [fromEpoch, toEpoch) (0, 0
// without any), and whether some cycle there has no recorded interval
// (history written before intervals were recorded).
func (s *Store) CycleIntervalRange(ctx context.Context, serverID, fromEpoch, toEpoch int64) (minS, maxS int, unknown bool, err error) {
	lo, hi := epochTimeBounds(fromEpoch, toEpoch)
	if err := s.pool.QueryRow(ctx, cycleIntervalRangeSQL, serverID, lo, hi, fromEpoch, toEpoch).Scan(&minS, &maxS, &unknown); err != nil {
		return 0, 0, false, fmt.Errorf("store: cycle interval range: %w", err)
	}
	return minS, maxS, unknown, nil
}

// TimedOffset is one sample's time, offset and delay.
type TimedOffset struct {
	TNs, OffsetNs, DelayNs int64
}

// SampleOffsets returns every sample of a server with fromNs <= t_ns <
// toNs, oldest first (time, offset and delay only), for series finer than
// one epoch. The caller bounds the window (series.MaxRawPoints).
func (s *Store) SampleOffsets(ctx context.Context, serverID, fromNs, toNs int64) ([]TimedOffset, error) {
	rows, err := s.pool.Query(ctx, sampleTimesSQL, serverID, tsz(fromNs), tsz(toNs).Add(time.Microsecond), fromNs, toNs)
	if err != nil {
		return nil, fmt.Errorf("store: sample offsets: %w", err)
	}
	defer rows.Close()
	var out []TimedOffset
	for rows.Next() {
		var r TimedOffset
		if err := rows.Scan(&r.TNs, &r.OffsetNs, &r.DelayNs); err != nil {
			return nil, fmt.Errorf("store: scan sample offset: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// HasSNMPIntBetween reports whether the metric has an integer row with
// loNs <= t_ns < hiNs. Both bounds are time bounds, so only the chunks of
// that range are touched. Text rows are ignored.
func (s *Store) HasSNMPIntBetween(ctx context.Context, serverID int64, key, idx string, loNs, hiNs int64) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `
SELECT EXISTS (SELECT 1 FROM snmp_metric
WHERE server_id = $1::bigint AND key = $2 AND idx = $3 AND int_v IS NOT NULL
  AND t >= $4 AND t < $5 AND t_ns >= $6::bigint AND t_ns < $7::bigint)`,
		serverID, key, idx, tsz(loNs), tsz(hiNs).Add(time.Microsecond), loNs, hiNs).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("store: snmp int row lookup: %w", err)
	}
	return ok, nil
}

const earliestSampleSQL = `
SELECT t_ns FROM ntp_sample
WHERE server_id = $1::bigint AND t >= $2 AND t < $3 AND t_ns >= $4::bigint AND t_ns < $5::bigint
ORDER BY t LIMIT 1`

const earliestComparisonSQL = `
SELECT t_ns FROM comparison WHERE server_id = $1::bigint AND mode = $2 AND delta_ns IS NOT NULL
  AND t >= $3 AND t < $4 AND t_ns >= $5::bigint AND t_ns < $6::bigint
ORDER BY t LIMIT 1`

// EarliestSampleNs returns the time of the server's oldest raw sample with
// loNs <= t_ns < hiNs, and whether there is one. Both are time bounds, so
// only the chunks of that range are scanned.
func (s *Store) EarliestSampleNs(ctx context.Context, serverID, loNs, hiNs int64) (int64, bool, error) {
	return s.earliest(ctx, earliestSampleSQL, serverID, tsz(loNs), tsz(hiNs).Add(time.Microsecond), loNs, hiNs)
}

// EarliestComparisonNs is EarliestSampleNs for comparison rows of one mode
// that have a value.
func (s *Store) EarliestComparisonNs(ctx context.Context, serverID int64, mode string, loNs, hiNs int64) (int64, bool, error) {
	return s.earliest(ctx, earliestComparisonSQL, serverID, mode, tsz(loNs), tsz(hiNs).Add(time.Microsecond), loNs, hiNs)
}

func (s *Store) earliest(ctx context.Context, q string, args ...any) (int64, bool, error) {
	var ns int64
	err := s.pool.QueryRow(ctx, q, args...).Scan(&ns)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, fmt.Errorf("store: earliest raw row: %w", err)
	}
	return ns, true, nil
}

const latestSampleSQL = `
SELECT t_ns FROM ntp_sample
WHERE server_id = $1::bigint AND t >= $2 AND t_ns >= $3::bigint
ORDER BY t DESC LIMIT 1`

const latestComparisonSQL = `
SELECT t_ns FROM comparison
WHERE server_id = $1::bigint AND t >= $2 AND t_ns >= $3::bigint
ORDER BY t DESC LIMIT 1`

// LatestSampleNs returns the time of the server's newest raw sample at or
// after sinceNs, and whether there is one. It is a change marker for the
// statistics cache, not a global "latest": the lower bound keeps the query on
// the newest chunks only, so a server silent since sinceNs reports none.
func (s *Store) LatestSampleNs(ctx context.Context, serverID, sinceNs int64) (int64, bool, error) {
	return s.earliest(ctx, latestSampleSQL, serverID, tsz(sinceNs), sinceNs)
}

// LatestComparisonNs is LatestSampleNs for comparison rows of any mode.
func (s *Store) LatestComparisonNs(ctx context.Context, serverID, sinceNs int64) (int64, bool, error) {
	return s.earliest(ctx, latestComparisonSQL, serverID, tsz(sinceNs), sinceNs)
}

const latestSNMPIntSQL = `
SELECT t_ns FROM snmp_metric
WHERE server_id = $1::bigint AND key = $2 AND idx = $3 AND int_v IS NOT NULL AND t >= $4 AND t_ns >= $5::bigint
ORDER BY t DESC LIMIT 1`

// LatestSNMPIntNs is LatestSampleNs for the integer rows of one SNMP metric.
func (s *Store) LatestSNMPIntNs(ctx context.Context, serverID int64, key, idx string, sinceNs int64) (int64, bool, error) {
	return s.earliest(ctx, latestSNMPIntSQL, serverID, key, idx, tsz(sinceNs), sinceNs)
}
