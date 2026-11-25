package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	// ErrUserExists is returned when an account name is taken (ignoring case).
	ErrUserExists = errors.New("store: an admin user with this name already exists")
	// ErrLastAdmin is returned when a change would leave no enabled admin.
	ErrLastAdmin = errors.New("store: this is the last enabled and unlocked admin user")
)

// AdminUserSummary is the part of an admin_user row an administrator may
// see in the user list. It holds no secret: no password hash, no TOTP seed
// (only whether TOTP is enrolled), and of the throttling state only whether
// the account is locked.
type AdminUserSummary struct {
	ID                 int64
	Username           string
	MustChangePassword bool
	Disabled           bool
	// Locked: the login throttle locked the account after too many
	// consecutive failures; UnlockAdminUser lifts it.
	Locked      bool
	TOTPEnabled bool
	CreatedNs   int64
}

const adminUserSummaryCols = `id, username, must_change_password, disabled, locked, totp_enc IS NOT NULL, created_ns`

func scanAdminUserSummary(row pgx.Row) (AdminUserSummary, error) {
	var u AdminUserSummary
	err := row.Scan(&u.ID, &u.Username, &u.MustChangePassword, &u.Disabled, &u.Locked, &u.TOTPEnabled, &u.CreatedNs)
	return u, err
}

// ListAdminUserSummaries returns every admin user ordered by id.
func (s *Store) ListAdminUserSummaries(ctx context.Context) ([]AdminUserSummary, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+adminUserSummaryCols+` FROM admin_user ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("store: list admin users: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (AdminUserSummary, error) { return scanAdminUserSummary(r) })
	if err != nil {
		return nil, fmt.Errorf("store: list admin users: %w", err)
	}
	return out, nil
}

// AdminUserSummaryByID returns one user's summary; ok is false when the
// user does not exist.
func (s *Store) AdminUserSummaryByID(ctx context.Context, id int64) (AdminUserSummary, bool, error) {
	u, err := scanAdminUserSummary(s.pool.QueryRow(ctx, `SELECT `+adminUserSummaryCols+` FROM admin_user WHERE id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return AdminUserSummary{}, false, nil
	}
	if err != nil {
		return AdminUserSummary{}, false, fmt.Errorf("store: get admin user: %w", err)
	}
	return u, true, nil
}

// CreateAdminUser adds an account with the given password hash (a PHC
// string, never a password) and returns its id. ErrUserExists when the
// name is taken, compared without regard to case.
func (s *Store) CreateAdminUser(ctx context.Context, username, phc string, mustChange bool, nowNs int64) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `INSERT INTO admin_user (username, phc, must_change_password, created_ns)
VALUES ($1, $2, $3, $4) RETURNING id`, username, phc, mustChange, nowNs).Scan(&id)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolation {
		return 0, ErrUserExists
	}
	if err != nil {
		return 0, fmt.Errorf("store: create admin user: %w", err)
	}
	return id, nil
}

// lastEnabled reports, inside tx, whether user id is the only admin who can
// still log in: enabled and not locked by the login throttle (a locked
// account cannot administer anything until `ticktrace admin unlock` or
// another admin's password reset lifts the lock). It locks every such row
// first, so concurrent disables or deletes are serialized: the later one
// re-reads the rows after the earlier commits and sees it.
func lastEnabled(ctx context.Context, tx pgx.Tx, id int64) (exists, last bool, err error) {
	rows, err := tx.Query(ctx, `SELECT id FROM admin_user WHERE NOT disabled AND NOT locked ORDER BY id FOR UPDATE`)
	if err != nil {
		return false, false, err
	}
	usable, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return false, false, err
	}
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM admin_user WHERE id = $1)`, id).Scan(&exists); err != nil {
		return false, false, err
	}
	return exists, len(usable) == 1 && usable[0] == id, nil
}

// SetAdminUserDisabled disables or enables an account. Disabling the last
// enabled and unlocked admin fails with ErrLastAdmin (should every other
// account be locked, `ticktrace admin unlock <user>` recovers one); pgx.ErrNoRows when the user does
// not exist. The caller ends a disabled user's sessions.
func (s *Store) SetAdminUserDisabled(ctx context.Context, id int64, disabled bool) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		exists, last, err := lastEnabled(ctx, tx, id)
		if err != nil {
			return fmt.Errorf("store: set admin user disabled: %w", err)
		}
		if !exists {
			return fmt.Errorf("store: set admin user disabled: %w", pgx.ErrNoRows)
		}
		if disabled && last {
			return ErrLastAdmin
		}
		if _, err := tx.Exec(ctx, `UPDATE admin_user SET disabled = $2 WHERE id = $1`, id, disabled); err != nil {
			return fmt.Errorf("store: set admin user disabled: %w", err)
		}
		return nil
	})
}

// DeleteAdminUser removes an account; its sessions and recovery codes go
// with it (ON DELETE CASCADE), its audit entries stay. Deleting the last
// enabled and unlocked admin fails with ErrLastAdmin; pgx.ErrNoRows when the user does
// not exist.
func (s *Store) DeleteAdminUser(ctx context.Context, id int64) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		exists, last, err := lastEnabled(ctx, tx, id)
		if err != nil {
			return fmt.Errorf("store: delete admin user: %w", err)
		}
		if !exists {
			return fmt.Errorf("store: delete admin user: %w", pgx.ErrNoRows)
		}
		if last {
			return ErrLastAdmin
		}
		if _, err := tx.Exec(ctx, `DELETE FROM admin_user WHERE id = $1`, id); err != nil {
			return fmt.Errorf("store: delete admin user: %w", err)
		}
		return nil
	})
}
