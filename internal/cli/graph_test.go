package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/store"
)

type fakeGraphs struct {
	gs   []store.Graph
	last store.GraphInput
}

func (f *fakeGraphs) CreateGraph(_ context.Context, in store.GraphInput) (store.Graph, error) {
	for _, g := range f.gs {
		if g.Slug == in.Slug {
			return store.Graph{}, store.ErrSlugExists
		}
	}
	f.last = in
	g := store.Graph{ID: int64(len(f.gs) + 1), Slug: in.Slug, Type: in.Type, ServerIDs: in.ServerIDs, DefaultRange: in.DefaultRange, Title: in.Title, Public: in.Public}
	f.gs = append(f.gs, g)
	return g, nil
}
func (f *fakeGraphs) ListGraphs(context.Context) ([]store.Graph, error) { return f.gs, nil }
func (f *fakeGraphs) DeleteGraph(_ context.Context, slug string) error {
	for i, g := range f.gs {
		if g.Slug == slug {
			f.gs = append(f.gs[:i], f.gs[i+1:]...)
			return nil
		}
	}
	return store.ErrGraphNotFound
}
func (f *fakeGraphs) RenameGraph(_ context.Context, slug, n string) (store.Graph, error) {
	if !store.ValidSlug(n) {
		return store.Graph{}, store.ErrInvalidSlug
	}
	for i := range f.gs {
		if f.gs[i].Slug == slug {
			f.gs[i].Slug = n
			return f.gs[i], nil
		}
	}
	return store.Graph{}, store.ErrGraphNotFound
}

func TestGraphCLI(t *testing.T) {
	ctx := context.Background()
	f := &fakeGraphs{}
	var out bytes.Buffer
	require.NoError(t, RunGraph(ctx, f, testAudit(), []string{"add", "--slug", "main", "--type", "offset", "--servers", "1, 2", "--range", "7d", "--title", "Main", "--public"}, &out))
	require.Contains(t, out.String(), "added graph main")
	require.Equal(t, []int64{1, 2}, f.last.ServerIDs)
	require.True(t, f.last.Public)
	require.Equal(t, "7d", f.last.DefaultRange)

	out.Reset()
	require.NoError(t, RunGraph(ctx, f, testAudit(), []string{"list"}, &out))
	require.Contains(t, out.String(), "/graph/main.png")
	require.Contains(t, out.String(), "1,2")

	out.Reset()
	require.NoError(t, RunGraph(ctx, f, testAudit(), []string{"rename", "main", "site"}, &out))
	require.NoError(t, RunGraph(ctx, f, testAudit(), []string{"list"}, &out))
	require.Contains(t, out.String(), "/graph/site.png")

	err := RunGraph(ctx, f, testAudit(), []string{"add", "--slug", "site", "--type", "offset", "--servers", "1"}, &out)
	require.ErrorContains(t, err, "already exists")
	require.ErrorContains(t, RunGraph(ctx, f, testAudit(), []string{"rename", "site", "Bad_"}, &out), "invalid slug")
	require.ErrorContains(t, RunGraph(ctx, f, testAudit(), []string{"remove", "nope"}, &out), "no such graph")
	require.NoError(t, RunGraph(ctx, f, testAudit(), []string{"remove", "site"}, &out))
	require.Empty(t, f.gs)
}

func TestGraphCLIUsage(t *testing.T) {
	ctx := context.Background()
	f := &fakeGraphs{}
	var out bytes.Buffer
	for _, args := range [][]string{
		nil, {"bogus"}, {"add"}, {"add", "--slug", "x", "--type", "offset"},
		{"add", "--slug", "x", "--type", "offset", "--servers", "a"},
		{"add", "--slug", "x", "--type", "offset", "--servers", "0"},
		{"add", "--slug", "x", "--type", "offset", "--servers", "1", "extra"},
		{"remove"}, {"rename", "a"},
	} {
		err := RunGraph(ctx, f, testAudit(), args, &out)
		require.Error(t, err, strings.Join(args, " "))
	}
	require.Empty(t, f.gs)
}

func TestGraphCLIAddRejectsInvisibleTitle(t *testing.T) {
	f := &fakeGraphs{}
	var out bytes.Buffer
	for _, bad := range []string{"evil\u202Egnp", "a\u200Bb", "a\nb"} {
		err := RunGraph(context.Background(), f, testAudit(), []string{"add", "--slug", "x", "--type", "offset", "--servers", "1", "--title", bad}, &out)
		require.ErrorContains(t, err, "invalid title", "%q", bad)
	}
	require.Empty(t, f.gs)
}

func TestGraphAudit(t *testing.T) {
	ctx := context.Background()
	f := &fakeGraphs{}
	au, rec := newTestAudit()
	require.NoError(t, RunGraph(ctx, f, au, []string{"add", "--slug", "main", "--type", "offset", "--servers", "1,2"}, &bytes.Buffer{}))
	row := requirePair(t, rec, "graph.create", "graph:main", "success")
	require.Equal(t, map[string]any{"from": nil, "to": "offset"}, row.Diff["type"])
	require.NoError(t, RunGraph(ctx, f, au, []string{"rename", "main", "site"}, &bytes.Buffer{}))
	row = requirePair(t, rec, "graph.rename", "graph:main", "success")
	require.Equal(t, map[string]any{"slug": map[string]any{"from": "main", "to": "site"}}, normalize(t, row.Diff))
	require.NoError(t, RunGraph(ctx, f, au, []string{"remove", "site"}, &bytes.Buffer{}))
	requirePair(t, rec, "graph.delete", "graph:site", "success")
	n := len(rec.rows)
	require.NoError(t, RunGraph(ctx, f, au, []string{"list"}, &bytes.Buffer{}))
	require.Len(t, rec.rows, n)
}
