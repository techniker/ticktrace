package admin

import (
	"context"
	"errors"
	"net/http"
	"time"

	"sixtopia.net/ticktrace/internal/adminsvc"
	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/store"
)

type modeReq struct {
	Mode string `json:"mode"`
}

func (h *Handler) comparisonGet(w http.ResponseWriter, r *http.Request, _ store.AdminUser) {
	mode, err := h.svc.settings.ComparisonMode(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, modeReq{Mode: mode})
}

func (h *Handler) comparisonPut(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	var req modeReq
	if !decode(w, r, &req) {
		return
	}
	h.mutate(w, r, u, actComparisonSet, "settings:"+adminval.ComparisonModeKey, func(ctx context.Context) (result, error) {
		ch, err := h.svc.settings.SetComparisonMode(ctx, req.Mode)
		return result{body: modeReq{Mode: req.Mode}, change: ch}, err
	})
}

func (h *Handler) dashboardGet(w http.ResponseWriter, r *http.Request, _ store.AdminUser) {
	v, err := h.svc.settings.Dashboard(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

type dashboardReq struct {
	Values map[string]string `json:"values"`
}

// dashboardPut stores several dashboard settings at once, all or none.
func (h *Handler) dashboardPut(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	var req dashboardReq
	if !decode(w, r, &req) {
		return
	}
	h.mutate(w, r, u, actDashboardSet, "settings:dashboard", func(ctx context.Context) (result, error) {
		if len(req.Values) == 0 {
			return result{}, adminval.Invalid("values", "name at least one setting")
		}
		v, ch, err := h.svc.settings.SetDashboard(ctx, req.Values)
		return result{body: v, change: ch}, err
	})
}

func (h *Handler) retentionList(w http.ResponseWriter, r *http.Request, _ store.AdminUser) {
	list, err := h.svc.retention.List(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"series": list})
}

// retentionReq changes the retention of one series. Retention is "30d",
// a Go duration such as "720h", or "forever" (agg_1h only).
type retentionReq struct {
	Series    string `json:"series"`
	Retention string `json:"retention"`
	// Preview returns what the change would do ("up to N rows" deleted)
	// without applying it. Confirm applies a change that deletes data;
	// without it such a change is refused with the preview (409).
	Preview bool `json:"preview"`
	Confirm bool `json:"confirm"`
}

// retentionSet previews or applies a retention change.
//
// The row count behind "up to N rows" is exact and can be slow on a large
// table; it has its own budget (Deps.RetentionTimeout, in the service). A
// preview, or a change still lacking confirmation, answers 503 when the
// count takes longer. A preview changes nothing and is not audited.
//
// Applying has a separate, generous budget (retentionApplyTimeout) on a
// context the client cannot cancel, and does not depend on the count: a
// confirmed change whose count runs out of time is applied without it.
// The connection's write deadline is moved to cover all of it, including
// the store's undo of a failed apply. One change is applied at a time; a
// second one meanwhile is 409 "another retention change is running".
func (h *Handler) retentionSet(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	var req retentionReq
	if !decode(w, r, &req) {
		return
	}
	set := func(ctx context.Context) (adminsvc.RetentionResult, adminsvc.Change, error) {
		d, err := adminval.ParseRetention(req.Retention)
		if err != nil {
			return adminsvc.RetentionResult{}, adminsvc.Change{}, err
		}
		return h.svc.retention.Set(ctx, req.Series, d, req.Preview, req.Confirm && !req.Preview)
	}
	if req.Preview {
		res, _, err := set(r.Context())
		if err != nil {
			h.fail(w, err)
			return
		}
		writeJSON(w, http.StatusOK, res)
		return
	}
	// The series is named in the audit object only when it is a real one.
	object := "retention"
	if _, ok := store.DefaultRetention[store.Series(req.Series)]; ok {
		object = "retention:" + req.Series
	}
	// Count, apply, a possible undo of a failed apply, the outcome row.
	extendWrite(w, h.retentionTimeout+retentionApplyTimeout+store.RetentionUndoTimeout+auditTimeout+10*time.Second)
	h.mutateWithin(w, r, u, actRetentionSet, object, h.retentionTimeout+retentionApplyTimeout, func(ctx context.Context) (result, error) {
		res, ch, err := set(ctx)
		if errors.Is(err, adminsvc.ErrConfirmRequired) {
			return result{errBody: func(w http.ResponseWriter) {
				writeJSON(w, http.StatusConflict, map[string]any{"error": "this change deletes data and needs confirmation",
					"code": "confirm_required", "preview": res})
			}}, err
		}
		return result{body: res, change: ch}, err
	})
}
