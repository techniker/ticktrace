package graph

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"golang.org/x/image/font/sfnt"
)

// The font is Liberation Sans Regular (name table: Version 2.1.4; from the
// liberation-fonts 2.1.5 release) as embedded by
// codeberg.org/go-fonts/liberation v0.5.0 (THIRD_PARTY.md). A module bump
// that changes the face fails here.
const liberationSansSHA256 = "597589a852868f782c68e25112bab7785b34bc726f6160dca1519198c6e8c762"

func TestEmbeddedFont(t *testing.T) {
	sum := sha256.Sum256(sansTTF)
	if got := hex.EncodeToString(sum[:]); got != liberationSansSHA256 {
		t.Errorf("font SHA-256 %s, want %s", got, liberationSansSHA256)
	}
	if !strings.Contains(FontLicense, "SIL OPEN FONT LICENSE Version 1.1") || !strings.Contains(FontLicense, "Reserved Font Name Liberation") {
		t.Error("the OFL text of the embedded font is missing")
	}
	f, err := sfnt.Parse(sansTTF)
	if err != nil {
		t.Fatal(err)
	}
	var buf sfnt.Buffer
	name, err := f.Name(&buf, sfnt.NameIDFull)
	if err != nil || name != "Liberation Sans" {
		t.Errorf("font name %q (%v)", name, err)
	}
	if v, err := f.Name(&buf, sfnt.NameIDVersion); err != nil || v != "Version 2.1.4" {
		t.Errorf("font version %q (%v), want Version 2.1.4", v, err)
	}
	// Every character the renderer prints outside plain ASCII must have a
	// glyph; a missing one would render as a box.
	for _, r := range usedRunes {
		gi, err := f.GlyphIndex(&buf, r)
		if err != nil || gi == 0 {
			t.Errorf("no glyph for %q (U+%04X)", r, r)
		}
	}
}

func TestFontCacheResolves(t *testing.T) {
	h := textHandler()
	face := h.Cache().Lookup(sansFont(10), 10)
	if face.Face == nil || face.Font.Typeface != sansTypeface {
		t.Fatalf("lookup returned %+v", face.Font)
	}
}
