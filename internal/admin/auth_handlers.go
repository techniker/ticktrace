package admin

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"sixtopia.net/ticktrace/internal/auth"
	"sixtopia.net/ticktrace/internal/dashcfg"
	"sixtopia.net/ticktrace/internal/store"
)

// Authentication endpoints (all JSON; every POST passes the CSRF layers,
// login and the TOTP/recovery steps with the pre-session's token):
//
//	GET  /api/admin/csrf                  the CSRF token of the current session; without
//	                                      one, a new anonymous pre-session (5 min)
//	POST /api/admin/login                 {username, password}
//	POST /api/admin/login/totp            {code}       (pre-session with a user)
//	POST /api/admin/login/recovery        {code}       (pre-session with a user)
//	POST /api/admin/logout
//	POST /api/admin/change-password       {current_password, new_password}
//	GET  /api/admin/me
//	POST /api/admin/totp/enrol/start      {password}
//	POST /api/admin/totp/enrol/confirm    {password, code}
//	POST /api/admin/totp/disable          {password, code}
//	POST /api/admin/sessions/logout-others
//	POST /api/admin/recovery-codes/regenerate  {password, code}
//
// Every credential failure, whatever the cause (unknown user, wrong
// password or code, disabled, locked or throttled account), is the same
// 401 {"error":"invalid credentials"}, and costs one argon2id computation
// at the current parameters on the password paths; the audit log records
// the real reason.

// errInvalid is the single response body of every credential failure.
const errInvalid = "invalid credentials"

// TOTPIssuer is the issuer of the enrolment URI.
const TOTPIssuer = "TickTrace"

// enrolTimeout bounds the time between starting and confirming a TOTP
// enrolment.
const enrolTimeout = 10 * time.Minute

func (h *Handler) failInvalid(w http.ResponseWriter) {
	writeJSON(w, http.StatusUnauthorized, map[string]string{"error": errInvalid, "code": "invalid_credentials"})
}

// allowAuth applies the per-client limit for credential checks. The first
// denial of an episode is audited, later ones are not (so a flood cannot
// fill the audit log).
func (h *Handler) allowAuth(w http.ResponseWriter, r *http.Request) bool {
	return h.allow(w, r, h.authLim, "credential attempts")
}

func (h *Handler) allow(w http.ResponseWriter, r *http.Request, l *auth.RateLimiter, what string) bool {
	ok, first, retry := l.Allow(clientIPFrom(r.Context()), h.now())
	if ok {
		return true
	}
	if first {
		_ = h.audit(r.Context(), r, event{action: actRateLimited, result: resFailure, reason: "per-client limit on " + what, object: r.URL.Path})
	}
	secs := int64((retry + time.Second - 1) / time.Second)
	w.Header().Set("Retry-After", strconv.FormatInt(max(secs, 1), 10))
	writeErr(w, http.StatusTooManyRequests, "too many requests")
	return false
}

// refusedReason says why an attempt on u could not be claimed, from the
// row read before the claim; when that row still looked usable, a
// concurrent attempt claimed the slot first.
func (h *Handler) refusedReason(u store.AdminUser) string {
	switch {
	case u.Disabled:
		return "account disabled"
	case u.Locked:
		return "account locked"
	case h.now().UnixNano() < u.NextAllowedNs:
		return "throttled"
	}
	return "throttled (concurrent attempt)"
}

// attempt is a claimed credential attempt: store.ClaimAuthAttempt has
// already charged it as a failure before anything is verified, so parallel
// attempts cannot outrun the delay or the lock. Exactly one of fail and
// succeed settles it; otherwise release takes the charge back (the
// credential turned out correct but the authentication continues, or
// nothing was decided: an unusable stored hash, an internal error).
type attempt struct {
	h       *Handler
	u       store.AdminUser
	f       store.AuthFailure
	settled bool
}

// claim claims one attempt on u. When the account is locked, disabled or
// inside its delay (or another attempt holds the slot) it answers the
// request itself, with the same 401 as every credential failure, after one
// dummy hash when dummyPassword is set (so a refused password attempt
// costs what a real check costs), verifying and counting nothing: an
// attempt during the delay must not lengthen it (that would let anyone
// lock an account in seconds), and a locked account gives no password
// oracle.
func (h *Handler) claim(w http.ResponseWriter, r *http.Request, u store.AdminUser, action string, dummy bool, dummyPassword string) (*attempt, bool) {
	ctx := r.Context()
	f, ok, err := h.st.ClaimAuthAttempt(ctx, u.ID, h.now().UnixNano(), Throttle)
	if err != nil {
		h.internal(w, "claim auth attempt", err)
		return nil, false
	}
	if !ok {
		if dummy {
			_ = h.hasher.DummyVerify(ctx, dummyPassword)
		}
		_ = h.audit(ctx, r, event{actorID: u.ID, actorName: u.Username, action: action, object: UserObject(u.Username), result: resFailure, reason: h.refusedReason(u)})
		h.failInvalid(w)
		return nil, false
	}
	return &attempt{h: h, u: u, f: f}, true
}

// claimNobody spends the claim statement for an unknown user (no row
// matches id 0), so the unknown-user path issues the same queries as a
// known one.
func (h *Handler) claimNobody(ctx context.Context) {
	if _, _, err := h.st.ClaimAuthAttempt(ctx, 0, h.now().UnixNano(), Throttle); err != nil {
		h.log.Error("admin: claim auth attempt", "err", err)
	}
}

// fail keeps the charged failure and audits it, plus the lockout when this
// attempt reached the limit.
func (a *attempt) fail(ctx context.Context, r *http.Request, action, reason string) {
	a.settled = true
	h, u := a.h, a.u
	_ = h.audit(ctx, r, event{actorID: u.ID, actorName: u.Username, action: action, object: UserObject(u.Username), result: resFailure, reason: reason})
	if a.f.LockedNow {
		h.log.Warn("admin: account locked after consecutive failures", "user", u.Username, "failures", a.f.Count)
		_ = h.audit(ctx, r, event{actorID: u.ID, actorName: u.Username, action: actLockout, object: UserObject(u.Username),
			result: resFailure, reason: strconv.Itoa(Throttle.LockAfter) + " consecutive failures"})
	}
}

// settleTimeout bounds the store call that settles an attempt. It runs
// detached from the request (the client may have gone away) but must not
// hang on a stalled database.
const settleTimeout = 5 * time.Second

// succeed completes an authentication: earlier failures are disregarded
// (NIST), including a lock this very attempt set when it was claimed. That
// lock is lifted only while the account is still as this claim left it
// (store.UnlockClaimedAttempt), never a lock set by someone else since.
func (a *attempt) succeed() {
	if a.settled {
		return
	}
	a.settled = true
	// Finish even if the client went away, but within settleTimeout.
	ctx, cancel := context.WithTimeout(context.Background(), settleTimeout)
	defer cancel()
	var err error
	if a.f.LockedNow {
		err = a.h.st.UnlockClaimedAttempt(ctx, a.u.ID, a.f.Count)
	} else {
		err = a.h.st.ResetAuthFailures(ctx, a.u.ID)
	}
	if err != nil {
		a.h.log.Error("admin: reset auth failures", "err", err)
	}
}

// release takes back the charge of an unsettled attempt; deferred by every
// handler that claims. Only the claim's own charge is refunded (the count
// and the delay it set must still be in place).
func (a *attempt) release() {
	if a == nil || a.settled {
		return
	}
	a.settled = true
	ctx, cancel := context.WithTimeout(context.Background(), settleTimeout)
	defer cancel()
	if err := a.h.st.RefundAuthAttempt(ctx, a.u.ID, a.f.Count, a.f.NextAllowedNs); err != nil {
		a.h.log.Error("admin: refund auth attempt", "err", err)
	}
}

// checkPassword verifies password for the claimed attempt with the
// login-timing guarantees of auth.Hasher.VerifyLogin. done is true when
// the response was written: a wrong password keeps the charged failure; an
// unusable stored hash (a server-side problem) is left to release, so it
// cannot lock the account.
func (h *Handler) checkPassword(w http.ResponseWriter, r *http.Request, a *attempt, password, action, reason string) (rehash, done bool) {
	ctx := r.Context()
	u := a.u
	ok, rehash, err := h.hasher.VerifyLogin(ctx, u.PHC, password)
	var pe *auth.PolicyError
	switch {
	case err == nil:
	case errors.As(err, &pe):
		ok = false // over the byte limit or not UTF-8: a wrong password
	case errors.Is(err, auth.ErrMalformedHash):
		h.log.Error("admin: stored password hash unusable", "user", u.Username)
		_ = h.audit(ctx, r, event{actorID: u.ID, actorName: u.Username, action: action, object: UserObject(u.Username), result: resFailure, reason: "stored hash unusable"})
		h.failInvalid(w)
		return false, true
	default:
		h.internal(w, "verify password", err)
		return false, true
	}
	if !ok {
		a.fail(ctx, r, action, reason)
		h.failInvalid(w)
		return false, true
	}
	return rehash, false
}

// csrfToken returns the CSRF token of the request's session. Without a
// valid session it creates an anonymous pre-session (the login form's),
// sets its cookie and returns its token; an anonymous pre-session past
// half its 5-minute life is replaced by a fresh one. The token is readable
// only by same-origin script (no CORS on /api/admin), and a request a
// browser marks as cross-site is refused, so no other site can mint one.
// The endpoint changes no account state and is exempt from the
// must-change gate: the client needs the token for change-password.
func (h *Handler) csrfToken(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		h.auditReject(r, "cross-origin request")
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	if s, ok := auth.SessionFrom(ctx); ok {
		stage := "full"
		switch {
		case s.PreAuth && s.UserID != 0:
			stage = "totp"
		case s.PreAuth:
			stage = "anonymous"
		}
		if stage != "anonymous" || h.now().UnixNano()-s.CreatedNs < int64(auth.PreAuthTimeout/2) {
			writeJSON(w, http.StatusOK, map[string]string{"csrf": s.CSRF, "stage": stage})
			return
		}
		tok, ns, err := h.sessions.Rotate(ctx, s, 0, true)
		if err == nil {
			auth.SetSessionCookie(w, tok)
			writeJSON(w, http.StatusOK, map[string]string{"csrf": ns.CSRF, "stage": "anonymous"})
			return
		}
		if !errors.Is(err, auth.ErrNoSession) {
			h.internal(w, "rotate pre-session", err)
			return
		}
	}
	if !h.allow(w, r, h.sessLim, "login sessions") {
		return
	}
	tok, s, err := h.sessions.Create(ctx, 0, true)
	if err != nil {
		h.internal(w, "create pre-session", err)
		return
	}
	auth.SetSessionCookie(w, tok)
	writeJSON(w, http.StatusOK, map[string]string{"csrf": s.CSRF, "stage": "anonymous"})
}

// newSession replaces the request's session by a new one for userID: a
// rotation when the old session is anonymous or the same user's, else the
// old one is destroyed and a new one created. A rotation returns
// auth.ErrNoSession when the old session vanished meanwhile (a concurrent
// login with the same pre-session won).
func (h *Handler) newSession(ctx context.Context, old auth.Session, userID int64, preAuth bool) (string, auth.Session, error) {
	if old.UserID == 0 || old.UserID == userID {
		return h.sessions.Rotate(ctx, old, userID, preAuth)
	}
	if err := h.sessions.Destroy(ctx, old); err != nil {
		return "", auth.Session{}, err
	}
	return h.sessions.Create(ctx, userID, preAuth)
}

type loginReq struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	if !h.allowAuth(w, r) {
		return
	}
	var req loginReq
	if !decode(w, r, &req) {
		return
	}
	ctx := r.Context()
	s, _ := auth.SessionFrom(ctx) // the CSRF layer guarantees one

	var u store.AdminUser
	found := false
	if auth.ValidateUsername(req.Username) == nil {
		var err error
		if u, found, err = h.st.AdminUserByName(ctx, req.Username); err != nil {
			h.internal(w, "load user", err)
			return
		}
	}
	if !found {
		// Same cost as a real check. The attempted name is not recorded:
		// people type passwords into the username field.
		h.claimNobody(ctx)
		_ = h.hasher.DummyVerify(ctx, req.Password)
		_ = h.audit(ctx, r, event{action: actLogin, result: resFailure, reason: "unknown user"})
		h.failInvalid(w)
		return
	}
	a, ok := h.claim(w, r, u, actLogin, true, req.Password)
	if !ok {
		return
	}
	defer a.release()
	rehash, done := h.checkPassword(w, r, a, req.Password, actLogin, "wrong password")
	if done {
		return
	}
	if rehash {
		if phc, err := h.hasher.Hash(ctx, req.Password); err != nil {
			h.log.Error("admin: re-hash password", "err", err)
		} else if err := h.st.UpdateAdminPHC(ctx, u.ID, phc); err != nil {
			h.log.Error("admin: store re-hashed password", "err", err)
		}
	}
	if u.TOTPEnc != nil {
		// Second factor pending: a pre-session bound to the user. Only
		// this attempt's charge is taken back (before the client can send
		// the code); earlier failures count until the second factor
		// succeeds, so knowing the password does not reset the throttle
		// on the codes.
		a.release()
		tok, ns, ok := h.startSession(w, r, s, u, actLogin, true, "password accepted, second factor pending")
		if !ok {
			return
		}
		auth.SetSessionCookie(w, tok)
		writeJSON(w, http.StatusOK, map[string]any{"stage": "totp", "csrf": ns.CSRF})
		return
	}
	h.completeLogin(w, r, s, a, actLogin, nil)
}

// startSession gives the request a new session for u and only then audits
// the success; a login that lost the race for its pre-session is audited as
// a failure, and when the success cannot be audited the new session is
// destroyed again (no session without an audit entry).
func (h *Handler) startSession(w http.ResponseWriter, r *http.Request, s auth.Session, u store.AdminUser, action string, preAuth bool, reason string) (string, auth.Session, bool) {
	ctx := r.Context()
	ev := event{actorID: u.ID, actorName: u.Username, action: action, object: UserObject(u.Username), result: resSuccess, reason: reason}
	tok, ns, err := h.newSession(ctx, s, u.ID, preAuth)
	if err != nil {
		if errors.Is(err, auth.ErrNoSession) {
			ev.result, ev.reason = resFailure, "credentials valid, but the pre-session was used by a concurrent request"
			_ = h.audit(ctx, r, ev)
		}
		h.sessionFailed(w, err)
		return "", auth.Session{}, false
	}
	if err := h.audit(ctx, r, ev); err != nil {
		if derr := h.sessions.Destroy(context.Background(), ns); derr != nil {
			h.log.Error("admin: destroy unaudited session", "err", derr)
		}
		auth.ClearSessionCookie(w)
		h.internal(w, "audit", err)
		return "", auth.Session{}, false
	}
	return tok, ns, true
}

func (h *Handler) sessionFailed(w http.ResponseWriter, err error) {
	if errors.Is(err, auth.ErrNoSession) {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	h.internal(w, "session", err)
}

// completeLogin finishes a successful authentication: the failure counter
// is reset (the credential was verified), then a new full session is
// created and the success audited (startSession).
func (h *Handler) completeLogin(w http.ResponseWriter, r *http.Request, s auth.Session, a *attempt, action string, extra map[string]any) {
	u := a.u
	a.succeed()
	tok, ns, ok := h.startSession(w, r, s, u, action, false, "")
	if !ok {
		return
	}
	auth.SetSessionCookie(w, tok)
	out := map[string]any{"stage": "full", "csrf": ns.CSRF, "must_change_password": u.MustChangePassword}
	for k, v := range extra {
		out[k] = v
	}
	writeJSON(w, http.StatusOK, out)
}

// secondFactorUser returns the account of a pre-session waiting for its
// second factor, or answers 401.
func (h *Handler) secondFactorUser(w http.ResponseWriter, r *http.Request) (auth.Session, store.AdminUser, bool) {
	ctx := r.Context()
	s, ok := auth.SessionFrom(ctx)
	if !ok || !s.PreAuth || s.UserID == 0 {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return s, store.AdminUser{}, false
	}
	u, found, err := h.st.AdminUserByID(ctx, s.UserID)
	if err != nil {
		h.internal(w, "load user", err)
		return s, u, false
	}
	if !found || u.TOTPEnc == nil {
		writeErr(w, http.StatusUnauthorized, "unauthorized")
		return s, u, false
	}
	return s, u, true
}

type codeReq struct {
	Code string `json:"code"`
}

// verifyTOTPCode checks code against u's seed and advances the accepted
// step atomically: of concurrent submissions of one code, from any number
// of sessions, at most one succeeds (RFC 6238 §5.2).
func (h *Handler) verifyTOTPCode(ctx context.Context, u store.AdminUser, code string) (bool, error) {
	key, err := auth.OpenTOTPSecret(h.box, u.ID, u.TOTPEnc)
	if err != nil {
		return false, err
	}
	step, ok := auth.VerifyTOTP(key, code, h.now(), u.TOTPLastStep)
	clear(key)
	if !ok {
		return false, nil
	}
	return h.st.AdvanceTOTPStep(ctx, u.ID, step)
}

func (h *Handler) loginTOTP(w http.ResponseWriter, r *http.Request) {
	if !h.allowAuth(w, r) {
		return
	}
	var req codeReq
	if !decode(w, r, &req) {
		return
	}
	s, u, ok := h.secondFactorUser(w, r)
	if !ok {
		return
	}
	a, ok := h.claim(w, r, u, actLoginTOTP, false, "")
	if !ok {
		return
	}
	defer a.release()
	valid, err := h.verifyTOTPCode(r.Context(), u, req.Code)
	if err != nil {
		h.internal(w, "verify totp", err)
		return
	}
	if !valid {
		a.fail(r.Context(), r, actLoginTOTP, "totp replay or invalid code")
		h.failInvalid(w)
		return
	}
	h.completeLogin(w, r, s, a, actLoginTOTP, nil)
}

func (h *Handler) loginRecovery(w http.ResponseWriter, r *http.Request) {
	if !h.allowAuth(w, r) {
		return
	}
	var req codeReq
	if !decode(w, r, &req) {
		return
	}
	s, u, ok := h.secondFactorUser(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	a, ok := h.claim(w, r, u, actLoginRecovery, false, "")
	if !ok {
		return
	}
	defer a.release()
	used := false
	if hash, err := auth.HashRecoveryCode(req.Code); err == nil {
		if used, err = h.st.UseRecoveryCode(ctx, u.ID, hash, h.now().UnixNano()); err != nil {
			h.internal(w, "use recovery code", err)
			return
		}
	}
	if !used {
		a.fail(ctx, r, actLoginRecovery, "invalid or used recovery code")
		h.failInvalid(w)
		return
	}
	left, err := h.st.UnusedRecoveryCodes(ctx, u.ID)
	if err != nil {
		h.log.Error("admin: count recovery codes", "err", err)
	}
	h.completeLogin(w, r, s, a, actLoginRecovery, map[string]any{"recovery_codes_left": left})
}

// logout destroys the session of the request (full or pre-session), drops
// the cookie and sends Clear-Site-Data. It never fails for want of an
// audit entry: ending a session must always work.
func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	s, _ := auth.SessionFrom(ctx)
	if err := h.sessions.Destroy(ctx, s); err != nil {
		h.internal(w, "destroy session", err)
		return
	}
	// Ending an anonymous login pre-session is not an account event.
	if s.UserID != 0 {
		ev := event{actorID: s.UserID, action: actLogout, result: resSuccess}
		if u, found, err := h.st.AdminUserByID(ctx, s.UserID); err == nil && found {
			ev.actorName, ev.object = u.Username, UserObject(u.Username)
		}
		_ = h.audit(ctx, r, ev)
	}
	auth.WriteLogoutHeaders(w)
	writeJSON(w, http.StatusOK, map[string]string{"status": "logged out"})
}

// siteTitle is a context word of the password policy.
func (h *Handler) siteTitle(ctx context.Context) string {
	if v, ok, err := h.st.Setting(ctx, dashcfg.KeySiteTitle); err == nil && ok && v != "" {
		return v
	}
	return dashcfg.Defaults[dashcfg.KeySiteTitle]
}

func policyRejected(w http.ResponseWriter, code, reason string) {
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": "password rejected", "code": code, "reason": reason})
}

type changePasswordReq struct {
	Current string `json:"current_password"`
	New     string `json:"new_password"`
}

// changePassword needs the current password (ASVS 6.2.3), applies the
// policy with the username and site title as context words, refuses the
// current password as the new one (an initial password must not become
// the long-term one, ASVS 6.4.1), clears must-change, rotates the session
// and ends the user's other sessions.
func (h *Handler) changePassword(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	if !h.allowAuth(w, r) {
		return
	}
	var req changePasswordReq
	if !decode(w, r, &req) {
		return
	}
	ctx := r.Context()
	s, _ := auth.SessionFrom(ctx)
	a, ok := h.claim(w, r, u, actPasswordChange, true, req.Current)
	if !ok {
		return
	}
	defer a.release()
	if _, done := h.checkPassword(w, r, a, req.Current, actPasswordChange, "wrong current password"); done {
		return
	}
	curN, errC := auth.NormalizePassword(req.Current)
	newN, errN := auth.NormalizePassword(req.New)
	if errC == nil && errN == nil && curN == newN {
		policyRejected(w, "same_as_current", "the new password must differ from the current one")
		return
	}
	if err := auth.CheckPassword(req.New, auth.PolicyContext{Username: u.Username, SiteTitle: h.siteTitle(ctx)}); err != nil {
		var pe *auth.PolicyError
		if errors.As(err, &pe) {
			policyRejected(w, pe.Code(), pe.Reason())
			return
		}
		h.internal(w, "password policy", err)
		return
	}
	phc, err := h.hasher.Hash(ctx, req.New)
	if err != nil {
		h.internal(w, "hash password", err)
		return
	}
	diff, err := auth.AuditDiff(
		map[string]any{"phc": u.PHC, "must_change": u.MustChangePassword},
		map[string]any{"phc": phc, "must_change": false})
	if err != nil {
		h.internal(w, "audit diff", err)
		return
	}
	if err := h.audit(ctx, r, event{actorID: u.ID, actorName: u.Username, action: actPasswordChange, object: UserObject(u.Username), result: resSuccess, diff: diff}); err != nil {
		h.internal(w, "audit", err)
		return
	}
	if err := h.st.SetAdminPassword(ctx, u.ID, phc, false); err != nil {
		_ = h.audit(ctx, r, event{actorID: u.ID, actorName: u.Username, action: actPasswordChange, object: UserObject(u.Username), result: resFailure, reason: "store error"})
		h.internal(w, "set password", err)
		return
	}
	a.succeed()
	h.rotateAndEndOthers(w, s, u, nil)
}

// rotateAndEndOthers gives the request a new session token after a
// credential change and ends the user's other sessions.
func (h *Handler) rotateAndEndOthers(w http.ResponseWriter, s auth.Session, u store.AdminUser, extra map[string]any) {
	// The change is done; finish even if the client went away, but within
	// settleTimeout.
	ctx, cancel := context.WithTimeout(context.Background(), settleTimeout)
	defer cancel()
	tok, ns, err := h.sessions.Rotate(ctx, s, u.ID, false)
	if err != nil {
		// The credential changed but this session could not be rotated:
		// end all sessions rather than keep the old token alive.
		_, _ = h.sessions.DestroyUser(ctx, u.ID)
		auth.ClearSessionCookie(w)
		h.sessionFailed(w, err)
		return
	}
	if _, err := h.sessions.DestroyOthers(ctx, ns); err != nil {
		h.log.Error("admin: end other sessions", "err", err)
	}
	auth.SetSessionCookie(w, tok)
	out := map[string]any{"csrf": ns.CSRF}
	for k, v := range extra {
		out[k] = v
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) me(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	out := map[string]any{
		"username":             u.Username,
		"must_change_password": u.MustChangePassword,
		"totp_enabled":         u.TOTPEnc != nil,
	}
	if u.TOTPEnc != nil {
		n, err := h.st.UnusedRecoveryCodes(r.Context(), u.ID)
		if err != nil {
			h.internal(w, "count recovery codes", err)
			return
		}
		out["recovery_codes_left"] = n
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *Handler) logoutOthers(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	ctx := r.Context()
	s, _ := auth.SessionFrom(ctx)
	n, err := h.sessions.DestroyOthers(ctx, s)
	if err != nil {
		h.internal(w, "end other sessions", err)
		return
	}
	_ = h.audit(ctx, r, event{actorID: u.ID, actorName: u.Username, action: actLogoutOthers, object: UserObject(u.Username),
		result: resSuccess, reason: strconv.FormatInt(n, 10) + " sessions ended"})
	writeJSON(w, http.StatusOK, map[string]any{"ended": n})
}

// totpAccount is the account label of the enrolment URI: the username,
// with the public host when configured, so several instances stay apart
// in an authenticator app.
func (h *Handler) totpAccount(u store.AdminUser) string {
	if h.origin != "" {
		if p, err := url.Parse(h.origin); err == nil && p.Hostname() != "" {
			return u.Username + "@" + p.Hostname()
		}
	}
	return u.Username
}

type passwordReq struct {
	Password string `json:"password"`
}

// totpEnrolStart needs the current password (OWASP: re-authenticate before
// changing factors). It stores a fresh seed as pending and returns it once,
// as base32 and as the otpauth URI for the client-side QR code.
func (h *Handler) totpEnrolStart(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	if !h.allowAuth(w, r) {
		return
	}
	var req passwordReq
	if !decode(w, r, &req) {
		return
	}
	if u.TOTPEnc != nil {
		writeErr(w, http.StatusConflict, "two-factor authentication is already enabled")
		return
	}
	a, ok := h.claim(w, r, u, actTOTPEnrolStart, true, req.Password)
	if !ok {
		return
	}
	defer a.release() // a correct password here is a step, not a completed authentication
	if _, done := h.checkPassword(w, r, a, req.Password, actTOTPEnrolStart, "wrong password"); done {
		return
	}
	ctx := r.Context()
	key, err := auth.NewTOTPSecret()
	if err != nil {
		h.internal(w, "totp secret", err)
		return
	}
	defer clear(key)
	uri, err := auth.OTPAuthURI(TOTPIssuer, h.totpAccount(u), key)
	if err != nil {
		h.internal(w, "otpauth uri", err)
		return
	}
	if err := h.audit(ctx, r, event{actorID: u.ID, actorName: u.Username, action: actTOTPEnrolStart, object: UserObject(u.Username), result: resSuccess}); err != nil {
		h.internal(w, "audit", err)
		return
	}
	if err := h.st.SetTOTPPending(ctx, u.ID, auth.SealTOTPPending(h.box, u.ID, key), h.now().UnixNano()); err != nil {
		h.internal(w, "store pending totp", err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"secret": auth.EncodeTOTPSecret(key), "otpauth_uri": uri})
}

type passwordCodeReq struct {
	Password string `json:"password"`
	Code     string `json:"code"`
}

// totpEnrolConfirm activates the pending seed with the current password
// and a valid code from it, and returns 10 new recovery codes once.
func (h *Handler) totpEnrolConfirm(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	if !h.allowAuth(w, r) {
		return
	}
	var req passwordCodeReq
	if !decode(w, r, &req) {
		return
	}
	ctx := r.Context()
	s, _ := auth.SessionFrom(ctx)
	if u.TOTPEnc != nil {
		writeErr(w, http.StatusConflict, "two-factor authentication is already enabled")
		return
	}
	if u.TOTPPendingEnc == nil || h.now().UnixNano()-u.TOTPPendingNs > int64(enrolTimeout) {
		writeErr(w, http.StatusBadRequest, "no enrolment in progress; start again")
		return
	}
	a, ok := h.claim(w, r, u, actTOTPEnable, true, req.Password)
	if !ok {
		return
	}
	defer a.release()
	if _, done := h.checkPassword(w, r, a, req.Password, actTOTPEnable, "wrong password"); done {
		return
	}
	key, err := auth.OpenTOTPPending(h.box, u.ID, u.TOTPPendingEnc)
	if err != nil {
		h.internal(w, "open pending totp", err)
		return
	}
	defer clear(key)
	step, ok := auth.VerifyTOTP(key, req.Code, h.now(), 0)
	if !ok {
		a.fail(ctx, r, actTOTPEnable, "invalid totp code")
		h.failInvalid(w)
		return
	}
	codes, hashes, err := auth.NewRecoveryCodes()
	if err != nil {
		h.internal(w, "recovery codes", err)
		return
	}
	diff, err := auth.AuditDiff(map[string]any{"two_factor": false}, map[string]any{"two_factor": true})
	if err != nil {
		h.internal(w, "audit diff", err)
		return
	}
	if err := h.audit(ctx, r, event{actorID: u.ID, actorName: u.Username, action: actTOTPEnable, object: UserObject(u.Username), result: resSuccess, diff: diff}); err != nil {
		h.internal(w, "audit", err)
		return
	}
	enabled, err := h.st.EnableTOTP(ctx, u.ID, u.TOTPPendingEnc, auth.SealTOTPSecret(h.box, u.ID, key), step, hashes)
	if err != nil || !enabled {
		_ = h.audit(ctx, r, event{actorID: u.ID, actorName: u.Username, action: actTOTPEnable, object: UserObject(u.Username), result: resFailure, reason: "enrolment changed meanwhile"})
		if err != nil {
			h.internal(w, "enable totp", err)
			return
		}
		writeErr(w, http.StatusConflict, "the enrolment changed meanwhile; start again")
		return
	}
	a.succeed()
	h.rotateAndEndOthers(w, s, u, map[string]any{"recovery_codes": codes})
}

// totpDisable needs the current password and a valid code.
func (h *Handler) totpDisable(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	if !h.allowAuth(w, r) {
		return
	}
	var req passwordCodeReq
	if !decode(w, r, &req) {
		return
	}
	ctx := r.Context()
	s, _ := auth.SessionFrom(ctx)
	if u.TOTPEnc == nil {
		writeErr(w, http.StatusConflict, "two-factor authentication is not enabled")
		return
	}
	a, ok := h.claim(w, r, u, actTOTPDisable, true, req.Password)
	if !ok {
		return
	}
	defer a.release()
	if _, done := h.checkPassword(w, r, a, req.Password, actTOTPDisable, "wrong password"); done {
		return
	}
	valid, err := h.verifyTOTPCode(ctx, u, req.Code)
	if err != nil {
		h.internal(w, "verify totp", err)
		return
	}
	if !valid {
		a.fail(ctx, r, actTOTPDisable, "totp replay or invalid code")
		h.failInvalid(w)
		return
	}
	diff, err := auth.AuditDiff(map[string]any{"two_factor": true}, map[string]any{"two_factor": false})
	if err != nil {
		h.internal(w, "audit diff", err)
		return
	}
	if err := h.audit(ctx, r, event{actorID: u.ID, actorName: u.Username, action: actTOTPDisable, object: UserObject(u.Username), result: resSuccess, diff: diff}); err != nil {
		h.internal(w, "audit", err)
		return
	}
	if err := h.st.DisableTOTP(ctx, u.ID); err != nil {
		h.internal(w, "disable totp", err)
		return
	}
	a.succeed()
	h.rotateAndEndOthers(w, s, u, nil)
}

// recoveryRegenerate replaces the user's recovery codes.
// Like every change to the second factor it needs the current password and
// a valid TOTP code, claimed against the account's failure counter like a
// login attempt. The 10 new codes are returned once; the old ones, used or
// not, stop working.
func (h *Handler) recoveryRegenerate(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	if !h.allowAuth(w, r) {
		return
	}
	var req passwordCodeReq
	if !decode(w, r, &req) {
		return
	}
	ctx := r.Context()
	if u.TOTPEnc == nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "two-factor authentication is not enabled", "code": "conflict"})
		return
	}
	a, ok := h.claim(w, r, u, actRecoveryRegen, true, req.Password)
	if !ok {
		return
	}
	defer a.release()
	if _, done := h.checkPassword(w, r, a, req.Password, actRecoveryRegen, "wrong password"); done {
		return
	}
	valid, err := h.verifyTOTPCode(ctx, u, req.Code)
	if err != nil {
		h.internal(w, "verify totp", err)
		return
	}
	if !valid {
		a.fail(ctx, r, actRecoveryRegen, "totp replay or invalid code")
		h.failInvalid(w)
		return
	}
	codes, hashes, err := auth.NewRecoveryCodes()
	if err != nil {
		h.internal(w, "recovery codes", err)
		return
	}
	left, err := h.st.UnusedRecoveryCodes(ctx, u.ID)
	if err != nil {
		h.internal(w, "count recovery codes", err)
		return
	}
	// No diff: codes and their hashes never reach the audit log.
	ev := event{actorID: u.ID, actorName: u.Username, action: actRecoveryRegen, object: UserObject(u.Username), result: resSuccess,
		reason: strconv.Itoa(left) + " unused codes replaced by " + strconv.Itoa(len(codes)) + " new ones"}
	if err := h.audit(ctx, r, ev); err != nil {
		h.internal(w, "audit", err)
		return
	}
	done, err := h.st.RegenerateRecoveryCodes(ctx, u.ID, hashes)
	if err != nil || !done {
		ev.result, ev.reason = resFailure, "two-factor authentication changed meanwhile"
		if err != nil {
			ev.reason = "store error"
		}
		_ = h.audit(ctx, r, ev)
		if err != nil {
			h.internal(w, "regenerate recovery codes", err)
			return
		}
		writeJSON(w, http.StatusConflict, map[string]string{"error": "two-factor authentication is not enabled", "code": "conflict"})
		return
	}
	a.succeed()
	writeJSON(w, http.StatusOK, map[string]any{"recovery_codes": codes})
}
