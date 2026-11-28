package admin

import (
	"context"
	"net/http"
	"time"

	"sixtopia.net/ticktrace/internal/adminsvc"
	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/store"
)

// apiGet returns the device API block of a server: the settings, the
// password only as "set" or "not set", and the status of the last poll.
func (h *Handler) apiGet(w http.ResponseWriter, r *http.Request, _ store.AdminUser) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	v, err := h.svc.deviceAPI.Get(r.Context(), id)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"api": v})
}

// apiReq is the device API block plus the version of the server it is for.
type apiReq struct {
	adminsvc.DeviceAPIInput
	ServerVersion *string `json:"server_version"`
}

// apiPut creates or replaces the device API block. Like the SNMP block it
// names the server version it was entered for (server_version or
// If-Match); the password is write-only (left out or null keeps the stored
// one while the base URL stays the same).
func (h *Handler) apiPut(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in apiReq
	if !decode(w, r, &in) {
		return
	}
	version := ifMatch(r)
	if in.ServerVersion != nil {
		version = *in.ServerVersion
	}
	h.mutate(w, r, u, actAPISet, objectID("server", id), func(ctx context.Context) (result, error) {
		if _, err := h.svc.deviceAPI.Get(ctx, id); err != nil {
			return result{}, err
		}
		if version == "" {
			return result{}, adminval.Invalid("server_version", "is required: send the version of the server as you last read it")
		}
		v, ch, err := h.svc.deviceAPI.Set(ctx, id, in.DeviceAPIInput, version)
		return result{body: map[string]any{"api": v}, change: ch}, err
	})
}

func (h *Handler) apiDelete(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	id, ok := pathID(w, r)
	if !ok || !noBody(w, r) {
		return
	}
	h.mutate(w, r, u, actAPIRemove, objectID("server", id), func(ctx context.Context) (result, error) {
		ch, err := h.svc.deviceAPI.Remove(ctx, id)
		return result{body: map[string]any{"api": nil}, change: ch}, err
	})
}

// apiTest reads the device once with the stored settings and shows the
// decoded data and the certificate it presented (for pinning). It stores
// nothing but sends requests with the stored credentials, so it is audited
// like a mutation.
func (h *Handler) apiTest(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	id, ok := pathID(w, r)
	if !ok || !noBody(w, r) {
		return
	}
	extendWrite(w, h.testTimeout+15*time.Second)
	h.mutateWithin(w, r, u, actAPITest, objectID("server", id), h.testTimeout, func(ctx context.Context) (result, error) {
		res, err := h.svc.deviceAPI.Test(ctx, id)
		return result{body: res}, err
	})
}
