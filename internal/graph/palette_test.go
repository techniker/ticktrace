package graph

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// webFile reads a file of the web app relative to the repository root.
func webFile(t *testing.T, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "web", "src", rel))
	if err != nil {
		t.Fatalf("read %s: %v", rel, err)
	}
	return string(b)
}

var hexRe = regexp.MustCompile(`'(#[0-9a-fA-F]{6})'`)

// block returns the text between the first `{` after start and its matching `}`.
func block(t *testing.T, src, start string) string {
	t.Helper()
	i := strings.Index(src, start)
	if i < 0 {
		t.Fatalf("%q not found", start)
	}
	j := strings.Index(src[i:], "{") + i
	depth := 0
	for k := j; k < len(src); k++ {
		switch src[k] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return src[j+1 : k]
			}
		}
	}
	t.Fatalf("unbalanced block after %q", start)
	return ""
}

// TestPaletteMatchesWeb parses web/src/lib/palette.ts (SERIES, TOKENS,
// DASHES) and web/src/theme.css (--rule) and compares them with palette.go,
// so the PNG graphs and the web charts cannot drift apart.
func TestPaletteMatchesWeb(t *testing.T) {
	ts := webFile(t, "lib/palette.ts")

	series := block(t, ts, "export const SERIES")
	for _, th := range []Theme{ThemeDark, ThemeLight} {
		m := regexp.MustCompile(string(th) + `:\s*\[([^\]]*)\]`).FindStringSubmatch(series)
		if m == nil {
			t.Fatalf("SERIES.%s not found", th)
		}
		var web []string
		for _, h := range hexRe.FindAllStringSubmatch(m[1], -1) {
			web = append(web, strings.ToLower(h[1]))
		}
		got := PaletteFor(th).Series
		if len(web) != len(got) {
			t.Fatalf("%s: web has %d series colours, Go %d", th, len(web), len(got))
		}
		for i := range web {
			if web[i] != strings.ToLower(got[i]) {
				t.Errorf("%s series %d: web %s, Go %s", th, i, web[i], got[i])
			}
		}
	}

	tokens := block(t, ts, "export const TOKENS")
	tokRe := regexp.MustCompile(`'?([a-z0-9-]+)'?:\s*'(#[0-9a-fA-F]{6})'`)
	for _, th := range []Theme{ThemeDark, ThemeLight} {
		web := map[string]string{}
		for _, m := range tokRe.FindAllStringSubmatch(block(t, tokens, string(th)+":"), -1) {
			web[m[1]] = strings.ToLower(m[2])
		}
		p := PaletteFor(th)
		want := map[string]string{
			"bg": p.Bg, "surface": p.Surface, "surface-2": p.Surface2, "text": p.Text,
			"text-muted": p.TextMuted, "accent": p.Accent, "ok": p.OK, "warn": p.Warn, "bad": p.Bad,
		}
		if len(web) != len(want) {
			t.Errorf("%s: web has %d tokens, Go compares %d", th, len(web), len(want))
		}
		for k, v := range want {
			if web[k] != strings.ToLower(v) {
				t.Errorf("%s token %s: web %q, Go %q", th, k, web[k], v)
			}
		}
	}

	// DASHES: [[], [8, 4], [2, 3], [10, 3, 2, 3]]
	m := regexp.MustCompile(`DASHES[^=]*=\s*\[(.*)\];`).FindStringSubmatch(ts)
	if m == nil {
		t.Fatal("DASHES not found")
	}
	var dashes [][]float64
	for _, g := range regexp.MustCompile(`\[([0-9,\s]*)\]`).FindAllStringSubmatch(m[1], -1) {
		var d []float64
		for _, f := range strings.FieldsFunc(g[1], func(r rune) bool { return r == ',' || r == ' ' }) {
			v, err := strconv.ParseFloat(f, 64)
			if err != nil {
				t.Fatal(err)
			}
			d = append(d, v)
		}
		dashes = append(dashes, d)
	}
	if len(dashes) != len(Dashes) {
		t.Fatalf("web has %d dash patterns, Go %d", len(dashes), len(Dashes))
	}
	for i := range dashes {
		if len(dashes[i]) != len(Dashes[i]) {
			t.Errorf("dash %d: web %v, Go %v", i, dashes[i], Dashes[i])
			continue
		}
		for k := range dashes[i] {
			if dashes[i][k] != Dashes[i][k] {
				t.Errorf("dash %d: web %v, Go %v", i, dashes[i], Dashes[i])
			}
		}
	}

	// theme.css: the custom properties of :root (dark) and of
	// :root[data-theme='light'] must equal the Go palette, including --rule
	// (which palette.ts does not carry).
	css := webFile(t, "theme.css")
	propRe := regexp.MustCompile(`--([a-z0-9-]+):\s*(#[0-9a-fA-F]{6})\s*;`)
	for th, sel := range map[Theme]string{ThemeDark: ":root {", ThemeLight: ":root[data-theme='light'] {"} {
		props := map[string]string{}
		for _, m := range propRe.FindAllStringSubmatch(block(t, css, sel), -1) {
			props[m[1]] = strings.ToLower(m[2])
		}
		p := PaletteFor(th)
		for k, v := range map[string]string{
			"bg": p.Bg, "surface": p.Surface, "surface-2": p.Surface2, "rule": p.Rule,
			"text": p.Text, "text-muted": p.TextMuted, "accent": p.Accent, "ok": p.OK, "warn": p.Warn, "bad": p.Bad,
		} {
			if props[k] != strings.ToLower(v) {
				t.Errorf("theme.css %s --%s: %q, Go %q", th, k, props[k], v)
			}
		}
	}
}

func TestPaletteColours(t *testing.T) {
	p := PaletteFor(ThemeLight)
	c := p.SeriesColor(11) // wraps: 11 mod 10 = 1
	if c != mustHex(p.Series[1]) {
		t.Errorf("SeriesColor(11) = %v", c)
	}
	if d := DashFor(5); len(d) != 2 { // 5 mod 4 = 1: [8, 4]
		t.Errorf("DashFor(5) = %v", d)
	}
	if PaletteFor("").Surface != PaletteFor(ThemeDark).Surface {
		t.Error("the empty theme is not dark")
	}
}
