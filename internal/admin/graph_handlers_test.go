package admin

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/auth"
	"sixtopia.net/ticktrace/internal/graphsvc"
	"sixtopia.net/ticktrace/internal/httpsec"
	"sixtopia.net/ticktrace/internal/store"
)

// fixtureGraph is the slug of the graph the endpoint table addresses.
const fixtureGraph = "fx-offset"

func (e *env) createGraph(c *client, slug string, servers ...int64) {
	e.t.Helper()
	r := c.do("POST", "/api/admin/graphs", map[string]any{"slug": slug, "type": "offset", "server_ids": servers})
	require.Equal(e.t, http.StatusCreated, r.code, r.raw)
}

// graphAuditRows counts the audit "requested" rows and the outcome rows of
// the graph actions: every mutation writes one of each.
func (e *env) graphAuditRows() (requests, outcomes int) {
	for _, row := range e.st.auditRows() {
		switch {
		case !strings.HasPrefix(row.Action, "graph."):
		case row.Result == resRequested:
			requests++
		default:
			outcomes++
		}
	}
	return
}

func field(t *testing.T, r resp, name string) string {
	t.Helper()
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	require.Equal(t, "validation", r.str("code"), r.raw)
	msg, ok := obj(t, r.body["fields"])[name].(string)
	require.True(t, ok, "no message for field %q in %s", name, r.raw)
	return msg
}

func TestGraphsCreateListGet(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()
	a := e.createServer(c, "a.example", "A")
	b := e.createServer(c, "b.example", "B")

	r := c.do("GET", "/api/admin/graphs", nil)
	require.Equal(t, 200, r.code, r.raw)
	require.Empty(t, list(t, r.body["graphs"]))
	require.Equal(t, len(store.GraphTypes), len(list(t, r.body["types"])))
	require.Equal(t, len(store.GraphRanges), len(list(t, r.body["ranges"])))

	r = c.do("POST", "/api/admin/graphs", map[string]any{"slug": "lab-offset", "type": "offset", "server_ids": []int64{a, b},
		"title": "  Lab offset  ", "public": true}, withUA)
	require.Equal(t, http.StatusCreated, r.code, r.raw)
	assert.Equal(t, "lab-offset", r.str("slug"))
	assert.Equal(t, "offset", r.str("type"))
	assert.Equal(t, "Lab offset", r.str("title"))
	assert.Equal(t, store.DefaultGraphRange, r.str("default_range"))
	assert.Equal(t, true, r.body["public"])
	assert.Equal(t, "/graph/lab-offset.png", r.str("url"))
	assert.Equal(t, []any{float64(a), float64(b)}, r.body["server_ids"])
	assert.NotEmpty(t, r.str("created_at"))
	row := e.outcome(actGraphCreate, "alice")
	assert.Equal(t, "graph:lab-offset", row.Object)
	assert.Equal(t, resSuccess, row.Result)
	assert.Equal(t, map[string]any{"from": nil, "to": "lab-offset"}, row.Diff["slug"])
	assert.Equal(t, map[string]any{"from": nil, "to": true}, row.Diff["public"])
	assert.Contains(t, row.Diff, "server_ids")

	// Not public unless asked for.
	r = c.do("POST", "/api/admin/graphs", map[string]any{"slug": "quiet", "type": "stability", "server_ids": []int64{a}, "default_range": "7d"})
	require.Equal(t, http.StatusCreated, r.code, r.raw)
	assert.Equal(t, false, r.body["public"])
	assert.Equal(t, "7d", r.str("default_range"))

	// Refused input: 400 with the field, 409 for a taken slug; each failure
	// is on record with its reason.
	r = c.do("POST", "/api/admin/graphs", map[string]any{"slug": "lab-offset", "type": "offset", "server_ids": []int64{a}})
	require.Equal(t, http.StatusConflict, r.code, r.raw)
	require.Equal(t, "conflict", r.str("code"))
	row = e.lastAudit(actGraphCreate)
	assert.Equal(t, resFailure, row.Result)
	assert.Equal(t, "graph", row.Object)
	assert.Contains(t, row.Reason, "already exists")
	for name, c2 := range map[string]struct {
		body  map[string]any
		field string
	}{
		"slug with capitals":     {map[string]any{"slug": "Lab", "type": "offset", "server_ids": []int64{a}}, "slug"},
		"empty slug":             {map[string]any{"type": "offset", "server_ids": []int64{a}}, "slug"},
		"slug too long":          {map[string]any{"slug": strings.Repeat("a", 65), "type": "offset", "server_ids": []int64{a}}, "slug"},
		"unknown type":           {map[string]any{"slug": "x", "type": "pie", "server_ids": []int64{a}}, "type"},
		"unknown range":          {map[string]any{"slug": "x", "type": "offset", "server_ids": []int64{a}, "default_range": "2h"}, "default_range"},
		"title too long":         {map[string]any{"slug": "x", "type": "offset", "server_ids": []int64{a}, "title": strings.Repeat("t", store.MaxGraphTitle+1)}, "title"},
		"title with a control":   {map[string]any{"slug": "x", "type": "offset", "server_ids": []int64{a}, "title": "a\nb"}, "title"},
		"title with an override": {map[string]any{"slug": "x", "type": "offset", "server_ids": []int64{a}, "title": "a\u202eb"}, "title"},
		"unknown server":         {map[string]any{"slug": "x", "type": "offset", "server_ids": []int64{a, 98765}}, "server_ids"},
		"no server":              {map[string]any{"slug": "x", "type": "offset", "server_ids": []int64{}}, "server_ids"},
		"duplicate server":       {map[string]any{"slug": "x", "type": "offset", "server_ids": []int64{a, a}}, "server_ids"},
		"stability with two":     {map[string]any{"slug": "x", "type": "stability", "server_ids": []int64{a, b}}, "server_ids"},
		"no SNMP target":         {map[string]any{"slug": "x", "type": "temperature", "server_ids": []int64{a}}, "server_ids"},
	} {
		r = c.do("POST", "/api/admin/graphs", c2.body)
		assert.NotEmpty(t, field(t, r, c2.field), name)
		assert.Equal(t, resFailure, e.lastAudit(actGraphCreate).Result, name)
	}
	r = c.do("POST", "/api/admin/graphs", map[string]any{"slug": "x", "type": "offset", "server_ids": []int64{a}, "id": 7})
	require.Equal(t, http.StatusBadRequest, r.code, "unknown field: %s", r.raw)

	r = c.do("GET", "/api/admin/graphs", nil)
	require.Equal(t, 200, r.code, r.raw)
	gs := list(t, r.body["graphs"])
	require.Len(t, gs, 2)
	assert.Equal(t, "lab-offset", obj(t, gs[0])["slug"])
	assert.Equal(t, "quiet", obj(t, gs[1])["slug"], "private definitions are listed too")

	r = c.do("GET", "/api/admin/graphs/quiet", nil)
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, "stability", r.str("type"))
	for _, p := range []string{"/api/admin/graphs/nope", "/api/admin/graphs/Not_A_Slug", "/api/admin/graphs/" + strings.Repeat("a", 65)} {
		r = c.do("GET", p, nil)
		require.Equal(t, http.StatusNotFound, r.code, "%s: %s", p, r.raw)
		require.Equal(t, "not_found", r.str("code"))
	}
	req, out := e.graphAuditRows()
	assert.Equal(t, req, out, "one outcome row per request row")
}

// PATCH merges onto the stored definition: fields left out keep their value.
func TestGraphPatchMerges(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()
	a := e.createServer(c, "a.example", "A")
	b := e.createServer(c, "b.example", "B")
	r := c.do("POST", "/api/admin/graphs", map[string]any{"slug": "g", "type": "offset", "server_ids": []int64{a, b},
		"default_range": "7d", "title": "Before", "public": true})
	require.Equal(t, http.StatusCreated, r.code, r.raw)
	id := idOf(t, r)

	r = c.do("PATCH", "/api/admin/graphs/g", map[string]any{"title": "After"}, withUA)
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, "After", r.str("title"))
	assert.Equal(t, "7d", r.str("default_range"))
	assert.Equal(t, true, r.body["public"])
	assert.Equal(t, []any{float64(a), float64(b)}, r.body["server_ids"])
	assert.Equal(t, id, idOf(t, r), "the id is kept")
	row := e.outcome(actGraphUpdate, "alice")
	assert.Equal(t, "graph:g", row.Object)
	assert.Equal(t, map[string]any{"title": map[string]any{"from": "Before", "to": "After"}}, row.Diff, "the diff holds only what changed")

	r = c.do("PATCH", "/api/admin/graphs/g", map[string]any{"public": false, "server_ids": []int64{b}, "default_range": "1h", "type": "stability"})
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, false, r.body["public"])
	assert.Equal(t, "stability", r.str("type"))
	assert.Equal(t, "1h", r.str("default_range"))
	assert.Equal(t, "After", r.str("title"))
	g, err := e.st.GetGraph(context.Background(), "g")
	require.NoError(t, err)
	assert.Equal(t, []int64{b}, g.ServerIDs)

	// The merged definition is validated as a whole.
	r = c.do("PATCH", "/api/admin/graphs/g", map[string]any{"server_ids": []int64{a, b}})
	assert.Contains(t, field(t, r, "server_ids"), "stability")
	row = e.lastAudit(actGraphUpdate)
	assert.Equal(t, resFailure, row.Result)
	assert.Contains(t, row.Reason, "server_ids")
	r = c.do("PATCH", "/api/admin/graphs/g", map[string]any{"type": "pie"})
	field(t, r, "type")
	// The slug changes only through rename.
	r = c.do("PATCH", "/api/admin/graphs/g", map[string]any{"slug": "h"})
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	_, err = e.st.GetGraph(context.Background(), "g")
	require.NoError(t, err)
	// An empty patch changes nothing and is still answered with the graph.
	r = c.do("PATCH", "/api/admin/graphs/g", map[string]any{})
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, "After", r.str("title"))

	r = c.do("PATCH", "/api/admin/graphs/nope", map[string]any{"title": "x"})
	require.Equal(t, http.StatusNotFound, r.code, r.raw)
	assert.Equal(t, "not found", e.lastAudit(actGraphUpdate).Reason)
	req, out := e.graphAuditRows()
	assert.Equal(t, req, out, "one outcome row per request row")
}

func TestGraphRenameAndDelete(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()
	a := e.createServer(c, "a.example", "A")
	e.createGraph(c, "old-name", a)
	e.createGraph(c, "taken", a)
	before, err := e.st.GetGraph(context.Background(), "old-name")
	require.NoError(t, err)

	r := c.do("POST", "/api/admin/graphs/old-name/rename", map[string]any{"slug": "new-name"}, withUA)
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, "new-name", r.str("slug"))
	assert.Equal(t, "/graph/new-name.png", r.str("url"))
	assert.Equal(t, before.ID, idOf(t, r), "the definition is kept")
	// Embeds of the old URL break: the response says so.
	assert.Contains(t, r.str("warning"), "/graph/old-name.png")
	assert.Contains(t, r.str("warning"), "no longer")
	row := e.outcome(actGraphRename, "alice")
	assert.Equal(t, "graph:old-name", row.Object)
	assert.Equal(t, map[string]any{"slug": map[string]any{"from": "old-name", "to": "new-name"}}, row.Diff)
	require.Equal(t, http.StatusNotFound, c.do("GET", "/api/admin/graphs/old-name", nil).code)
	require.Equal(t, 200, c.do("GET", "/api/admin/graphs/new-name", nil).code)

	r = c.do("POST", "/api/admin/graphs/new-name/rename", map[string]any{"slug": "taken"})
	require.Equal(t, http.StatusConflict, r.code, r.raw)
	assert.Equal(t, resFailure, e.lastAudit(actGraphRename).Result)
	r = c.do("POST", "/api/admin/graphs/new-name/rename", map[string]any{"slug": "Bad Slug"})
	field(t, r, "slug")
	r = c.do("POST", "/api/admin/graphs/gone/rename", map[string]any{"slug": "x"})
	require.Equal(t, http.StatusNotFound, r.code, r.raw)
	// Renaming to the same slug changes nothing and warns of nothing.
	r = c.do("POST", "/api/admin/graphs/new-name/rename", map[string]any{"slug": "new-name"})
	require.Equal(t, 200, r.code, r.raw)
	assert.Nil(t, r.body["warning"])

	r = c.do("DELETE", "/api/admin/graphs/new-name", rawBody(`{"x":1}`))
	require.Equal(t, http.StatusBadRequest, r.code, "a delete takes no body: %s", r.raw)
	r = c.do("DELETE", "/api/admin/graphs/new-name", nil, withUA)
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, "deleted", r.str("status"))
	row = e.outcome(actGraphDelete, "alice")
	assert.Equal(t, "graph:new-name", row.Object)
	assert.Equal(t, map[string]any{"from": "new-name", "to": nil}, row.Diff["slug"])
	r = c.do("DELETE", "/api/admin/graphs/new-name", nil)
	require.Equal(t, http.StatusNotFound, r.code, r.raw)
	assert.Equal(t, resFailure, e.lastAudit(actGraphDelete).Result)
	req, out := e.graphAuditRows()
	assert.Equal(t, req, out, "one outcome row per request row")
}

// Without the request audit row no graph is created, changed or removed.
func TestGraphMutationsFailClosedOnAudit(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()
	a := e.createServer(c, "a.example", "A")
	e.createGraph(c, "g", a)
	before := e.stateOf()
	e.st.mu.Lock()
	e.st.failErr = errFake
	e.st.mu.Unlock()
	for _, ep := range []endpoint{
		{"POST", "/api/admin/graphs", map[string]any{"slug": "h", "type": "offset", "server_ids": []int64{a}}},
		{"PATCH", "/api/admin/graphs/g", map[string]any{"title": "x"}},
		{"POST", "/api/admin/graphs/g/rename", map[string]any{"slug": "h"}},
		{"DELETE", "/api/admin/graphs/g", nil},
	} {
		r := c.do(ep.method, ep.path, ep.body)
		assert.Equal(t, http.StatusInternalServerError, r.code, "%s %s: %s", ep.method, ep.path, r.raw)
	}
	e.st.mu.Lock()
	e.st.failErr = nil
	e.st.mu.Unlock()
	assert.Equal(t, before, e.stateOf())
}

// An unexpected store error is a generic 500, not a leaked message.
func TestGraphInternalError(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()
	a := e.createServer(c, "a.example", "A")
	e.createGraph(c, "g", a)
	e.st.dom.failGet = errFake
	defer func() { e.st.dom.failGet = nil }()
	for _, ep := range []endpoint{
		{"GET", "/api/admin/graphs/g", nil},
		{"PATCH", "/api/admin/graphs/g", map[string]any{"title": "x"}},
	} {
		r := c.do(ep.method, ep.path, ep.body)
		require.Equal(t, http.StatusInternalServerError, r.code, r.raw)
		require.Equal(t, "internal", r.str("code"))
		require.NotContains(t, r.raw, errFake.Error())
	}
	assert.Equal(t, "internal error", e.lastAudit(actGraphUpdate).Reason)
	assert.True(t, bytes.Contains([]byte(e.logText()), []byte(errFake.Error())))
}

// A graph PATCH and a rename are based on a read: they must name its
// version, and lose against a change made in the meantime.
func TestGraphChangesNeedCurrentVersion(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()
	a := e.createServer(c, "a.example", "A")
	e.createGraph(c, "g", a)
	get := func(slug string) resp {
		r := c.do("GET", "/api/admin/graphs/"+slug, nil)
		require.Equal(t, 200, r.code, r.raw)
		return r
	}
	v1 := get("g").str("version")
	require.Len(t, v1, 16)
	assert.Equal(t, v1, obj(t, list(t, c.do("GET", "/api/admin/graphs", nil).body["graphs"])[0])["version"])

	// Missing: 400 naming the field. (The explicit empty version keeps the
	// test client from adding one.) An unknown graph is still a 404.
	for _, ep := range []endpoint{
		{"PATCH", "/api/admin/graphs/g", map[string]any{"title": "B", "version": ""}},
		{"POST", "/api/admin/graphs/g/rename", map[string]any{"slug": "h", "version": ""}},
	} {
		r := c.do(ep.method, ep.path, ep.body)
		assert.Contains(t, field(t, r, "version"), "required", ep.path)
	}
	assert.Equal(t, resFailure, e.lastAudit(actGraphRename).Result)
	r := c.do("PATCH", "/api/admin/graphs/nope", map[string]any{"title": "B", "version": ""})
	require.Equal(t, http.StatusNotFound, r.code, r.raw)

	// Two administrators read the same version; the second write loses.
	r = c.do("PATCH", "/api/admin/graphs/g", map[string]any{"title": "First", "version": v1})
	require.Equal(t, 200, r.code, r.raw)
	v2 := r.str("version")
	assert.NotEqual(t, v1, v2)
	r = c.do("PATCH", "/api/admin/graphs/g", map[string]any{"public": true, "version": v1}, withUA)
	require.Equal(t, http.StatusConflict, r.code, r.raw)
	assert.Equal(t, "version_mismatch", r.str("code"))
	assert.Contains(t, r.str("error"), "graph")
	row := e.outcome(actGraphUpdate, "alice")
	assert.Equal(t, resFailure, row.Result)
	assert.Empty(t, row.Diff)
	r = c.do("POST", "/api/admin/graphs/g/rename", map[string]any{"slug": "h", "version": v1})
	require.Equal(t, http.StatusConflict, r.code, r.raw)
	assert.Equal(t, "version_mismatch", r.str("code"))
	g, err := e.st.GetGraph(context.Background(), "g")
	require.NoError(t, err)
	assert.Equal(t, "First", g.Title)
	assert.False(t, g.Public)

	// If-Match works as well; an explicit empty version in the body wins.
	im := func(v string) func(*http.Request) {
		return func(r *http.Request) { r.Header.Set("If-Match", `"`+v+`"`) }
	}
	r = c.do("PATCH", "/api/admin/graphs/g", map[string]any{"public": true, "version": ""}, im(v2))
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	r = c.do("PATCH", "/api/admin/graphs/g", rawBody(`{"public":true}`), im(v2))
	require.Equal(t, 200, r.code, r.raw)
	v3 := r.str("version")
	assert.NotEqual(t, v2, v3)
	// The slug is part of the version: a rename changes it.
	r = c.do("POST", "/api/admin/graphs/g/rename", rawBody(`{"slug":"h"}`), im(v3))
	require.Equal(t, 200, r.code, r.raw)
	v4 := r.str("version")
	assert.NotEqual(t, v3, v4)
	assert.Equal(t, v4, get("h").str("version"))

	// The check holds under the change's own lock: a change that lands
	// between the handler's read and its write is still caught.
	underneath := func(title string) {
		once := true
		e.st.dom.beforeModifyGraph = func() {
			if once {
				once = false
				g := e.st.dom.graphs["h"]
				g.Title = title
				e.st.dom.graphs["h"] = g
			}
		}
	}
	underneath("changed underneath")
	r = c.do("PATCH", "/api/admin/graphs/h", map[string]any{"default_range": "7d", "version": v4})
	require.Equal(t, http.StatusConflict, r.code, r.raw)
	assert.Equal(t, "version_mismatch", r.str("code"))
	v5 := get("h").str("version")
	underneath("changed again")
	r = c.do("POST", "/api/admin/graphs/h/rename", map[string]any{"slug": "i", "version": v5})
	require.Equal(t, http.StatusConflict, r.code, r.raw)
	g, err = e.st.GetGraph(context.Background(), "h")
	require.NoError(t, err, "not renamed")
	assert.Equal(t, "changed again", g.Title)
	assert.Equal(t, store.DefaultGraphRange, g.DefaultRange)
	req, out := e.graphAuditRows()
	assert.Equal(t, req, out, "one outcome row per request row")
}

// The audit diff's "from" is what the change replaced, read inside the
// change itself, not what an earlier read saw.
func TestGraphAuditBeforeIsReadInsideTheChange(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()
	a := e.createServer(c, "a.example", "A")
	r := c.do("POST", "/api/admin/graphs", map[string]any{"slug": "g", "type": "offset", "server_ids": []int64{a}, "title": "As read"})
	require.Equal(t, http.StatusCreated, r.code, r.raw)
	e.st.dom.beforeModifyGraph = func() {
		g := e.st.dom.graphs["g"]
		g.Title = "changed underneath"
		e.st.dom.graphs["g"] = g
	}
	r = c.do("DELETE", "/api/admin/graphs/g", nil, withUA)
	require.Equal(t, 200, r.code, r.raw)
	row := e.outcome(actGraphDelete, "alice")
	assert.Equal(t, map[string]any{"from": "changed underneath", "to": nil}, row.Diff["title"])
}

// A form gets every invalid field of a graph back at once, each with the
// server's message.
func TestGraphValidationReportsAllFields(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()
	a := e.createServer(c, "a.example", "A")
	r := c.do("POST", "/api/admin/graphs", map[string]any{"slug": "Bad Slug", "type": "pie", "server_ids": []int64{},
		"default_range": "2h", "title": "a\u202Eb"})
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	require.Equal(t, "validation", r.str("code"))
	fields := obj(t, r.body["fields"])
	for _, f := range []string{"slug", "type", "server_ids", "default_range", "title"} {
		assert.NotEmpty(t, fields[f], "%s: %s", f, r.raw)
	}
	assert.Len(t, fields, 5)
	assert.Contains(t, e.lastAudit(actGraphCreate).Reason, "default_range")

	e.createGraph(c, "g", a)
	r = c.do("PATCH", "/api/admin/graphs/g", map[string]any{"type": "stability", "server_ids": []int64{a, a}, "default_range": "", "title": "x\u200Fy"})
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	fields = obj(t, r.body["fields"])
	for _, f := range []string{"server_ids", "default_range", "title"} {
		assert.NotEmpty(t, fields[f], "%s: %s", f, r.raw)
	}
	// Rules that need the stored servers are checked once the rest is valid.
	r = c.do("PATCH", "/api/admin/graphs/g", map[string]any{"type": "temperature"})
	assert.Contains(t, field(t, r, "server_ids"), "SNMP")
}

// fakePreview is the renderer behind the admin preview.
type fakePreview struct {
	slug, query string
	png         []byte
	err         error
}

func (f *fakePreview) Preview(_ context.Context, slug, rawQuery string) ([]byte, error) {
	f.slug, f.query = slug, rawQuery
	return f.png, f.err
}

func withPreview(p GraphPreviewer) envOpt { return func(d *Deps) { d.GraphPreview = p } }

// The admin preview serves the image of any definition, public or not, to a
// full session only: an image content type under the Admin header class,
// never cached, never embeddable elsewhere.
func TestGraphPreview(t *testing.T) {
	png := []byte("\x89PNG\r\n\x1a\nfake")
	fp := &fakePreview{png: png}
	e := newEnv(t, withPreview(fp))
	c, _ := e.admin()
	a := e.createServer(c, "a.example", "A")
	e.createGraph(c, "quiet", a) // not public
	audits := len(e.st.auditRows())

	site, err := httpsec.NewHeaders(httpsec.Options{})
	require.NoError(t, err)
	h := site.Handler(e.h)
	req := httptest.NewRequest("GET", testOrigin+"/api/admin/graphs/quiet/preview.png?w=640&theme=light&v=abc", nil)
	req.RemoteAddr = c.ip + ":40000"
	req.AddCookie(&http.Cookie{Name: auth.SessionCookie, Value: c.tok})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	require.Equal(t, 200, rec.Code, rec.Body.String())
	assert.Equal(t, png, rec.Body.Bytes())
	assert.Equal(t, "quiet", fp.slug)
	assert.Equal(t, "w=640&theme=light&v=abc", fp.query)
	hd := rec.Header()
	assert.Equal(t, "image/png", hd.Get("Content-Type"))
	assert.Equal(t, "no-store", hd.Get("Cache-Control"))
	assert.Equal(t, "nosniff", hd.Get("X-Content-Type-Options"))
	assert.Equal(t, site.CSP(httpsec.Admin), hd.Get("Content-Security-Policy"), "the Admin class, not the Image class")
	assert.Contains(t, hd.Get("Content-Security-Policy"), "frame-ancestors 'none'")
	assert.NotEqual(t, "cross-origin", hd.Get("Cross-Origin-Resource-Policy"), "not hot-linkable")
	assert.Empty(t, hd.Get("ETag"))
	assert.Empty(t, hd.Get("Age"))
	assert.Len(t, e.st.auditRows(), audits, "a preview is a read")

	// Errors are the admin API's JSON errors with a code.
	r := c.do("GET", "/api/admin/graphs/Not_A_Slug/preview.png", nil)
	require.Equal(t, http.StatusNotFound, r.code, r.raw)
	fp.err = store.ErrGraphNotFound
	r = c.do("GET", "/api/admin/graphs/gone/preview.png", nil)
	require.Equal(t, http.StatusNotFound, r.code, r.raw)
	assert.Equal(t, "not_found", r.str("code"))
	fp.err = &graphsvc.ParamError{Msg: "invalid 'theme': want dark or light"}
	r = c.do("GET", "/api/admin/graphs/quiet/preview.png?theme=pink", nil)
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	assert.Equal(t, "bad_request", r.str("code"))
	assert.Contains(t, r.str("error"), "theme")
	fp.err = graphsvc.ErrBusy
	r = c.do("GET", "/api/admin/graphs/quiet/preview.png", nil)
	require.Equal(t, http.StatusServiceUnavailable, r.code, r.raw)
	assert.Equal(t, "busy", r.str("code"))
	assert.NotEmpty(t, r.hdr.Get("Retry-After"))
	fp.err = errors.New("renderer exploded: " + secCommunity)
	r = c.do("GET", "/api/admin/graphs/quiet/preview.png", nil)
	require.Equal(t, http.StatusInternalServerError, r.code, r.raw)
	assert.Equal(t, "internal", r.str("code"))
	assert.NotContains(t, r.raw, "exploded")

	// No session, no image; and without a renderer the route says so.
	fp.err = nil
	anon := e.client()
	require.Equal(t, http.StatusUnauthorized, anon.do("GET", "/api/admin/graphs/quiet/preview.png", nil).code)
	e2 := newEnv(t, withPreview(nil))
	c2, _ := e2.admin()
	r = c2.do("GET", "/api/admin/graphs/quiet/preview.png", nil)
	require.Equal(t, http.StatusServiceUnavailable, r.code, r.raw)
	assert.Equal(t, "unavailable", r.str("code"))
}
