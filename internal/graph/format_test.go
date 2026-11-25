package graph

import (
	"math"
	"strconv"
	"strings"
	"testing"
)

// The cases mirror web/src/lib/format.test.ts: the PNG graphs print numbers
// by the same rule as the web cards.
func TestFormatUncertain(t *testing.T) {
	cases := []struct {
		v, u int64
		want string
	}{
		{123_456, 1543, "+123.5 ± 1.6 µs"},
		{0, 1501, "0.0 ± 1.6 µs"},
		{0, 1500, "0.0 ± 1.5 µs"},
		{5_000, 9_901, "+5.0 ± 10.0 µs"},
		{12_345_678, 950, "+12.34568 ± 0.00096 ms"}, // θ rounds by 2 ns: u 952 → 960
		{-2_500_000, 750_000, "−2.50 ± 0.75 ms"},
		{-3, 7, "−3 ± 7 ns"},
		{42, 15, "+42 ± 15 ns"},
		{0, 15, "0 ± 15 ns"},
		{1234, 0, "+1.234 ± 0.000 µs"},
		{1_500_000_000, 20_000_000, "+1.500 ± 0.020 s"},
		// u padded by the rounding of θ (format.test.ts, commit 78dec6a).
		{123_456, 600_000, "+120 ± 610 µs"},
		{1_050, 1_000, "+1.1 ± 1.1 µs"},
		{-1_050, 1_000, "−1.1 ± 1.1 µs"},
		{120_000, 600_000, "+120 ± 600 µs"},
		{12_345, 150, "+12.35 ± 0.16 µs"}, // was ± 0.15, which excluded 12 195
	}
	for _, c := range cases {
		if got := FormatUncertain(c.v, c.u); got != c.want {
			t.Errorf("FormatUncertain(%d, %d) = %q, want %q", c.v, c.u, got, c.want)
		}
	}
}

func TestResolutionFor(t *testing.T) {
	for u, want := range map[int64]int64{0: 1, 7: 1, 15: 1, 99: 1, 150: 10, 1543: 100, 750_000: 10_000} {
		if got := ResolutionFor(u); got != want {
			t.Errorf("ResolutionFor(%d) = %d, want %d", u, got, want)
		}
	}
}

func TestFormatSig(t *testing.T) {
	cases := map[int64]string{
		1_234_567: "1.23 ms",
		15_000:    "15.0 µs",
		812:       "812 ns",
		0:         "0 ns",
		999_500:   "1.00 ms",
		99_950:    "100 µs",
		999:       "999 ns",
		-1_234:    "−1.23 µs",
	}
	for v, want := range cases {
		if got := FormatSig(v, 3); got != want {
			t.Errorf("FormatSig(%d) = %q, want %q", v, got, want)
		}
	}
}

func TestFormatAxisNs(t *testing.T) {
	got := formatAxisNs([]float64{-2000, 0, 2000, 4000}, 2000)
	want := []string{"−2 µs", "0 µs", "+2 µs", "+4 µs"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("tick %d = %q, want %q", i, got[i], want[i])
		}
	}
	got = formatAxisNs([]float64{100, 150, 200}, 50)
	want = []string{"+100 ns", "+150 ns", "+200 ns"}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("tick %d = %q, want %q", i, got[i], want[i])
		}
	}
	// A step of 500 ns on a µs axis gets exactly one decimal.
	got = formatAxisNs([]float64{1000, 1500}, 500)
	if got[0] != "+1.0 µs" || got[1] != "+1.5 µs" {
		t.Errorf("µs ticks = %q", got)
	}
}

func TestFormatCount(t *testing.T) {
	cases := map[float64]string{0: "0", 12.345: "12.3", 1234.5: "1230", 0.012345: "0.0123", -5.55: "−5.55"}
	for v, want := range cases {
		if got := FormatCount(v, 3); got != want {
			t.Errorf("FormatCount(%v) = %q, want %q", v, got, want)
		}
	}
}

// parseShown turns a shown decimal and unit back into integer ns.
func parseShown(t *testing.T, dec, unitName string) int64 {
	t.Helper()
	exp := map[string]int{"ns": 0, "µs": 3, "ms": 6, "s": 9}[unitName]
	neg := strings.HasPrefix(dec, minus)
	dec = strings.TrimPrefix(strings.TrimPrefix(dec, minus), "+")
	in, frac, _ := strings.Cut(dec, ".")
	if len(frac) > exp {
		t.Fatalf("more decimals than the unit has: %s %s", dec, unitName)
	}
	v, err := strconv.ParseInt(in+frac+strings.Repeat("0", exp-len(frac)), 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	if neg {
		return -v
	}
	return v
}

// The property of format.test.ts: the shown interval contains the measured
// one, θ′ is θ to the nearest step, u′ < u + |θ − θ′| + step.
func TestFormatUncertainContains(t *testing.T) {
	var s lcg = 0x5eed
	rnd := func() float64 { return (s.next() + 1) / 2 }
	for i := 0; i < 20_000; i++ {
		theta := int64(math.Round((rnd() - 0.5) * math.Pow(10, rnd()*12)))
		u := int64(math.Floor(math.Pow(10, rnd()*10)))
		txt := FormatUncertain(theta, u)
		parts := strings.Fields(txt) // value, ±, u, unit
		if len(parts) != 4 {
			t.Fatalf("%q", txt)
		}
		ts, us := parseShown(t, parts[0], parts[3]), parseShown(t, parts[2], parts[3])
		r := ResolutionFor(u)
		off := abs64(theta - ts)
		if ts-us > theta-u || ts+us < theta+u || 2*off > r || us >= u+off+r {
			t.Fatalf("θ=%d u=%d → %s", theta, u, txt)
		}
	}
}
