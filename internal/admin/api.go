package admin

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"sixtopia.net/ticktrace/internal/adminsvc"
	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/store"
)

// Management endpoints. Every one needs a full session of an account that
// has changed its initial password; every one that is not a GET also passes
// the CSRF layers. Bodies are JSON (Content-Type application/json, unknown
// fields refused); ids in paths are positive integers.
//
//	GET    /api/admin/servers                    {servers: [server]}
//	POST   /api/admin/servers                    server fields            -> 201 server
//	GET    /api/admin/servers/{id}               server
//	PATCH  /api/admin/servers/{id}               server fields, all optional -> server
//	DELETE /api/admin/servers/{id}
//	GET    /api/admin/servers/{id}/snmp          {snmp: block | null}
//	PUT    /api/admin/servers/{id}/snmp          SNMP block               -> server
//	DELETE /api/admin/servers/{id}/snmp                                   -> server
//	GET    /api/admin/servers/{id}/api           {api: block | null}
//	PUT    /api/admin/servers/{id}/api           device API block         -> {api: block}
//	DELETE /api/admin/servers/{id}/api                                    -> {api: null}
//	POST   /api/admin/servers/{id}/api/test      (no body)                -> device API test result
//	POST   /api/admin/servers/{id}/test          (no body)                -> test result
//	POST   /api/admin/servers/{id}/rate-reset    (no body)                -> server
//	GET    /api/admin/comparison                 {mode}
//	PUT    /api/admin/comparison                 {mode}
//	GET    /api/admin/dashboard                  {keys, values, defaults}
//	PUT    /api/admin/dashboard                  {values: {key: value}}
//	GET    /api/admin/links                      {links: [link]}
//	POST   /api/admin/links                      {title, url}             -> 201 link
//	PUT    /api/admin/links/{id}                 {title, url}             -> link
//	DELETE /api/admin/links/{id}
//	POST   /api/admin/links/order                {ids}                    -> {links}
//	GET    /api/admin/texts                      {texts: [text]}
//	POST   /api/admin/texts                      {markdown}               -> 201 text
//	PUT    /api/admin/texts/{id}                 {markdown}               -> text
//	DELETE /api/admin/texts/{id}
//	POST   /api/admin/texts/order                {ids}                    -> {texts}
//	POST   /api/admin/texts/preview              {markdown}               -> {html}
//	GET    /api/admin/retention                  {series: [retention]}
//	POST   /api/admin/retention                  {series, retention, preview, confirm}
//	GET    /api/admin/users                      {users: [user]}
//	POST   /api/admin/users                      {username, password}     -> 201 user
//	POST   /api/admin/users/{id}/disable                                  -> user
//	POST   /api/admin/users/{id}/enable                                   -> user
//	POST   /api/admin/users/{id}/password        {password}               -> user
//	DELETE /api/admin/users/{id}
//	GET    /api/admin/graphs ...                 graph definitions: see graph_handlers.go
//	GET    /api/admin/audit                      ?actor&action&result&from&to&limit&cursor
//	GET    /api/admin/health
//
// Auditing. A mutation is recorded in two audit rows that share a random
// request id (audit_log.request_id), which the response carries too (the
// X-Request-ID header, and "id" in a 500 body):
//
//  1. before anything is changed, a row with result "requested": the
//     action, the method and path as object. If it cannot be written the
//     request fails with 500 and nothing is changed: no mutation without
//     an audit entry.
//  2. after the service call, the outcome row with the same action, the
//     object ("server:3"), result success with the secret-free field diff,
//     or result failure with the reason.
//
// The diff exists only after the change (the services return it), which is
// why the entry that must precede the change cannot carry it. If the
// outcome row cannot be written the change stands, the "requested" row is
// the record, and the response is a 500 saying so.
//
// Once the "requested" row is written the mutation no longer depends on
// the client: it runs on a context detached from the request, under its
// own time budget, and so does the outcome row. A client that goes away
// cannot stop a change half-way or leave it recorded as failed.
//
// Re-authentication. Creating a user and setting another
// user's password need the acting admin's current password, and a TOTP
// code if the actor has two-factor authentication, in the body
// (current_password, code). They are checked like a login attempt, against
// the actor's failure counter, delay and lock, so a stolen session cannot
// mint a persistent admin or guess the password unthrottled.
//
// Errors are JSON {"error", "code"}; every error response has a code:
// "validation" (400, with "fields": {field: message} for every invalid
// field), "bad_request" (400: malformed or oversized body, unknown
// field), "not_found" (404), "conflict" (409), "version_mismatch" (409:
// the record changed since it was read), "confirm_required" (409, with
// "preview"), "busy" (409; 503 with Retry-After from the graph preview),
// "self" (409), "cooldown" (429, with Retry-After), "rate_limited" (429),
// "timeout" (503), "unavailable" (503: no graph renderer), "internal" (500,
// with the "id" of the log line), "unsupported_media_type" (415).
// Session errors are 401 "unauthorized", 401 "invalid_credentials", 403
// "pre_auth", 403 "must_change_password" and 403 "csrf".

// Audit actions of the management endpoints.
const (
	actServerCreate    = "server.create"
	actServerUpdate    = "server.update"
	actServerDelete    = "server.delete"
	actSNMPSet         = "server.snmp.set"
	actSNMPRemove      = "server.snmp.remove"
	actAPISet          = "server.api.set"
	actAPIRemove       = "server.api.remove"
	actAPITest         = "server.api.test"
	actServerTest      = "server.test"
	actRateReset       = "server.rate_reset"
	actComparisonSet   = "comparison.set"
	actDashboardSet    = "dashboard.set"
	actLinkCreate      = "link.create"
	actLinkUpdate      = "link.update"
	actLinkDelete      = "link.delete"
	actLinkReorder     = "link.reorder"
	actTextCreate      = "text.create"
	actTextUpdate      = "text.update"
	actTextDelete      = "text.delete"
	actTextReorder     = "text.reorder"
	actRetentionSet    = "retention.set"
	actUserCreate      = "user.create"
	actUserDisable     = "user.disable"
	actUserEnable      = "user.enable"
	actUserUnlock      = "user.unlock"
	actUserDelete      = "user.delete"
	actUserSetPassword = "user.set_password"
	actGraphCreate     = "graph.create"
	actGraphUpdate     = "graph.update"
	actGraphRename     = "graph.rename"
	actGraphDelete     = "graph.delete"
)

// DefaultRetentionTimeout bounds the row count behind a retention preview
// ("up to N rows"). It stays under the HTTP server's write timeout, so a
// count that takes too long is answered with 503 rather than a cut
// connection.
const DefaultRetentionTimeout = 20 * time.Second

// Time budgets of a mutation once its "requested" row is written. They
// replace the request's own context, which the client can cancel.
const (
	// mutationTimeout is for ordinary changes (a few statements).
	mutationTimeout = 20 * time.Second
	// retentionApplyTimeout is for applying a retention change, which
	// rewrites TimescaleDB policies on several relations and may wait for
	// their locks. It is separate from, and far longer than, the row
	// count's budget.
	retentionApplyTimeout = 2 * time.Minute
	// auditTimeout bounds writing the outcome row.
	auditTimeout = 5 * time.Second
)

// services are the domain services behind the management endpoints.
type services struct {
	servers   *adminsvc.Servers
	tester    *adminsvc.Tester
	deviceAPI *adminsvc.DeviceAPI
	settings  *adminsvc.Settings
	content   *adminsvc.Content
	retention *adminsvc.Retention
	users     *adminsvc.Users
	audit     *adminsvc.Audit
	health    *adminsvc.Health
	graphs    *adminsvc.Graphs
}

func newServices(d Deps, h *Handler) services {
	st := d.Store
	tester := adminsvc.NewTester(st, d.Prober, d.Poller, d.Box)
	tester.SetClock(d.Now)
	deviceAPI := adminsvc.NewDeviceAPI(st, d.Box, d.APIPoller)
	deviceAPI.SetClock(d.Now)
	retention := adminsvc.NewRetention(st)
	retention.CountTimeout = d.RetentionTimeout
	return services{
		servers:   adminsvc.NewServers(st, d.Box),
		tester:    tester,
		deviceAPI: deviceAPI,
		settings:  adminsvc.NewSettings(st),
		content:   adminsvc.NewContent(st),
		retention: retention,
		users:     adminsvc.NewUsers(st, d.Sessions, d.Hasher, h.siteTitle),
		audit:     adminsvc.NewAudit(st),
		health: adminsvc.NewHealth(adminsvc.HealthDeps{Store: st, NetworkMode: d.NetworkMode, Interface: d.Interface,
			HWTS: d.HWTS, Now: d.Now}),
		graphs: adminsvc.NewGraphs(st),
	}
}

// routes registers the management endpoints. Each goes through h.full, so
// no handler below runs without a fully authenticated, password-changed
// account; the CSRF layer wraps the whole mux.
func (h *Handler) routes(mux *routeMux) {
	handle := func(pattern string, fn userHandler) { mux.Handle(pattern, h.full(false, fn)) }

	handle("GET /api/admin/servers", h.serverList)
	handle("POST /api/admin/servers", h.serverCreate)
	handle("GET /api/admin/servers/{id}", h.serverGet)
	handle("PATCH /api/admin/servers/{id}", h.serverPatch)
	handle("DELETE /api/admin/servers/{id}", h.serverDelete)
	handle("GET /api/admin/servers/{id}/snmp", h.snmpGet)
	handle("PUT /api/admin/servers/{id}/snmp", h.snmpPut)
	handle("DELETE /api/admin/servers/{id}/snmp", h.snmpDelete)
	handle("GET /api/admin/servers/{id}/api", h.apiGet)
	handle("PUT /api/admin/servers/{id}/api", h.apiPut)
	handle("DELETE /api/admin/servers/{id}/api", h.apiDelete)
	handle("POST /api/admin/servers/{id}/api/test", h.apiTest)
	handle("POST /api/admin/servers/{id}/test", h.serverTest)
	handle("POST /api/admin/servers/{id}/rate-reset", h.rateReset)

	handle("GET /api/admin/comparison", h.comparisonGet)
	handle("PUT /api/admin/comparison", h.comparisonPut)
	handle("GET /api/admin/dashboard", h.dashboardGet)
	handle("PUT /api/admin/dashboard", h.dashboardPut)

	handle("GET /api/admin/links", h.linkList)
	handle("POST /api/admin/links", h.linkCreate)
	handle("PUT /api/admin/links/{id}", h.linkUpdate)
	handle("DELETE /api/admin/links/{id}", h.linkDelete)
	handle("POST /api/admin/links/order", h.linkReorder)
	handle("GET /api/admin/texts", h.textList)
	handle("POST /api/admin/texts", h.textCreate)
	handle("PUT /api/admin/texts/{id}", h.textUpdate)
	handle("DELETE /api/admin/texts/{id}", h.textDelete)
	handle("POST /api/admin/texts/order", h.textReorder)
	handle("POST /api/admin/texts/preview", h.textPreview)

	handle("GET /api/admin/retention", h.retentionList)
	handle("POST /api/admin/retention", h.retentionSet)

	handle("GET /api/admin/users", h.userList)
	handle("POST /api/admin/users", h.userCreate)
	handle("POST /api/admin/users/{id}/disable", h.userDisable)
	handle("POST /api/admin/users/{id}/enable", h.userEnable)
	handle("POST /api/admin/users/{id}/unlock", h.userUnlock)
	handle("POST /api/admin/users/{id}/password", h.userSetPassword)
	handle("DELETE /api/admin/users/{id}", h.userDelete)

	handle("GET /api/admin/graphs", h.graphList)
	handle("POST /api/admin/graphs", h.graphCreate)
	handle("GET /api/admin/graphs/{slug}", h.graphGet)
	handle("PATCH /api/admin/graphs/{slug}", h.graphPatch)
	handle("POST /api/admin/graphs/{slug}/rename", h.graphRename)
	handle("DELETE /api/admin/graphs/{slug}", h.graphDelete)
	handle("GET /api/admin/graphs/{slug}/preview.png", h.graphPreview)

	handle("GET /api/admin/audit", h.auditList)
	handle("GET /api/admin/health", h.healthGet)
}

// pathID returns the positive integer id of the path, or answers 404: a
// path that names no possible object is simply not found.
func pathID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		notFound(w)
		return 0, false
	}
	return id, true
}

func notFound(w http.ResponseWriter) {
	writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found", "code": "not_found"})
}

func objectID(kind string, id int64) string { return kind + ":" + strconv.FormatInt(id, 10) }

// fail maps a service error to its response. Only validation and conflict
// messages, which the services word for the administrator and which never
// contain a secret, reach the client; everything unexpected is a generic
// 500 with the correlation id of its log line.
func (h *Handler) fail(w http.ResponseWriter, err error) { h.failID(w, err, "") }

// failID is fail with the correlation id to use for an internal error.
func (h *Handler) failID(w http.ResponseWriter, err error, id string) {
	var ves adminval.Errors
	var ve *adminval.Error
	var ce *adminsvc.ConflictError
	var cd *adminsvc.CooldownError
	switch {
	case errors.As(err, &ves):
		fields := make(map[string]string, len(ves))
		for _, e := range ves {
			fields[e.Field] = e.Msg
		}
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "validation failed", "code": "validation", "fields": fields})
	case errors.As(err, &ve):
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "validation failed", "code": "validation",
			"fields": map[string]string{ve.Field: ve.Msg}})
	case errors.Is(err, adminsvc.ErrNotFound):
		notFound(w)
	case errors.Is(err, store.ErrRetentionInconsistent):
		// The one failure that is not "nothing changed": say so, with the
		// id under which the log has the details.
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "the retention change " + retentionInconsistent,
			"code": "retention_inconsistent", "id": h.logInternal("retention", err, id)})
	case errors.Is(err, adminsvc.ErrVersion):
		writeJSON(w, http.StatusConflict, map[string]string{"error": adminsvc.ErrVersion.Msg, "code": "version_mismatch"})
	case errors.Is(err, adminsvc.ErrGraphVersion):
		writeJSON(w, http.StatusConflict, map[string]string{"error": adminsvc.ErrGraphVersion.Msg, "code": "version_mismatch"})
	case errors.As(err, &ce):
		writeJSON(w, http.StatusConflict, map[string]string{"error": ce.Msg, "code": "conflict"})
	case errors.Is(err, adminsvc.ErrConflict):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "conflict", "code": "conflict"})
	case errors.Is(err, adminsvc.ErrConfirmRequired):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "this change deletes data and needs confirmation", "code": "confirm_required"})
	case errors.Is(err, adminsvc.ErrBusy):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "a test of this server is already running", "code": "busy"})
	case errors.Is(err, adminsvc.ErrSelf):
		writeJSON(w, http.StatusConflict, map[string]string{"error": "not allowed on your own account", "code": "self"})
	case errors.As(err, &cd):
		secs := int64((cd.RetryAfter + time.Second - 1) / time.Second)
		w.Header().Set("Retry-After", strconv.FormatInt(max(secs, 1), 10))
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "this server was tested a moment ago; try again shortly", "code": "cooldown"})
	case errors.Is(err, context.DeadlineExceeded):
		h.log.Warn("admin: request timed out", "err", err, "id", id)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "the operation took too long and was stopped", "code": "timeout"})
	default:
		h.internalID(w, "admin api", err, id)
	}
}

// failureReason is the audit reason of a failed mutation: the same fixed
// or service-worded texts the client gets, never a raw internal error.
func failureReason(err error) string {
	var ves adminval.Errors
	var ve *adminval.Error
	var ce *adminsvc.ConflictError
	switch {
	case errors.As(err, &ves):
		// A message may quote a short piece of the input (an unknown
		// series name); the reason is bounded so a request cannot bloat
		// the log.
		return clip("invalid: "+ves.Error(), maxReason)
	case errors.As(err, &ve):
		return clip("invalid "+ve.Field+": "+ve.Msg, maxReason)
	case errors.Is(err, adminsvc.ErrNotFound):
		return "not found"
	case errors.Is(err, store.ErrRetentionInconsistent):
		return retentionInconsistent
	case errors.As(err, &ce):
		return ce.Msg
	case errors.Is(err, adminsvc.ErrConflict):
		return "conflict"
	case errors.Is(err, adminsvc.ErrConfirmRequired):
		return "confirmation required"
	case errors.Is(err, adminsvc.ErrBusy):
		return "a test of this server is already running"
	case errors.Is(err, adminsvc.ErrSelf):
		return "not allowed on one's own account"
	case errors.Is(err, adminsvc.ErrCooldown):
		return "tested a moment ago (cooldown)"
	case errors.Is(err, context.DeadlineExceeded):
		return "timed out"
	}
	return "internal error"
}

// retentionInconsistent is the audit reason, and the end of the response
// message, of a retention change whose apply failed and whose undo failed
// too. Unlike every other failure it does not mean "nothing changed".
const retentionInconsistent = "failed and could not be fully undone; policies may differ from the setting"

// maxReason bounds an audit reason built from a validation message.
const maxReason = 300

// clip cuts s to at most n bytes of valid UTF-8.
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n], "") + "…"
}

// result is what a mutation hands back to mutate.
type result struct {
	object string // the audit object, when it is only known after the call (a new id)
	code   int    // response status; 0 is 200
	body   any    // response body
	change adminsvc.Change
	// errBody replaces the generic error body when the call fails (the
	// retention preview that comes with "confirmation required").
	errBody func(w http.ResponseWriter)
}

// mutate runs an ordinary mutation (mutationTimeout).
func (h *Handler) mutate(w http.ResponseWriter, r *http.Request, u store.AdminUser, action, object string,
	fn func(ctx context.Context) (result, error)) {
	h.mutateWithin(w, r, u, action, object, mutationTimeout, fn)
}

// mutateWithin runs a mutation between its two audit rows (see the top of
// this file): the "requested" row first, failing closed, then fn, then the
// outcome row with the secret-free diff of fn's change.
//
// The "requested" row is written on the request's context: a client that
// has already gone changes nothing. From then on the client has no say:
// fn runs on a context that keeps the request's values but not its
// cancellation, limited by budget, so a change is never cut off half-way
// by a closed connection, and what the audit log says happened did.
func (h *Handler) mutateWithin(w http.ResponseWriter, r *http.Request, u store.AdminUser, action, object string,
	budget time.Duration, fn func(ctx context.Context) (result, error)) {
	rid := newID()
	w.Header().Set("X-Request-ID", rid)
	req := event{actorID: u.ID, actorName: u.Username, action: action, object: r.Method + " " + r.URL.Path,
		result: resRequested, requestID: rid}
	if err := h.audit(r.Context(), r, req); err != nil {
		h.internalID(w, "audit", err, rid)
		return
	}
	detached := context.WithoutCancel(r.Context())
	mctx, cancel := context.WithTimeout(detached, budget)
	res, err := fn(mctx)
	cancel()

	actx, cancel := context.WithTimeout(detached, auditTimeout)
	defer cancel()
	out := event{actorID: u.ID, actorName: u.Username, action: action, object: object, requestID: rid}
	if res.object != "" {
		out.object = res.object
	}
	var diff map[string]any
	var diffErr error
	if res.change.Before != nil || res.change.After != nil {
		// On an error diff is nil: an unredacted diff is never written.
		diff, diffErr = res.change.Diff()
	}
	if err != nil {
		// A call can fail after it changed something (an account disabled
		// whose sessions could not be ended): the diff is recorded then too.
		out.result, out.reason, out.diff = resFailure, failureReason(err), diff
		_ = h.audit(actx, r, out)
		if res.errBody != nil {
			res.errBody(w)
			return
		}
		h.failID(w, err, rid)
		return
	}
	if diffErr != nil {
		out.result, out.reason = resFailure, "the change was applied, but its audit diff could not be built"
		_ = h.audit(actx, r, out)
		h.internalID(w, "audit diff", diffErr, rid)
		return
	}
	out.result, out.diff = resSuccess, diff
	if err := h.audit(actx, r, out); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{
			"error": "the change was applied, but its outcome could not be recorded in the audit log",
			"code":  "internal", "id": h.logInternal("audit outcome of "+action, err, rid)})
		return
	}
	code := res.code
	if code == 0 {
		code = http.StatusOK
	}
	writeJSON(w, code, res.body)
}

// reauth checks the acting admin's current password, and a TOTP code when
// the account has two-factor authentication, before a change that needs
// re-authentication. The attempt is claimed against the
// actor's failure counter like a login, so it is throttled and can lock
// the account; any credential failure is the generic 401 of every
// credential check and is audited under action. It reports whether the
// request may go on; if not, the response is written.
//
// The order is: password, then validate, then the TOTP code. validate
// checks the request's other fields (nil: nothing to check). It runs only
// after the password is verified, so nobody without the password learns
// anything from it, and before the code is consumed, so a mistyped form
// does not cost the administrator a code (a code is accepted once and the
// next comes up to 30 s later). What it can report (format and policy
// rules, an unknown id) is no more than the session alone can read, so it
// is no oracle for the second factor. A validation failure is not a
// credential failure: the attempt's charge is taken back.
func (h *Handler) reauth(w http.ResponseWriter, r *http.Request, u store.AdminUser, action, password, code string, validate func() error) bool {
	if !h.allowAuth(w, r) {
		return false
	}
	a, ok := h.claim(w, r, u, action, true, password)
	if !ok {
		return false
	}
	defer a.release()
	if _, done := h.checkPassword(w, r, a, password, action, "wrong current password"); done {
		return false
	}
	if validate != nil {
		if err := validate(); err != nil {
			_ = h.audit(r.Context(), r, event{actorID: u.ID, actorName: u.Username, action: action, object: r.Method + " " + r.URL.Path,
				result: resFailure, reason: failureReason(err)})
			h.fail(w, err)
			return false
		}
	}
	if u.TOTPEnc != nil {
		valid, err := h.verifyTOTPCode(r.Context(), u, code)
		if err != nil {
			h.internal(w, "verify totp", err)
			return false
		}
		if !valid {
			a.fail(r.Context(), r, action, "totp replay or invalid code")
			h.failInvalid(w)
			return false
		}
	}
	a.succeed()
	return true
}

// deleted is the body of a successful delete.
var deleted = map[string]string{"status": "deleted"}

// extendWrite moves the connection's write deadline for a request that may
// legitimately take longer than the server's write timeout ("test now").
// Where the deadline cannot be set (a test recorder) nothing happens.
func extendWrite(w http.ResponseWriter, d time.Duration) {
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(d))
}
