package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// DeviceAPITarget is the meinbergOS REST API configuration and status of a
// server (internal/deviceapi). The password is stored exactly as given
// (already sealed).
type DeviceAPITarget struct {
	ServerID      int64
	Enabled       bool
	BaseURL       string
	Username      string
	PasswordEnc   []byte
	TLSPinSHA256  string // lower-case hex, "" = verify chain and name
	PollIntervalS int
	// The data groups the public API serves.
	PublicReceiver, PublicAntenna, PublicSystem, PublicSkyplot, PublicSignalEnv bool
	LastOKNs                                                                    int64
	LastError, LastErrorKind                                                    string
	LastErrorNs                                                                 int64
}

const deviceAPITargetCols = `server_id, enabled, base_url, username, password_enc, tls_pin_sha256, poll_interval_s,
public_receiver, public_antenna, public_system, public_skyplot, last_ok_ns, last_error, last_error_kind, last_error_ns,
public_signal_env`

const upsertDeviceAPITargetSQL = `
INSERT INTO device_api_target (server_id, enabled, base_url, username, password_enc, tls_pin_sha256, poll_interval_s,
  public_receiver, public_antenna, public_system, public_skyplot, last_ok_ns, last_error, last_error_kind, last_error_ns,
  public_signal_env)
VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16)
ON CONFLICT (server_id) DO UPDATE SET enabled=EXCLUDED.enabled, base_url=EXCLUDED.base_url, username=EXCLUDED.username,
  password_enc=EXCLUDED.password_enc, tls_pin_sha256=EXCLUDED.tls_pin_sha256, poll_interval_s=EXCLUDED.poll_interval_s,
  public_receiver=EXCLUDED.public_receiver, public_antenna=EXCLUDED.public_antenna,
  public_system=EXCLUDED.public_system, public_skyplot=EXCLUDED.public_skyplot,
  public_signal_env=EXCLUDED.public_signal_env`

func upsertDeviceAPIArgs(t DeviceAPITarget) []any {
	return []any{t.ServerID, t.Enabled, t.BaseURL, t.Username, t.PasswordEnc, t.TLSPinSHA256, int32(t.PollIntervalS),
		t.PublicReceiver, t.PublicAntenna, t.PublicSystem, t.PublicSkyplot, t.LastOKNs, t.LastError, t.LastErrorKind,
		t.LastErrorNs, t.PublicSignalEnv}
}

func scanDeviceAPITarget(row pgx.Row) (DeviceAPITarget, error) {
	var t DeviceAPITarget
	var interval int32
	err := row.Scan(&t.ServerID, &t.Enabled, &t.BaseURL, &t.Username, &t.PasswordEnc, &t.TLSPinSHA256, &interval,
		&t.PublicReceiver, &t.PublicAntenna, &t.PublicSystem, &t.PublicSkyplot, &t.LastOKNs, &t.LastError,
		&t.LastErrorKind, &t.LastErrorNs, &t.PublicSignalEnv)
	t.PollIntervalS = int(interval)
	return t, err
}

// UpsertDeviceAPITarget inserts or replaces the configuration of a target;
// the status fields of an existing one are kept (SetDeviceAPIStatus).
func (s *Store) UpsertDeviceAPITarget(ctx context.Context, t DeviceAPITarget) error {
	if _, err := s.pool.Exec(ctx, upsertDeviceAPITargetSQL, upsertDeviceAPIArgs(t)...); err != nil {
		return fmt.Errorf("store: upsert device api target: %w", err)
	}
	return nil
}

// ModifyDeviceAPITarget reads a server and its API target, passes them to
// fn (prev is nil when there is none) and stores what fn returns, in one
// transaction holding the server's row lock, as ModifySNMPTarget does. An
// error from fn is returned unchanged and nothing is stored.
// pgx.ErrNoRows when the server does not exist.
func (s *Store) ModifyDeviceAPITarget(ctx context.Context, serverID int64, fn func(sv Server, prev *DeviceAPITarget) (DeviceAPITarget, error)) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		sv, err := scanServer(tx.QueryRow(ctx, `SELECT `+serverCols+` FROM server WHERE id = $1::bigint FOR UPDATE`, serverID))
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("store: modify device api target: %w", pgx.ErrNoRows)
		}
		if err != nil {
			return fmt.Errorf("store: modify device api target: %w", err)
		}
		var prev *DeviceAPITarget
		cur, err := scanDeviceAPITarget(tx.QueryRow(ctx, `SELECT `+deviceAPITargetCols+` FROM device_api_target WHERE server_id = $1::bigint`, serverID))
		switch {
		case err == nil:
			prev = &cur
		case !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("store: modify device api target: %w", err)
		}
		t, err := fn(sv, prev)
		if err != nil {
			return err
		}
		t.ServerID = serverID
		if _, err := tx.Exec(ctx, upsertDeviceAPITargetSQL, upsertDeviceAPIArgs(t)...); err != nil {
			return fmt.Errorf("store: modify device api target: %w", err)
		}
		return nil
	})
}

// GetDeviceAPITarget returns the API target of a server; ok is false if
// none exists.
func (s *Store) GetDeviceAPITarget(ctx context.Context, serverID int64) (DeviceAPITarget, bool, error) {
	t, err := scanDeviceAPITarget(s.pool.QueryRow(ctx, `SELECT `+deviceAPITargetCols+` FROM device_api_target WHERE server_id=$1`, serverID))
	if errors.Is(err, pgx.ErrNoRows) {
		return DeviceAPITarget{}, false, nil
	}
	if err != nil {
		return DeviceAPITarget{}, false, fmt.Errorf("store: get device api target: %w", err)
	}
	return t, true, nil
}

// ListDeviceAPITargets returns all API targets ordered by server id.
func (s *Store) ListDeviceAPITargets(ctx context.Context) ([]DeviceAPITarget, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+deviceAPITargetCols+` FROM device_api_target ORDER BY server_id`)
	if err != nil {
		return nil, fmt.Errorf("store: list device api targets: %w", err)
	}
	defer rows.Close()
	var out []DeviceAPITarget
	for rows.Next() {
		t, err := scanDeviceAPITarget(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan device api target: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// SetDeviceAPIEnabled turns polling of an API target on or off.
func (s *Store) SetDeviceAPIEnabled(ctx context.Context, serverID int64, enabled bool) error {
	return s.exec1(ctx, "set device api enabled", `UPDATE device_api_target SET enabled=$2 WHERE server_id=$1`, serverID, enabled)
}

// RemoveDeviceAPITarget deletes the API target (measurements are kept).
func (s *Store) RemoveDeviceAPITarget(ctx context.Context, serverID int64) error {
	return s.exec1(ctx, "remove device api target", `DELETE FROM device_api_target WHERE server_id=$1`, serverID)
}

// SetDeviceAPIStatus records the outcome of a poll: okNs > 0 replaces the
// last success time; the error text, kind and time are always overwritten
// (empty clears the error).
func (s *Store) SetDeviceAPIStatus(ctx context.Context, serverID, okNs int64, errText, errKind string, errNs int64) error {
	return s.exec1(ctx, "set device api status", `
UPDATE device_api_target SET last_ok_ns=CASE WHEN $2::bigint > 0 THEN $2::bigint ELSE last_ok_ns END,
  last_error=$3::text, last_error_kind=$4::text, last_error_ns=$5::bigint
WHERE server_id=$1`, serverID, okNs, errText, errKind, errNs)
}

// DeviceAPIMetricRow is one numeric value of a poll.
type DeviceAPIMetricRow struct {
	Key, Idx string
	Value    float64
}

// DeviceAPIPollRecord is what one successful poll writes.
type DeviceAPIPollRecord struct {
	ServerID, AtNs int64
	Metrics        []DeviceAPIMetricRow
	Snapshot       []byte // JSON
	// Obs are the poll's satellites for the signal environment analysis
	// (gnss_obs, source "poll").
	Obs []GNSSObs
}

// InsertDeviceAPIPoll writes the metrics and the latest snapshot of a poll
// in one transaction.
func (s *Store) InsertDeviceAPIPoll(ctx context.Context, r DeviceAPIPollRecord) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t := tsz(r.AtNs)
		b := &pgx.Batch{}
		for _, m := range r.Metrics {
			b.Queue(`INSERT INTO device_api_metric (t, t_ns, server_id, key, idx, value) VALUES ($1,$2,$3,$4,$5,$6)`,
				t, r.AtNs, r.ServerID, m.Key, m.Idx, m.Value)
		}
		if len(r.Snapshot) > 0 {
			b.Queue(`INSERT INTO device_api_latest (server_id, t_ns, snapshot) VALUES ($1,$2,$3)
ON CONFLICT (server_id) DO UPDATE SET t_ns=EXCLUDED.t_ns, snapshot=EXCLUDED.snapshot`, r.ServerID, r.AtNs, r.Snapshot)
		}
		if len(r.Obs) > 0 {
			queueGNSSObs(b, r.ServerID, r.Obs)
		}
		if b.Len() == 0 {
			return nil
		}
		if err := tx.SendBatch(ctx, b).Close(); err != nil {
			return fmt.Errorf("store: insert device api poll: %w", err)
		}
		return nil
	})
}

// InsertDeviceAPIMetrics writes computed metric values (the signal
// environment's interference index), each at its own time.
func (s *Store) InsertDeviceAPIMetrics(ctx context.Context, serverID int64, rows []DeviceAPIMetricAt) error {
	if len(rows) == 0 {
		return nil
	}
	b := &pgx.Batch{}
	for _, m := range rows {
		b.Queue(`INSERT INTO device_api_metric (t, t_ns, server_id, key, idx, value) VALUES ($1,$2,$3,$4,$5,$6)`,
			tsz(m.AtNs), m.AtNs, serverID, m.Key, m.Idx, m.Value)
	}
	if err := s.pool.SendBatch(ctx, b).Close(); err != nil {
		return fmt.Errorf("store: insert device api metrics: %w", err)
	}
	return nil
}

// DeviceAPIMetricAt is a metric value with its time.
type DeviceAPIMetricAt struct {
	AtNs int64
	DeviceAPIMetricRow
}

// LatestDeviceAPISnapshot returns the most recent API snapshot of a server.
func (s *Store) LatestDeviceAPISnapshot(ctx context.Context, serverID int64) (atNs int64, snapshot []byte, ok bool, err error) {
	err = s.pool.QueryRow(ctx, `SELECT t_ns, snapshot FROM device_api_latest WHERE server_id=$1`, serverID).Scan(&atNs, &snapshot)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil, false, nil
	}
	if err != nil {
		return 0, nil, false, fmt.Errorf("store: latest device api snapshot: %w", err)
	}
	return atNs, snapshot, true, nil
}

// DeviceAPIPoint is one point of an API metric series.
type DeviceAPIPoint struct {
	AtNs  int64
	Idx   string
	Value float64
}

// DeviceAPIMetricSeries returns a metric's values with from <= t_ns < to,
// oldest first; idx "" with all = true returns every index of the key.
func (s *Store) DeviceAPIMetricSeries(ctx context.Context, serverID int64, key, idx string, all bool, fromNs, toNs int64) ([]DeviceAPIPoint, error) {
	rows, err := s.pool.Query(ctx, `
SELECT t_ns, idx, value FROM device_api_metric
WHERE server_id=$1 AND key=$2 AND ($3::bool OR idx=$4) AND t >= $5 AND t < $6 AND t_ns >= $7 AND t_ns < $8
ORDER BY t_ns, idx`,
		serverID, key, all, idx, tsz(fromNs), tsz(toNs).Add(time.Microsecond), fromNs, toNs)
	if err != nil {
		return nil, fmt.Errorf("store: device api metric series: %w", err)
	}
	defer rows.Close()
	var out []DeviceAPIPoint
	for rows.Next() {
		var p DeviceAPIPoint
		if err := rows.Scan(&p.AtNs, &p.Idx, &p.Value); err != nil {
			return nil, fmt.Errorf("store: scan device api metric: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}
