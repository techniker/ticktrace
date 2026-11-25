package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"sixtopia.net/ticktrace/internal/admin"
	"sixtopia.net/ticktrace/internal/auth"
	"sixtopia.net/ticktrace/internal/dashcfg"
	"sixtopia.net/ticktrace/internal/store"
)

// AdminStore is the subset of the repository the admin command uses.
type AdminStore interface {
	AdminUserByName(ctx context.Context, name string) (store.AdminUser, bool, error)
	// ResetAdminPassword sets the hash and must-change, clears the lockout
	// and deletes the user's sessions in one transaction.
	ResetAdminPassword(ctx context.Context, id int64, phc string) (int64, error)
	UnlockAdminUser(ctx context.Context, id int64) error
	// ResetAdminTOTP removes the TOTP seed, any pending enrolment and the
	// recovery codes and deletes the user's sessions in one transaction.
	ResetAdminTOTP(ctx context.Context, id int64) (int64, error)
	InsertAudit(ctx context.Context, r store.AuditRow) error
	Setting(ctx context.Context, key string) (string, bool, error)
}

// AdminDeps are the admin command's dependencies.
type AdminDeps struct {
	Store  AdminStore
	Hasher *auth.Hasher
	Now    func() time.Time
	Log    admin.Logger // the audit events' structured log lines
}

// cliActor is the audit actor of operator commands.
const cliActor = "cli"

const adminUsage = `usage: ticktrace admin reset-password <user>   (new password on stdin, one line)
       ticktrace admin unlock <user>
       ticktrace admin reset-2fa <user>`

// RunAdmin executes `ticktrace admin <args...>`:
//
//   - reset-password <user> reads the new password as one line from stdin
//     (pipe it in, e.g. from a secrets file; it is echoed on a terminal),
//     applies the password policy, stores it with must-change set, clears
//     the lockout, failure counter and delay, and ends the user's sessions;
//   - unlock <user> clears a lockout by consecutive failures, the failure
//     counter and the delay. An account an administrator disabled stays
//     disabled (the lockout is a separate flag);
//   - reset-2fa <user> removes two-factor authentication: the TOTP seed,
//     any pending enrolment and the recovery codes, and ends the user's
//     sessions. The next login asks for the password only.
//
// All are audited with the actor "cli".
func RunAdmin(ctx context.Context, d AdminDeps, args []string, in io.Reader, out io.Writer) error {
	if len(args) != 2 || (args[0] != "reset-password" && args[0] != "unlock" && args[0] != "reset-2fa") {
		return errors.New(adminUsage)
	}
	u, found, err := d.Store.AdminUserByName(ctx, args[1])
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("no such user %q", args[1])
	}
	switch args[0] {
	case "reset-password":
		return resetPassword(ctx, d, u, in, out)
	case "reset-2fa":
		return reset2FA(ctx, d, u, out)
	default:
		return unlock(ctx, d, u, out)
	}
}

// ReadPasswordLine reads one line of at most auth.MaxPasswordBytes bytes
// (plus the line end, which is removed) from r. Errors never contain the
// input.
func ReadPasswordLine(r io.Reader) (string, error) {
	br := bufio.NewReaderSize(r, auth.MaxPasswordBytes+2)
	line, err := br.ReadSlice('\n')
	switch {
	case errors.Is(err, bufio.ErrBufferFull):
		return "", auth.ErrPasswordTooLong
	case err != nil && !errors.Is(err, io.EOF):
		return "", fmt.Errorf("read password: %w", err)
	}
	s := strings.TrimSuffix(strings.TrimSuffix(string(line), "\n"), "\r")
	if s == "" {
		return "", errors.New("no password given on stdin")
	}
	return s, nil
}

func siteTitle(ctx context.Context, st AdminStore) string {
	if v, ok, err := st.Setting(ctx, dashcfg.KeySiteTitle); err == nil && ok && v != "" {
		return v
	}
	return dashcfg.Defaults[dashcfg.KeySiteTitle]
}

func audit(ctx context.Context, d AdminDeps, u store.AdminUser, action string, diff map[string]any, reason string) error {
	return admin.WriteAudit(ctx, d.Store, d.Log, store.AuditRow{
		TimeNs: d.Now().UnixNano(), ActorName: cliActor, Action: action, Object: admin.UserObject(u.Username),
		Result: "success", Reason: reason, Diff: diff,
	})
}

func resetPassword(ctx context.Context, d AdminDeps, u store.AdminUser, in io.Reader, out io.Writer) error {
	pw, err := ReadPasswordLine(in)
	if err != nil {
		return err
	}
	if err := auth.CheckPassword(pw, auth.PolicyContext{Username: u.Username, SiteTitle: siteTitle(ctx, d.Store)}); err != nil {
		return err // a *PolicyError: the reason, never the password
	}
	phc, err := d.Hasher.Hash(ctx, pw)
	if err != nil {
		return err
	}
	diff, err := auth.AuditDiff(
		map[string]any{"phc": u.PHC, "must_change": u.MustChangePassword, "locked": u.Locked, "failed_count": u.FailedCount},
		map[string]any{"phc": phc, "must_change": true, "locked": false, "failed_count": 0})
	if err != nil {
		return err
	}
	// Audit first: no reset without an audit entry.
	if err := audit(ctx, d, u, admin.ActionCLIResetPassword, diff, ""); err != nil {
		return fmt.Errorf("audit: %w", err)
	}
	n, err := d.Store.ResetAdminPassword(ctx, u.ID, phc)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "password of %q reset: it must be changed at the next login; lockout cleared; %d session(s) ended\n", u.Username, n)
	if u.Disabled {
		fmt.Fprintln(out, "note: the account is disabled by an administrator and stays disabled")
	}
	return nil
}

func unlock(ctx context.Context, d AdminDeps, u store.AdminUser, out io.Writer) error {
	diff, err := auth.AuditDiff(
		map[string]any{"locked": u.Locked, "failed_count": u.FailedCount, "next_allowed_ns": u.NextAllowedNs},
		map[string]any{"locked": false, "failed_count": 0, "next_allowed_ns": 0})
	if err != nil {
		return err
	}
	if err := audit(ctx, d, u, admin.ActionCLIUnlock, diff, ""); err != nil {
		return fmt.Errorf("audit: %w", err)
	}
	if err := d.Store.UnlockAdminUser(ctx, u.ID); err != nil {
		return err
	}
	switch {
	case u.Locked:
		fmt.Fprintf(out, "unlocked %q: lockout, failure counter and delay cleared\n", u.Username)
	default:
		fmt.Fprintf(out, "%q was not locked: failure counter and delay cleared\n", u.Username)
	}
	if u.Disabled {
		fmt.Fprintln(out, "note: the account is disabled by an administrator and stays disabled; unlock does not re-enable it")
	}
	return nil
}

func reset2FA(ctx context.Context, d AdminDeps, u store.AdminUser, out io.Writer) error {
	enrolled := u.TOTPEnc != nil
	diff, err := auth.AuditDiff(map[string]any{"two_factor": enrolled}, map[string]any{"two_factor": false})
	if err != nil {
		return err
	}
	if err := audit(ctx, d, u, admin.ActionCLIReset2FA, diff, ""); err != nil {
		return fmt.Errorf("audit: %w", err)
	}
	n, err := d.Store.ResetAdminTOTP(ctx, u.ID)
	if err != nil {
		return err
	}
	if enrolled {
		fmt.Fprintf(out, "two-factor authentication of %q removed: TOTP secret and recovery codes deleted; %d session(s) ended\n", u.Username, n)
	} else {
		fmt.Fprintf(out, "%q had no two-factor authentication: pending enrolment and recovery codes cleared; %d session(s) ended\n", u.Username, n)
	}
	if u.Disabled {
		fmt.Fprintln(out, "note: the account is disabled by an administrator and stays disabled")
	}
	return nil
}
