package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"sixtopia.net/ticktrace/internal/ntp"
	"sixtopia.net/ticktrace/internal/scheduler"
)

// Server is a monitored NTP server.
type Server struct {
	ID          int64
	Host        string
	Port        uint16
	Label       string
	Description string
	Enabled     bool
	Public      bool
	IsReference bool
	// IntervalS is the configured probing interval in seconds: a power of
	// two from 1 to 1024 (below 64 s the server is probed several times
	// per epoch).
	IntervalS   int
	BackoffMult int
	State       string // "active" or "refused"
	Limits      Limits // operator limits; set with SetServerLimits
}

// Probed reports whether the collector probes s: enabled and not refused.
func (s Server) Probed() bool { return s.Enabled && s.State != "refused" }

// FollowsOthers reports whether a reference among servers follows the
// other servers' epochs, i.e. whether any non-reference server is probed.
func FollowsOthers(servers []Server) bool {
	for _, s := range servers {
		if !s.IsReference && s.Probed() {
			return true
		}
	}
	return false
}

// EffectiveIntervalS returns the effective probing interval of s in
// seconds (RATE back-off included), given whether the reference follows
// other servers (see scheduler.Interval).
func (s Server) EffectiveIntervalS(followsOthers bool) int {
	return int(scheduler.Interval(s.IntervalS, s.BackoffMult, s.IsReference, followsOthers) / time.Second)
}

const pgUniqueViolation = "23505"

// AddServer inserts s (with its operator limits) and returns its id. A
// second reference server yields ErrReferenceExists, a duplicate host and
// port ErrServerExists.
func (s *Store) AddServer(ctx context.Context, sv Server) (int64, error) {
	intervalS, backoffMult := sv.IntervalS, sv.BackoffMult
	if intervalS == 0 {
		intervalS = scheduler.EpochS
	}
	if backoffMult == 0 {
		backoffMult = 1
	}
	port := sv.Port
	if port == 0 {
		port = 123
	}
	var id int64
	err := s.pool.QueryRow(ctx, `
INSERT INTO server (host, port, label, description, enabled, public, is_reference, interval_s, backoff_mult,
  limit_offset_ns, limit_root_dist_ns, limit_delay_ns, limit_temp_c)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10::bigint, $11::bigint, $12::bigint, $13::int) RETURNING id`,
		sv.Host, int32(port), sv.Label, sv.Description, sv.Enabled, sv.Public, sv.IsReference, intervalS, backoffMult,
		sv.Limits.OffsetNs, sv.Limits.RootDistNs, sv.Limits.DelayNs, sv.Limits.TempC,
	).Scan(&id)
	if err := serverConflict(err); err != nil {
		return 0, err
	}
	if err != nil {
		return 0, fmt.Errorf("store: add server: %w", err)
	}
	return id, nil
}

// serverConflict maps a unique violation on server to ErrReferenceExists or
// ErrServerExists; other errors (and nil) give nil.
func serverConflict(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolation {
		if pgErr.ConstraintName == "one_reference" {
			return fmt.Errorf("%w: %w", ErrReferenceExists, err)
		}
		return fmt.Errorf("%w: %w", ErrServerExists, err)
	}
	return nil
}

// serverCols are the server columns scanServer reads, in order.
const serverCols = `id, host, port, label, description, enabled, public, is_reference, interval_s, backoff_mult, state,
  limit_offset_ns, limit_root_dist_ns, limit_delay_ns, limit_temp_c::bigint`

func scanServer(row pgx.Row) (Server, error) {
	var sv Server
	var port int32
	err := row.Scan(&sv.ID, &sv.Host, &port, &sv.Label, &sv.Description, &sv.Enabled, &sv.Public,
		&sv.IsReference, &sv.IntervalS, &sv.BackoffMult, &sv.State,
		&sv.Limits.OffsetNs, &sv.Limits.RootDistNs, &sv.Limits.DelayNs, &sv.Limits.TempC)
	sv.Port = uint16(port)
	return sv, err
}

// ListServers returns all servers ordered by id.
func (s *Store) ListServers(ctx context.Context) ([]Server, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+serverCols+` FROM server ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("store: list servers: %w", err)
	}
	defer rows.Close()
	var out []Server
	for rows.Next() {
		sv, err := scanServer(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan server: %w", err)
		}
		out = append(out, sv)
	}
	return out, rows.Err()
}

// UpdateKoD persists the kiss-o'-death state: the backoff multiplier, and
// state 'refused' when the server denied service.
func (s *Store) UpdateKoD(ctx context.Context, id int64, k ntp.KoDState) error {
	state := "active"
	if k.Refused {
		state = "refused"
	}
	return s.exec1(ctx, "update kod", `UPDATE server SET backoff_mult=$2, state=$3 WHERE id=$1`, id, k.BackoffMult, state)
}

// SetEnabled turns monitoring of a server on or off. Enabling also clears
// a DENY/RSTR refusal (state 'refused' -> 'active'): probing of a
// refusing server until the admin re-enables it. The RATE backoff
// multiplier is kept.
func (s *Store) SetEnabled(ctx context.Context, id int64, enabled bool) error {
	return s.exec1(ctx, "set enabled",
		`UPDATE server SET enabled=$2, state=CASE WHEN $2 AND state='refused' THEN 'active' ELSE state END WHERE id=$1`,
		id, enabled)
}

// RemoveServer deletes a server and, by cascade, its measurements.
func (s *Store) RemoveServer(ctx context.Context, id int64) error {
	return s.exec1(ctx, "remove server", `DELETE FROM server WHERE id=$1`, id)
}

// exec1 runs a statement expected to affect exactly one server row.
func (s *Store) exec1(ctx context.Context, what, q string, args ...any) error {
	tag, err := s.pool.Exec(ctx, q, args...)
	if err != nil {
		return fmt.Errorf("store: %s: %w", what, err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("store: %s: %w", what, pgx.ErrNoRows)
	}
	return nil
}

// IsPermanent reports whether err is an integrity constraint violation
// (SQLSTATE class 23, e.g. a foreign key to a removed server). Retrying
// such a write can never succeed.
func IsPermanent(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && strings.HasPrefix(pgErr.Code, "23")
}
