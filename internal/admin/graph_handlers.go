package admin

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"sixtopia.net/ticktrace/internal/adminsvc"
	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/graphsvc"
	"sixtopia.net/ticktrace/internal/store"
)

// Graph definitions (the embeddable PNGs at /graph/{slug}.png). A graph is
// addressed by its slug; a path that names no possible slug is a 404.
//
//	GET    /api/admin/graphs                {graphs: [graph], types, ranges}
//	POST   /api/admin/graphs                {slug, type, server_ids, default_range, title, public} -> 201 graph
//	GET    /api/admin/graphs/{slug}         graph
//	PATCH  /api/admin/graphs/{slug}         {version, type, server_ids, default_range, title, public} -> graph
//	POST   /api/admin/graphs/{slug}/rename  {version, slug}  -> graph with "warning": embeds of the old URL break
//	DELETE /api/admin/graphs/{slug}
//	GET    /api/admin/graphs/{slug}/preview.png  ?range&w&h&theme -> image/png, public or not
//
// The store's rules decide what a definition may be; refused fields are a
// 400 "validation" naming every one of them, a taken slug a 409 "conflict",
// an unknown slug a 404.
//
// A graph carries a "version". PATCH and rename are based on a read of the
// graph, so they must name the version they read, in the body or as
// If-Match (the fields of a PATCH are optional, the version is not): 400
// if it is missing, 409 "version_mismatch" if the graph has been changed or
// renamed since, in which case nothing changes.

type graphCreateReq struct {
	Slug         string  `json:"slug"`
	Type         string  `json:"type"`
	ServerIDs    []int64 `json:"server_ids"`
	DefaultRange string  `json:"default_range"`
	Title        string  `json:"title"`
	Public       bool    `json:"public"`
}

type graphPatchReq struct {
	// Version is the "version" of the graph as the client last read it (or
	// the If-Match header); required.
	Version      *string  `json:"version"`
	Type         *string  `json:"type"`
	ServerIDs    *[]int64 `json:"server_ids"`
	DefaultRange *string  `json:"default_range"`
	Title        *string  `json:"title"`
	Public       *bool    `json:"public"`
}

type graphRenameReq struct {
	Slug    string  `json:"slug"`
	Version *string `json:"version"`
}

// graphVersion is the version a graph change names: the body's, else the
// If-Match header's.
func graphVersion(r *http.Request, body *string) string {
	if body != nil {
		return *body
	}
	return ifMatch(r)
}

// graphAt answers what a versioned change needs before it runs: that the
// graph exists (404 before anything else) and that a version was sent.
// Whether it is the current one is decided under the change's own lock.
func (h *Handler) graphAt(ctx context.Context, slug, version string) error {
	if _, err := h.svc.graphs.Get(ctx, slug); err != nil {
		return err
	}
	if version == "" {
		return adminval.Invalid("version", "is required: send the version of the graph as you last read it")
	}
	return nil
}

// pathSlug returns the graph slug of the path, or answers 404.
func pathSlug(w http.ResponseWriter, r *http.Request) (string, bool) {
	slug := r.PathValue("slug")
	if !store.ValidSlug(slug) {
		notFound(w)
		return "", false
	}
	return slug, true
}

func graphObject(slug string) string { return "graph:" + slug }

func (h *Handler) graphList(w http.ResponseWriter, r *http.Request, _ store.AdminUser) {
	gs, err := h.svc.graphs.List(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"graphs": gs, "types": store.GraphTypes, "ranges": store.GraphRanges})
}

func (h *Handler) graphGet(w http.ResponseWriter, r *http.Request, _ store.AdminUser) {
	slug, ok := pathSlug(w, r)
	if !ok {
		return
	}
	v, err := h.svc.graphs.Get(r.Context(), slug)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (h *Handler) graphCreate(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	var req graphCreateReq
	if !decode(w, r, &req) {
		return
	}
	// The audit object of a failed create is plain "graph": a refused slug
	// is not recorded as if it named something.
	h.mutate(w, r, u, actGraphCreate, "graph", func(ctx context.Context) (result, error) {
		v, ch, err := h.svc.graphs.Create(ctx, adminsvc.GraphFields{Slug: req.Slug, Type: req.Type, ServerIDs: req.ServerIDs,
			DefaultRange: req.DefaultRange, Title: req.Title, Public: req.Public})
		if err != nil {
			return result{}, err
		}
		return result{object: graphObject(v.Slug), code: http.StatusCreated, body: v, change: ch}, nil
	})
}

// graphPatch changes the given fields of a graph, merged onto the stored
// definition under its row lock, if the stored definition still has the
// version the request names.
func (h *Handler) graphPatch(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	slug, ok := pathSlug(w, r)
	if !ok {
		return
	}
	var req graphPatchReq
	if !decode(w, r, &req) {
		return
	}
	version := graphVersion(r, req.Version)
	h.mutate(w, r, u, actGraphUpdate, graphObject(slug), func(ctx context.Context) (result, error) {
		if err := h.graphAt(ctx, slug, version); err != nil {
			return result{}, err
		}
		v, ch, err := h.svc.graphs.Update(ctx, slug, adminsvc.GraphPatch{Type: req.Type, ServerIDs: req.ServerIDs,
			DefaultRange: req.DefaultRange, Title: req.Title, Public: req.Public}, version)
		return result{body: v, change: ch}, err
	})
}

// graphRename changes the slug. The audit object is the old slug; the diff
// holds both.
func (h *Handler) graphRename(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	slug, ok := pathSlug(w, r)
	if !ok {
		return
	}
	var req graphRenameReq
	if !decode(w, r, &req) {
		return
	}
	version := graphVersion(r, req.Version)
	h.mutate(w, r, u, actGraphRename, graphObject(slug), func(ctx context.Context) (result, error) {
		if err := h.graphAt(ctx, slug, version); err != nil {
			return result{}, err
		}
		v, ch, err := h.svc.graphs.Rename(ctx, slug, req.Slug, version)
		return result{body: v, change: ch}, err
	})
}

func (h *Handler) graphDelete(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	slug, ok := pathSlug(w, r)
	if !ok || !noBody(w, r) {
		return
	}
	h.mutate(w, r, u, actGraphDelete, graphObject(slug), func(ctx context.Context) (result, error) {
		ch, err := h.svc.graphs.Delete(ctx, slug)
		return result{body: deleted, change: ch}, err
	})
}

// GraphPreviewer renders the PNG of a graph definition, public or not
// (*graphsvc.Service). rawQuery holds the image route's parameters.
type GraphPreviewer interface {
	Preview(ctx context.Context, slug, rawQuery string) ([]byte, error)
}

// previewRetryAfter is the Retry-After of a busy preview, in seconds.
const previewRetryAfter = 5

// graphPreview serves the image of a graph to the administrator, also of
// one that is not public (the public /graph/{slug}.png answers 404 for
// those). It is an admin response in every respect but its content type:
// a full session is needed, it carries the Admin security headers (never
// framed, not readable cross-origin) and Cache-Control: no-store, and no
// ETag, so nothing of a non-public graph stays in a cache. Errors are the
// API's JSON errors. A read: not audited.
func (h *Handler) graphPreview(w http.ResponseWriter, r *http.Request, _ store.AdminUser) {
	slug, ok := pathSlug(w, r)
	if !ok {
		return
	}
	if h.preview == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "graph rendering is not available", "code": "unavailable"})
		return
	}
	png, err := h.preview.Preview(r.Context(), slug, r.URL.RawQuery)
	var pe *graphsvc.ParamError
	switch {
	case err == nil:
	case errors.Is(err, store.ErrGraphNotFound):
		notFound(w)
		return
	case errors.As(err, &pe):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": pe.Msg, "code": "bad_request"})
		return
	case errors.Is(err, graphsvc.ErrBusy), errors.Is(err, context.DeadlineExceeded):
		w.Header().Set("Retry-After", strconv.Itoa(previewRetryAfter))
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "the graph renderer is busy; try again shortly", "code": "busy"})
		return
	case r.Context().Err() != nil:
		return // the client has gone
	default:
		h.internal(w, "graph preview", err)
		return
	}
	hd := w.Header()
	hd.Set("Content-Type", "image/png")
	hd.Set("Cache-Control", "no-store")
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Content-Length", strconv.Itoa(len(png)))
	_, _ = w.Write(png)
}
