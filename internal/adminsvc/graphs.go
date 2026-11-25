package adminsvc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/store"
)

// GraphStore is the repository subset the graph definition service uses.
type GraphStore interface {
	CreateGraph(ctx context.Context, in store.GraphInput) (store.Graph, error)
	GetGraph(ctx context.Context, slug string) (store.Graph, error)
	ListGraphs(ctx context.Context) ([]store.Graph, error)
	// ModifyGraph is a transactional read-modify-write: fn sees the stored
	// definition under its row lock (store.ModifyGraph).
	ModifyGraph(ctx context.Context, slug string, fn func(cur store.Graph) (store.GraphInput, error)) (before, after store.Graph, err error)
	// RenameGraphIf renames under the row lock, after check agreed.
	RenameGraphIf(ctx context.Context, slug, newSlug string, check func(cur store.Graph) error) (before, after store.Graph, err error)
	// RemoveGraph deletes a definition and returns what it deleted.
	RemoveGraph(ctx context.Context, slug string) (store.Graph, error)
}

var _ GraphStore = (*store.Store)(nil)

// Graphs manages the graph definitions behind the embeddable PNGs
// (/graph/{slug}.png). The rules of a definition are the store's
// (store.CreateGraph and its sentinels), the same as the CLI's; this
// service words them for the administrator.
type Graphs struct{ st GraphStore }

// NewGraphs returns the graph definition service.
func NewGraphs(st GraphStore) *Graphs { return &Graphs{st: st} }

// GraphView is a graph definition. URL is the path of its PNG, which is
// served only while the definition is public.
type GraphView struct {
	ID           int64   `json:"id"`
	Slug         string  `json:"slug"`
	Type         string  `json:"type"`
	ServerIDs    []int64 `json:"server_ids"`
	DefaultRange string  `json:"default_range"`
	Title        string  `json:"title"`
	Public       bool    `json:"public"`
	CreatedAt    string  `json:"created_at"`
	URL          string  `json:"url"`
	// Version identifies the definition as it is stored. A change or a
	// rename must name the version it was based on (Graphs.Update,
	// Graphs.Rename); the audit diff does not show it.
	Version string `json:"version"`
	// Warning tells the administrator of a consequence of the change (a
	// rename breaks the embeds of the old URL).
	Warning string `json:"warning,omitempty"`
}

// GraphPath is the public URL path of a graph's PNG.
func GraphPath(slug string) string { return "/graph/" + slug + ".png" }

func graphView(g store.Graph) GraphView {
	ids := slices.Clone(g.ServerIDs)
	if ids == nil {
		ids = []int64{}
	}
	return GraphView{ID: g.ID, Slug: g.Slug, Type: g.Type, ServerIDs: ids, DefaultRange: g.DefaultRange,
		Title: g.Title, Public: g.Public, CreatedAt: timeString(g.CreatedNs), URL: GraphPath(g.Slug), Version: graphVersion(g)}
}

// graphVersion is a fingerprint of a stored definition, its slug included:
// equal definitions, equal version. Like a server's version it is not a
// secret and not a counter; it only lets a change detect that the
// definition was changed or renamed since it was read.
func graphVersion(g store.Graph) string {
	h := sha256.New()
	// %q keeps field boundaries unambiguous.
	fmt.Fprintf(h, "%d %q %q %v %q %q %t", g.ID, g.Slug, g.Type, g.ServerIDs, g.DefaultRange, g.Title, g.Public)
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// ErrGraphVersion is the conflict of a change based on a stale read: the
// definition was changed or renamed by someone else in the meantime.
var ErrGraphVersion = &ConflictError{Msg: "the graph was changed in the meantime; reload it and apply the change again"}

// graphVersionCheck refuses a stored definition that is not at version;
// "" skips the check.
func graphVersionCheck(version string) func(store.Graph) error {
	return func(cur store.Graph) error {
		if version != "" && graphVersion(cur) != version {
			return ErrGraphVersion
		}
		return nil
	}
}

func (v GraphView) audit() map[string]any {
	return map[string]any{"slug": v.Slug, "type": v.Type, "server_ids": v.ServerIDs,
		"default_range": v.DefaultRange, "title": v.Title, "public": v.Public}
}

// GraphFields are the fields of a new definition. An empty DefaultRange
// means store.DefaultGraphRange.
type GraphFields struct {
	Slug         string
	Type         string
	ServerIDs    []int64
	DefaultRange string
	Title        string
	Public       bool
}

// GraphPatch changes the fields that are not nil; the slug changes only
// through Rename.
type GraphPatch struct {
	Type         *string
	ServerIDs    *[]int64
	DefaultRange *string
	Title        *string
	Public       *bool
}

// graphTitle is the shared title rule (adminval.GraphTitle).
func graphTitle(raw string) (string, error) { return adminval.GraphTitle(raw, store.MaxGraphTitle) }

// graphFields checks everything about a definition that needs no look at
// the stored servers, and reports every wrong field at once (the store
// stops at the first). slug is checked when not nil; titleErr is the
// outcome of graphTitle. What it lets through, the store validates again,
// together with the rules about the servers themselves (that they exist,
// have an SNMP target, are not all the reference).
func graphFields(slug *string, in store.GraphInput, titleErr error) error {
	var errs []error
	if slug != nil && !store.ValidSlug(*slug) {
		errs = append(errs, graphErr(store.ErrInvalidSlug))
	}
	if !slices.Contains(store.GraphTypes, in.Type) {
		errs = append(errs, graphErr(store.ErrInvalidType))
	}
	if in.DefaultRange != "" && !slices.Contains(store.GraphRanges, in.DefaultRange) {
		errs = append(errs, graphErr(store.ErrInvalidRange))
	}
	errs = append(errs, titleErr)
	ids := slices.Compact(slices.Sorted(slices.Values(in.ServerIDs)))
	switch {
	case len(ids) != len(in.ServerIDs):
		errs = append(errs, adminval.Invalid("server_ids", "names a server twice"))
	case len(ids) == 0 || len(ids) > store.MaxGraphServers:
		errs = append(errs, adminval.Invalid("server_ids", "want 1 to %d servers", store.MaxGraphServers))
	case in.Type == store.GraphStability && len(ids) != 1:
		errs = append(errs, adminval.Invalid("server_ids", "a stability graph needs exactly one server"))
	}
	return adminval.Join(errs...)
}

// graphErr words the store's graph errors: validation as *adminval.Error
// naming the field, an unknown slug as ErrNotFound, a taken one as a
// conflict.
func graphErr(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrGraphNotFound):
		return ErrNotFound
	case errors.Is(err, store.ErrSlugExists):
		return &ConflictError{Msg: "a graph with this slug already exists"}
	case errors.Is(err, store.ErrInvalidSlug):
		return adminval.Invalid("slug", "want 1 to 64 characters of a-z, 0-9 and -")
	case errors.Is(err, store.ErrInvalidType):
		return adminval.Invalid("type", "want one of %s", strings.Join(store.GraphTypes, ", "))
	case errors.Is(err, store.ErrInvalidRange):
		return adminval.Invalid("default_range", "want one of %s", strings.Join(store.GraphRanges, ", "))
	case errors.Is(err, store.ErrInvalidTitle):
		return adminval.Invalid("title", "must be at most %d characters", store.MaxGraphTitle)
	case errors.Is(err, store.ErrUnknownServer):
		return adminval.Invalid("server_ids", "names a server that does not exist")
	case errors.Is(err, store.ErrServerCount):
		return adminval.Invalid("server_ids", "%s", strings.TrimPrefix(err.Error(), "store: "))
	case errors.Is(err, store.ErrNoSNMPServer):
		return adminval.Invalid("server_ids", "this graph type needs servers with an SNMP target")
	case errors.Is(err, store.ErrNeedNonRefComp):
		return adminval.Invalid("server_ids", "a comparison needs at least one server that is not the reference")
	}
	return err
}

// List returns every definition, public or not, ordered by slug.
func (g *Graphs) List(ctx context.Context) ([]GraphView, error) {
	gs, err := g.st.ListGraphs(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]GraphView, 0, len(gs))
	for _, d := range gs {
		out = append(out, graphView(d))
	}
	return out, nil
}

// Get returns the definition with the given slug.
func (g *Graphs) Get(ctx context.Context, slug string) (GraphView, error) {
	if !store.ValidSlug(slug) {
		return GraphView{}, ErrNotFound
	}
	d, err := g.st.GetGraph(ctx, slug)
	if err != nil {
		return GraphView{}, graphErr(err)
	}
	return graphView(d), nil
}

// Create stores a new definition.
func (g *Graphs) Create(ctx context.Context, f GraphFields) (GraphView, Change, error) {
	title, terr := graphTitle(f.Title)
	in := store.GraphInput{Slug: f.Slug, Type: f.Type, ServerIDs: f.ServerIDs,
		DefaultRange: f.DefaultRange, Title: title, Public: f.Public}
	if err := graphFields(&f.Slug, in, terr); err != nil {
		return GraphView{}, Change{}, err
	}
	d, err := g.st.CreateGraph(ctx, in)
	if err != nil {
		return GraphView{}, Change{}, graphErr(err)
	}
	v := graphView(d)
	return v, Change{Before: map[string]any{}, After: v.audit()}, nil
}

// Update merges p onto the stored definition and validates the result as a
// whole. Id, slug and creation time are kept.
//
// version is the GraphView.Version the change is based on. If the stored
// definition no longer has it, nothing is changed and the error is
// ErrGraphVersion: the merge would otherwise undo, or be judged against,
// what someone else changed since. Read, comparison, merge and write
// happen under one row lock, so the audit change's "before" is exactly
// what the update replaced. "" skips the check.
func (g *Graphs) Update(ctx context.Context, slug string, p GraphPatch, version string) (GraphView, Change, error) {
	if !store.ValidSlug(slug) {
		return GraphView{}, Change{}, ErrNotFound
	}
	check := graphVersionCheck(version)
	before, after, err := g.st.ModifyGraph(ctx, slug, func(cur store.Graph) (store.GraphInput, error) {
		if err := check(cur); err != nil {
			return store.GraphInput{}, err
		}
		in := store.GraphInput{Type: cur.Type, ServerIDs: cur.ServerIDs, DefaultRange: cur.DefaultRange,
			Title: cur.Title, Public: cur.Public}
		var terr, rerr error
		if p.Type != nil {
			in.Type = *p.Type
		}
		if p.ServerIDs != nil {
			in.ServerIDs = *p.ServerIDs
		}
		if p.DefaultRange != nil {
			// A patch cannot fall back to the default by sending "".
			if in.DefaultRange = *p.DefaultRange; in.DefaultRange == "" {
				rerr = graphErr(store.ErrInvalidRange)
			}
		}
		if p.Title != nil {
			in.Title, terr = graphTitle(*p.Title)
		}
		if p.Public != nil {
			in.Public = *p.Public
		}
		return in, adminval.Join(graphFields(nil, in, terr), rerr)
	})
	if err != nil {
		return GraphView{}, Change{}, graphErr(err)
	}
	b, a := graphView(before), graphView(after)
	return a, Change{Before: b.audit(), After: a.audit()}, nil
}

// Rename changes a definition's slug. The old URL stops resolving at once,
// so every embed of it breaks: the view's Warning says so. version is as
// for Update; renaming to the same slug changes nothing.
func (g *Graphs) Rename(ctx context.Context, slug, newSlug, version string) (GraphView, Change, error) {
	if !store.ValidSlug(slug) {
		return GraphView{}, Change{}, ErrNotFound
	}
	before, after, err := g.st.RenameGraphIf(ctx, slug, newSlug, graphVersionCheck(version))
	if err != nil {
		return GraphView{}, Change{}, graphErr(err)
	}
	b, a := graphView(before), graphView(after)
	if b.Slug == a.Slug {
		return a, Change{}, nil
	}
	a.Warning = "Embeds of the old URL " + b.URL + " no longer work; update them to " + a.URL + "."
	return a, Change{Before: b.audit(), After: a.audit()}, nil
}

// Delete removes a definition; its URL stops resolving. The audit change's
// "before" is the definition the delete itself removed.
func (g *Graphs) Delete(ctx context.Context, slug string) (Change, error) {
	if !store.ValidSlug(slug) {
		return Change{}, ErrNotFound
	}
	d, err := g.st.RemoveGraph(ctx, slug)
	if err != nil {
		return Change{}, graphErr(err)
	}
	return Change{Before: graphView(d).audit(), After: map[string]any{}}, nil
}
