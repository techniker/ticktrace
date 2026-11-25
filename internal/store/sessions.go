package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// SessionRow is one admin_session row. UserID 0 means no user (a pre-auth
// session for the login form). VerifierSHA256 is SHA-256 of the token's
// verifier; the verifier itself is never stored.
type SessionRow struct {
	ID             string
	UserID         int64
	VerifierSHA256 []byte
	CreatedNs      int64
	LastSeenNs     int64
	CSRF           string
	PreAuth        bool
}

func validSessionRow(r SessionRow) error {
	if r.ID == "" || r.CSRF == "" {
		return errors.New("store: session id and csrf are required")
	}
	if len(r.VerifierSHA256) != 32 {
		return errors.New("store: session verifier hash must be 32 bytes")
	}
	return nil
}

// userArg maps UserID 0 to NULL.
func userArg(id int64) any {
	if id == 0 {
		return nil
	}
	return id
}

const insertSessionSQL = `INSERT INTO admin_session (id, user_id, verifier_sha256, created_ns, last_seen_ns, csrf, pre_auth)
VALUES ($1, $2, $3, $4, $5, $6, $7)`

func sessionArgs(r SessionRow) []any {
	return []any{r.ID, userArg(r.UserID), r.VerifierSHA256, r.CreatedNs, r.LastSeenNs, r.CSRF, r.PreAuth}
}

// InsertSession stores a new session.
func (s *Store) InsertSession(ctx context.Context, r SessionRow) error {
	if err := validSessionRow(r); err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, insertSessionSQL, sessionArgs(r)...); err != nil {
		return fmt.Errorf("store: insert session: %w", err)
	}
	return nil
}

// GetSession returns the session with this id and whether it exists.
func (s *Store) GetSession(ctx context.Context, id string) (SessionRow, bool, error) {
	var r SessionRow
	var user *int64
	err := s.pool.QueryRow(ctx, `SELECT id, user_id, verifier_sha256, created_ns, last_seen_ns, csrf, pre_auth
FROM admin_session WHERE id = $1`, id).Scan(&r.ID, &user, &r.VerifierSHA256, &r.CreatedNs, &r.LastSeenNs, &r.CSRF, &r.PreAuth)
	if errors.Is(err, pgx.ErrNoRows) {
		return SessionRow{}, false, nil
	}
	if err != nil {
		return SessionRow{}, false, fmt.Errorf("store: get session: %w", err)
	}
	if user != nil {
		r.UserID = *user
	}
	return r, true, nil
}

// TouchSession records activity at nowNs and reports whether the session is
// still alive: it exists, was last seen at or after idleCutNs and was
// created at or after absCutNs. The check and the update are one
// statement, so an expired session is never revived. last_seen_ns never
// moves backwards.
func (s *Store) TouchSession(ctx context.Context, id string, nowNs, idleCutNs, absCutNs int64) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE admin_session SET last_seen_ns = GREATEST(last_seen_ns, $2)
WHERE id = $1 AND last_seen_ns >= $3 AND created_ns >= $4`, id, nowNs, idleCutNs, absCutNs)
	if err != nil {
		return false, fmt.Errorf("store: touch session: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// DeleteSession removes a session and reports whether it existed.
func (s *Store) DeleteSession(ctx context.Context, id string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM admin_session WHERE id = $1`, id)
	if err != nil {
		return false, fmt.Errorf("store: delete session: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// RotateSession replaces session oldID by r in one transaction and reports
// whether oldID existed. When it did not (already rotated, logged out or
// expired), nothing is inserted: of concurrent rotations of one session
// exactly one succeeds.
func (s *Store) RotateSession(ctx context.Context, oldID string, r SessionRow) (bool, error) {
	if err := validSessionRow(r); err != nil {
		return false, err
	}
	rotated := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `DELETE FROM admin_session WHERE id = $1`, oldID)
		if err != nil {
			return fmt.Errorf("store: rotate session: %w", err)
		}
		if tag.RowsAffected() != 1 {
			return nil
		}
		if _, err := tx.Exec(ctx, insertSessionSQL, sessionArgs(r)...); err != nil {
			return fmt.Errorf("store: rotate session: %w", err)
		}
		rotated = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return rotated, nil
}

// DeleteUserSessions removes every session of userID except exceptID
// ("" removes all) and returns how many it removed.
func (s *Store) DeleteUserSessions(ctx context.Context, userID int64, exceptID string) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM admin_session WHERE user_id = $1 AND id <> $2`, userID, exceptID)
	if err != nil {
		return 0, fmt.Errorf("store: delete user sessions: %w", err)
	}
	return tag.RowsAffected(), nil
}

// DeleteExpiredSessions removes sessions last seen before idleCutNs,
// created before absCutNs, or pre-auth sessions created before preCutNs,
// and returns how many it removed.
func (s *Store) DeleteExpiredSessions(ctx context.Context, idleCutNs, absCutNs, preCutNs int64) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM admin_session
WHERE last_seen_ns < $1 OR created_ns < $2 OR (pre_auth AND created_ns < $3)`, idleCutNs, absCutNs, preCutNs)
	if err != nil {
		return 0, fmt.Errorf("store: delete expired sessions: %w", err)
	}
	return tag.RowsAffected(), nil
}
