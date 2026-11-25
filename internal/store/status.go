package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"sixtopia.net/ticktrace/internal/scheduler"
)

// Limits are a server's optional operator limits; nil means no
// limit. They are policy, set by the operator, not protocol facts.
type Limits struct {
	// OffsetNs bounds |θ| and, when a comparison exists, |Δ|.
	OffsetNs *int64
	// RootDistNs bounds the self-reported root distance root_delay/2 + root_disp.
	RootDistNs *int64
	// DelayNs bounds the round-trip delay δ.
	DelayNs *int64
	// TempC bounds the device temperature in whole °C (SNMP).
	TempC *int64
}

// SetServerLimits replaces all operator limits of a server.
func (s *Store) SetServerLimits(ctx context.Context, id int64, l Limits) error {
	return s.exec1(ctx, "set server limits", `
UPDATE server SET limit_offset_ns=$2::bigint, limit_root_dist_ns=$3::bigint, limit_delay_ns=$4::bigint, limit_temp_c=$5::int
WHERE id=$1::bigint`, id, l.OffsetNs, l.RootDistNs, l.DelayNs, l.TempC)
}

// StatusEvent is one status change of a server, stamped with the
// evaluation time.
type StatusEvent struct {
	ServerID, TNs int64
	State, Reason string
}

// InsertStatusEvent stores one status change.
func (s *Store) InsertStatusEvent(ctx context.Context, e StatusEvent) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO status_event (t, t_ns, server_id, state, reason) VALUES ($1, $2::bigint, $3::bigint, $4::text, $5::text)`,
		tsz(e.TNs), e.TNs, e.ServerID, e.State, e.Reason)
	if err != nil {
		return fmt.Errorf("store: insert status event: %w", err)
	}
	return nil
}

// CurrentStatuses returns the newest status event of every server that has
// one, keyed by server id.
//
// This is the one status_event query without a time bound: a state can be
// unchanged for months, so the newest event may lie in any chunk. Per
// server it is an ORDER BY t DESC LIMIT 1 over the (server_id, t DESC)
// index; TimescaleDB scans the chunks newest first and stops at the first
// row, and the table holds only changes.
func (s *Store) CurrentStatuses(ctx context.Context) (map[int64]StatusEvent, error) {
	rows, err := s.pool.Query(ctx, `
SELECT sv.id, e.t_ns, e.state, e.reason
FROM server sv
CROSS JOIN LATERAL (
  SELECT t_ns, state, reason FROM status_event
  WHERE server_id = sv.id ORDER BY t DESC, t_ns DESC LIMIT 1) e`)
	if err != nil {
		return nil, fmt.Errorf("store: current statuses: %w", err)
	}
	defer rows.Close()
	out := map[int64]StatusEvent{}
	for rows.Next() {
		var e StatusEvent
		if err := rows.Scan(&e.ServerID, &e.TNs, &e.State, &e.Reason); err != nil {
			return nil, fmt.Errorf("store: current statuses: %w", err)
		}
		out[e.ServerID] = e
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: current statuses: %w", err)
	}
	return out, nil
}

// StatusEvents returns a server's status events with fromNs <= t_ns < toNs,
// oldest first. The t bounds prune chunks (upper bound widened by 1 µs for
// the microsecond resolution of timestamptz); t_ns decides.
func (s *Store) StatusEvents(ctx context.Context, serverID, fromNs, toNs int64) ([]StatusEvent, error) {
	rows, err := s.pool.Query(ctx, `
SELECT server_id, t_ns, state, reason FROM status_event
WHERE server_id = $1::bigint AND t >= $2 AND t <= $3 AND t_ns >= $4::bigint AND t_ns < $5::bigint
ORDER BY t, t_ns`, serverID, tsz(fromNs), tsz(toNs), fromNs, toNs)
	if err != nil {
		return nil, fmt.Errorf("store: status events: %w", err)
	}
	evs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (StatusEvent, error) {
		var e StatusEvent
		err := r.Scan(&e.ServerID, &e.TNs, &e.State, &e.Reason)
		return e, err
	})
	if err != nil {
		return nil, fmt.Errorf("store: status events: %w", err)
	}
	return evs, nil
}

// StatusEventBefore returns the server's newest status event with
// t_ns < atNs: the state in force at atNs. Like CurrentStatuses it has no
// lower time bound, since a state can be unchanged for months; it is an
// ORDER BY t DESC LIMIT 1 over the (server_id, t DESC) index, scanning
// chunks newest first from the upper bound (widened by 1 µs for the
// microsecond resolution of timestamptz; t_ns decides).
func (s *Store) StatusEventBefore(ctx context.Context, serverID, atNs int64) (StatusEvent, bool, error) {
	var e StatusEvent
	err := s.pool.QueryRow(ctx, `
SELECT server_id, t_ns, state, reason FROM status_event
WHERE server_id = $1::bigint AND t <= $2 AND t_ns < $3::bigint
ORDER BY t DESC, t_ns DESC LIMIT 1`, serverID, tsz(atNs), atNs).
		Scan(&e.ServerID, &e.TNs, &e.State, &e.Reason)
	if errors.Is(err, pgx.ErrNoRows) {
		return StatusEvent{}, false, nil
	}
	if err != nil {
		return StatusEvent{}, false, fmt.Errorf("store: status event before: %w", err)
	}
	return e, true, nil
}

// CycleInfo is one attempted probe cycle (an ntp_cycle row).
type CycleInfo struct {
	Epoch     int64
	HasSample bool
	// Reason is why the cycle yielded no sample ("" if it did), Kiss the
	// kiss code received, if any.
	Reason, Kiss string
}

// LatestCycle returns the server's newest cycle with epoch <= maxEpoch and
// t >= fromNs. When an epoch holds more than one cycle, one with a sample
// wins. The upper time bound is the end of maxEpoch plus one epoch of
// clock-step margin (as in EpochSamples).
func (s *Store) LatestCycle(ctx context.Context, serverID, fromNs, maxEpoch int64) (CycleInfo, bool, error) {
	var c CycleInfo
	err := s.pool.QueryRow(ctx, `
SELECT epoch, has_sample, reason, kiss FROM ntp_cycle
WHERE server_id = $1::bigint AND t >= $2 AND t < $3 AND epoch <= $4::bigint
ORDER BY epoch DESC, has_sample DESC, t DESC LIMIT 1`,
		serverID, tsz(fromNs), tsz(scheduler.Start(maxEpoch)+2*int64(scheduler.Epoch)), maxEpoch).
		Scan(&c.Epoch, &c.HasSample, &c.Reason, &c.Kiss)
	if errors.Is(err, pgx.ErrNoRows) {
		return CycleInfo{}, false, nil
	}
	if err != nil {
		return CycleInfo{}, false, fmt.Errorf("store: latest cycle: %w", err)
	}
	return c, true, nil
}

// EpochSample returns the server's sample of the given epoch: the one with
// the minimum delay if there were several (a sub-epoch interval; the clock
// filter's choice), the earliest on a tie. Time-bounded like EpochSamples.
func (s *Store) EpochSample(ctx context.Context, serverID, epoch int64) (SampleRow, bool, error) {
	lo := tsz(scheduler.Start(epoch) - int64(scheduler.Epoch))
	hi := tsz(scheduler.Start(epoch) + 2*int64(scheduler.Epoch))
	r, err := scanSampleRow(s.pool.QueryRow(ctx, `
SELECT `+sampleCols+` FROM ntp_sample
WHERE server_id = $1::bigint AND epoch = $2::bigint AND t >= $3 AND t < $4
ORDER BY delay_ns, t_ns LIMIT 1`, serverID, epoch, lo, hi))
	if errors.Is(err, pgx.ErrNoRows) {
		return SampleRow{}, false, nil
	}
	if err != nil {
		return SampleRow{}, false, fmt.Errorf("store: epoch sample: %w", err)
	}
	return r, true, nil
}

// EpochComparison returns the server's comparison row of mode for exactly
// the given epoch (its t is the epoch start, so the time bound is that
// instant). The row may be a gap (DeltaNs nil).
func (s *Store) EpochComparison(ctx context.Context, serverID int64, mode string, epoch int64) (ComparisonRow, bool, error) {
	var r ComparisonRow
	t := tsz(scheduler.Start(epoch))
	err := s.pool.QueryRow(ctx, `
SELECT epoch, t_ns, server_id, mode, ref_server_id, delta_ns, u_ns, reason, members, COALESCE(samples, 0)
FROM comparison
WHERE server_id = $1::bigint AND mode = $2::text AND epoch = $3::bigint AND t >= $4 AND t <= $4
LIMIT 1`, serverID, mode, epoch, t).
		Scan(&r.Epoch, &r.TNs, &r.ServerID, &r.Mode, &r.RefServerID, &r.DeltaNs, &r.UNs, &r.Reason, &r.Members, &r.Samples)
	if errors.Is(err, pgx.ErrNoRows) {
		return ComparisonRow{}, false, nil
	}
	if err != nil {
		return ComparisonRow{}, false, fmt.Errorf("store: epoch comparison: %w", err)
	}
	return r, true, nil
}

// StatusCurrent is the evaluator's latest verdict for a server. AsOfNs is
// the time of the evaluated cycle, EvaluatedNs when the evaluation ran.
type StatusCurrent struct {
	ServerID                 int64
	State, Reason            string
	WithinUncertaintyOfLimit []string
	LimitBasis               string
	AsOfNs, EvaluatedNs      int64
}

// UpsertStatusCurrent replaces the server's current status row.
func (s *Store) UpsertStatusCurrent(ctx context.Context, c StatusCurrent) error {
	within := c.WithinUncertaintyOfLimit
	if within == nil {
		within = []string{}
	}
	_, err := s.pool.Exec(ctx, `
INSERT INTO server_status_current (server_id, state, reason, within_uncertainty, limit_basis, as_of_ns, evaluated_ns)
VALUES ($1::bigint, $2::text, $3::text, $4::text[], $5::text, $6::bigint, $7::bigint)
ON CONFLICT (server_id) DO UPDATE SET state = EXCLUDED.state, reason = EXCLUDED.reason,
  within_uncertainty = EXCLUDED.within_uncertainty, limit_basis = EXCLUDED.limit_basis,
  as_of_ns = EXCLUDED.as_of_ns, evaluated_ns = EXCLUDED.evaluated_ns`,
		c.ServerID, c.State, c.Reason, within, c.LimitBasis, c.AsOfNs, c.EvaluatedNs)
	if err != nil {
		return fmt.Errorf("store: upsert status current: %w", err)
	}
	return nil
}

// StatusCurrents returns every server's current status row, keyed by server
// id (one row per server, no time series).
func (s *Store) StatusCurrents(ctx context.Context) (map[int64]StatusCurrent, error) {
	rows, err := s.pool.Query(ctx, `
SELECT server_id, state, reason, within_uncertainty, limit_basis, as_of_ns, evaluated_ns FROM server_status_current`)
	if err != nil {
		return nil, fmt.Errorf("store: status currents: %w", err)
	}
	defer rows.Close()
	out := map[int64]StatusCurrent{}
	for rows.Next() {
		var c StatusCurrent
		if err := rows.Scan(&c.ServerID, &c.State, &c.Reason, &c.WithinUncertaintyOfLimit, &c.LimitBasis, &c.AsOfNs, &c.EvaluatedNs); err != nil {
			return nil, fmt.Errorf("store: status currents: %w", err)
		}
		if c.WithinUncertaintyOfLimit == nil {
			c.WithinUncertaintyOfLimit = []string{}
		}
		out[c.ServerID] = c
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: status currents: %w", err)
	}
	return out, nil
}
