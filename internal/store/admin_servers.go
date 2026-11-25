package store

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// GetServer returns one server; ok is false when it does not exist.
func (s *Store) GetServer(ctx context.Context, id int64) (Server, bool, error) {
	sv, err := scanServer(s.pool.QueryRow(ctx, `SELECT `+serverCols+` FROM server WHERE id = $1::bigint`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Server{}, false, nil
	}
	if err != nil {
		return Server{}, false, fmt.Errorf("store: get server: %w", err)
	}
	return sv, true, nil
}

// UpdateServer replaces the administrator-set fields of sv.ID: host, port,
// label, description, enabled, public, reference flag, interval and the
// operator limits. The kiss-o'-death state (backoff_mult, state) is the
// collector's, with two exceptions that are the admin's to make:
//   - turning a disabled server on clears a DENY/RSTR refusal (the admin's
//     re-enable, as SetEnabled); the RATE back-off is kept;
//   - a new host or port is a different server, so its KoD state starts
//     afresh (backoff_mult 1, state active).
//
// A new host or port also clears the stored SNMP credentials, in the same
// transaction: the sealed blobs are removed and the SNMP
// block is disabled until credentials are entered again, so a write-only
// secret is never sent to a host it was not entered for. snmpCleared
// reports that this happened. Host names are compared without regard to
// case.
//
// check, when not nil, is called with the stored row while it is locked,
// before anything is written; an error from it aborts the update and is
// returned unchanged. It is how a caller makes the update conditional on
// the row still being what it read (optimistic concurrency).
//
// pgx.ErrNoRows when the server does not exist; ErrReferenceExists and
// ErrServerExists as for AddServer.
func (s *Store) UpdateServer(ctx context.Context, sv Server, check func(cur Server) error) (snmpCleared bool, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		snmpCleared = false
		// The row lock serializes this with ModifySNMPTarget and with other
		// updates of the same server.
		cur, err := scanServer(tx.QueryRow(ctx, `SELECT `+serverCols+` FROM server WHERE id = $1::bigint FOR UPDATE`, sv.ID))
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("store: update server: %w", pgx.ErrNoRows)
		}
		if err != nil {
			return fmt.Errorf("store: update server: %w", err)
		}
		if check != nil {
			if err := check(cur); err != nil {
				return err
			}
		}
		// One definition of "moved" for the KoD reset and the credential
		// clearing: host names ignore case.
		moved := !strings.EqualFold(cur.Host, sv.Host) || cur.Port != sv.Port
		_, err = tx.Exec(ctx, `
UPDATE server SET
  backoff_mult = CASE WHEN $14::bool THEN 1 ELSE backoff_mult END,
  state = CASE WHEN $14::bool THEN 'active'
               WHEN $6::bool AND NOT enabled AND state = 'refused' THEN 'active'
               ELSE state END,
  host = $2::text, port = $3::int, label = $4::text, description = $5::text, enabled = $6::bool,
  public = $7::bool, is_reference = $8::bool, interval_s = $9::int,
  limit_offset_ns = $10::bigint, limit_root_dist_ns = $11::bigint, limit_delay_ns = $12::bigint, limit_temp_c = $13::int
WHERE id = $1::bigint`,
			sv.ID, sv.Host, int32(sv.Port), sv.Label, sv.Description, sv.Enabled, sv.Public, sv.IsReference, sv.IntervalS,
			sv.Limits.OffsetNs, sv.Limits.RootDistNs, sv.Limits.DelayNs, sv.Limits.TempC, moved)
		if cerr := serverConflict(err); cerr != nil {
			return cerr
		}
		if err != nil {
			return fmt.Errorf("store: update server: %w", err)
		}
		if !moved {
			return nil
		}
		tag, err := tx.Exec(ctx, `UPDATE snmp_target SET enabled = false, community_enc = NULL,
  v3_auth_pass_enc = NULL, v3_priv_pass_enc = NULL
WHERE server_id = $1::bigint AND (community_enc IS NOT NULL OR v3_auth_pass_enc IS NOT NULL OR v3_priv_pass_enc IS NOT NULL)`, sv.ID)
		if err != nil {
			return fmt.Errorf("store: update server: clear snmp credentials: %w", err)
		}
		snmpCleared = tag.RowsAffected() > 0
		return nil
	})
	if err != nil {
		return false, err
	}
	return snmpCleared, nil
}

// GetServerWithSNMP returns a server and its SNMP target (nil if it has
// none) as one consistent snapshot: both are read in one repeatable-read
// transaction, so a concurrent change (a host change that clears the
// credentials) is seen entirely or not at all. ok is false when the server
// does not exist.
func (s *Store) GetServerWithSNMP(ctx context.Context, id int64) (sv Server, target *SNMPTarget, ok bool, err error) {
	err = pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		target, ok = nil, false
		var err error
		sv, err = scanServer(tx.QueryRow(ctx, `SELECT `+serverCols+` FROM server WHERE id = $1::bigint`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		ok = true
		t, err := scanSNMPTarget(tx.QueryRow(ctx, `SELECT `+snmpTargetCols+` FROM snmp_target WHERE server_id = $1::bigint`, id))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		target = &t
		return nil
	})
	if err != nil {
		return Server{}, nil, false, fmt.Errorf("store: get server with snmp: %w", err)
	}
	return sv, target, ok, nil
}

// ResetBackoff sets a server's RATE back-off multiplier to 1 (the
// admin lifts a RATE back-off) and returns the previous multiplier. A
// DENY/RSTR refusal is not touched; re-enabling the server lifts that. The
// collector re-reads the server list every epoch, so the reset takes effect
// at the next epoch.
func (s *Store) ResetBackoff(ctx context.Context, id int64) (int, error) {
	var old int
	err := s.pool.QueryRow(ctx, `
UPDATE server n SET backoff_mult = 1 FROM (SELECT id, backoff_mult FROM server WHERE id = $1::bigint FOR UPDATE) o
WHERE n.id = o.id RETURNING o.backoff_mult`, id).Scan(&old)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, fmt.Errorf("store: reset backoff: %w", pgx.ErrNoRows)
	}
	if err != nil {
		return 0, fmt.Errorf("store: reset backoff: %w", err)
	}
	return old, nil
}

// RenderRefID formats a reference identifier as the API shows it: four
// ASCII characters for stratum 0 and 1 (a kiss code or a reference clock
// name), an IPv4 address otherwise.
func RenderRefID(stratum uint8, id [4]byte) string { return renderRefID(stratum, id) }
