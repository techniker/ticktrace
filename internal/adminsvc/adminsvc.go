// Package adminsvc is the domain layer of the admin API:
// servers and their SNMP block, "test now", comparison mode, dashboard
// settings, links and texts, retention, users, the audit log and
// measurement health. The HTTP handlers (internal/admin) call these
// services; they own authentication, CSRF, sessions and writing the audit
// rows.
//
// Every mutation returns a Change whose Diff is the audit_log diff, with
// secrets already reduced to auth.RedactedValue. Views never contain a
// secret: SNMP credentials are write-only and shown as "set"/"not set",
// user views carry no password hash or TOTP data.
//
// Errors: *adminval.Error for invalid input (HTTP 400), ErrNotFound (404),
// ErrConflict and its *ConflictError details (409), ErrConfirmRequired
// (a retention change that deletes data needs confirm), ErrBusy (a test of
// the same server is running), ErrSelf (an admin acting on their own
// account where that is not allowed). Anything else is internal.
package adminsvc

import (
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"sixtopia.net/ticktrace/internal/auth"
)

var (
	// ErrNotFound is returned when the addressed object does not exist.
	ErrNotFound = errors.New("adminsvc: not found")
	// ErrConflict is returned when a change clashes with existing state.
	ErrConflict = errors.New("adminsvc: conflict")
	// ErrLastAdmin is the conflict of disabling or deleting the last admin
	// who can log in: enabled and not locked (errors.Is ErrConflict too).
	ErrLastAdmin = &ConflictError{Msg: "the last enabled and unlocked admin user cannot be disabled or deleted"}
	// ErrConfirmRequired is returned when a retention change would delete
	// data and was not confirmed; the preview comes with it.
	ErrConfirmRequired = errors.New("adminsvc: this change deletes data and needs confirmation")
	// ErrBusy is returned when a test of the same server is already running.
	ErrBusy = errors.New("adminsvc: a test of this server is already running")
	// ErrCooldown is what a *CooldownError matches with errors.Is.
	ErrCooldown = errors.New("adminsvc: this server was tested a moment ago")
	// ErrSelf is returned when an admin disables, deletes or resets the
	// password of their own account (the own password is changed through
	// change-password, which checks the current one).
	ErrSelf = errors.New("adminsvc: not allowed on your own account")
	// ErrNoSecretKey is returned when SNMP credentials are written without
	// a configured secret key.
	ErrNoSecretKey = errors.New("adminsvc: no secret key configured for SNMP credentials")
)

// ConflictError explains a conflict; errors.Is(err, ErrConflict) holds.
type ConflictError struct{ Msg string }

func (e *ConflictError) Error() string        { return e.Msg }
func (e *ConflictError) Is(target error) bool { return target == ErrConflict }

// CooldownError is returned when a server is tested again before its
// cooldown is over; RetryAfter is the time left.
type CooldownError struct{ RetryAfter time.Duration }

func (e *CooldownError) Error() string        { return ErrCooldown.Error() }
func (e *CooldownError) Is(target error) bool { return target == ErrCooldown }

// notFound maps the store's "no such row" to ErrNotFound.
func notFound(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// Change is the before and after state of one mutation, as plain maps for
// the audit diff. Secret fields hold only markers ("set", "not set",
// "replaced"), never values.
type Change struct {
	Before map[string]any `json:"before"`
	After  map[string]any `json:"after"`
}

// SecretPaths are the audit fields that are always redacted, in addition to
// auth.AuditDiff's name rules.
var SecretPaths = []string{"snmp.community", "snmp.v3_auth_pass", "snmp.v3_priv_pass", "api.password", "password"}

// Diff returns the audit_log diff of the change (see auth.AuditDiff).
func (c Change) Diff() (map[string]any, error) {
	return auth.AuditDiff(c.Before, c.After, SecretPaths...)
}

// Credential state markers in views and audit maps.
const (
	CredSet      = "set"
	CredNotSet   = "not set"
	credReplaced = "replaced" // audit only: a new value was written
)

func credState(b []byte) string {
	if len(b) > 0 {
		return CredSet
	}
	return CredNotSet
}

// timeString formats Unix nanoseconds as RFC 3339 (UTC); "" for 0. JSON
// timestamps are strings throughout the API.
func timeString(ns int64) string {
	if ns == 0 {
		return ""
	}
	return time.Unix(0, ns).UTC().Format(time.RFC3339Nano)
}

func wrapf(err error, format string, args ...any) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf(format+": %w", append(args, err)...)
}
