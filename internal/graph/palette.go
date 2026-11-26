package graph

import (
	"fmt"
	"image/color"
	"strconv"
)

// Palette is the colour set of one theme. The values equal
// web/src/lib/palette.ts (SERIES, TOKENS) and web/src/theme.css (--rule);
// TestPaletteMatchesWeb parses both files and fails when they drift apart.
// The web side validates contrast and colour-vision distances
// (scripts/check-palette.mjs), so the PNG graphs inherit those checks.
type Palette struct {
	Series                                       []string
	Bg, Surface, Surface2, Rule, Text, TextMuted string
	Accent, OK, Warn, Bad                        string
}

var palettes = map[Theme]Palette{
	ThemeDark: {
		Series:    []string{"#E69F00", "#56B4E9", "#009E73", "#F0E442", "#0072B2", "#CC79A7", "#9C7CFF", "#D0D0D0", "#7C6212", "#905080"},
		Bg:        "#0e1013",
		Surface:   "#151820",
		Surface2:  "#1b1f29",
		Rule:      "#2a2f3b",
		Text:      "#e4e7ec",
		TextMuted: "#8c94a3",
		Accent:    "#5aa9ff",
		OK:        "#37e6a0",
		Warn:      "#a08737",
		Bad:       "#e65a46",
	},
	ThemeLight: {
		Series:    []string{"#0072B2", "#D55E00", "#009E73", "#CC79A7", "#882255", "#332288", "#5028F8", "#5890F8", "#C800A0", "#709048"},
		Bg:        "#f6f7f9",
		Surface:   "#ffffff",
		Surface2:  "#eef0f4",
		Rule:      "#d3d8e0",
		Text:      "#15181f",
		TextMuted: "#5a6373",
		Accent:    "#0b63c4",
		OK:        "#006e3c",
		Warn:      "#735000",
		Bad:       "#b4321e",
	},
}

// Dashes are the dash patterns (px) that accompany the colours in overlays,
// index-aligned with palette.ts DASHES: series i gets colour i mod 10 and
// dash i mod 4, so colour is never the only cue in a PNG (which has no
// cursor tooltip to name a line).
var Dashes = [][]float64{{}, {8, 4}, {2, 3}, {10, 3, 2, 3}}

// PaletteFor returns the palette of a theme; the empty theme is dark (the
// web default).
func PaletteFor(t Theme) Palette {
	if t == "" {
		t = ThemeDark
	}
	return palettes[t]
}

// SeriesColor is the colour of series i (wrapping).
func (p Palette) SeriesColor(i int) color.NRGBA {
	return mustHex(p.Series[i%len(p.Series)])
}

// DashFor is the dash pattern (px) of series i (wrapping).
func DashFor(i int) []float64 { return Dashes[i%len(Dashes)] }

// mustHex parses #rrggbb; the palette is a compile-time table, so a bad
// value is a programming error caught by the tests.
func mustHex(s string) color.NRGBA {
	if len(s) != 7 || s[0] != '#' {
		panic(fmt.Sprintf("graph: bad colour %q", s))
	}
	v, err := strconv.ParseUint(s[1:], 16, 32)
	if err != nil {
		panic(fmt.Sprintf("graph: bad colour %q", s))
	}
	return color.NRGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 0xff}
}

// withAlpha is c with alpha a (0..1), for band fills.
func withAlpha(c color.NRGBA, a float64) color.NRGBA {
	c.A = uint8(a*255 + 0.5)
	return c
}
