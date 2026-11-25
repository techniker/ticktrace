package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"time"

	"github.com/jackc/pgx/v5"
)

// AdminUser is one admin_user row. PHC, TOTPEnc and TOTPPendingEnc are
// secrets at rest (a password hash and sealed seeds): never return them to
// a client or write them to a log.
type AdminUser struct {
	ID                 int64
	Username           string
	PHC                string
	MustChangePassword bool
	// Disabled is an administrator's decision; Locked is set by the login
	// throttle at the consecutive-failure limit. Either refuses every login.
	Disabled       bool
	Locked         bool
	FailedCount    int
	NextAllowedNs  int64
	TOTPEnc        []byte // nil: TOTP not enrolled
	TOTPLastStep   int64
	TOTPPendingEnc []byte // an enrolment started but not confirmed
	TOTPPendingNs  int64
	CreatedNs      int64
}

// String keeps the hash and seeds out of accidental prints.
func (u AdminUser) String() string {
	return fmt.Sprintf("AdminUser{id:%d username:%q}", u.ID, u.Username)
}

// GoString is String, for %#v.
func (u AdminUser) GoString() string { return u.String() }

const adminUserCols = `id, username, phc, must_change_password, disabled, locked, failed_count,
next_allowed_ns, totp_enc, totp_last_step, totp_pending_enc, totp_pending_ns, created_ns`

func scanAdminUser(row pgx.Row) (AdminUser, bool, error) {
	var u AdminUser
	err := row.Scan(&u.ID, &u.Username, &u.PHC, &u.MustChangePassword, &u.Disabled, &u.Locked,
		&u.FailedCount, &u.NextAllowedNs, &u.TOTPEnc, &u.TOTPLastStep, &u.TOTPPendingEnc, &u.TOTPPendingNs, &u.CreatedNs)
	if errors.Is(err, pgx.ErrNoRows) {
		return AdminUser{}, false, nil
	}
	if err != nil {
		return AdminUser{}, false, fmt.Errorf("store: get admin user: %w", err)
	}
	return u, true, nil
}

// AdminUserByName returns the user with this name, compared without regard
// to case (the unique index is on lower(username)).
func (s *Store) AdminUserByName(ctx context.Context, name string) (AdminUser, bool, error) {
	return scanAdminUser(s.pool.QueryRow(ctx, `SELECT `+adminUserCols+` FROM admin_user WHERE lower(username) = lower($1)`, name))
}

// AdminUserByID returns the user with this id.
func (s *Store) AdminUserByID(ctx context.Context, id int64) (AdminUser, bool, error) {
	return scanAdminUser(s.pool.QueryRow(ctx, `SELECT `+adminUserCols+` FROM admin_user WHERE id = $1`, id))
}

// CountAdminUsers returns the number of admin accounts.
func (s *Store) CountAdminUsers(ctx context.Context) (int, error) {
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM admin_user`).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count admin users: %w", err)
	}
	return n, nil
}

// bootstrapLockKey names the transaction-scoped advisory lock serialising
// first-admin creation across instances.
const bootstrapLockKey = "ticktrace.admin_bootstrap"

// BootstrapAdminUser creates the first admin, with must_change_password set,
// only if admin_user is empty, and reports whether it did. The emptiness
// check and the insert run in one transaction under an advisory lock, so of
// several instances starting at once exactly one creates an account, even
// when they were given different usernames.
func (s *Store) BootstrapAdminUser(ctx context.Context, username, phc string, nowNs int64) (int64, bool, error) {
	var id int64
	created := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, bootstrapLockKey); err != nil {
			return fmt.Errorf("store: bootstrap lock: %w", err)
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM admin_user`).Scan(&n); err != nil {
			return fmt.Errorf("store: bootstrap count: %w", err)
		}
		if n > 0 {
			return nil
		}
		if err := tx.QueryRow(ctx, `INSERT INTO admin_user (username, phc, must_change_password, created_ns)
VALUES ($1, $2, true, $3) RETURNING id`, username, phc, nowNs).Scan(&id); err != nil {
			return fmt.Errorf("store: bootstrap insert: %w", err)
		}
		created = true
		return nil
	})
	if err != nil {
		return 0, false, err
	}
	return id, created, nil
}

// ErrUserNotFound is returned when the addressed admin user does not exist.
var ErrUserNotFound = errors.New("store: no such admin user")

// FailurePolicy is the per-account login throttle: after the n-th
// consecutive failure the next attempt is allowed BaseDelay*2^(n-1) later,
// at most MaxDelay; at LockAfter consecutive failures the account locks.
type FailurePolicy struct {
	BaseDelay time.Duration
	MaxDelay  time.Duration
	LockAfter int
}

// AuthFailure is the account state after a recorded failure. LockedNow is
// true only for the failure that reached the limit.
type AuthFailure struct {
	Count         int
	NextAllowedNs int64
	Locked        bool
	LockedNow     bool
}

// maxDelayShift bounds the doubling exponent so the shift cannot overflow
// (1 s << 20 is about 12 days, far above any sane cap).
const maxDelayShift = 20

// ClaimAuthAttempt claims one credential attempt (password, TOTP code or
// recovery code) for the user before it is verified, and pre-charges it as
// a failure: failed_count + 1, the next delay, and the lock at the limit.
// It claims only if the account is neither locked nor disabled and its
// delay has passed, all in one statement, so of parallel attempts at most
// one is claimed per delay and none after the lock: the throttle cannot be
// outrun by concurrency. claimed is false otherwise (also for an unknown
// id, which callers use to spend the same statement on refused paths). On
// success the caller calls ResetAuthFailures (or RefundAuthAttempt when the
// login continues with a second factor).
func (s *Store) ClaimAuthAttempt(ctx context.Context, id, nowNs int64, p FailurePolicy) (AuthFailure, bool, error) {
	if p.BaseDelay <= 0 || p.MaxDelay < p.BaseDelay || p.LockAfter < 1 {
		return AuthFailure{}, false, errors.New("store: invalid failure policy")
	}
	var f AuthFailure
	// In SET, failed_count is the value before this update.
	err := s.pool.QueryRow(ctx, `UPDATE admin_user SET
  failed_count = failed_count + 1,
  next_allowed_ns = $2 + LEAST($3::bigint << LEAST(failed_count, $6), $4),
  locked = failed_count + 1 >= $5
WHERE id = $1 AND NOT locked AND NOT disabled AND next_allowed_ns <= $2
RETURNING failed_count, next_allowed_ns, locked`,
		id, nowNs, int64(p.BaseDelay), int64(p.MaxDelay), p.LockAfter, maxDelayShift).Scan(&f.Count, &f.NextAllowedNs, &f.Locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return AuthFailure{}, false, nil
	}
	if err != nil {
		return AuthFailure{}, false, fmt.Errorf("store: claim auth attempt: %w", err)
	}
	// A locked account claims nothing, so a claim that locks is the one
	// that reached the limit.
	f.LockedNow = f.Locked
	return f, true, nil
}

// RefundAuthAttempt takes back the pre-charged failure of the attempt
// claimed as number count with the delay nextAllowedNs (both as
// ClaimAuthAttempt returned them), when it turned out correct but the
// authentication continues (a second factor is pending, or the request
// was refused for another reason than the credential). The delay, already
// over when the attempt was claimed, is cleared, and a lock this attempt
// set is lifted. If the row is no longer exactly as this claim left it
// (another attempt was claimed since, or an operator reset or unlocked
// the account and it was claimed again), nothing changes.
func (s *Store) RefundAuthAttempt(ctx context.Context, id int64, count int, nextAllowedNs int64) error {
	if _, err := s.pool.Exec(ctx, `UPDATE admin_user SET failed_count = failed_count - 1, next_allowed_ns = 0, locked = false
WHERE id = $1 AND failed_count = $2 AND $2 > 0 AND next_allowed_ns = $3`, id, count, nextAllowedNs); err != nil {
		return fmt.Errorf("store: refund auth attempt: %w", err)
	}
	return nil
}

// UnlockClaimedAttempt lifts the lock that the attempt claimed as number
// count set itself, after that attempt turned out to be a complete,
// successful authentication, and clears the counter and delay. It only
// acts while the account is still locked with that very count: a lock an
// earlier attempt set, or any state written since, is left alone.
func (s *Store) UnlockClaimedAttempt(ctx context.Context, id int64, count int) error {
	if _, err := s.pool.Exec(ctx, `UPDATE admin_user SET locked = false, failed_count = 0, next_allowed_ns = 0
WHERE id = $1 AND locked AND failed_count = $2`, id, count); err != nil {
		return fmt.Errorf("store: unlock claimed attempt: %w", err)
	}
	return nil
}

// ResetAuthFailures clears the failure counter and delay after a complete
// successful authentication. It does not clear a lockout.
func (s *Store) ResetAuthFailures(ctx context.Context, id int64) error {
	if _, err := s.pool.Exec(ctx, `UPDATE admin_user SET failed_count = 0, next_allowed_ns = 0
WHERE id = $1 AND (failed_count <> 0 OR next_allowed_ns <> 0)`, id); err != nil {
		return fmt.Errorf("store: reset auth failures: %w", err)
	}
	return nil
}

// UnlockAdminUser clears a lockout, the failure counter and the delay. It
// does not re-enable an account an administrator disabled. ErrUserNotFound
// when the user does not exist.
func (s *Store) UnlockAdminUser(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `UPDATE admin_user SET locked = false, failed_count = 0, next_allowed_ns = 0 WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("store: unlock admin user: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("store: unlock admin user: %w", ErrUserNotFound)
	}
	return nil
}

// AdvanceTOTPStep stores step as the user's last accepted TOTP step if it
// is later than the stored one, and reports whether it did. Being a single
// conditional UPDATE, of concurrent submissions of one code (from any
// number of sessions) exactly one succeeds: this is the replay guard.
func (s *Store) AdvanceTOTPStep(ctx context.Context, id, step int64) (bool, error) {
	tag, err := s.pool.Exec(ctx, `UPDATE admin_user SET totp_last_step = $2 WHERE id = $1 AND totp_last_step < $2`, id, step)
	if err != nil {
		return false, fmt.Errorf("store: advance totp step: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// UpdateAdminPHC replaces the stored hash of an unchanged password (a
// re-hash with current parameters); the must-change flag stays.
func (s *Store) UpdateAdminPHC(ctx context.Context, id int64, phc string) error {
	if _, err := s.pool.Exec(ctx, `UPDATE admin_user SET phc = $2 WHERE id = $1`, id, phc); err != nil {
		return fmt.Errorf("store: update password hash: %w", err)
	}
	return nil
}

// SetAdminPassword stores a new password hash and the must-change flag.
func (s *Store) SetAdminPassword(ctx context.Context, id int64, phc string, mustChange bool) error {
	if _, err := s.pool.Exec(ctx, `UPDATE admin_user SET phc = $2, must_change_password = $3 WHERE id = $1`, id, phc, mustChange); err != nil {
		return fmt.Errorf("store: set password: %w", err)
	}
	return nil
}

// ResetAdminPassword is the operator's reset, in one transaction: a new
// hash, must-change set, lockout, counter and delay cleared, and every
// session of the user deleted (returned: how many). Disabled stays as it
// is. On error nothing changes, so no old session outlives a reset.
func (s *Store) ResetAdminPassword(ctx context.Context, id int64, phc string) (int64, error) {
	var ended int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE admin_user SET phc = $2, must_change_password = true,
locked = false, failed_count = 0, next_allowed_ns = 0 WHERE id = $1`, id, phc)
		if err != nil {
			return fmt.Errorf("store: reset password: %w", err)
		}
		if tag.RowsAffected() != 1 {
			return fmt.Errorf("store: reset password: %w", ErrUserNotFound)
		}
		tag, err = tx.Exec(ctx, `DELETE FROM admin_session WHERE user_id = $1`, id)
		if err != nil {
			return fmt.Errorf("store: reset password: %w", err)
		}
		ended = tag.RowsAffected()
		return nil
	})
	if err != nil {
		return 0, err
	}
	return ended, nil
}

// SetTOTPPending stores the sealed seed of a started enrolment, replacing
// any earlier pending one.
func (s *Store) SetTOTPPending(ctx context.Context, id int64, enc []byte, nowNs int64) error {
	if _, err := s.pool.Exec(ctx, `UPDATE admin_user SET totp_pending_enc = $2, totp_pending_ns = $3 WHERE id = $1`, id, enc, nowNs); err != nil {
		return fmt.Errorf("store: set pending totp: %w", err)
	}
	return nil
}

// EnableTOTP activates TOTP in one transaction: the sealed seed and the
// accepted step are stored, the pending enrolment is cleared and the
// recovery codes are replaced. It succeeds only while the pending blob is
// still pending (compare-and-swap), so a replaced or concurrent enrolment
// cannot activate a stale seed.
func (s *Store) EnableTOTP(ctx context.Context, id int64, pending, enc []byte, step int64, codeHashes [][]byte) (bool, error) {
	for _, h := range codeHashes {
		if len(h) != 32 {
			return false, errBadCodeHash
		}
	}
	ok := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE admin_user SET totp_enc = $3, totp_last_step = $4,
totp_pending_enc = NULL, totp_pending_ns = 0
WHERE id = $1 AND totp_pending_enc = $2 AND totp_enc IS NULL`, id, pending, enc, step)
		if err != nil {
			return fmt.Errorf("store: enable totp: %w", err)
		}
		if tag.RowsAffected() != 1 {
			return nil
		}
		if _, err := tx.Exec(ctx, `DELETE FROM admin_recovery_code WHERE user_id = $1`, id); err != nil {
			return fmt.Errorf("store: enable totp: %w", err)
		}
		for _, h := range codeHashes {
			if _, err := tx.Exec(ctx, `INSERT INTO admin_recovery_code (user_id, sha256) VALUES ($1, $2)`, id, h); err != nil {
				return fmt.Errorf("store: enable totp: %w", err)
			}
		}
		ok = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return ok, nil
}

// RegenerateRecoveryCodes replaces all recovery codes of a user who has
// TOTP enabled with new ones (SHA-256 hashes), in one transaction with the
// user's row locked: the old codes, used or not, stop working the moment
// the new ones exist, and a concurrent TOTP disable cannot leave codes
// behind. It reports false, changing nothing, when the user does not exist
// or has no TOTP.
func (s *Store) RegenerateRecoveryCodes(ctx context.Context, id int64, codeHashes [][]byte) (bool, error) {
	for _, h := range codeHashes {
		if len(h) != 32 {
			return false, errBadCodeHash
		}
	}
	ok := false
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		ok = false
		var enrolled bool
		err := tx.QueryRow(ctx, `SELECT totp_enc IS NOT NULL FROM admin_user WHERE id = $1 FOR UPDATE`, id).Scan(&enrolled)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !enrolled) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("store: regenerate recovery codes: %w", err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM admin_recovery_code WHERE user_id = $1`, id); err != nil {
			return fmt.Errorf("store: regenerate recovery codes: %w", err)
		}
		for _, h := range codeHashes {
			if _, err := tx.Exec(ctx, `INSERT INTO admin_recovery_code (user_id, sha256) VALUES ($1, $2)`, id, h); err != nil {
				return fmt.Errorf("store: regenerate recovery codes: %w", err)
			}
		}
		ok = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return ok, nil
}

// DisableTOTP removes the seed, any pending enrolment and the recovery
// codes in one transaction.
func (s *Store) DisableTOTP(ctx context.Context, id int64) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE admin_user SET totp_enc = NULL, totp_pending_enc = NULL, totp_pending_ns = 0 WHERE id = $1`, id); err != nil {
			return fmt.Errorf("store: disable totp: %w", err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM admin_recovery_code WHERE user_id = $1`, id); err != nil {
			return fmt.Errorf("store: disable totp: %w", err)
		}
		return nil
	})
}

// ResetAdminTOTP removes the seed, any pending enrolment and the recovery
// codes of a user and deletes the user's sessions, in one transaction
// (`ticktrace admin reset-2fa`). It returns the number of sessions ended,
// or ErrUserNotFound.
func (s *Store) ResetAdminTOTP(ctx context.Context, id int64) (int64, error) {
	var ended int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE admin_user SET totp_enc = NULL, totp_pending_enc = NULL, totp_pending_ns = 0 WHERE id = $1`, id)
		if err != nil {
			return fmt.Errorf("store: reset totp: %w", err)
		}
		if tag.RowsAffected() != 1 {
			return fmt.Errorf("store: reset totp: %w", ErrUserNotFound)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM admin_recovery_code WHERE user_id = $1`, id); err != nil {
			return fmt.Errorf("store: reset totp: %w", err)
		}
		tag, err = tx.Exec(ctx, `DELETE FROM admin_session WHERE user_id = $1`, id)
		if err != nil {
			return fmt.Errorf("store: reset totp: %w", err)
		}
		ended = tag.RowsAffected()
		return nil
	})
	if err != nil {
		return 0, err
	}
	return ended, nil
}

// AuditRow is one audit_log entry. ActorID 0 means none (an unknown or
// anonymous actor, the CLI, the bootstrap); an invalid IP is stored as
// NULL. Diff must already be redacted (auth.AuditDiff).
type AuditRow struct {
	TimeNs    int64
	ActorID   int64
	ActorName string
	IP        netip.Addr
	UA        string
	Action    string
	Object    string
	// Result is "success" or "failure", or "requested" for the entry an
	// admin mutation writes before it changes anything.
	Result string
	Reason string
	Diff   map[string]any
	// RequestID links the entries of one request; "" if it has only one.
	RequestID string
}

// InsertAudit appends an audit entry.
func (s *Store) InsertAudit(ctx context.Context, r AuditRow) error {
	var ip any
	if r.IP.IsValid() {
		ip = r.IP.String()
	}
	var diff any
	if r.Diff != nil {
		b, err := json.Marshal(r.Diff)
		if err != nil {
			return errors.New("store: audit diff is not JSON-encodable")
		}
		diff = b
	}
	if _, err := s.pool.Exec(ctx, `INSERT INTO audit_log (t, t_ns, actor_id, actor_name, ip, ua, action, object, result, reason, diff, request_id)
VALUES ($11, $1, $2, $3, $4::inet, $5, $6, $7, $8, $9, $10::jsonb, $12)`,
		r.TimeNs, userArg(r.ActorID), r.ActorName, ip, r.UA, r.Action, r.Object, r.Result, r.Reason, diff, time.Unix(0, r.TimeNs).UTC(), r.RequestID); err != nil {
		return fmt.Errorf("store: insert audit: %w", err)
	}
	return nil
}
