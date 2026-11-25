package web

import (
	"io/fs"
	"testing"
	"testing/fstest"
)

func TestDistHasIndex(t *testing.T) {
	b, err := fs.ReadFile(Dist(), "index.html")
	if err != nil || len(b) == 0 {
		t.Fatalf("embedded dist has no index.html: %v", err)
	}
}

func TestPickPrefersBuiltApp(t *testing.T) {
	root := fstest.MapFS{
		"index.html":      {Data: []byte("placeholder")},
		"app/index.html":  {Data: []byte("app")},
		"app/assets/a.js": {Data: []byte("js")},
	}
	got, err := fs.ReadFile(pick(root), "index.html")
	if err != nil || string(got) != "app" {
		t.Fatalf("index.html = %q, %v; want the app's", got, err)
	}
	if _, err := fs.Stat(pick(root), "assets/a.js"); err != nil {
		t.Fatalf("assets not served from the app root: %v", err)
	}
}

func TestPickFallsBackToPlaceholder(t *testing.T) {
	cases := map[string]fstest.MapFS{
		"no app dir":       {"index.html": {Data: []byte("placeholder")}},
		"app without html": {"index.html": {Data: []byte("placeholder")}, "app/other": {Data: []byte("x")}},
	}
	for name, root := range cases {
		got, err := fs.ReadFile(pick(root), "index.html")
		if err != nil || string(got) != "placeholder" {
			t.Errorf("%s: index.html = %q, %v; want the placeholder", name, got, err)
		}
	}
}
