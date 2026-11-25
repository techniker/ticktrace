package store

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"sixtopia.net/ticktrace/internal/snmp/meinberg"
)

// SNMPTarget is the SNMP polling configuration and status of a server.
// Secrets are stored exactly as given (already encrypted).
type SNMPTarget struct {
	ServerID                         int64
	Enabled                          bool
	Version                          string
	Port                             int
	CommunityEnc                     []byte
	V3User, V3AuthProto              string
	V3AuthPassEnc                    []byte
	V3PrivProto                      string
	V3PrivPassEnc                    []byte
	ProfileOverride, DetectedProfile string
	PollIntervalS                    int
	HidePosition                     bool
	HideIdentifiers                  bool
	LastOKNs                         int64
	LastError                        string
	LastErrorNs                      int64
}

const snmpTargetCols = `server_id, enabled, version, port, community_enc, v3_user, v3_auth_proto, v3_auth_pass_enc,
v3_priv_proto, v3_priv_pass_enc, COALESCE(profile_override,''), detected_profile, poll_interval_s, hide_position,
hide_identifiers, last_ok_ns, last_error, last_error_ns`

const upsertSNMPTargetSQL = `
INSERT INTO snmp_target (server_id, enabled, version, port, community_enc, v3_user, v3_auth_proto, v3_auth_pass_enc,
  v3_priv_proto, v3_priv_pass_enc, profile_override, detected_profile, poll_interval_s, hide_position,
  hide_identifiers, last_ok_ns, last_error, last_error_ns)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)
ON CONFLICT (server_id) DO UPDATE SET enabled=EXCLUDED.enabled, version=EXCLUDED.version, port=EXCLUDED.port,
  community_enc=EXCLUDED.community_enc, v3_user=EXCLUDED.v3_user, v3_auth_proto=EXCLUDED.v3_auth_proto,
  v3_auth_pass_enc=EXCLUDED.v3_auth_pass_enc, v3_priv_proto=EXCLUDED.v3_priv_proto,
  v3_priv_pass_enc=EXCLUDED.v3_priv_pass_enc, profile_override=EXCLUDED.profile_override,
  poll_interval_s=EXCLUDED.poll_interval_s, hide_position=EXCLUDED.hide_position,
  hide_identifiers=EXCLUDED.hide_identifiers`

func upsertSNMPTargetArgs(t SNMPTarget) []any {
	return []any{t.ServerID, t.Enabled, t.Version, int32(t.Port), t.CommunityEnc, t.V3User, t.V3AuthProto, t.V3AuthPassEnc,
		t.V3PrivProto, t.V3PrivPassEnc, nullIf(t.ProfileOverride == "", t.ProfileOverride), t.DetectedProfile,
		int32(t.PollIntervalS), t.HidePosition, t.HideIdentifiers, t.LastOKNs, t.LastError, t.LastErrorNs}
}

// UpsertSNMPTarget inserts or updates the configuration of a target. An
// update leaves the status fields (detected profile, last ok/error) alone;
// see SetSNMPStatus.
func (s *Store) UpsertSNMPTarget(ctx context.Context, t SNMPTarget) error {
	if _, err := s.pool.Exec(ctx, upsertSNMPTargetSQL, upsertSNMPTargetArgs(t)...); err != nil {
		return fmt.Errorf("store: upsert snmp target: %w", err)
	}
	return nil
}

// ModifySNMPTarget reads a server and its target, passes them to fn (prev
// is nil when the server has no target) and stores what fn returns, all in
// one transaction that holds the server's row lock: a concurrent
// ModifySNMPTarget or UpdateServer of the same server waits, so no update
// is computed from a stale read (and credentials cleared by a host change
// cannot be written back from an older copy). fn sees the server as it is
// under the lock and can refuse the change when it is not the record the
// caller expected. An error from fn is returned unchanged and nothing is
// stored. pgx.ErrNoRows when the server does not exist.
func (s *Store) ModifySNMPTarget(ctx context.Context, serverID int64, fn func(sv Server, prev *SNMPTarget) (SNMPTarget, error)) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		sv, err := scanServer(tx.QueryRow(ctx, `SELECT `+serverCols+` FROM server WHERE id = $1::bigint FOR UPDATE`, serverID))
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("store: modify snmp target: %w", pgx.ErrNoRows)
		}
		if err != nil {
			return fmt.Errorf("store: modify snmp target: %w", err)
		}
		var prev *SNMPTarget
		cur, err := scanSNMPTarget(tx.QueryRow(ctx, `SELECT `+snmpTargetCols+` FROM snmp_target WHERE server_id = $1::bigint`, serverID))
		switch {
		case err == nil:
			prev = &cur
		case !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("store: modify snmp target: %w", err)
		}
		t, err := fn(sv, prev)
		if err != nil {
			return err
		}
		t.ServerID = serverID
		if _, err := tx.Exec(ctx, upsertSNMPTargetSQL, upsertSNMPTargetArgs(t)...); err != nil {
			return fmt.Errorf("store: modify snmp target: %w", err)
		}
		return nil
	})
}

func scanSNMPTarget(row pgx.Row) (SNMPTarget, error) {
	var t SNMPTarget
	var port, interval int32
	err := row.Scan(&t.ServerID, &t.Enabled, &t.Version, &port, &t.CommunityEnc, &t.V3User, &t.V3AuthProto,
		&t.V3AuthPassEnc, &t.V3PrivProto, &t.V3PrivPassEnc, &t.ProfileOverride, &t.DetectedProfile, &interval,
		&t.HidePosition, &t.HideIdentifiers, &t.LastOKNs, &t.LastError, &t.LastErrorNs)
	t.Port, t.PollIntervalS = int(port), int(interval)
	return t, err
}

// GetSNMPTarget returns the target of a server; ok is false if none exists.
func (s *Store) GetSNMPTarget(ctx context.Context, serverID int64) (SNMPTarget, bool, error) {
	t, err := scanSNMPTarget(s.pool.QueryRow(ctx, `SELECT `+snmpTargetCols+` FROM snmp_target WHERE server_id=$1`, serverID))
	if errors.Is(err, pgx.ErrNoRows) {
		return SNMPTarget{}, false, nil
	}
	if err != nil {
		return SNMPTarget{}, false, fmt.Errorf("store: get snmp target: %w", err)
	}
	return t, true, nil
}

// ListSNMPTargets returns all targets ordered by server id.
func (s *Store) ListSNMPTargets(ctx context.Context) ([]SNMPTarget, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+snmpTargetCols+` FROM snmp_target ORDER BY server_id`)
	if err != nil {
		return nil, fmt.Errorf("store: list snmp targets: %w", err)
	}
	defer rows.Close()
	var out []SNMPTarget
	for rows.Next() {
		t, err := scanSNMPTarget(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan snmp target: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// SetSNMPEnabled turns polling of a target on or off.
func (s *Store) SetSNMPEnabled(ctx context.Context, serverID int64, enabled bool) error {
	return s.exec1(ctx, "set snmp enabled", `UPDATE snmp_target SET enabled=$2 WHERE server_id=$1`, serverID, enabled)
}

// RemoveSNMPTarget deletes the target (measurements are kept).
func (s *Store) RemoveSNMPTarget(ctx context.Context, serverID int64) error {
	return s.exec1(ctx, "remove snmp target", `DELETE FROM snmp_target WHERE server_id=$1`, serverID)
}

// SetSNMPStatus records the outcome of a poll: a non-empty detected profile
// replaces the stored one, okNs > 0 replaces the last success time; the
// error text and time are always overwritten (an empty text clears the error).
func (s *Store) SetSNMPStatus(ctx context.Context, serverID int64, detected string, okNs int64, errText string, errNs int64) error {
	return s.exec1(ctx, "set snmp status", `
UPDATE snmp_target SET detected_profile=COALESCE(NULLIF($2::text,''), detected_profile),
  last_ok_ns=CASE WHEN $3::bigint > 0 THEN $3::bigint ELSE last_ok_ns END, last_error=$4::text, last_error_ns=$5::bigint
WHERE server_id=$1`, serverID, detected, okNs, errText, errNs)
}

// SNMPMetricRow is one metric value; exactly one of Int, Uint and Text is
// normally set.
type SNMPMetricRow struct {
	Key, Idx string
	Int      *int64
	Uint     *uint64
	Text     *string
}

// SNMPStateRow is one enumerated state value with its label.
type SNMPStateRow struct {
	Key, Idx string
	Value    int64
	Label    string
}

// SNMPPollRecord is everything one poll produced.
type SNMPPollRecord struct {
	ServerID, AtNs, DurationNs int64
	Profile                    string
	OK                         bool
	Err                        string
	Metrics                    []SNMPMetricRow
	States                     []SNMPStateRow
	Rate                       *meinberg.Rate
	Snapshot                   []byte // JSON
}

// uint64Numeric encodes v exactly as a numeric, never through a float.
func uint64Numeric(v uint64) pgtype.Numeric {
	return pgtype.Numeric{Int: new(big.Int).SetUint64(v), Valid: true}
}

// numericUint64 decodes a numeric(20,0) value; ok is false for NULL.
func numericUint64(n pgtype.Numeric) (v uint64, ok bool, err error) {
	if !n.Valid {
		return 0, false, nil
	}
	if n.NaN || n.InfinityModifier != pgtype.Finite || n.Int == nil {
		return 0, false, fmt.Errorf("store: numeric %v is not a finite integer", n)
	}
	i := new(big.Int).Set(n.Int)
	if n.Exp > 0 {
		i.Mul(i, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n.Exp)), nil))
	} else if n.Exp < 0 {
		q, r := new(big.Int).QuoRem(i, new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(-n.Exp)), nil), new(big.Int))
		if r.Sign() != 0 {
			return 0, false, fmt.Errorf("store: numeric %v is not an integer", n)
		}
		i = q
	}
	if i.Sign() < 0 || !i.IsUint64() {
		return 0, false, fmt.Errorf("store: numeric %v out of uint64 range", n)
	}
	return i.Uint64(), true, nil
}

// InsertSNMPPoll writes a poll, its metrics, states, request rate and the
// latest snapshot in one transaction. A failed poll (OK=false) still writes
// its snmp_poll row; the other parts are written only if provided.
func (s *Store) InsertSNMPPoll(ctx context.Context, r SNMPPollRecord) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("store: begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	t := tsz(r.AtNs)
	b := &pgx.Batch{}
	b.Queue(`INSERT INTO snmp_poll (t, t_ns, server_id, profile, ok, error, duration_ns) VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		t, r.AtNs, r.ServerID, r.Profile, r.OK, r.Err, r.DurationNs)
	for _, m := range r.Metrics {
		var u any
		if m.Uint != nil {
			u = uint64Numeric(*m.Uint)
		}
		b.Queue(`INSERT INTO snmp_metric (t, t_ns, server_id, key, idx, int_v, uint_v, text_v) VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
			t, r.AtNs, r.ServerID, m.Key, m.Idx, m.Int, u, m.Text)
	}
	for _, st := range r.States {
		b.Queue(`INSERT INTO snmp_state (t, t_ns, server_id, key, idx, value, label) VALUES ($1,$2,$3,$4,$5,$6,$7)`,
			t, r.AtNs, r.ServerID, st.Key, st.Idx, st.Value, st.Label)
	}
	if r.Rate != nil {
		b.Queue(`INSERT INTO ntp_req_rate (t, t_ns, server_id, rate, window_ns) VALUES ($1,$2,$3,$4,$5)`,
			tsz(r.Rate.AtNs), r.Rate.AtNs, r.ServerID, r.Rate.PerSecond, r.Rate.WindowNs)
	}
	if len(r.Snapshot) > 0 {
		b.Queue(`INSERT INTO snmp_latest (server_id, t_ns, profile, snapshot) VALUES ($1,$2,$3,$4)
ON CONFLICT (server_id) DO UPDATE SET t_ns=EXCLUDED.t_ns, profile=EXCLUDED.profile, snapshot=EXCLUDED.snapshot`,
			r.ServerID, r.AtNs, r.Profile, r.Snapshot)
	}
	res := tx.SendBatch(ctx, b)
	for i := 0; i < b.Len(); i++ {
		if _, err := res.Exec(); err != nil {
			_ = res.Close()
			return fmt.Errorf("store: insert snmp poll: %w", err)
		}
	}
	if err := res.Close(); err != nil {
		return fmt.Errorf("store: insert snmp poll: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("store: commit snmp poll: %w", err)
	}
	return nil
}

// LatestSNMPSnapshot returns the most recent snapshot of a server.
func (s *Store) LatestSNMPSnapshot(ctx context.Context, serverID int64) (atNs int64, profile string, snapshot []byte, ok bool, err error) {
	err = s.pool.QueryRow(ctx, `SELECT t_ns, profile, snapshot FROM snmp_latest WHERE server_id=$1`, serverID).
		Scan(&atNs, &profile, &snapshot)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, "", nil, false, nil
	}
	if err != nil {
		return 0, "", nil, false, fmt.Errorf("store: latest snmp snapshot: %w", err)
	}
	return atNs, profile, snapshot, true, nil
}

// ReqRates returns the NTP request rates with from <= t_ns < to, oldest first.
// The t bounds only prune chunks (upper bound widened by 1 µs); t_ns decides.
func (s *Store) ReqRates(ctx context.Context, serverID, fromNs, toNs int64) ([]meinberg.Rate, error) {
	rows, err := s.pool.Query(ctx, `
SELECT t_ns, rate, window_ns FROM ntp_req_rate
WHERE server_id=$1 AND t >= $2 AND t < $3 AND t_ns >= $4 AND t_ns < $5 ORDER BY t_ns`,
		serverID, tsz(fromNs), tsz(toNs).Add(time.Microsecond), fromNs, toNs)
	if err != nil {
		return nil, fmt.Errorf("store: req rates: %w", err)
	}
	defer rows.Close()
	var out []meinberg.Rate
	for rows.Next() {
		var r meinberg.Rate
		if err := rows.Scan(&r.AtNs, &r.PerSecond, &r.WindowNs); err != nil {
			return nil, fmt.Errorf("store: scan req rate: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// SNMPMetricPoint is one point of a metric series.
type SNMPMetricPoint = struct {
	AtNs int64
	SNMPMetricRow
}

// SNMPMetricSeries returns a metric's values with from <= t_ns < to, oldest first.
func (s *Store) SNMPMetricSeries(ctx context.Context, serverID int64, key, idx string, fromNs, toNs int64) ([]struct {
	AtNs int64
	SNMPMetricRow
}, error) {
	rows, err := s.pool.Query(ctx, `
SELECT t_ns, int_v, uint_v, text_v FROM snmp_metric
WHERE server_id=$1 AND key=$2 AND idx=$3 AND t >= $4 AND t < $5 AND t_ns >= $6 AND t_ns < $7 ORDER BY t_ns`,
		serverID, key, idx, tsz(fromNs), tsz(toNs).Add(time.Microsecond), fromNs, toNs)
	if err != nil {
		return nil, fmt.Errorf("store: snmp metric series: %w", err)
	}
	defer rows.Close()
	var out []SNMPMetricPoint
	for rows.Next() {
		p := SNMPMetricPoint{SNMPMetricRow: SNMPMetricRow{Key: key, Idx: idx}}
		var n pgtype.Numeric
		if err := rows.Scan(&p.AtNs, &p.Int, &n, &p.Text); err != nil {
			return nil, fmt.Errorf("store: scan snmp metric: %w", err)
		}
		u, ok, err := numericUint64(n)
		if err != nil {
			return nil, err
		}
		if ok {
			p.Uint = &u
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
