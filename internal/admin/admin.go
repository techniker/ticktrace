// Package admin is the admin area's JSON API under /api/admin/. This file
// holds the handler, its middleware chain and the shared helpers; the
// authentication endpoints are in auth_handlers.go, the management
// endpoints (servers, SNMP, settings, content, retention, users, graph
// definitions, audit log, measurement health) in api.go and the *_handlers.go files next to it.
//
// Middleware order for every request (the security headers of the Admin
// class, including Cache-Control: no-store, are set outside by
// httpsec.Headers.Handler for every path under /api/admin):
//
//	client IP -> session load -> CSRF (unsafe methods) -> route
//
// and on routes that need a fully authenticated user additionally
//
//	-> full session + account still usable -> must-change gate -> handler
package admin

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/netip"
	"time"

	"sixtopia.net/ticktrace/internal/adminsvc"
	"sixtopia.net/ticktrace/internal/auth"
	"sixtopia.net/ticktrace/internal/httpsec"
	"sixtopia.net/ticktrace/internal/hwts"
	"sixtopia.net/ticktrace/internal/secret"
	"sixtopia.net/ticktrace/internal/store"
)

// Store is the persistence the admin API needs (implemented by
// *store.Store).
type Store interface {
	AdminUserByName(ctx context.Context, name string) (store.AdminUser, bool, error)
	AdminUserByID(ctx context.Context, id int64) (store.AdminUser, bool, error)
	ClaimAuthAttempt(ctx context.Context, id, nowNs int64, p store.FailurePolicy) (store.AuthFailure, bool, error)
	RefundAuthAttempt(ctx context.Context, id int64, count int, nextAllowedNs int64) error
	ResetAuthFailures(ctx context.Context, id int64) error
	UnlockClaimedAttempt(ctx context.Context, id int64, count int) error
	AdvanceTOTPStep(ctx context.Context, id, step int64) (bool, error)
	UpdateAdminPHC(ctx context.Context, id int64, phc string) error
	SetAdminPassword(ctx context.Context, id int64, phc string, mustChange bool) error
	SetTOTPPending(ctx context.Context, id int64, enc []byte, nowNs int64) error
	EnableTOTP(ctx context.Context, id int64, pending, enc []byte, step int64, codeHashes [][]byte) (bool, error)
	DisableTOTP(ctx context.Context, id int64) error
	UseRecoveryCode(ctx context.Context, userID int64, hash []byte, nowNs int64) (bool, error)
	UnusedRecoveryCodes(ctx context.Context, userID int64) (int, error)
	RegenerateRecoveryCodes(ctx context.Context, id int64, codeHashes [][]byte) (bool, error)
	InsertAudit(ctx context.Context, r store.AuditRow) error
	Setting(ctx context.Context, key string) (string, bool, error)

	// The management endpoints: the repositories of the domain services
	// (internal/adminsvc).
	adminsvc.ServerStore
	adminsvc.DeviceAPIStore
	adminsvc.SettingsStore
	adminsvc.ContentStore
	adminsvc.RetentionStore
	adminsvc.UserStore
	adminsvc.AuditStore
	adminsvc.HealthStore
	adminsvc.GraphStore
}

// Throttle is the per-account login throttle: the delay starts at
// 1 s and doubles with each consecutive failure up to 15 min; the 50th
// consecutive failure locks the account (NIST SP 800-63B-4 allows at most
// 100). Password, TOTP and recovery-code failures all count.
var Throttle = store.FailurePolicy{BaseDelay: time.Second, MaxDelay: 15 * time.Minute, LockAfter: 50}

// rejectAuditLimit bounds the audit entries for rejected cross-site or
// tokenless requests per client (20 at once, then one per 30 s), so that a
// flood of forged requests cannot fill the audit log; the first suppressed
// one of an episode is noted in the log.
var rejectAuditLimit = auth.RateLimit{Burst: 20, Every: 30 * time.Second, MaxClients: 10000}

// SweepInterval is how often expired sessions are deleted.
const SweepInterval = 10 * time.Minute

// Deps are the handler's dependencies.
type Deps struct {
	Store    Store
	Sessions *auth.Sessions
	Hasher   *auth.Hasher
	Box      *secret.Box
	CSRF     *httpsec.CSRF
	// ClientIP derives the client address (auth.ProxyTrust.ClientIP).
	ClientIP func(*http.Request) netip.Addr
	Now      func() time.Time
	Log      *slog.Logger
	// PublicOrigin names this instance in the TOTP enrolment URI.
	PublicOrigin string
	// Per-client rate limits; zero values take auth.AuthRateLimit and
	// auth.SessionRateLimit.
	AuthLimit    auth.RateLimit
	SessionLimit auth.RateLimit

	// Prober runs the NTP burst of "test now" (adminsvc.BurstProber);
	// required. Poller runs its SNMP poll (*snmppoll.Poller); nil reports
	// SNMP as unavailable.
	Prober adminsvc.NTPProber
	Poller adminsvc.SNMPPoller
	// APIPoller reads a device's REST API for its test (*deviceapi.Poller);
	// nil reports the test as unavailable.
	APIPoller adminsvc.DeviceAPIPoller
	// NetworkMode and Interface are the startup detection (netmode), shown
	// on the measurement health page; HWTS queries the interface's
	// hardware timestamping capability (nil: hwts.Detect).
	NetworkMode string
	Interface   string
	HWTS        func(ifname string) hwts.Capability
	// TestTimeout bounds one "test now" (0: adminsvc.DefaultTestTimeout);
	// RetentionTimeout bounds the row count behind a retention preview
	// (0: DefaultRetentionTimeout). Applying a retention change has its
	// own budget (retentionApplyTimeout).
	TestTimeout      time.Duration
	RetentionTimeout time.Duration
	// GraphPreview renders the admin preview of a graph definition
	// (*graphsvc.Service); nil answers the preview route with 503.
	GraphPreview GraphPreviewer
}

// Handler serves /api/admin/.
type Handler struct {
	st       Store
	sessions *auth.Sessions
	hasher   *auth.Hasher
	box      *secret.Box
	csrf     *httpsec.CSRF
	clientIP func(*http.Request) netip.Addr
	now      func() time.Time
	log      *slog.Logger
	origin   string
	authLim  *auth.RateLimiter
	sessLim  *auth.RateLimiter
	rejLim   *auth.RateLimiter // audit entries for CSRF rejections, per client
	root     http.Handler

	patterns         []string // every registered route pattern
	svc              services
	testTimeout      time.Duration
	retentionTimeout time.Duration
	preview          GraphPreviewer
}

// New returns the admin API handler. It installs the CSRF rejection hook
// (an audit entry per rejection) on d.CSRF.
func New(d Deps) (*Handler, error) {
	if d.Store == nil || d.Sessions == nil || d.Hasher == nil || d.Box == nil || d.CSRF == nil || d.Prober == nil {
		return nil, errors.New("admin: store, sessions, hasher, box, csrf and prober are required")
	}
	if d.TestTimeout <= 0 {
		d.TestTimeout = adminsvc.DefaultTestTimeout
	}
	if d.RetentionTimeout <= 0 {
		d.RetentionTimeout = DefaultRetentionTimeout
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	if d.ClientIP == nil {
		d.ClientIP = auth.NewProxyTrust(nil).ClientIP
	}
	if d.AuthLimit == (auth.RateLimit{}) {
		d.AuthLimit = auth.AuthRateLimit
	}
	if d.SessionLimit == (auth.RateLimit{}) {
		d.SessionLimit = auth.SessionRateLimit
	}
	h := &Handler{st: d.Store, sessions: d.Sessions, hasher: d.Hasher, box: d.Box, csrf: d.CSRF,
		clientIP: d.ClientIP, now: d.Now, log: d.Log, origin: d.PublicOrigin,
		authLim: auth.NewRateLimiter(d.AuthLimit), sessLim: auth.NewRateLimiter(d.SessionLimit),
		rejLim:      auth.NewRateLimiter(rejectAuditLimit),
		testTimeout: d.TestTimeout, retentionTimeout: d.RetentionTimeout, preview: d.GraphPreview}
	h.svc = newServices(d, h)
	d.CSRF.OnReject(h.onCSRFReject)

	mux := &routeMux{ServeMux: http.NewServeMux()}
	// Pre-login: no full session needed.
	mux.HandleFunc("GET /api/admin/csrf", h.csrfToken)
	mux.HandleFunc("POST /api/admin/login", h.login)
	mux.HandleFunc("POST /api/admin/login/totp", h.loginTOTP)
	mux.HandleFunc("POST /api/admin/login/recovery", h.loginRecovery)
	mux.HandleFunc("POST /api/admin/logout", h.logout)
	// Full session; allowed while a password change is pending.
	mux.Handle("POST /api/admin/change-password", h.full(true, h.changePassword))
	// Who am I: allowed during a forced change, so the client can route to
	// it.
	mux.Handle("GET /api/admin/me", h.full(true, h.me))
	// Full session, password change done.
	mux.Handle("POST /api/admin/totp/enrol/start", h.full(false, h.totpEnrolStart))
	mux.Handle("POST /api/admin/totp/enrol/confirm", h.full(false, h.totpEnrolConfirm))
	mux.Handle("POST /api/admin/totp/disable", h.full(false, h.totpDisable))
	mux.Handle("POST /api/admin/sessions/logout-others", h.full(false, h.logoutOthers))
	mux.Handle("POST /api/admin/recovery-codes/regenerate", h.full(false, h.recoveryRegenerate))
	// The management endpoints: all need a full session, password changed.
	h.routes(mux)
	// Anything else under /api/admin/ is a JSON 404, but only for a full
	// session: without one even the route map stays hidden.
	mux.Handle("/api/admin/", h.full(false, func(w http.ResponseWriter, r *http.Request, _ store.AdminUser) {
		writeErr(w, http.StatusNotFound, "not found")
	}))
	h.patterns = mux.patterns

	h.root = h.withClientIP(h.withSession(h.csrf.Protect(sessionCSRF, mux)))
	return h, nil
}

// routeMux is a ServeMux that remembers the patterns registered on it, so
// the tests can prove that their table of routes is the real one.
type routeMux struct {
	*http.ServeMux
	patterns []string
}

func (m *routeMux) Handle(pattern string, handler http.Handler) {
	m.patterns = append(m.patterns, pattern)
	m.ServeMux.Handle(pattern, handler)
}

func (m *routeMux) HandleFunc(pattern string, handler func(http.ResponseWriter, *http.Request)) {
	m.Handle(pattern, http.HandlerFunc(handler))
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.root.ServeHTTP(w, r) }

// Sweep deletes expired sessions.
func (h *Handler) Sweep(ctx context.Context) (int64, error) { return h.sessions.Sweep(ctx) }

// RunSweeper deletes expired sessions once at start and then every
// interval until ctx ends.
func (h *Handler) RunSweeper(ctx context.Context, every time.Duration) {
	sweep := func() {
		sctx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		if n, err := h.Sweep(sctx); err != nil {
			if ctx.Err() == nil {
				h.log.Error("admin: session sweep", "err", err)
			}
		} else if n > 0 {
			h.log.Debug("admin: expired sessions deleted", "count", n)
		}
	}
	sweep()
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			sweep()
		}
	}
}

type ipKey struct{}

func (h *Handler) withClientIP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ipKey{}, h.clientIP(r))))
	})
}

func clientIPFrom(ctx context.Context) netip.Addr {
	a, _ := ctx.Value(ipKey{}).(netip.Addr)
	return a
}

// withSession verifies the session cookie, if any, and stores the session
// in the request context. A missing or invalid token just leaves it out.
func (h *Handler) withSession(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s, err := h.sessions.FromRequest(r.Context(), r)
		switch {
		case err == nil:
			r = r.WithContext(auth.WithSession(r.Context(), s))
		case errors.Is(err, auth.ErrNoSession):
		default:
			h.log.Error("admin: load session", "err", err)
			writeErr(w, http.StatusInternalServerError, "internal error")
			return
		}
		next.ServeHTTP(w, r)
	})
}

// sessionCSRF is the CSRF layer's expected token: the one held by the
// request's verified session or pre-session.
func sessionCSRF(r *http.Request) (string, bool) {
	s, ok := auth.SessionFrom(r.Context())
	if !ok {
		return "", false
	}
	return s.CSRF, true
}

func (h *Handler) onCSRFReject(r *http.Request, reason httpsec.Reason) {
	h.auditReject(r, reason.String())
}

// auditReject audits a rejected cross-site or tokenless request, at most
// rejectAuditLimit per client.
func (h *Handler) auditReject(r *http.Request, reason string) {
	ip := clientIPFrom(r.Context())
	if ok, first, _ := h.rejLim.Allow(ip, h.now()); !ok {
		if first {
			h.log.Warn("admin: further rejected requests from this client are not audited for now", "ip", ip.String())
		}
		return
	}
	ev := event{action: actCSRFReject, result: resFailure, reason: reason, object: r.Method + " " + r.URL.Path}
	if s, ok := auth.SessionFrom(r.Context()); ok {
		ev.actorID = s.UserID
	}
	_ = h.audit(r.Context(), r, ev)
}

type userHandler func(http.ResponseWriter, *http.Request, store.AdminUser)

// full requires a fully authenticated session whose account still exists
// and is neither disabled nor locked. Without a session the answer is 401;
// with a pre-session (the login form's, or one still waiting for the
// second factor) it is 403 with code "pre_auth" and the stage, so a client
// can tell "log in" from "finish logging in". Unless allowMustChange, an
// account that must change its password gets 403 (until the
// password is changed only change-password and logout work).
func (h *Handler) full(allowMustChange bool, next userHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		s, ok := auth.SessionFrom(ctx)
		if !ok {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		if auth.RequireFull(s) != nil {
			stage := "anonymous"
			if s.UserID != 0 {
				stage = "totp"
			}
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "authentication incomplete", "code": "pre_auth", "stage": stage})
			return
		}
		u, found, err := h.st.AdminUserByID(ctx, s.UserID)
		if err != nil {
			h.internal(w, "load user", err)
			return
		}
		if !found || u.Disabled || u.Locked {
			if _, err := h.sessions.DestroyUser(ctx, s.UserID); err != nil {
				h.log.Error("admin: end sessions of unusable account", "err", err)
			}
			auth.ClearSessionCookie(w)
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		if u.MustChangePassword && !allowMustChange {
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "password change required", "code": "must_change_password", "must_change_password": true})
			return
		}
		next(w, r, u)
	})
}

// maxBody bounds a request body: the largest legitimate one outside the
// text endpoints is a 1024-byte password twice plus JSON.
const maxBody = 16 << 10

// decode parses a JSON request body into v: Content-Type application/json
// (a cross-site form cannot send it without a CORS preflight, which is
// never granted), at most maxBody bytes, no unknown fields, one value.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	return decodeMax(w, r, v, maxBody)
}

// decodeMax is decode with another size limit.
func decodeMax(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		writeErr(w, http.StatusUnsupportedMediaType, "content type must be application/json")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	// The decoder's error is not returned: it can quote the offending
	// input, which may be a secret in the wrong field.
	if err := dec.Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, "bad request")
		return false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		writeErr(w, http.StatusBadRequest, "bad request")
		return false
	}
	return true
}

// noBody refuses a request that carries a body: an endpoint without
// parameters takes none, so nothing in a request can be mistaken for one.
func noBody(w http.ResponseWriter, r *http.Request) bool {
	var one [1]byte
	if n, _ := io.ReadFull(http.MaxBytesReader(w, r.Body, 1), one[:]); n > 0 {
		writeErr(w, http.StatusBadRequest, "this request takes no body")
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_, _ = w.Write(append(b, '\n'))
}

// writeErr answers an error. Every error body carries a machine-readable
// "code" next to the text; here it follows from the status.
func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg, "code": statusCode(code)})
}

// statusCode is the error code of a response that has no more specific one.
func statusCode(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "bad_request"
	case http.StatusUnauthorized:
		return "unauthorized"
	case http.StatusForbidden:
		return "forbidden"
	case http.StatusNotFound:
		return "not_found"
	case http.StatusConflict:
		return "conflict"
	case http.StatusUnsupportedMediaType:
		return "unsupported_media_type"
	case http.StatusTooManyRequests:
		return "rate_limited"
	case http.StatusServiceUnavailable:
		return "timeout"
	}
	return "internal"
}

// internal logs err (never a secret: store and crypto errors carry none)
// under a fresh correlation id and answers a generic 500 that carries only
// that id, so an operator can find the log line for a report.
func (h *Handler) internal(w http.ResponseWriter, what string, err error) {
	h.internalID(w, what, err, "")
}

// internalID is internal with a given correlation id (a mutation's request
// id, which its audit rows carry too); "" makes a new one.
func (h *Handler) internalID(w http.ResponseWriter, what string, err error, id string) {
	writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "internal error", "code": "internal", "id": h.logInternal(what, err, id)})
}

// newID returns a random correlation id.
func newID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// logInternal logs err under the correlation id (a new one if "") and
// returns the id.
func (h *Handler) logInternal(what string, err error, id string) string {
	if id == "" {
		id = newID()
	}
	h.log.Error("admin: "+what, "err", err, "id", id)
	return id
}
