package adminsvc

import (
	"context"
	"errors"
	"time"

	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/auth"
	"sixtopia.net/ticktrace/internal/store"
)

// UserStore is the repository subset the users service uses. The summary
// methods never read a hash or seed. ResetAdminPassword is the operator
// reset the CLI uses too: a new hash with must-change set, the lockout
// cleared and every session of the account deleted, in one transaction;
// it returns the number of sessions ended, and store.ErrUserNotFound for
// an unknown id.
type UserStore interface {
	ListAdminUserSummaries(ctx context.Context) ([]store.AdminUserSummary, error)
	AdminUserSummaryByID(ctx context.Context, id int64) (store.AdminUserSummary, bool, error)
	CreateAdminUser(ctx context.Context, username, phc string, mustChange bool, nowNs int64) (int64, error)
	SetAdminUserDisabled(ctx context.Context, id int64, disabled bool) error
	DeleteAdminUser(ctx context.Context, id int64) error
	ResetAdminPassword(ctx context.Context, id int64, phc string) (int64, error)
	// UnlockAdminUser clears a lockout, the failure counter and the delay;
	// store.ErrUserNotFound for an unknown id.
	UnlockAdminUser(ctx context.Context, id int64) error
}

// SessionTerminator ends every session of a user (*auth.Sessions).
type SessionTerminator interface {
	DestroyUser(ctx context.Context, userID int64) (int64, error)
}

// PasswordHasher hashes a password to a PHC string (*auth.Hasher).
type PasswordHasher interface {
	Hash(ctx context.Context, password string) (string, error)
}

// Users manages admin accounts.
type Users struct {
	st        UserStore
	sessions  SessionTerminator
	hasher    PasswordHasher
	siteTitle func(context.Context) string // a password context word
	now       func() time.Time
}

// NewUsers returns the users service. siteTitle returns the dashboard's
// site title, which the password policy rejects as a dominant word.
func NewUsers(st UserStore, sessions SessionTerminator, hasher PasswordHasher, siteTitle func(context.Context) string) *Users {
	if siteTitle == nil {
		siteTitle = func(context.Context) string { return "" }
	}
	return &Users{st: st, sessions: sessions, hasher: hasher, siteTitle: siteTitle, now: time.Now}
}

// UserView is an account as the admin API shows it: no password hash, no
// TOTP seed or recovery codes; of the throttling state only whether the
// account is locked.
type UserView struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
	Disabled bool   `json:"disabled"`
	// Locked: the login throttle locked the account after too many
	// consecutive failed logins. It cannot log in until it is unlocked
	// (Users.Unlock, or an administrator setting a new password).
	Locked             bool   `json:"locked"`
	MustChangePassword bool   `json:"must_change_password"`
	TOTPEnabled        bool   `json:"totp_enabled"`
	CreatedAt          string `json:"created_at"`
	// Notice tells the administrator what the change just made did not do
	// (NoticeStillLocked); "" otherwise.
	Notice string `json:"notice,omitempty"`
}

// NoticeStillLocked is the notice of Enable for an account that is locked:
// enabling does not unlock.
const NoticeStillLocked = "the account is enabled but still locked after too many failed logins; unlock it to let the user log in"

func userView(u store.AdminUserSummary) UserView {
	return UserView{ID: u.ID, Username: u.Username, Disabled: u.Disabled, Locked: u.Locked,
		MustChangePassword: u.MustChangePassword, TOTPEnabled: u.TOTPEnabled, CreatedAt: timeString(u.CreatedNs)}
}

func (v UserView) audit() map[string]any {
	// "must_change", not "must_change_password": a key with "password" in
	// its name is redacted by auth.AuditDiff, and this flag is no secret.
	return map[string]any{"username": v.Username, "disabled": v.Disabled, "locked": v.Locked, "must_change": v.MustChangePassword}
}

// List returns every account ordered by id.
func (u *Users) List(ctx context.Context) ([]UserView, error) {
	all, err := u.st.ListAdminUserSummaries(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]UserView, 0, len(all))
	for _, x := range all {
		out = append(out, userView(x))
	}
	return out, nil
}

func (u *Users) get(ctx context.Context, id int64) (UserView, error) {
	x, ok, err := u.st.AdminUserSummaryByID(ctx, id)
	if err != nil {
		return UserView{}, err
	}
	if !ok {
		return UserView{}, ErrNotFound
	}
	return userView(x), nil
}

// checkPassword applies the password policy (NIST SP 800-63B-4; the
// username and site title are context words) without hashing.
func (u *Users) checkPassword(ctx context.Context, username string, pw Secret) (string, error) {
	v, ok := pw.Value()
	if !ok {
		return "", adminval.Invalid("password", "is required")
	}
	if err := auth.CheckPassword(v, auth.PolicyContext{Username: username, SiteTitle: u.siteTitle(ctx)}); err != nil {
		var pe *auth.PolicyError
		if errors.As(err, &pe) {
			return "", adminval.Invalid("password", "%s", pe.Reason())
		}
		return "", err
	}
	return v, nil
}

// hash checks the password policy and hashes the password.
func (u *Users) hash(ctx context.Context, username string, pw Secret) (string, error) {
	v, err := u.checkPassword(ctx, username, pw)
	if err != nil {
		return "", err
	}
	return u.hasher.Hash(ctx, v) // Hash normalises (NFC) as CheckPassword did
}

// CheckCreate reports what Create would refuse about its input (username
// format, password policy) without creating or hashing anything. The HTTP
// layer runs it before it consumes the acting admin's TOTP code, so a
// mistyped form does not cost a code. It reveals nothing that is not
// public: the rules, not any stored state (a taken name is only found by
// Create itself).
func (u *Users) CheckCreate(ctx context.Context, username string, password Secret) error {
	name, nameErr := adminval.Username(username)
	_, pwErr := u.checkPassword(ctx, name, password)
	return adminval.Join(nameErr, pwErr)
}

// CheckSetPassword is CheckCreate for SetPassword: ErrSelf, ErrNotFound, or
// the password policy for that account.
func (u *Users) CheckSetPassword(ctx context.Context, actorID, id int64, password Secret) error {
	if actorID == id {
		return ErrSelf
	}
	target, err := u.get(ctx, id)
	if err != nil {
		return err
	}
	_, err = u.checkPassword(ctx, target.Username, password)
	return err
}

// passwordAudit marks a password change for the diff: the value never
// appears, the diff shows auth.RedactedValue.
func passwordAudit(m map[string]any, set bool) map[string]any {
	if set {
		m["password"] = credReplaced
	} else {
		m["password"] = CredSet
	}
	return m
}

// Create adds an account with an initial password set by an admin; the
// user must change it at first login.
func (u *Users) Create(ctx context.Context, actorID int64, username string, password Secret) (UserView, Change, error) {
	name, nameErr := adminval.Username(username)
	phc, err := u.hash(ctx, name, password)
	// Both fields are reported together.
	if err := adminval.Join(nameErr, err); err != nil {
		return UserView{}, Change{}, err
	}
	id, err := u.st.CreateAdminUser(ctx, name, phc, true, u.now().UnixNano())
	if errors.Is(err, store.ErrUserExists) {
		return UserView{}, Change{}, &ConflictError{Msg: "an admin user with this name already exists"}
	}
	if err != nil {
		return UserView{}, Change{}, err
	}
	v, err := u.get(ctx, id)
	if err != nil {
		return UserView{}, Change{}, err
	}
	return v, Change{Before: map[string]any{}, After: passwordAudit(v.audit(), true)}, nil
}

func lastAdmin(err error) error {
	if errors.Is(err, store.ErrLastAdmin) {
		return ErrLastAdmin
	}
	return notFound(err)
}

// Disable disables account id and ends all of its sessions. An admin cannot
// disable their own account (ErrSelf) or the last enabled and unlocked one
// (ErrLastAdmin; an account locked by the login throttle does not count as
// a remaining admin, `ticktrace admin unlock <user>` recovers it). When ending the sessions fails the account stays
// disabled and the error is returned; a disabled account's sessions are
// refused at every request anyway.
func (u *Users) Disable(ctx context.Context, actorID, id int64) (UserView, Change, error) {
	if actorID == id {
		return UserView{}, Change{}, ErrSelf
	}
	before, err := u.get(ctx, id)
	if err != nil {
		return UserView{}, Change{}, err
	}
	if err := u.st.SetAdminUserDisabled(ctx, id, true); err != nil {
		return UserView{}, Change{}, lastAdmin(err)
	}
	after, err := u.get(ctx, id)
	if err != nil {
		return UserView{}, Change{}, err
	}
	ch := Change{Before: before.audit(), After: after.audit()}
	if _, err := u.sessions.DestroyUser(ctx, id); err != nil {
		return after, ch, wrapf(err, "adminsvc: account disabled, but ending its sessions failed")
	}
	return after, ch, nil
}

// Enable re-enables account id. It does not lift a lock of the login
// throttle: for a locked account the view's Notice says that it still
// cannot log in and points to Unlock.
func (u *Users) Enable(ctx context.Context, actorID, id int64) (UserView, Change, error) {
	before, err := u.get(ctx, id)
	if err != nil {
		return UserView{}, Change{}, err
	}
	if err := u.st.SetAdminUserDisabled(ctx, id, false); err != nil {
		return UserView{}, Change{}, notFound(err)
	}
	after, err := u.get(ctx, id)
	if err != nil {
		return UserView{}, Change{}, err
	}
	ch := Change{Before: before.audit(), After: after.audit()}
	if after.Locked {
		after.Notice = NoticeStillLocked
	}
	return after, ch, nil
}

// Unlock lifts the lock the login throttle put on account id and clears
// its failure counter and delay. It does not enable a disabled account
// (Enable does), as Enable does not unlock: the two states have different
// causes, and each is lifted by its own, separately audited action.
func (u *Users) Unlock(ctx context.Context, actorID, id int64) (UserView, Change, error) {
	before, err := u.get(ctx, id)
	if err != nil {
		return UserView{}, Change{}, err
	}
	if err := u.st.UnlockAdminUser(ctx, id); err != nil {
		if errors.Is(err, store.ErrUserNotFound) {
			return UserView{}, Change{}, ErrNotFound
		}
		return UserView{}, Change{}, err
	}
	after, err := u.get(ctx, id)
	if err != nil {
		return UserView{}, Change{}, err
	}
	return after, Change{Before: before.audit(), After: after.audit()}, nil
}

// Delete removes account id (its sessions go with it). Not one's own
// account (ErrSelf), not the last enabled admin (ErrLastAdmin).
func (u *Users) Delete(ctx context.Context, actorID, id int64) (Change, error) {
	if actorID == id {
		return Change{}, ErrSelf
	}
	before, err := u.get(ctx, id)
	if err != nil {
		return Change{}, err
	}
	if err := u.st.DeleteAdminUser(ctx, id); err != nil {
		return Change{}, lastAdmin(err)
	}
	return Change{Before: before.audit(), After: map[string]any{}}, nil
}

// SetPassword sets a new password for account id chosen by an admin: the
// user must change it at the next login, a lockout is cleared and every
// session of the account ends, all in the store's one transaction
// (store.ResetAdminPassword), so there is no moment in which the old
// sessions outlive the old password. An admin changes their own password
// through change-password, which checks the current one; here it
// is ErrSelf.
func (u *Users) SetPassword(ctx context.Context, actorID, id int64, password Secret) (UserView, Change, error) {
	if actorID == id {
		return UserView{}, Change{}, ErrSelf
	}
	before, err := u.get(ctx, id)
	if err != nil {
		return UserView{}, Change{}, err
	}
	phc, err := u.hash(ctx, before.Username, password)
	if err != nil {
		return UserView{}, Change{}, err
	}
	if _, err := u.st.ResetAdminPassword(ctx, id, phc); err != nil {
		if errors.Is(err, store.ErrUserNotFound) {
			return UserView{}, Change{}, ErrNotFound
		}
		return UserView{}, Change{}, err
	}
	after, err := u.get(ctx, id)
	if err != nil {
		return UserView{}, Change{}, err
	}
	return after, Change{Before: passwordAudit(before.audit(), false), After: passwordAudit(after.audit(), true)}, nil
}
