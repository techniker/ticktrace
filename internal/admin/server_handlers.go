package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"sixtopia.net/ticktrace/internal/adminsvc"
	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/store"
)

// optInt64 is an optional, nullable number of a PATCH body: left out (keep
// the stored value), null (clear it) or a number.
type optInt64 struct {
	set bool
	v   *int64
}

func (o *optInt64) UnmarshalJSON(b []byte) error {
	o.set = true
	if string(b) == "null" {
		o.v = nil
		return nil
	}
	var n int64
	if err := json.Unmarshal(b, &n); err != nil {
		return err
	}
	o.v = &n
	return nil
}

func (o optInt64) apply(dst **int64) {
	if o.set {
		*dst = o.v
	}
}

// serverFields is the body of a server create or patch. Every field is
// optional: a patch keeps what is left out, a create takes the defaults
// (port 123, interval 64 s, enabled, not public, not the reference, no
// limits). A limit given as null is removed.
type serverFields struct {
	Host        *string `json:"host"`
	Port        *int    `json:"port"`
	Label       *string `json:"label"`
	Description *string `json:"description"`
	Enabled     *bool   `json:"enabled"`
	Public      *bool   `json:"public"`
	Reference   *bool   `json:"reference"`
	IntervalS   *int    `json:"interval_s"`
	// Version is the "version" of the server as the client last read it;
	// required for a patch (or the If-Match header), not used by a create.
	Version *string `json:"version"`
	Limits  *struct {
		OffsetNs   optInt64 `json:"offset_ns"`
		RootDistNs optInt64 `json:"root_dist_ns"`
		DelayNs    optInt64 `json:"delay_ns"`
		TempC      optInt64 `json:"temp_c"`
	} `json:"limits"`
}

func setIf[T any](dst, src *T) {
	if src != nil {
		*dst = *src
	}
}

// merge lays the given fields over in. The services replace every field of
// a server, so a patch is merged onto the stored record first.
func (f serverFields) merge(in adminsvc.ServerInput) adminsvc.ServerInput {
	setIf(&in.Host, f.Host)
	setIf(&in.Port, f.Port)
	setIf(&in.Label, f.Label)
	setIf(&in.Description, f.Description)
	setIf(&in.Enabled, f.Enabled)
	setIf(&in.Public, f.Public)
	setIf(&in.Reference, f.Reference)
	setIf(&in.IntervalS, f.IntervalS)
	if l := f.Limits; l != nil {
		l.OffsetNs.apply(&in.Limits.OffsetNs)
		l.RootDistNs.apply(&in.Limits.RootDistNs)
		l.DelayNs.apply(&in.Limits.DelayNs)
		l.TempC.apply(&in.Limits.TempC)
	}
	return in
}

// inputOf is the stored record in the services' input form.
func inputOf(v adminsvc.ServerView) adminsvc.ServerInput {
	return adminsvc.ServerInput{Host: v.Host, Port: int(v.Port), Label: v.Label, Description: v.Description,
		Enabled: v.Enabled, Public: v.Public, Reference: v.Reference, IntervalS: v.IntervalS, Limits: v.Limits}
}

func (h *Handler) serverList(w http.ResponseWriter, r *http.Request, _ store.AdminUser) {
	list, err := h.svc.servers.List(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	if list == nil {
		list = []adminsvc.ServerView{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": list})
}

func (h *Handler) serverGet(w http.ResponseWriter, r *http.Request, _ store.AdminUser) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	v, err := h.svc.servers.Get(r.Context(), id)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (h *Handler) serverCreate(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	var f serverFields
	if !decode(w, r, &f) {
		return
	}
	in := f.merge(adminsvc.ServerInput{Enabled: true})
	h.mutate(w, r, u, actServerCreate, "server", func(ctx context.Context) (result, error) {
		v, ch, err := h.svc.servers.Create(ctx, in)
		if err != nil {
			return result{}, err
		}
		return result{object: objectID("server", v.ID), code: http.StatusCreated, body: v, change: ch}, nil
	})
}

// serverPatch changes the given fields of a server. The services replace a
// whole record, so the patch is merged onto the stored one; to keep two
// administrators from overwriting each other's changes that way, the
// request must name the version it was based on (the "version" of the
// server as read, in the body or as If-Match). If the stored record has
// another version by the time it is locked for the update, nothing changes
// and the answer is 409 "version_mismatch".
func (h *Handler) serverPatch(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var f serverFields
	if !decode(w, r, &f) {
		return
	}
	version := ifMatch(r)
	if f.Version != nil {
		version = *f.Version
	}
	h.mutate(w, r, u, actServerUpdate, objectID("server", id), func(ctx context.Context) (result, error) {
		cur, err := h.svc.servers.Get(ctx, id)
		if err != nil {
			return result{}, err
		}
		if version == "" {
			return result{}, adminval.Invalid("version", "is required: send the version of the server as you last read it")
		}
		if cur.Version != version {
			return result{}, adminsvc.ErrVersion
		}
		v, ch, err := h.svc.servers.Update(ctx, id, f.merge(inputOf(cur)), version)
		return result{body: v, change: ch}, err
	})
}

func (h *Handler) serverDelete(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	id, ok := pathID(w, r)
	if !ok || !noBody(w, r) {
		return
	}
	h.mutate(w, r, u, actServerDelete, objectID("server", id), func(ctx context.Context) (result, error) {
		ch, err := h.svc.servers.Delete(ctx, id)
		return result{body: deleted, change: ch}, err
	})
}

// snmpGet returns the SNMP block of a server: the settings, and for each
// credential only whether one is stored ("set" or "not set").
func (h *Handler) snmpGet(w http.ResponseWriter, r *http.Request, _ store.AdminUser) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	v, err := h.svc.servers.Get(r.Context(), id)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"snmp": v.SNMP})
}

// snmpReq is the SNMP block plus the version of the server it is for.
// ("version" is the SNMP version, hence the longer name.)
type snmpReq struct {
	adminsvc.SNMPInput
	// ServerVersion is the "version" of the server as the client last read
	// it (or the If-Match header); required.
	ServerVersion *string `json:"server_version"`
}

// ifMatch returns the version of an If-Match header, "" if there is none.
func ifMatch(r *http.Request) string {
	return strings.Trim(strings.TrimPrefix(strings.TrimSpace(r.Header.Get("If-Match")), "W/"), `"`)
}

// snmpPut creates or replaces the SNMP block. The request must name the
// version of the server record the credentials were entered for
// (server_version, or If-Match); if the server has changed since (another
// host, say), nothing is stored and the answer is 409 "version_mismatch",
// so credentials are never saved against a host the administrator did not
// see. Credentials are write-only: a
// credential left out or null keeps the stored one (same version only), an
// empty one is refused. There is no implicit way to clear a credential:
// the block cannot work without it, so clearing means removing the block
// (DELETE), which is explicit and audited.
func (h *Handler) snmpPut(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var in snmpReq
	if !decode(w, r, &in) {
		return
	}
	version := ifMatch(r)
	if in.ServerVersion != nil {
		version = *in.ServerVersion
	}
	h.mutate(w, r, u, actSNMPSet, objectID("server", id), func(ctx context.Context) (result, error) {
		if _, err := h.svc.servers.Get(ctx, id); err != nil {
			return result{}, err
		}
		if version == "" {
			return result{}, adminval.Invalid("server_version", "is required: send the version of the server as you last read it")
		}
		v, ch, err := h.svc.servers.SetSNMP(ctx, id, in.SNMPInput, version)
		return result{body: v, change: ch}, err
	})
}

func (h *Handler) snmpDelete(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	id, ok := pathID(w, r)
	if !ok || !noBody(w, r) {
		return
	}
	h.mutate(w, r, u, actSNMPRemove, objectID("server", id), func(ctx context.Context) (result, error) {
		v, ch, err := h.svc.servers.RemoveSNMP(ctx, id)
		return result{body: v, change: ch}, err
	})
}

// serverTest runs "test now": one NTP burst and one SNMP poll of a
// configured server, addressed by its id only. The request has no body and
// no parameters, so it cannot be pointed at any other host. It stores
// nothing but sends packets, so it is audited like a mutation. It is
// bounded by h.testTimeout (not by the client: a started test finishes
// and is recorded); the connection's write deadline is moved past that,
// because a test may outlast the server's write timeout.
func (h *Handler) serverTest(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	id, ok := pathID(w, r)
	if !ok || !noBody(w, r) {
		return
	}
	extendWrite(w, h.testTimeout+15*time.Second)
	h.mutateWithin(w, r, u, actServerTest, objectID("server", id), h.testTimeout, func(ctx context.Context) (result, error) {
		res, err := h.svc.tester.TestNow(ctx, id)
		return result{body: res}, err
	})
}

// rateReset lifts a RATE back-off: backoff_mult becomes 1.
func (h *Handler) rateReset(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	id, ok := pathID(w, r)
	if !ok || !noBody(w, r) {
		return
	}
	h.mutate(w, r, u, actRateReset, objectID("server", id), func(ctx context.Context) (result, error) {
		v, ch, err := h.svc.servers.ResetRate(ctx, id)
		return result{body: v, change: ch}, err
	})
}
