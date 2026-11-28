package graph

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gonum.org/v1/plot/cmpimg"
	"gonum.org/v1/plot/vg"

	"sixtopia.net/ticktrace/internal/stats"
)

var update = flag.Bool("update", false, "rewrite the golden images in testdata")

var (
	renderedAt = time.Date(2026, 11, 24, 10, 0, 5, 0, time.UTC)
	dayTo      = time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC)
	day        = Window{FromNs: dayTo.Add(-24 * time.Hour).UnixNano(), ToNs: dayTo.UnixNano()}
	week       = Window{FromNs: dayTo.Add(-7 * 24 * time.Hour).UnixNano(), ToNs: dayTo.UnixNano()}
)

func testRenderer() *Renderer {
	return &Renderer{Site: "Example Observatory", Now: func() time.Time { return renderedAt }}
}

// lcg is a tiny deterministic noise source (no dependence on math/rand's
// algorithm, so fixtures stay identical across Go releases).
type lcg uint64

func (l *lcg) next() float64 { // uniform in [-1, 1)
	*l = *l*6364136223846793005 + 1442695040888963407
	return float64(uint64(*l)>>11)/float64(1<<52) - 1
}

const epochNs = int64(64 * time.Second)

// rawSeries: one point per epoch over w, θ around base with noise, u per
// point; epochs in [gapFrom, gapTo) are missing (no row at all).
func rawSeries(label string, w Window, base, amp float64, u int64, gapFrom, gapTo int, seed lcg) TimeSeries {
	ts := TimeSeries{Label: label, IntervalS: 64}
	n := int((w.ToNs - w.FromNs) / epochNs)
	for i := 0; i < n; i++ {
		if i >= gapFrom && i < gapTo {
			continue
		}
		v := base + amp*math.Sin(float64(i)/120) + amp*0.3*seed.next()
		ts.Raw = append(ts.Raw, ValuePoint{TNs: w.FromNs + int64(i)*epochNs + 5e9, ValueNs: int64(v), UNs: u + int64(float64(u)*0.2*seed.next())})
	}
	return ts
}

func aggSeries(label string, w Window, base, amp float64, u int64, seed lcg) TimeSeries {
	ts := TimeSeries{Label: label, BucketS: 3600, IntervalS: 64}
	hour := int64(time.Hour)
	for b := w.FromNs; b < w.ToNs; b += hour {
		i := float64((b - w.FromNs) / hour)
		if i >= 60 && i < 66 { // six empty hours: a gap
			continue
		}
		c := base + amp*math.Sin(i/20)
		lo := c - amp*0.4 - amp*0.1*seed.next()
		hi := c + amp*0.4 + amp*0.1*seed.next()
		ts.Agg = append(ts.Agg, BucketPoint{StartNs: b, MinNs: int64(lo), MaxNs: int64(hi), BestNs: int64(c + amp*0.05*seed.next()), UNs: u})
	}
	return ts
}

func metricSeries(label string, w Window, stepS int64, f func(i int) float64) MetricSeries {
	ms := MetricSeries{Label: label, IntervalS: float64(stepS)}
	for i, t := 0, w.FromNs; t < w.ToNs; i, t = i+1, t+stepS*1e9 {
		if v := f(i); !math.IsNaN(v) {
			ms.Points = append(ms.Points, MetricPoint{TNs: t, V: v})
		}
	}
	return ms
}

func stabilitySeries(label string, tau0, scale float64, approx bool, gaps int) StabilitySeries {
	ss := StabilitySeries{Label: label, N: 1350 - gaps, Gaps: gaps, Tau0S: tau0, Tau0OrigS: tau0, Approximate: approx, Source: "raw", Domain: "monitor"}
	for m := 1; m <= 256; m *= 2 {
		tau := tau0 * float64(m)
		v := scale * math.Pow(tau, -0.5)
		f := 1 + 0.6/math.Sqrt(float64(1350/m))*3
		ss.Points = append(ss.Points, StabilityPoint{TauS: tau, Value: v, Lo: v / f, Hi: v * f, HasCI: true})
	}
	return ss
}

type fixture struct {
	name string
	def  Definition
	win  Window
	data Data
}

func fixtures() []fixture {
	cmp := ComparisonData{Mode: ModeReference, BaseLabel: "ntp1.example.net"}
	cmp.Series = []TimeSeries{
		rawSeries("ntp2.example.net", day, 1200, 800, 400, -1, -1, 3),
		rawSeries("ntp3.example.net", day, -2500, 1500, 900, 700, 760, 4),
	}
	return []fixture{
		{"offset_raw", Definition{Type: TypeOffset, Title: "Offset — ntp1, ntp2", Servers: []string{"ntp1.example.net", "ntp2.example.net"}, Range: "24h"}, day,
			OffsetData{Series: []TimeSeries{
				rawSeries("ntp1.example.net", day, 15_000, 4_000, 1_500, 500, 560, 1),
				rawSeries("ntp2.example.net", day, -8_000, 6_000, 2_500, -1, -1, 2),
			}}},
		{"offset_agg", Definition{Type: TypeOffset, Title: "Offset — ntp1", Servers: []string{"ntp1.example.net"}, Range: "7d"}, week,
			OffsetData{Series: []TimeSeries{aggSeries("ntp1.example.net", week, 20_000, 30_000, 900, 5)}}},
		{"comparison", Definition{Type: TypeComparison, Title: "Δ vs reference", Servers: []string{"ntp2.example.net", "ntp3.example.net"}, Range: "24h"}, day, cmp},
		{"comparison_bands", Definition{Type: TypeComparison, Title: "Δ vs reference, bands", Servers: []string{"ntp2.example.net", "ntp3.example.net"}, Range: "24h", Bands: true}, day, cmp},
		{"reqrate", Definition{Type: TypeReqRate, Title: "NTP requests", Servers: []string{"m3.example.net"}, Range: "24h"}, day,
			ReqRateData{Series: []RateSeries{func() RateSeries {
				rs := RateSeries{Label: "m3.example.net", IntervalS: 60}
				var s lcg = 9
				for i, t := 0, day.FromNs; t < day.ToNs; i, t = i+1, t+60e9 {
					if i >= 300 && i < 340 {
						continue
					}
					rs.Points = append(rs.Points, RatePoint{TNs: t, PerSecond: 180 + 60*math.Sin(float64(i)/230) + 10*s.next(), WindowNs: 60e9})
				}
				return rs
			}()}}},
		{"refclock", Definition{Type: TypeRefclockOffset, Title: "Refclock offset", Servers: []string{"m3.example.net"}, Range: "24h"}, day,
			RefclockData{Series: []MetricSeries{func() MetricSeries {
				var s lcg = 11
				return metricSeries("m3.example.net", day, 60, func(i int) float64 {
					if i >= 900 && i < 950 {
						return math.NaN()
					}
					return math.Round(40 * s.next())
				})
			}()}}},
		{"temperature", Definition{Type: TypeTemperature, Title: "Temperature", Servers: []string{"m3.example.net"}, Range: "24h"}, day,
			TemperatureData{Series: []MetricSeries{metricSeries("m3.example.net", day, 60, func(i int) float64 {
				return math.Round(40 + 2*math.Sin(float64(i)/200))
			})}}},
		{"satellites", Definition{Type: TypeSatellites, Title: "Satellites", Servers: []string{"m3.example.net"}, Range: "24h"}, day,
			SatellitesData{Series: []SatSeries{{
				Label:  "m3.example.net",
				Good:   metricSeries("", day, 60, func(i int) float64 { return math.Round(9 + 3*math.Sin(float64(i)/90)) }).Points,
				InView: metricSeries("", day, 60, func(i int) float64 { return math.Round(14 + 2*math.Sin(float64(i)/150)) }).Points,
			}}}},
		{"stability", Definition{Type: TypeStability, Title: "Overlapping Allan deviation", Servers: []string{"ntp1.example.net", "ntp2.example.net"}, Range: "24h"}, day,
			StabilityData{Stat: stats.OADEV, CILevel: stats.CILevel, Series: []StabilitySeries{
				stabilitySeries("ntp1.example.net", 64, 2e-8, false, 0),
				func() StabilitySeries {
					s := stabilitySeries("ntp2.example.net", 64, 6e-8, true, 37)
					s.Points[len(s.Points)-1].Hi = math.Inf(1) // tiny EDF: no upper bound
					return s
				}(),
			}}},
	}
}

func decode(t *testing.T, b []byte) image.Image {
	t.Helper()
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	return img
}

// TestGoldenImages renders every graph type in both themes with the
// injected clock and compares decoded pixels approximately with the golden
// PNGs (go test ./internal/graph -run TestGoldenImages -update rewrites them).
func TestGoldenImages(t *testing.T) {
	r := testRenderer()
	for _, f := range fixtures() {
		for _, th := range []Theme{ThemeDark, ThemeLight} {
			name := f.name + "_" + string(th)
			t.Run(name, func(t *testing.T) {
				def := f.def
				def.Theme = th
				if def.Width == 0 && def.Height == 0 {
					def.Width, def.Height = ReferenceWidth, ReferenceHeight // goldens at the design size
				}
				got, err := r.Render(def, f.win, f.data)
				if err != nil {
					t.Fatal(err)
				}
				img := decode(t, got)
				if b := img.Bounds(); b.Dx() != def.Width || b.Dy() != def.Height {
					t.Fatalf("size %v, want %dx%d", b, def.Width, def.Height)
				}
				path := filepath.Join("testdata", name+".png")
				if *update {
					if err := os.WriteFile(path, got, 0o644); err != nil {
						t.Fatal(err)
					}
					return
				}
				want, err := os.ReadFile(path)
				if err != nil {
					t.Fatalf("%v (run with -update to create)", err)
				}
				ok, err := cmpimg.EqualApprox("png", got, want, 0.01)
				if err != nil {
					t.Fatal(err)
				}
				if !ok {
					// A stable place to look at the failed render:
					// $GRAPH_GOLDEN_OUT, else testdata/failed (git-ignored).
					dir := os.Getenv("GRAPH_GOLDEN_OUT")
					if dir == "" {
						dir = filepath.Join("testdata", "failed")
					}
					out := filepath.Join(dir, name+".png")
					if err := os.MkdirAll(dir, 0o755); err == nil {
						err = os.WriteFile(out, got, 0o644)
					}
					abs, _ := filepath.Abs(out)
					t.Errorf("%s differs from the golden image; got written to %s", name, abs)
				}
			})
		}
	}
}

func TestSplitRuns(t *testing.T) {
	nan := math.NaN()
	pts := []pt{{x: 0, y: 1}, {x: 1, y: 2}, {x: 2, y: nan}, {x: 3, y: 4}, {x: 4, y: 5}, {x: 10, y: 6}, {x: 11, y: 7}}
	runs, gaps := splitRuns(pts, 1.5)
	if gaps != 2 {
		t.Errorf("gaps = %d, want 2 (one NaN, one missing stretch)", gaps)
	}
	var lens []int
	for _, r := range runs {
		lens = append(lens, len(r))
		for _, p := range r {
			if math.IsNaN(p.y) {
				t.Error("a run contains NaN")
			}
		}
	}
	if len(lens) != 3 || lens[0] != 2 || lens[1] != 2 || lens[2] != 2 {
		t.Errorf("run lengths %v, want [2 2 2]", lens)
	}
	// A band edge that is NaN breaks the band at the same place.
	runs, _ = splitRuns([]pt{{x: 0, y: 1, lo: 0, hi: 2}, {x: 1, y: 1, lo: nan, hi: 2}, {x: 2, y: 1, lo: 0, hi: 2}}, 1.5)
	if len(runs) != 2 {
		t.Errorf("band NaN: %d runs, want 2", len(runs))
	}
	if c := cadence([]float64{0, 64, 128, 256, 320, 384}, 64); c != 64 {
		t.Errorf("cadence = %v", c)
	}
	if c := cadence([]float64{0, 32, 64, 96}, 64); c != 32 {
		t.Errorf("cadence follows the shorter data spacing: %v", c)
	}
}

// chromatic reports whether a pixel carries colour (a series line or band),
// as opposed to the grey background, rules and text.
func chromatic(c [3]uint32) bool {
	mx := max(c[0], c[1], c[2])
	mn := min(c[0], c[1], c[2])
	return (mx-mn)>>8 > 30
}

func colourColumns(img image.Image, x0, x1 int) int {
	n := 0
	for x := x0; x < x1; x++ {
		for y := img.Bounds().Min.Y; y < img.Bounds().Max.Y; y++ {
			r, g, b, _ := img.At(x, y).RGBA()
			if chromatic([3]uint32{r, g, b}) {
				n++
				break
			}
		}
	}
	return n
}

// TestRenderGapsAndLogSafety: a missing stretch is never bridged (neither
// the line nor its band), and values ≤ 0 on the log-log axes are omitted and
// counted instead of panicking.
func TestRenderGapsAndLogSafety(t *testing.T) {
	r := testRenderer()

	// Δ with explicit gap rows (no value) over the middle third of the day,
	// and a second series whose middle third is simply absent.
	n := int((day.ToNs - day.FromNs) / epochNs)
	var a, b TimeSeries
	a.Label, a.IntervalS = "gapped by rows", 64
	b.Label, b.IntervalS = "gapped by absence", 64
	for i := 0; i < n; i++ {
		tn := day.FromNs + int64(i)*epochNs
		inGap := i >= n/3 && i < 2*n/3
		a.Raw = append(a.Raw, ValuePoint{TNs: tn, ValueNs: 5000, UNs: 1000, Gap: inGap})
		if !inGap {
			b.Raw = append(b.Raw, ValuePoint{TNs: tn, ValueNs: -5000, UNs: 1000})
		}
	}
	for _, th := range []Theme{ThemeDark, ThemeLight} {
		out, err := r.Render(Definition{Type: TypeComparison, Title: "gaps", Theme: th},
			day, ComparisonData{Mode: ModeEnsemble, BaseLabel: EnsembleLabel, Series: []TimeSeries{a, b}})
		if err != nil {
			t.Fatal(err)
		}
		img := decode(t, out)
		w := img.Bounds().Dx()
		// The plot spans most of the width; the middle 15 % of the image lies
		// well inside the gap (the middle third of the time axis).
		if got := colourColumns(img, w*45/100, w*60/100); got != 0 {
			t.Errorf("%s: %d columns inside the gap carry series colour: the gap is bridged", th, got)
		}
		if got := colourColumns(img, w*25/100, w*35/100); got == 0 {
			t.Errorf("%s: no series colour before the gap: nothing drawn", th)
		}
		if got := colourColumns(img, w*75/100, w*85/100); got == 0 {
			t.Errorf("%s: no series colour after the gap", th)
		}
	}

	// Log-log: zero, negative and NaN deviations, a CI whose lower end is
	// ≤ 0, and a τ of 0. None may panic; each is omitted and counted.
	nan := math.NaN()
	ss := StabilitySeries{Label: "bad values", N: 100, Tau0S: 64, Tau0OrigS: 64, Points: []StabilityPoint{
		{TauS: 64, Value: 1e-9, Lo: -1e-10, Hi: 2e-9, HasCI: true}, // lower CI end omitted
		{TauS: 128, Value: 0},
		{TauS: 256, Value: -1e-9},
		{TauS: 512, Value: 3e-10, Lo: 2e-10, Hi: 4e-10, HasCI: true},
		{TauS: 1024, Value: nan},
		{TauS: 0, Value: 1e-9},
		{TauS: 2048, Value: 2e-10, Lo: 1e-10, Hi: math.Inf(1), HasCI: true}, // upper end omitted
	}}
	data := StabilityData{Stat: stats.OADEV, CILevel: stats.CILevel, Series: []StabilitySeries{ss}}
	def := Definition{Type: TypeStability, Title: "log safety"}
	if _, err := r.Render(def, day, data); err != nil {
		t.Fatal(err)
	}
	foot, err := r.Footer(def, day, data)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(foot, "\n")
	if !strings.Contains(all, "4 points with a value ≤ 0 or undefined omitted") {
		t.Errorf("footer does not count the omitted points:\n%s", all)
	}
	if !strings.Contains(all, "2 CI ends omitted") {
		t.Errorf("footer does not count the omitted CI ends:\n%s", all)
	}

	// Only invalid values: still no panic, an empty plot.
	data.Series[0].Points = []StabilityPoint{{TauS: 64, Value: 0}, {TauS: 128, Value: -1}}
	if _, err := r.Render(def, day, data); err != nil {
		t.Fatal(err)
	}
	// Single isolated points between gaps are drawn (as dots), not dropped.
	iso := TimeSeries{Label: "isolated", IntervalS: 64, Raw: []ValuePoint{{TNs: day.FromNs + 3600e9, ValueNs: 10, UNs: 2}, {TNs: day.FromNs + 7200e9, ValueNs: 12, UNs: 2}}}
	if _, err := r.Render(Definition{Type: TypeOffset}, day, OffsetData{Series: []TimeSeries{iso}}); err != nil {
		t.Fatal(err)
	}
}

func TestFooterContent(t *testing.T) {
	r := testRenderer()
	for _, f := range fixtures() {
		foot, err := r.Footer(f.def, f.win, f.data)
		if err != nil {
			t.Fatal(err)
		}
		all := strings.Join(foot, "\n")
		for _, want := range []string{"Example Observatory", "UTC", "rendered 2026-11-24 10:00:05 UTC"} {
			if !strings.Contains(all, want) {
				t.Errorf("%s footer lacks %q:\n%s", f.name, want, all)
			}
		}
		wantRange := "2026-11-23 10:00 to 2026-11-24 10:00 UTC (24h)"
		if f.name == "offset_agg" {
			wantRange = "2026-11-17 10:00 to 2026-11-24 10:00 UTC (7d)"
		}
		if !strings.Contains(all, wantRange) {
			t.Errorf("%s footer lacks the range %q:\n%s", f.name, wantRange, all)
		}
		switch f.name {
		case "comparison":
			for _, want := range []string{"reference server ntp1.example.net", "Common view", "path asymmetry"} {
				if !strings.Contains(all, want) {
					t.Errorf("comparison footer lacks %q:\n%s", want, all)
				}
			}
		case "comparison_bands":
			if !strings.Contains(all, "band Δ ± u") || strings.Contains(all, "omitted") {
				t.Errorf("bands=1 footer does not say the bands are drawn:\n%s", all)
			}
		case "offset_raw":
			if !strings.Contains(all, "θ ± u bands are omitted") || !strings.Contains(all, "bands=1") {
				t.Errorf("overlay footer does not say the bands are omitted:\n%s", all)
			}
		case "stability":
			for _, want := range []string{"N = 1350", "N = 1313", "τ0 = 64 s", "CI 68.27 %", "approximate"} {
				if !strings.Contains(all, want) {
					t.Errorf("stability footer lacks %q:\n%s", want, all)
				}
			}
		case "offset_agg":
			if !strings.Contains(all, "min–max") || !strings.Contains(all, "minimum-delay") {
				t.Errorf("aggregate footer does not say what is drawn:\n%s", all)
			}
		case "refclock":
			if !strings.Contains(all, "device-internal") {
				t.Errorf("refclock footer does not name the domain:\n%s", all)
			}
		}
	}
	// Ensemble mode carries its label and the caveat too.
	foot, _ := r.Footer(Definition{Type: TypeComparison, Range: "24h"}, day, ComparisonData{Mode: ModeEnsemble, BaseLabel: EnsembleLabel})
	if all := strings.Join(foot, "\n"); !strings.Contains(all, "ensemble median") || !strings.Contains(all, "Common view") {
		t.Errorf("ensemble footer:\n%s", all)
	}
}

// TestOverlayBands: an overlay of several θ or Δ series draws no band and
// its y range fits the lines unless Bands is set; a single series keeps its
// band.
func TestOverlayBands(t *testing.T) {
	r := testRenderer()
	two := []TimeSeries{
		rawSeries("a", day, 1000, 500, 30_000, -1, -1, 1),
		rawSeries("b", day, -1000, 500, 30_000, -1, -1, 2),
	}
	for _, c := range []struct {
		name      string
		series    []TimeSeries
		bands     bool
		wantBands bool
	}{
		{"overlay", two, false, false},
		{"overlay bands=1", two, true, true},
		{"single", two[:1], false, true},
	} {
		def := Definition{Type: TypeComparison, Range: "24h", Bands: c.bands}
		ch, err := r.build(def, day, ComparisonData{Mode: ModeReference, BaseLabel: "ref", Series: c.series})
		if err != nil {
			t.Fatal(err)
		}
		for i, s := range ch.series {
			if s.band != c.wantBands || ch.legend[i].band != c.wantBands {
				t.Errorf("%s: series %d band %v, legend band %v, want %v", c.name, i, s.band, ch.legend[i].band, c.wantBands)
			}
		}
		// The rendered image works either way.
		def.Width, def.Height = ReferenceWidth, ReferenceHeight
		if _, err := r.Render(def, day, ComparisonData{Mode: ModeReference, BaseLabel: "ref", Series: c.series}); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSizeBounds(t *testing.T) {
	cases := []struct {
		w, h       int
		gw, gh     int
		outOfRange bool
	}{
		{0, 0, MaxWidth, MaxHeight, false},
		{320, 200, 320, 200, false},
		{2000, 1200, 2000, 1200, false},
		{319, 400, 0, 0, true},
		{2001, 400, 0, 0, true},
		{800, 199, 0, 0, true},
		{800, 1201, 0, 0, true},
		{-5, 400, 0, 0, true},
	}
	for _, c := range cases {
		w, h, err := Size(c.w, c.h)
		if c.outOfRange {
			if !errors.Is(err, ErrBounds) {
				t.Errorf("Size(%d, %d): err %v, want ErrBounds", c.w, c.h, err)
			}
			continue
		}
		if err != nil || w != c.gw || h != c.gh {
			t.Errorf("Size(%d, %d) = %d, %d, %v", c.w, c.h, w, h, err)
		}
	}
	r := testRenderer()
	f := fixtures()[0]
	for _, wh := range [][2]int{{320, 200}, {2000, 1200}, {1234, 567}} {
		def := f.def
		def.Width, def.Height = wh[0], wh[1]
		out, err := r.Render(def, f.win, f.data)
		if err != nil {
			t.Fatal(err)
		}
		if b := decode(t, out).Bounds(); b.Dx() != wh[0] || b.Dy() != wh[1] {
			t.Errorf("rendered %v, want %dx%d", b, wh[0], wh[1])
		}
	}
	def := f.def
	def.Width = 5000
	if _, err := r.Render(def, f.win, f.data); !errors.Is(err, ErrBounds) {
		t.Errorf("Render with w=5000: %v, want ErrBounds", err)
	}
}

func TestRenderRejects(t *testing.T) {
	r := testRenderer()
	for name, c := range map[string]struct {
		def  Definition
		win  Window
		data Data
	}{
		"data of another type": {Definition{Type: TypeOffset}, day, ReqRateData{}},
		"unknown type":         {Definition{Type: "pie"}, day, OffsetData{}},
		"unknown theme":        {Definition{Type: TypeOffset, Theme: "sepia"}, day, OffsetData{}},
		"empty window":         {Definition{Type: TypeOffset}, Window{FromNs: 10, ToNs: 10}, OffsetData{}},
		"unknown statistic":    {Definition{Type: TypeStability}, day, StabilityData{Stat: stats.Kind(99)}},
	} {
		if _, err := r.Render(c.def, c.win, c.data); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: err %v, want ErrInvalid", name, err)
		}
	}
	// No data at all is not an error: the graph says so.
	if _, err := r.Render(Definition{Type: TypeOffset}, day, OffsetData{}); err != nil {
		t.Error(err)
	}
}

// TestRender100kPoints: a 100 000-point series (line and band) renders
// within a generous bound. Measured on the development host (Apple M1 Max,
// go1.26.0 darwin/amd64): about 56 ms with the per-pixel-column decimation,
// 1.14 s before it. The 10 s bound leaves room for slow CI runners and the
// race detector.
func TestRender100kPoints(t *testing.T) {
	const n = 100_000
	w := Window{FromNs: day.FromNs, ToNs: day.FromNs + n*int64(time.Second)}
	ts := TimeSeries{Label: "dense", IntervalS: 1}
	var s lcg = 7
	for i := 0; i < n; i++ {
		ts.Raw = append(ts.Raw, ValuePoint{TNs: w.FromNs + int64(i)*1e9, ValueNs: int64(1e4 * (math.Sin(float64(i)/5000) + 0.2*s.next())), UNs: 500})
	}
	r := testRenderer()
	start := time.Now()
	out, err := r.Render(Definition{Type: TypeOffset, Title: "100k"}, w, OffsetData{Series: []TimeSeries{ts}})
	el := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("100k points: %v, %d bytes", el, len(out))
	if el > 10*time.Second {
		t.Errorf("rendering 100k points took %v (bound 10 s)", el)
	}
}

func TestDecimation(t *testing.T) {
	var r []pt
	for i := 0; i < 1000; i++ {
		y := float64(i % 7)
		r = append(r, pt{x: float64(i), y: y, lo: y - 1, hi: y + 1})
	}
	r[500].y, r[500].lo = -50, -60 // a spike must survive
	r[501].hi = 80
	got := m4(r, 0, 1000, 10) // 100 points per column
	if len(got) > 40 {
		t.Errorf("m4 kept %d points, want ≤ 40", len(got))
	}
	found := false
	for i, p := range got {
		if p.y == -50 {
			found = true
		}
		if i > 0 && p.x <= got[i-1].x {
			t.Fatal("m4 output not in x order")
		}
	}
	if !found || got[0].x != 0 || got[len(got)-1].x != 999 {
		t.Errorf("m4 lost the spike or the run ends: %v", got)
	}
	env := envelope(r, 0, 1000, 10)
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, p := range env {
		lo, hi = math.Min(lo, p.lo), math.Max(hi, p.hi)
	}
	if lo != -60 || hi != 80 || len(env) > 20 {
		t.Errorf("envelope: lo %v hi %v n %d", lo, hi, len(env))
	}
	if short := m4(r[:30], 0, 1000, 10); len(short) != 30 {
		t.Error("a sparse run was decimated")
	}
}

// TestRenderConcurrent: one Renderer serves parallel requests (the HTTP
// layer renders up to two at a time); run with -race.
func TestRenderConcurrent(t *testing.T) {
	r := testRenderer()
	f := fixtures()
	want, err := r.Render(f[2].def, f[2].win, f[2].data)
	if err != nil {
		t.Fatal(err)
	}
	errs := make(chan error, 4)
	for range 4 {
		go func() {
			got, err := r.Render(f[2].def, f[2].win, f[2].data)
			if err == nil && !bytes.Equal(got, want) {
				err = errors.New("concurrent render differs")
			}
			errs <- err
		}()
	}
	for range 4 {
		if err := <-errs; err != nil {
			t.Error(err)
		}
	}
}

// TestCIEnds: an omitted CI end is recorded as such and drawn as an open
// arrow pointing outwards, never as a cap at the value.
func TestCIEnds(t *testing.T) {
	c, err := buildStability(StabilityData{Stat: stats.OADEV, CILevel: stats.CILevel, Series: []StabilitySeries{{
		Label: "s", Points: []StabilityPoint{
			{TauS: 64, Value: 1e-9, Lo: 5e-10, Hi: math.Inf(1), HasCI: true},
			{TauS: 128, Value: 1e-9, Lo: -1, Hi: 2e-9, HasCI: true},
			{TauS: 256, Value: 1e-9, Lo: 5e-10, Hi: 2e-9, HasCI: true},
		},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	want := [][2]bool{{true, false}, {false, true}, {true, true}}
	for i, b := range c.bars {
		if b.loOK != want[i][0] || b.hiOK != want[i][1] {
			t.Errorf("bar %d: loOK %v hiOK %v, want %v", i, b.loOK, b.hiOK, want[i])
		}
		if !b.hiOK && b.hi != b.v || !b.loOK && b.lo != b.v {
			t.Errorf("bar %d: an omitted end widened the range: %+v", i, b)
		}
	}
	// Geometry on a linear stand-in transform (y = value × 1e10 points).
	tr := func(v float64) vg.Length { return vg.Length(v * 1e10) }
	bp := barPlotter{bar: c.bars[0], capW: 3, open: 10}
	v := tr(c.bars[0].v)
	var caps []vg.Length
	top := v
	for _, ln := range bp.lines(100, tr) {
		for _, q := range ln {
			top = max(top, q.Y)
		}
		if len(ln) == 2 && ln[0].Y == ln[1].Y {
			caps = append(caps, ln[0].Y)
		}
	}
	if len(caps) != 1 || caps[0] != tr(5e-10) {
		t.Errorf("caps at %v, want one at the real lower end %v", caps, tr(5e-10))
	}
	if top != v+10 {
		t.Errorf("open upper end reaches %v, want an arrow to %v", top, v+10)
	}
	if !strings.Contains(strings.Join(c.notes, " "), "open arrows mark them") {
		t.Errorf("footer does not explain the arrows: %v", c.notes)
	}
}

// TestLogTicksLabelled: every log axis carries at least two labelled ticks,
// including a range far narrower than a decade.
func TestLogTicksLabelled(t *testing.T) {
	check := func(mn, mx float64) {
		t.Helper()
		lo, hi := logRange(mn, mx)
		if lo > mn || hi < mx {
			t.Fatalf("range [%g, %g] does not cover the data [%g, %g]", lo, hi, mn, mx)
		}
		var labels []string
		for _, tk := range (logAxis{}).Ticks(lo, hi) {
			if tk.Label != "" {
				labels = append(labels, tk.Label)
			}
		}
		if len(labels) < 2 {
			t.Errorf("data [%g, %g], axis [%g, %g]: labels %v, want ≥ 2", mn, mx, lo, hi, labels)
		}
	}
	check(3e-10, 3.5e-10)
	lo, hi := logRange(3e-10, 3.5e-10)
	var got []string
	for _, tk := range (logAxis{}).Ticks(lo, hi) {
		if tk.Label != "" {
			got = append(got, tk.Label)
		}
	}
	if strings.Join(got, ",") != "3e−10,4e−10" {
		t.Errorf("3e-10..3.5e-10 labels %v, want [3e−10 4e−10]", got)
	}
	check(1.1e-10, 1.3e-10) // no multiple inside after padding: widened
	check(9.5e-9, 1.05e-8)
	var s lcg = 3
	for range 2000 {
		mn := math.Pow(10, -12+10*(s.next()+1)/2)
		check(mn, mn*math.Pow(10, 3*(s.next()+1)/2))
	}
}

func TestStabilityAllOmittedAndColour(t *testing.T) {
	r := testRenderer()
	d := StabilityData{Stat: stats.MDEV, CILevel: stats.CILevel, Series: []StabilitySeries{{Label: "s", Points: []StabilityPoint{{TauS: 64, Value: 0}, {TauS: 128, Value: -1}}}}}
	c, err := r.build(Definition{Type: TypeStability}, day, d)
	if err != nil {
		t.Fatal(err)
	}
	if c.emptyMsg != "No positive values to plot on log axes" {
		t.Errorf("empty message %q", c.emptyMsg)
	}
	// A single series takes series colour 1, as the web chart does.
	if c.series[0].colour != 1 || c.legend[0].colour != 1 {
		t.Errorf("single-series colour %d, want 1", c.series[0].colour)
	}
	d.Series = append(d.Series, d.Series[0])
	if c, _ = r.build(Definition{Type: TypeStability}, day, d); c.series[0].colour != 0 || c.series[1].colour != 1 {
		t.Error("overlay colours are not 0, 1")
	}
}

// Samples too few for any τ say so; no samples at all keep the plain no-data text.
func TestStabilityTooFewVersusEmpty(t *testing.T) {
	r := testRenderer()
	for name, tc := range map[string]struct {
		series []StabilitySeries
		want   string
	}{
		"too few":      {[]StabilitySeries{{Label: "s", N: 10}}, "Not enough data in this range"},
		"too few, two": {[]StabilitySeries{{Label: "a", N: 0}, {Label: "b", N: 10}}, "Not enough data in this range"},
		"empty":        {[]StabilitySeries{{Label: "s"}}, ""},
		"no series":    {nil, ""},
		"one has data": {[]StabilitySeries{{Label: "a", N: 10}, stabilitySeries("b", 64, 1, false, 0)}, ""},
	} {
		c, err := r.build(Definition{Type: TypeStability}, day, StabilityData{Stat: stats.TDEV, CILevel: stats.CILevel, Series: tc.series})
		if err != nil {
			t.Fatal(name, err)
		}
		if c.emptyMsg != tc.want {
			t.Errorf("%s: empty message %q, want %q", name, c.emptyMsg, tc.want)
		}
	}
}

// A reference switch is not a gap; a missing stretch within one reference is.
func TestComparisonGapsAcrossReferenceSwitch(t *testing.T) {
	ts := TimeSeries{Label: "x", IntervalS: 64}
	for i := 0; i < 100; i++ {
		g := int64(1)
		if i >= 50 {
			g = 2 // reference changes at epoch 50
		}
		if i >= 70 && i < 75 {
			continue // a real outage under reference 2
		}
		ts.Raw = append(ts.Raw, ValuePoint{TNs: day.FromNs + int64(i)*epochNs, ValueNs: 10, UNs: 5, Group: g})
	}
	// Back to reference 1 at the end: its own break spans reference 2's
	// stretch and is a hand-over, not a gap.
	for i := 100; i < 110; i++ {
		ts.Raw = append(ts.Raw, ValuePoint{TNs: day.FromNs + int64(i)*epochNs, ValueNs: 10, UNs: 5, Group: 1})
	}
	c := buildTime([]TimeSeries{ts}, "Δ", false)
	if n := len(c.series[0].runs); n != 4 {
		t.Errorf("%d runs, want 4 (ref 1, ref 2 before and after the outage, ref 1 again)", n)
	}
}

func TestSatellitesSecondCue(t *testing.T) {
	r := testRenderer()
	pts := []MetricPoint{{TNs: day.FromNs, V: 5}, {TNs: day.FromNs + 60e9, V: 6}}
	c, err := r.build(Definition{Type: TypeSatellites}, day, SatellitesData{Series: []SatSeries{
		{Label: "a", Good: pts, InView: pts, IntervalS: 60},
		{Label: "b", Good: pts, InView: pts, IntervalS: 60},
	}})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range c.legend {
		k := fmt.Sprint(e.dash)
		if seen[k] {
			t.Errorf("dash %v repeats: line style does not tell the lines apart", e.dash)
		}
		seen[k] = true
	}
	if c.legend[1].label != "a: in view" || c.legend[2].label != "b: good" {
		t.Errorf("legend %v", c.legend)
	}
}

func TestEmptyBaseLabel(t *testing.T) {
	foot, err := testRenderer().Footer(Definition{Type: TypeComparison}, day, ComparisonData{Mode: ModeReference})
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(foot, "\n")
	if strings.Contains(all, " .") || !strings.Contains(all, "Δ = θ − θ of the reference server.") {
		t.Errorf("footer with an empty base label:\n%s", all)
	}
}

func TestFooterExtraNotes(t *testing.T) {
	r := testRenderer()
	for _, f := range fixtures() {
		def := f.def
		def.Notes = []string{"Caller note one.", "Caller note two."}
		foot, err := r.Footer(def, f.win, f.data)
		if err != nil {
			t.Fatal(err)
		}
		if n := len(foot); n < 3 || foot[n-2] != "Caller note one." || foot[n-1] != "Caller note two." {
			t.Errorf("%s: extra notes not at the end of the footer: %q", f.name, foot)
		}
	}
}

// TestDeviceGaugesJoined: request rate, temperature and satellites join
// missing polls (the line is continuous across them, the footer counts them),
// while timing series (offset) still break.
func TestDeviceGaugesJoined(t *testing.T) {
	r := testRenderer()
	n := int((day.ToNs - day.FromNs) / 60e9)
	inGap := func(i int) bool { return i >= n/3 && i < 2*n/3 }
	rs := RateSeries{Label: "rate", IntervalS: 60}
	for i := 0; i < n; i++ {
		if !inGap(i) {
			rs.Points = append(rs.Points, RatePoint{TNs: day.FromNs + int64(i)*60e9, PerSecond: 10})
		}
	}
	def := Definition{Type: TypeReqRate, Title: "joined", Theme: ThemeDark}
	data := ReqRateData{Series: []RateSeries{rs}}
	out, err := r.Render(def, day, data)
	if err != nil {
		t.Fatal(err)
	}
	img := decode(t, out)
	w := img.Bounds().Dx()
	if got := colourColumns(img, w*45/100, w*60/100); got == 0 {
		t.Error("reqrate: no series colour across the missing polls: not joined")
	}
	foot, err := r.Footer(def, day, data)
	if err != nil {
		t.Fatal(err)
	}
	all := strings.Join(foot, "\n")
	if strings.Contains(all, "missing") || strings.Contains(all, "gap") {
		t.Errorf("reqrate footer carries gap wording:\n%s", all)
	}

	// The same gap in an offset series still breaks the line.
	ts := TimeSeries{Label: "offset", IntervalS: 60}
	for i := 0; i < n; i++ {
		if !inGap(i) {
			ts.Raw = append(ts.Raw, ValuePoint{TNs: day.FromNs + int64(i)*60e9, ValueNs: 1000, UNs: 100})
		}
	}
	out, err = r.Render(Definition{Type: TypeOffset, Title: "split", Theme: ThemeDark}, day, OffsetData{Series: []TimeSeries{ts}})
	if err != nil {
		t.Fatal(err)
	}
	img = decode(t, out)
	if got := colourColumns(img, w*45/100, w*60/100); got != 0 {
		t.Errorf("offset: %d columns inside the gap carry series colour: the gap is bridged", got)
	}
}

func TestJoinRuns(t *testing.T) {
	nan := math.NaN()
	pts := []pt{{x: 0, y: 1}, {x: 60, y: nan}, {x: 120, y: 2}, {x: 300, y: 3}, {x: 360, y: 4}}
	for i := range pts {
		pts[i].lo, pts[i].hi = pts[i].y, pts[i].y
	}
	runs, missing := joinRuns(pts, 60)
	if len(runs) != 1 || len(runs[0]) != 4 {
		t.Fatalf("runs = %v, want one run of 4 points", runs)
	}
	if missing != 3 { // one at 60 s (NaN), two between 120 and 300 s
		t.Errorf("missing = %d, want 3", missing)
	}
}

// Below one epoch a sample may sit up to twice the interval from its
// neighbour (burst spread); at an epoch or more 1.5× applies.
func TestGapStep(t *testing.T) {
	for _, c := range []struct{ cadence, want float64 }{{8, 16}, {16, 32}, {32, 64}, {64, 96}, {128, 192}} {
		if got := gapStep(c.cadence); got != c.want {
			t.Errorf("gapStep(%v) = %v, want %v", c.cadence, got, c.want)
		}
	}
}

// The footer names the device API when a temperature or satellites graph
// draws its series.
func TestDeviceSourceNotes(t *testing.T) {
	r := testRenderer()
	win := Window{FromNs: 0, ToNs: int64(time.Hour)}
	pts := []MetricPoint{{TNs: int64(time.Minute), V: 1.5}}
	for _, tc := range []struct {
		data Data
		want string
	}{
		{TemperatureData{Series: []MetricSeries{{Label: "a", Points: pts, IntervalS: 60}}}, "reported over SNMP, in °C"},
		{TemperatureData{Series: []MetricSeries{{Label: "a antenna", Points: pts, IntervalS: 60}}, Source: SourceAPI}, "REST API (meinbergOS)"},
		{TemperatureData{Series: []MetricSeries{{Label: "a", Points: pts, IntervalS: 60}}, Source: SourceMixed}, "lines named \"antenna\""},
		{SatellitesData{Series: []SatSeries{{Label: "a", Good: pts, InView: pts, IntervalS: 60}}}, "receiver over SNMP"},
		{SatellitesData{Series: []SatSeries{{Label: "a", Good: pts, InView: pts, IntervalS: 60}}, Source: SourceAPI}, "device's REST API"},
	} {
		c, err := r.build(Definition{Type: tc.data.graphType(), Range: "1h"}, win, tc.data)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(c.notes, " "); !strings.Contains(got, tc.want) {
			t.Errorf("%T %v: notes %q lack %q", tc.data, tc.data, got, tc.want)
		}
	}
}
