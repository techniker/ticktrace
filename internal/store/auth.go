package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// errBadCodeHash rejects a recovery-code hash that is not a SHA-256 digest.
var errBadCodeHash = errors.New("store: recovery code hash must be 32 bytes")

// ReplaceRecoveryCodes replaces every recovery code of a user with the given
// SHA-256 hashes in one transaction; on error the old set stays.
func (s *Store) ReplaceRecoveryCodes(ctx context.Context, userID int64, hashes [][]byte) error {
	for i, h := range hashes {
		if len(h) != 32 {
			return errBadCodeHash
		}
		for _, o := range hashes[:i] {
			if bytes.Equal(h, o) {
				return errors.New("store: duplicate recovery code hash")
			}
		}
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM admin_recovery_code WHERE user_id = $1`, userID); err != nil {
			return fmt.Errorf("store: delete recovery codes: %w", err)
		}
		for _, h := range hashes {
			if _, err := tx.Exec(ctx, `INSERT INTO admin_recovery_code (user_id, sha256) VALUES ($1, $2)`, userID, h); err != nil {
				return fmt.Errorf("store: insert recovery code: %w", err)
			}
		}
		return nil
	})
}

// UseRecoveryCode marks the user's unused code with this hash as used at
// nowNs and reports whether it did. The single conditional UPDATE makes the
// use atomic: of concurrent attempts with one code, exactly one succeeds.
func (s *Store) UseRecoveryCode(ctx context.Context, userID int64, hash []byte, nowNs int64) (bool, error) {
	if len(hash) != 32 {
		return false, errBadCodeHash
	}
	tag, err := s.pool.Exec(ctx, `UPDATE admin_recovery_code SET used_ns = $3
WHERE user_id = $1 AND sha256 = $2 AND used_ns IS NULL`, userID, hash, nowNs)
	if err != nil {
		return false, fmt.Errorf("store: use recovery code: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// UnusedRecoveryCodes counts the user's recovery codes not yet used.
func (s *Store) UnusedRecoveryCodes(ctx context.Context, userID int64) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM admin_recovery_code WHERE user_id = $1 AND used_ns IS NULL`, userID).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("store: count recovery codes: %w", err)
	}
	return n, nil
}
