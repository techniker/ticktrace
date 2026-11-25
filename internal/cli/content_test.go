package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/store"
)

type fakeContent struct {
	links []store.Link
	texts []store.Text
	next  int64
}

func (f *fakeContent) AddLink(_ context.Context, title, url string) (int64, error) {
	f.next++
	f.links = append(f.links, store.Link{ID: f.next, Position: len(f.links) + 1, Title: title, URL: url})
	return f.next, nil
}
func (f *fakeContent) ListLinks(context.Context) ([]store.Link, error) { return f.links, nil }
func (f *fakeContent) RemoveLink(_ context.Context, id int64) error {
	for i, l := range f.links {
		if l.ID == id {
			f.links = append(f.links[:i], f.links[i+1:]...)
			return nil
		}
	}
	return pgx.ErrNoRows
}
func (f *fakeContent) MoveLink(_ context.Context, id int64, pos int) error {
	for i := range f.links {
		if f.links[i].ID == id {
			f.links[i].Position = pos
			return nil
		}
	}
	return pgx.ErrNoRows
}
func (f *fakeContent) AddText(_ context.Context, md string) (int64, error) {
	f.next++
	f.texts = append(f.texts, store.Text{ID: f.next, Position: len(f.texts) + 1, Markdown: md})
	return f.next, nil
}
func (f *fakeContent) ListTexts(context.Context) ([]store.Text, error) { return f.texts, nil }
func (f *fakeContent) RemoveText(_ context.Context, id int64) error {
	for i, t := range f.texts {
		if t.ID == id {
			f.texts = append(f.texts[:i], f.texts[i+1:]...)
			return nil
		}
	}
	return pgx.ErrNoRows
}
func (f *fakeContent) MoveText(_ context.Context, id int64, pos int) error {
	for i := range f.texts {
		if f.texts[i].ID == id {
			f.texts[i].Position = pos
			return nil
		}
	}
	return pgx.ErrNoRows
}

func TestLinkRejectsNonHTTPURLs(t *testing.T) {
	f := &fakeContent{}
	for _, u := range []string{
		"javascript:alert(1)", "JavaScript:alert(1)", "data:text/html,x", "ftp://example.org/",
		"file:///etc/passwd", "//example.org", "example.org", "https://", "https://user:pw@example.org/", "",
	} {
		err := RunLink(context.Background(), f, testAudit(), []string{"add", "T", u}, &bytes.Buffer{})
		assert.Error(t, err, u)
	}
	assert.Empty(t, f.links, "nothing stored")
	for _, u := range []string{"http://example.org", "https://example.org/a?b=c#d"} {
		require.NoError(t, RunLink(context.Background(), f, testAudit(), []string{"add", "T", u}, &bytes.Buffer{}), u)
	}
	assert.Len(t, f.links, 2)
	require.NoError(t, RunLink(context.Background(), f, testAudit(), []string{"add", "Up", "HTTPS://Example.org/A"}, &bytes.Buffer{}))
	assert.Equal(t, "https://Example.org/A", f.links[2].URL, "scheme lower-cased, rest untouched")
	assert.Error(t, RunLink(context.Background(), f, testAudit(), []string{"add", "  ", "https://example.org"}, &bytes.Buffer{}), "empty title")
}

func TestLinkCommands(t *testing.T) {
	f := &fakeContent{}
	ctx := context.Background()
	var out bytes.Buffer
	require.NoError(t, RunLink(ctx, f, testAudit(), []string{"add", "Home page", "https://example.org"}, &out))
	assert.Equal(t, "added link 1\n", out.String())
	out.Reset()
	require.NoError(t, RunLink(ctx, f, testAudit(), []string{"list"}, &out))
	assert.Contains(t, out.String(), "Home page")
	assert.Contains(t, out.String(), "https://example.org")
	require.NoError(t, RunLink(ctx, f, testAudit(), []string{"move", "1", "7"}, &out))
	assert.Equal(t, 7, f.links[0].Position)
	assert.Error(t, RunLink(ctx, f, testAudit(), []string{"move", "1", "-1"}, &out))
	assert.Error(t, RunLink(ctx, f, testAudit(), []string{"move", "1"}, &out))
	assert.Error(t, RunLink(ctx, f, testAudit(), []string{"move", "9", "1"}, &out))
	require.NoError(t, RunLink(ctx, f, testAudit(), []string{"remove", "1"}, &out))
	assert.Error(t, RunLink(ctx, f, testAudit(), []string{"remove", "1"}, &out))
	assert.Error(t, RunLink(ctx, f, testAudit(), []string{"remove", "x"}, &out))
	assert.Error(t, RunLink(ctx, f, testAudit(), nil, &out))
	assert.Error(t, RunLink(ctx, f, testAudit(), []string{"bogus"}, &out))
}

func TestTextCommands(t *testing.T) {
	f := &fakeContent{}
	ctx := context.Background()
	var out bytes.Buffer
	require.NoError(t, RunText(ctx, f, testAudit(), []string{"add"}, strings.NewReader("\n# Title\n\nbody <b>x</b>\n\n"), &out))
	assert.Equal(t, "# Title\n\nbody <b>x</b>", f.texts[0].Markdown, "stored as given (rendering is safe at serve time), trimmed")
	assert.Error(t, RunText(ctx, f, testAudit(), []string{"add"}, strings.NewReader("  \n"), &out), "empty stdin")
	assert.Error(t, RunText(ctx, f, testAudit(), []string{"add"}, strings.NewReader(strings.Repeat("x", adminval.MaxTextBytes+1)), &out), "too large")
	assert.Error(t, RunText(ctx, f, testAudit(), []string{"add", "extra"}, strings.NewReader("x"), &out))
	out.Reset()
	require.NoError(t, RunText(ctx, f, testAudit(), []string{"list"}, nil, &out))
	assert.Contains(t, out.String(), "# Title")
	require.NoError(t, RunText(ctx, f, testAudit(), []string{"move", "1", "0"}, nil, &out))
	require.NoError(t, RunText(ctx, f, testAudit(), []string{"remove", "1"}, nil, &out))
	assert.True(t, errors.Is(RunText(ctx, f, testAudit(), []string{"remove", "1"}, nil, &out), pgx.ErrNoRows))
}

func TestContentAudit(t *testing.T) {
	ctx := context.Background()
	f := &fakeContent{}
	au, rec := newTestAudit()
	require.NoError(t, RunLink(ctx, f, au, []string{"add", "Home", "https://example.org"}, &bytes.Buffer{}))
	row := requirePair(t, rec, "link.create", "link:1", "success")
	assert.Equal(t, map[string]any{"from": nil, "to": "https://example.org"}, row.Diff["url"])
	require.NoError(t, RunLink(ctx, f, au, []string{"move", "1", "3"}, &bytes.Buffer{}))
	requirePair(t, rec, "link.reorder", "links", "success")
	require.NoError(t, RunLink(ctx, f, au, []string{"remove", "1"}, &bytes.Buffer{}))
	row = requirePair(t, rec, "link.delete", "link:1", "success")
	assert.Equal(t, map[string]any{"from": "Home", "to": nil}, row.Diff["title"])

	require.NoError(t, RunText(ctx, f, au, []string{"add"}, strings.NewReader("# Note\n"), &bytes.Buffer{}))
	row = requirePair(t, rec, "text.create", "text:2", "success")
	assert.Equal(t, map[string]any{"from": nil, "to": "# Note"}, row.Diff["markdown"])
	require.NoError(t, RunText(ctx, f, au, []string{"move", "2", "1"}, nil, &bytes.Buffer{}))
	requirePair(t, rec, "text.reorder", "texts", "success")
	require.NoError(t, RunText(ctx, f, au, []string{"remove", "2"}, nil, &bytes.Buffer{}))
	requirePair(t, rec, "text.delete", "text:2", "success")

	n := len(rec.rows)
	require.NoError(t, RunLink(ctx, f, au, []string{"list"}, &bytes.Buffer{}))
	require.NoError(t, RunText(ctx, f, au, []string{"list"}, nil, &bytes.Buffer{}))
	require.Len(t, rec.rows, n)
}
