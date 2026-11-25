package graph

import (
	_ "embed"
	"fmt"
	"sync"

	"codeberg.org/go-fonts/liberation/liberationsansregular"
	"golang.org/x/image/font/opentype"
	"gonum.org/v1/plot/font"
	"gonum.org/v1/plot/text"
	"gonum.org/v1/plot/vg"
)

// sansTTF is Liberation Sans Regular, font version 2.1.4 from the
// liberation-fonts 2.1.5 release (SIL Open Font License 1.1),
// the copy that codeberg.org/go-fonts/liberation embeds and gonum/plot
// already links (so no second copy is shipped). Rendering never reads the
// filesystem or the network. Provenance and checksum: THIRD_PARTY.md and
// fonts_test.go, which pins these bytes.
var sansTTF = liberationsansregular.TTF

// FontLicense is the licence of the embedded font (copyright notice and the
// full OFL 1.1 text). The OFL requires it to accompany the font; it ships in
// the binary next to the font.
//
//go:embed fonts/OFL-LiberationSans.txt
var FontLicense string

// sansTypeface is the cache key of the embedded font. It is a name of our
// own, so the lookup can never fall back to gonum/plot's default (serif) face.
const sansTypeface font.Typeface = "TickTraceSans"

// usedRunes are the characters outside ASCII the renderer prints; the font
// test checks each has a glyph.
var usedRunes = []rune("Δθτσ±µ−–·°≤×")

var (
	fontOnce sync.Once
	handler  text.Plain
)

// textHandler is the plain-text handler with a cache holding only the
// embedded font. Built once; the cache is safe for concurrent use.
func textHandler() text.Plain {
	fontOnce.Do(func() {
		f, err := opentype.Parse(sansTTF)
		if err != nil {
			panic(fmt.Sprintf("graph: embedded font: %v", err)) // the bytes are fixed at build time
		}
		handler = text.Plain{Fonts: font.NewCache(font.Collection{{Font: font.Font{Typeface: sansTypeface}, Face: f}})}
	})
	return handler
}

// sansFont is the embedded font at size pt.
func sansFont(size vg.Length) font.Font {
	return font.Font{Typeface: sansTypeface, Size: size}
}
