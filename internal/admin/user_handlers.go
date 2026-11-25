package admin

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"sixtopia.net/ticktrace/internal/adminsvc"
	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/store"
)

func (h *Handler) userList(w http.ResponseWriter, r *http.Request, _ store.AdminUser) {
	list, err := h.svc.users.List(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	if list == nil {
		list = []adminsvc.UserView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": list})
}

// reauthFields are the acting admin's own credentials in the body of a
// request that needs re-authentication: the current
// password, and a TOTP code if the account has two-factor authentication.
type reauthFields struct {
	CurrentPassword string `json:"current_password"`
	Code            string `json:"code"`
}

// userCreateReq carries the initial password, which the new user must
// change at first login. adminsvc.Secret never prints or logs its value.
type userCreateReq struct {
	reauthFields
	Username string          `json:"username"`
	Password adminsvc.Secret `json:"password"`
}

// userCreate adds an admin account. It needs the acting admin's current
// password (and TOTP code): a stolen session must not be able to create
// itself a lasting account.
func (h *Handler) userCreate(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	var req userCreateReq
	if !decode(w, r, &req) {
		return
	}
	check := func() error { return h.svc.users.CheckCreate(r.Context(), req.Username, req.Password) }
	if !h.reauth(w, r, u, actUserCreate, req.CurrentPassword, req.Code, check) {
		return
	}
	h.mutate(w, r, u, actUserCreate, "user", func(ctx context.Context) (result, error) {
		v, ch, err := h.svc.users.Create(ctx, u.ID, req.Username, req.Password)
		if err != nil {
			return result{}, err
		}
		return result{object: UserObject(v.Username), code: http.StatusCreated, body: v, change: ch}, nil
	})
}

// userObject names account id for the audit log before the change: by name
// when it exists, by id otherwise (a request for an unknown id).
func (h *Handler) userObject(ctx context.Context, id int64) string {
	if t, found, err := h.st.AdminUserSummaryByID(ctx, id); err == nil && found {
		return UserObject(t.Username)
	}
	return "user:#" + strconv.FormatInt(id, 10)
}

// userChange runs one of the account changes that take only the id.
func (h *Handler) userChange(w http.ResponseWriter, r *http.Request, u store.AdminUser, action string,
	fn func(ctx context.Context, actorID, id int64) (adminsvc.UserView, adminsvc.Change, error)) {
	id, ok := pathID(w, r)
	if !ok || !noBody(w, r) {
		return
	}
	h.mutate(w, r, u, action, h.userObject(r.Context(), id), func(ctx context.Context) (result, error) {
		v, ch, err := fn(ctx, u.ID, id)
		return result{body: v, change: ch}, err
	})
}

// userDisable disables an account and ends its sessions. Not one's own
// account, and not the last enabled and unlocked admin.
func (h *Handler) userDisable(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	h.userChange(w, r, u, actUserDisable, h.svc.users.Disable)
}

// userEnable re-enables a disabled account. It does not unlock: for an
// account that is (also) locked the response carries a "notice" saying it
// still cannot log in, and "locked" stays true until userUnlock.
func (h *Handler) userEnable(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	h.userChange(w, r, u, actUserEnable, h.svc.users.Enable)
}

// userUnlock lifts the lock the login throttle put on an account after too
// many consecutive failed logins, and clears its failure counter and
// delay. It does not enable a disabled account.
func (h *Handler) userUnlock(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	h.userChange(w, r, u, actUserUnlock, h.svc.users.Unlock)
}

func (h *Handler) userDelete(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	h.userChange(w, r, u, actUserDelete, func(ctx context.Context, actorID, id int64) (adminsvc.UserView, adminsvc.Change, error) {
		ch, err := h.svc.users.Delete(ctx, actorID, id)
		return adminsvc.UserView{}, ch, err
	})
}

type userPasswordReq struct {
	reauthFields
	Password adminsvc.Secret `json:"password"`
}

// userSetPassword sets another account's password: the user must change it
// at the next login, a lockout is cleared and the account's sessions end.
// One's own password is changed with change-password. Like creating a
// user it needs the acting admin's current password (and TOTP code):
// otherwise a stolen session could take over any other account.
func (h *Handler) userSetPassword(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req userPasswordReq
	if !decode(w, r, &req) {
		return
	}
	check := func() error { return h.svc.users.CheckSetPassword(r.Context(), u.ID, id, req.Password) }
	if !h.reauth(w, r, u, actUserSetPassword, req.CurrentPassword, req.Code, check) {
		return
	}
	h.mutate(w, r, u, actUserSetPassword, h.userObject(r.Context(), id), func(ctx context.Context) (result, error) {
		v, ch, err := h.svc.users.SetPassword(ctx, u.ID, id, req.Password)
		return result{body: v, change: ch}, err
	})
}

// maxFilter bounds an audit filter value.
const maxFilter = 256

// auditParams are the query parameters of the audit log listing.
var auditParams = map[string]bool{"actor": true, "action": true, "result": true, "from": true, "to": true, "limit": true, "cursor": true}

// auditQuery parses the listing's query: actor (exact name), action (exact,
// or a prefix ending in "*"), result (success or failure), from and to
// (RFC 3339; from inclusive, to exclusive), limit (1-200) and cursor (the
// next_cursor of the previous page). Unknown parameters are refused, so a
// misspelt filter is not silently ignored.
func auditQuery(v url.Values) (adminsvc.AuditQuery, error) {
	for k, vals := range v {
		if !auditParams[k] {
			return adminsvc.AuditQuery{}, adminval.Invalid("query", "unknown parameter")
		}
		if len(vals) != 1 {
			return adminsvc.AuditQuery{}, adminval.Invalid(k, "given more than once")
		}
	}
	q := adminsvc.AuditQuery{Actor: v.Get("actor"), Action: v.Get("action"), Result: v.Get("result"), Cursor: v.Get("cursor")}
	// The filters go to the database as text parameters: no NUL (which
	// PostgreSQL refuses with an error), no invalid UTF-8, no control
	// characters, and no longer than any stored value could be.
	for name, s := range map[string]string{"actor": q.Actor, "action": q.Action, "result": q.Result, "cursor": q.Cursor} {
		if !utf8.ValidString(s) || strings.IndexFunc(s, unicode.IsControl) >= 0 || len(s) > maxFilter {
			return adminsvc.AuditQuery{}, adminval.Invalid(name, "is not a valid filter value")
		}
	}
	if s := v.Get("limit"); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 {
			return q, adminval.Invalid("limit", "must be 1 to %d", adminsvc.MaxAuditPage)
		}
		q.Limit = n
	} else if v.Has("limit") {
		return q, adminval.Invalid("limit", "must be 1 to %d", adminsvc.MaxAuditPage)
	}
	for name, dst := range map[string]*time.Time{"from": &q.From, "to": &q.To} {
		s := v.Get(name)
		if s == "" {
			continue
		}
		t, err := time.Parse(time.RFC3339Nano, s)
		// 1970 to 2200: inside what Unix nanoseconds (int64, to 2262) and
		// the database hold, with room to spare.
		if err != nil || t.UTC().Year() < 1970 || t.UTC().Year() > 2200 {
			return q, adminval.Invalid(name, "want an RFC 3339 time between 1970 and 2200, such as 2026-11-24T12:00:00Z")
		}
		*dst = t
	}
	return q, nil
}

// auditList returns one page of the audit log, newest first. The log is
// read-only here: no route changes or deletes an entry.
func (h *Handler) auditList(w http.ResponseWriter, r *http.Request, _ store.AdminUser) {
	q, err := auditQuery(r.URL.Query())
	if err != nil {
		h.fail(w, err)
		return
	}
	page, err := h.svc.audit.Page(r.Context(), q)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

// healthGet returns the measurement health page: host clock, timestamp
// sources, network mode and interface, the NIC's hardware timestamping
// capability, recent SNMP errors and kiss-o'-death events, and the servers
// under a back-off (candidates for a RATE reset).
func (h *Handler) healthGet(w http.ResponseWriter, r *http.Request, _ store.AdminUser) {
	v, err := h.svc.health.Get(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}
