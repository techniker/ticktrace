package admin

import (
	"context"
	"net/http"

	"sixtopia.net/ticktrace/internal/adminsvc"
	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/api"
	"sixtopia.net/ticktrace/internal/store"
)

// maxTextBody bounds the body of a text request: a Markdown text of
// adminval.MaxTextBytes in which every byte needs a JSON escape, plus the
// envelope.
const maxTextBody = 6*adminval.MaxTextBytes + 1024

type linkReq struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

type textReq struct {
	Markdown string `json:"markdown"`
}

type orderReq struct {
	IDs []int64 `json:"ids"`
}

func (h *Handler) links(ctx context.Context) (map[string]any, error) {
	list, err := h.svc.content.Links(ctx)
	if err != nil {
		return nil, err
	}
	if list == nil {
		list = []adminsvc.LinkView{}
	}
	return map[string]any{"links": list}, nil
}

func (h *Handler) texts(ctx context.Context) (map[string]any, error) {
	list, err := h.svc.content.Texts(ctx)
	if err != nil {
		return nil, err
	}
	if list == nil {
		list = []adminsvc.TextView{}
	}
	return map[string]any{"texts": list}, nil
}

func (h *Handler) linkList(w http.ResponseWriter, r *http.Request, _ store.AdminUser) {
	body, err := h.links(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, body)
}

func (h *Handler) linkCreate(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	var req linkReq
	if !decode(w, r, &req) {
		return
	}
	h.mutate(w, r, u, actLinkCreate, "link", func(ctx context.Context) (result, error) {
		v, ch, err := h.svc.content.CreateLink(ctx, req.Title, req.URL)
		if err != nil {
			return result{}, err
		}
		return result{object: objectID("link", v.ID), code: http.StatusCreated, body: v, change: ch}, nil
	})
}

func (h *Handler) linkUpdate(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req linkReq
	if !decode(w, r, &req) {
		return
	}
	h.mutate(w, r, u, actLinkUpdate, objectID("link", id), func(ctx context.Context) (result, error) {
		v, ch, err := h.svc.content.UpdateLink(ctx, id, req.Title, req.URL)
		return result{body: v, change: ch}, err
	})
}

func (h *Handler) linkDelete(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	id, ok := pathID(w, r)
	if !ok || !noBody(w, r) {
		return
	}
	h.mutate(w, r, u, actLinkDelete, objectID("link", id), func(ctx context.Context) (result, error) {
		ch, err := h.svc.content.DeleteLink(ctx, id)
		return result{body: deleted, change: ch}, err
	})
}

// linkReorder puts the links in the order of ids, which must name every
// link exactly once; it returns the new list.
func (h *Handler) linkReorder(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	var req orderReq
	if !decode(w, r, &req) {
		return
	}
	h.mutate(w, r, u, actLinkReorder, "links", func(ctx context.Context) (result, error) {
		ch, err := h.svc.content.ReorderLinks(ctx, req.IDs)
		if err != nil {
			return result{}, err
		}
		body, err := h.links(ctx)
		return result{body: body, change: ch}, err
	})
}

func (h *Handler) textList(w http.ResponseWriter, r *http.Request, _ store.AdminUser) {
	body, err := h.texts(r.Context())
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, body)
}

func (h *Handler) textCreate(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	var req textReq
	if !decodeMax(w, r, &req, maxTextBody) {
		return
	}
	h.mutate(w, r, u, actTextCreate, "text", func(ctx context.Context) (result, error) {
		v, ch, err := h.svc.content.CreateText(ctx, req.Markdown)
		if err != nil {
			return result{}, err
		}
		return result{object: objectID("text", v.ID), code: http.StatusCreated, body: v, change: ch}, nil
	})
}

func (h *Handler) textUpdate(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req textReq
	if !decodeMax(w, r, &req, maxTextBody) {
		return
	}
	h.mutate(w, r, u, actTextUpdate, objectID("text", id), func(ctx context.Context) (result, error) {
		v, ch, err := h.svc.content.UpdateText(ctx, id, req.Markdown)
		return result{body: v, change: ch}, err
	})
}

func (h *Handler) textDelete(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	id, ok := pathID(w, r)
	if !ok || !noBody(w, r) {
		return
	}
	h.mutate(w, r, u, actTextDelete, objectID("text", id), func(ctx context.Context) (result, error) {
		ch, err := h.svc.content.DeleteText(ctx, id)
		return result{body: deleted, change: ch}, err
	})
}

func (h *Handler) textReorder(w http.ResponseWriter, r *http.Request, u store.AdminUser) {
	var req orderReq
	if !decode(w, r, &req) {
		return
	}
	h.mutate(w, r, u, actTextReorder, "texts", func(ctx context.Context) (result, error) {
		ch, err := h.svc.content.ReorderTexts(ctx, req.IDs)
		if err != nil {
			return result{}, err
		}
		body, err := h.texts(ctx)
		return result{body: body, change: ch}, err
	})
}

// textPreview renders Markdown exactly as the public dashboard will show it
// (api.RenderMarkdown: goldmark without raw HTML or unsafe link targets),
// so the editor's preview cannot differ from the page. It stores nothing
// and is not audited; it is a POST only because the text travels in the
// body.
func (h *Handler) textPreview(w http.ResponseWriter, r *http.Request, _ store.AdminUser) {
	var req textReq
	if !decodeMax(w, r, &req, maxTextBody) {
		return
	}
	md, err := adminval.Markdown(req.Markdown)
	if err != nil {
		h.fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"html": api.RenderMarkdown(md)})
}
