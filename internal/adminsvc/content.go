package adminsvc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"

	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/store"
)

// ContentStore is the repository subset the links and texts service uses.
type ContentStore interface {
	AddLink(ctx context.Context, title, url string) (int64, error)
	ListLinks(ctx context.Context) ([]store.Link, error)
	GetLink(ctx context.Context, id int64) (store.Link, bool, error)
	UpdateLink(ctx context.Context, id int64, title, url string) error
	RemoveLink(ctx context.Context, id int64) error
	ReorderLinks(ctx context.Context, ids []int64) error
	AddText(ctx context.Context, markdown string) (int64, error)
	ListTexts(ctx context.Context) ([]store.Text, error)
	GetText(ctx context.Context, id int64) (store.Text, bool, error)
	UpdateText(ctx context.Context, id int64, markdown string) error
	RemoveText(ctx context.Context, id int64) error
	ReorderTexts(ctx context.Context, ids []int64) error
}

// Content manages the dashboard's links and Markdown texts. Validation is
// adminval's, the same as the CLI's.
type Content struct{ st ContentStore }

// NewContent returns the links and texts service.
func NewContent(st ContentStore) *Content { return &Content{st: st} }

// LinkView is a dashboard link.
type LinkView struct {
	ID       int64  `json:"id"`
	Position int    `json:"position"`
	Title    string `json:"title"`
	URL      string `json:"url"`
}

// TextView is a dashboard Markdown block (rendered to HTML by the public
// API with goldmark's safe defaults).
type TextView struct {
	ID       int64  `json:"id"`
	Position int    `json:"position"`
	Markdown string `json:"markdown"`
}

func linkView(l store.Link) LinkView {
	return LinkView{ID: l.ID, Position: l.Position, Title: l.Title, URL: l.URL}
}

func (l LinkView) audit() map[string]any { return map[string]any{"title": l.Title, "url": l.URL} }

func textView(t store.Text) TextView {
	return TextView{ID: t.ID, Position: t.Position, Markdown: t.Markdown}
}

// MaxAuditText is the longest Markdown text recorded in full in an audit
// diff. A longer one is recorded as its length and SHA-256: the log shows
// that and when the text changed, and which version it was, without
// keeping two copies of up to 64 KiB per edit.
const MaxAuditText = 2 << 10

// AuditText is a Markdown text as an audit diff records it (the CLI uses it
// too): in full up to MaxAuditText bytes, otherwise its length and SHA-256.
func AuditText(md string) string {
	if len(md) <= MaxAuditText {
		return md
	}
	sum := sha256.Sum256([]byte(md))
	return fmt.Sprintf("[%d bytes, sha256 %s]", len(md), hex.EncodeToString(sum[:]))
}

func (t TextView) audit() map[string]any { return map[string]any{"markdown": AuditText(t.Markdown)} }

func validLink(title, url string) (string, string, error) {
	t, terr := adminval.LinkTitle(title)
	u, uerr := adminval.LinkURL(url)
	return t, u, adminval.Join(terr, uerr)
}

// Links returns the links in display order.
func (c *Content) Links(ctx context.Context) ([]LinkView, error) {
	ls, err := c.st.ListLinks(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]LinkView, 0, len(ls))
	for _, l := range ls {
		out = append(out, linkView(l))
	}
	return out, nil
}

func (c *Content) link(ctx context.Context, id int64) (LinkView, error) {
	l, ok, err := c.st.GetLink(ctx, id)
	if err != nil {
		return LinkView{}, err
	}
	if !ok {
		return LinkView{}, ErrNotFound
	}
	return linkView(l), nil
}

// CreateLink appends a link.
func (c *Content) CreateLink(ctx context.Context, title, url string) (LinkView, Change, error) {
	t, u, err := validLink(title, url)
	if err != nil {
		return LinkView{}, Change{}, err
	}
	id, err := c.st.AddLink(ctx, t, u)
	if err != nil {
		return LinkView{}, Change{}, err
	}
	v, err := c.link(ctx, id)
	if err != nil {
		return LinkView{}, Change{}, err
	}
	return v, Change{Before: map[string]any{}, After: v.audit()}, nil
}

// UpdateLink replaces a link's title and URL.
func (c *Content) UpdateLink(ctx context.Context, id int64, title, url string) (LinkView, Change, error) {
	t, u, err := validLink(title, url)
	if err != nil {
		return LinkView{}, Change{}, err
	}
	before, err := c.link(ctx, id)
	if err != nil {
		return LinkView{}, Change{}, err
	}
	if err := c.st.UpdateLink(ctx, id, t, u); err != nil {
		return LinkView{}, Change{}, notFound(err)
	}
	after, err := c.link(ctx, id)
	if err != nil {
		return LinkView{}, Change{}, err
	}
	return after, Change{Before: before.audit(), After: after.audit()}, nil
}

// DeleteLink removes a link.
func (c *Content) DeleteLink(ctx context.Context, id int64) (Change, error) {
	before, err := c.link(ctx, id)
	if err != nil {
		return Change{}, err
	}
	if err := c.st.RemoveLink(ctx, id); err != nil {
		return Change{}, notFound(err)
	}
	return Change{Before: before.audit(), After: map[string]any{}}, nil
}

// errOrder is the validation error of an incomplete or repeated order.
var errOrder = adminval.Invalid("order", "must list every item exactly once")

func reorder(ctx context.Context, ids []int64, list func(context.Context) ([]int64, error), apply func(context.Context, []int64) error) (Change, error) {
	before, err := list(ctx)
	if err != nil {
		return Change{}, err
	}
	if err := apply(ctx, ids); err != nil {
		if errors.Is(err, store.ErrOrderMismatch) {
			return Change{}, errOrder
		}
		return Change{}, err
	}
	after, err := list(ctx)
	if err != nil {
		return Change{}, err
	}
	return Change{Before: map[string]any{"order": before}, After: map[string]any{"order": after}}, nil
}

// ReorderLinks puts the links in the order of ids, which must list every
// link exactly once.
func (c *Content) ReorderLinks(ctx context.Context, ids []int64) (Change, error) {
	return reorder(ctx, ids, func(ctx context.Context) ([]int64, error) {
		ls, err := c.st.ListLinks(ctx)
		out := make([]int64, 0, len(ls))
		for _, l := range ls {
			out = append(out, l.ID)
		}
		return out, err
	}, c.st.ReorderLinks)
}

// Texts returns the text blocks in display order.
func (c *Content) Texts(ctx context.Context) ([]TextView, error) {
	ts, err := c.st.ListTexts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]TextView, 0, len(ts))
	for _, t := range ts {
		out = append(out, textView(t))
	}
	return out, nil
}

func (c *Content) text(ctx context.Context, id int64) (TextView, error) {
	t, ok, err := c.st.GetText(ctx, id)
	if err != nil {
		return TextView{}, err
	}
	if !ok {
		return TextView{}, ErrNotFound
	}
	return textView(t), nil
}

// CreateText appends a Markdown block.
func (c *Content) CreateText(ctx context.Context, markdown string) (TextView, Change, error) {
	md, err := adminval.Markdown(markdown)
	if err != nil {
		return TextView{}, Change{}, err
	}
	id, err := c.st.AddText(ctx, md)
	if err != nil {
		return TextView{}, Change{}, err
	}
	v, err := c.text(ctx, id)
	if err != nil {
		return TextView{}, Change{}, err
	}
	return v, Change{Before: map[string]any{}, After: v.audit()}, nil
}

// UpdateText replaces a block's Markdown.
func (c *Content) UpdateText(ctx context.Context, id int64, markdown string) (TextView, Change, error) {
	md, err := adminval.Markdown(markdown)
	if err != nil {
		return TextView{}, Change{}, err
	}
	before, err := c.text(ctx, id)
	if err != nil {
		return TextView{}, Change{}, err
	}
	if err := c.st.UpdateText(ctx, id, md); err != nil {
		return TextView{}, Change{}, notFound(err)
	}
	after, err := c.text(ctx, id)
	if err != nil {
		return TextView{}, Change{}, err
	}
	return after, Change{Before: before.audit(), After: after.audit()}, nil
}

// DeleteText removes a block.
func (c *Content) DeleteText(ctx context.Context, id int64) (Change, error) {
	before, err := c.text(ctx, id)
	if err != nil {
		return Change{}, err
	}
	if err := c.st.RemoveText(ctx, id); err != nil {
		return Change{}, notFound(err)
	}
	return Change{Before: before.audit(), After: map[string]any{}}, nil
}

// ReorderTexts puts the blocks in the order of ids.
func (c *Content) ReorderTexts(ctx context.Context, ids []int64) (Change, error) {
	return reorder(ctx, ids, func(ctx context.Context) ([]int64, error) {
		ts, err := c.st.ListTexts(ctx)
		out := make([]int64, 0, len(ts))
		for _, t := range ts {
			out = append(out, t.ID)
		}
		return out, err
	}, c.st.ReorderTexts)
}
