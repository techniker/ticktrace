package admin

import (
	"context"
	"net/http"
	"net/netip"
	"strings"
	"unicode"

	"sixtopia.net/ticktrace/internal/store"
)

// Audit actions of the authentication flow. Reasons are fixed strings from
// this package; no password, code, seed, token or unknown username ever
// reaches a reason, object or diff.
const (
	actLogin          = "login"          // password step
	actLoginTOTP      = "login.totp"     // TOTP step
	actLoginRecovery  = "login.recovery" // recovery-code step
	actLockout        = "lockout"        // the failure that locked an account
	actLogout         = "logout"
	actLogoutOthers   = "logout_others"
	actPasswordChange = "password.change"
	actTOTPEnrolStart = "totp.enrol_start"
	actTOTPEnable     = "totp.enable"
	actTOTPDisable    = "totp.disable"
	actCSRFReject     = "csrf_reject"
	actRateLimited    = "rate_limited"
	actRecoveryRegen  = "recovery_codes.regenerate"

	resSuccess = "success"
	resFailure = "failure"
	// resRequested marks the row written before an admin mutation runs:
	// neither outcome is known yet.
	resRequested = "requested"
)

// ActionBootstrap, ActionCLIResetPassword, ActionCLIUnlock and
// ActionCLIReset2FA are written by the bootstrap in cmd/ticktrace and by
// the CLI.
const (
	ActionBootstrap        = "bootstrap"
	ActionCLIResetPassword = "cli.reset_password"
	ActionCLIUnlock        = "cli.unlock"
	ActionCLIReset2FA      = "cli.reset_2fa"
)

// maxUA bounds the stored user agent.
const maxUA = 256

// CleanUA returns the user agent fit for the audit log: valid UTF-8,
// control characters removed, at most maxUA bytes.
func CleanUA(ua string) string {
	ua = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.ToValidUTF8(ua, ""))
	if len(ua) > maxUA {
		ua = strings.ToValidUTF8(ua[:maxUA], "")
	}
	return ua
}

type event struct {
	actorID   int64
	actorName string
	action    string
	object    string
	result    string
	reason    string
	diff      map[string]any
	requestID string // links the two rows of one mutation
}

// maxAuditObject bounds an audit object in bytes. Some objects are built
// from the request path, which anyone can make arbitrarily long.
const maxAuditObject = 256 // including the ellipsis a clipped object ends in

// UserObject names an account as an audit object.
func UserObject(name string) string { return "user:" + name }

// audit writes the structured log line and then the audit_log row. The log
// line comes first, so the event is recorded even when the database write
// fails; the error is returned so state-changing callers can refuse to
// proceed without an audit entry.
func (h *Handler) audit(ctx context.Context, r *http.Request, ev event) error {
	ip := clientIPFrom(ctx)
	ua := CleanUA(r.UserAgent())
	ev.object = clip(ev.object, maxAuditObject-len("…"))
	return WriteAudit(ctx, h.st, h.log, store.AuditRow{
		TimeNs: h.now().UnixNano(), ActorID: ev.actorID, ActorName: ev.actorName, IP: ip, UA: ua,
		Action: ev.action, Object: ev.object, Result: ev.result, Reason: ev.reason, Diff: ev.diff, RequestID: ev.requestID,
	})
}

// AuditWriter is the audit_log persistence (implemented by *store.Store).
type AuditWriter interface {
	InsertAudit(ctx context.Context, r store.AuditRow) error
}

// Logger is the structured logger WriteAudit uses (*slog.Logger).
type Logger interface {
	Info(msg string, args ...any)
	Error(msg string, args ...any)
}

// WriteAudit logs an audit event as a structured line and appends it to
// audit_log, returning the database error. The bootstrap and the CLI use
// it too, so every audit entry has the same shape.
func WriteAudit(ctx context.Context, st AuditWriter, log Logger, row store.AuditRow) error {
	ip := ""
	if row.IP.IsValid() && row.IP != (netip.Addr{}) {
		ip = row.IP.String()
	}
	log.Info("audit", "action", row.Action, "result", row.Result, "reason", row.Reason, "request_id", row.RequestID,
		"actor_id", row.ActorID, "actor", row.ActorName, "object", row.Object, "ip", ip, "ua", row.UA)
	if err := st.InsertAudit(ctx, row); err != nil {
		log.Error("audit: write failed", "action", row.Action, "err", err)
		return err
	}
	return nil
}
