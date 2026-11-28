package graph

import (
	"bytes"
	"fmt"
	"image/color"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"gonum.org/v1/plot"
	"gonum.org/v1/plot/plotter"
	"gonum.org/v1/plot/text"
	"gonum.org/v1/plot/vg"
	"gonum.org/v1/plot/vg/draw"
	"gonum.org/v1/plot/vg/vgimg"

	"sixtopia.net/ticktrace/internal/scheduler"
	"sixtopia.net/ticktrace/internal/stats"
)

// dpi of the PNG: 1 px = 0.75 pt.
const dpi = 96

// px converts pixels to vg lengths (points) at dpi.
func px(v float64) vg.Length { return vg.Length(v * 72 / dpi) }

// Renderer renders graphs. Site is printed in every footer; Now is the
// clock of the footer's render time (injectable for tests; nil = time.Now).
// A Renderer is safe for concurrent use.
type Renderer struct {
	Site string
	Now  func() time.Time
}

// pt is one plotted point: y with its band edges lo and hi (lo = hi = y
// where there is no band). A non-finite y, lo or hi is a gap.
type pt struct{ x, y, lo, hi float64 }

type axisKind int

const (
	axisNs axisKind = iota
	axisPlain
	axisLog
)

type chartSeries struct {
	runs    [][]pt
	colour  int
	dash    []float64 // px; nil = solid
	band    bool      // fill lo..hi
	markers bool      // circles at every point (stability)
}

// ciBar is a CI error bar at x around the value v. loOK/hiOK say whether
// that end is a real bound (drawn with a cap); an omitted end (≤ 0 on the
// log axis, undefined, or not enclosing the value) is drawn as an open
// arrow pointing outwards from v, never as a cap.
type ciBar struct {
	x, v, lo, hi float64
	loOK, hiOK   bool
}

type legendEntry struct {
	label  string
	colour int
	dash   []float64
	band   bool
}

// chart is a graph reduced to drawable parts, independent of gonum/plot.
type chart struct {
	yKind          axisKind
	logX           bool
	xLabel, yLabel string
	yShort         string  // y label for small plots
	floor          float64 // y resolution (finest tick step) for linear axes
	xmin, xmax     float64
	series         []chartSeries
	bars           []ciBar
	barColours     []int // colour of bars[i]
	legend         []legendEntry
	notes          []string // footer lines after the site/range line
	emptyMsg       string   // shown when nothing can be plotted
}

func finite(vs ...float64) bool {
	for _, v := range vs {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return false
		}
	}
	return true
}

// splitRuns splits points (ascending x) into runs that may be connected:
// a run ends at a non-finite point (y, lo or hi) and where consecutive
// points are more than maxStep apart. gaps counts the breaks (one per
// missing stretch, however long). Leading and trailing gaps are not breaks.
func splitRuns(pts []pt, maxStep float64) (runs [][]pt, gaps int) {
	var cur []pt
	pending, seen := false, false
	lastX := 0.0
	for _, p := range pts {
		if !finite(p.y, p.lo, p.hi) {
			pending = seen
			continue
		}
		if seen && (pending || p.x-lastX > maxStep) {
			gaps++
			runs = append(runs, cur)
			cur = nil
		}
		pending, seen = false, true
		cur = append(cur, p)
		lastX = p.x
	}
	if len(cur) > 0 {
		runs = append(runs, cur)
	}
	return runs, gaps
}

// joinRuns is splitRuns for non-timing device readings (request rate,
// temperature, satellites): a missed poll of a slowly varying gauge is not a
// measurement gap, so the line joins the neighbouring real samples. Nothing
// is invented: non-finite points are dropped, and missing counts the polls
// skipped (by the cadence) so the footer can state them.
func joinRuns(pts []pt, cad float64) (runs [][]pt, missing int) {
	var cur []pt
	for _, p := range pts {
		if !finite(p.y, p.lo, p.hi) {
			continue
		}
		if n := len(cur); n > 0 && cad > 0 {
			if d := p.x - cur[n-1].x; d > 1.5*cad {
				missing += max(1, int(math.Round(d/cad))-1)
			}
		}
		cur = append(cur, p)
	}
	if len(cur) > 0 {
		runs = append(runs, cur)
	}
	return runs, missing
}

// gapStep is the largest spacing (s) of raw θ/Δ points that still counts as
// consecutive. A sample is stamped with the time of its burst's
// minimum-delay request, so below one epoch neighbours can be up to twice
// the interval apart without a probe missing; at an epoch or more the burst
// spread is small against the interval and 1.5× applies (transform.ts
// gapStepS).
func gapStep(cadence float64) float64 {
	if cadence < float64(scheduler.EpochS) {
		return 2 * cadence
	}
	return 1.5 * cadence
}

// cadence is the expected spacing (s) of points: the configured interval or
// the most frequent spacing in the data, whichever is shorter (series.ts
// cadenceS). The shorter one never hides a gap.
func cadence(xs []float64, intervalS float64) float64 {
	if intervalS <= 0 {
		intervalS = math.Inf(1)
	}
	if len(xs) < 3 {
		return intervalS
	}
	counts := map[int64]int{}
	for i := 1; i < len(xs); i++ {
		if d := int64(math.Round(xs[i] - xs[i-1])); d > 0 {
			counts[d]++
		}
	}
	var best int64
	bestN := 0
	for d, n := range counts {
		if n > bestN || (n == bestN && d < best) {
			best, bestN = d, n
		}
	}
	if best > 0 {
		return math.Min(intervalS, float64(best))
	}
	return intervalS
}

func nsToS(ns int64) float64 { return float64(ns/1e9) + float64(ns%1e9)/1e9 }

// grouped splits points by group (in order of first appearance) and each
// group into runs: points of different groups (reference servers) are never
// connected. A break within a group counts as a gap only when no point of
// another group lies inside it: the hand-over at a reference switch is not
// a missing stretch.
func grouped(pts []pt, groups []int64, maxStep float64) (runs [][]pt, gaps int) {
	var order []int64
	by := map[int64][]pt{}
	for i, p := range pts {
		g := groups[i]
		if _, ok := by[g]; !ok {
			order = append(order, g)
		}
		by[g] = append(by[g], p)
	}
	for _, g := range order {
		r, _ := splitRuns(by[g], maxStep)
		for k := 1; k < len(r); k++ {
			a, b := r[k-1][len(r[k-1])-1].x, r[k][0].x
			switched := false
			for _, h := range order {
				if h == g {
					continue
				}
				o := by[h] // ascending x
				i := sort.Search(len(o), func(i int) bool { return o[i].x > a })
				if i < len(o) && o[i].x < b {
					switched = true
					break
				}
			}
			if !switched {
				gaps++
			}
		}
		runs = append(runs, r...)
	}
	return runs, gaps
}

func median(v []int64) int64 {
	if len(v) == 0 {
		return 0
	}
	s := slices.Clone(v)
	slices.Sort(s)
	return s[len(s)/2]
}

func bucketName(s int64) string {
	switch {
	case s%3600 == 0:
		return strconv.FormatInt(s/3600, 10) + " h"
	case s%60 == 0:
		return strconv.FormatInt(s/60, 10) + " min"
	}
	return strconv.FormatInt(s, 10) + " s"
}

// buildTime builds an offset or comparison chart (sym θ or Δ). An overlay
// of several series draws its bands only with bands set (Definition.Bands).
func buildTime(series []TimeSeries, sym string, bands bool) *chart {
	c := &chart{yKind: axisNs, xLabel: "time (UTC)"}
	var us []int64
	gaps := 0
	raw, agg := false, false
	var buckets []string
	multi := len(series) > 1
	withBands := !multi || bands
	for i, ts := range series {
		var pts []pt
		var groups []int64
		var maxStep float64
		le := legendEntry{label: ts.Label, colour: i, band: withBands}
		if multi {
			le.dash = DashFor(i)
		}
		if ts.Agg != nil {
			agg = true
			if b := bucketName(ts.BucketS); !slices.Contains(buckets, b) {
				buckets = append(buckets, b)
			}
			for _, b := range ts.Agg {
				pts = append(pts, pt{x: nsToS(b.StartNs), y: float64(b.BestNs), lo: float64(b.MinNs), hi: float64(b.MaxNs)})
				groups = append(groups, b.Group)
				if b.UNs > 0 {
					us = append(us, b.UNs)
				}
			}
			// A bucket shorter than the probe interval can be empty
			// without anything missing (transform.ts aggTable).
			maxStep = float64(ts.BucketS) + ts.IntervalS
		} else {
			raw = true
			xs := make([]float64, 0, len(ts.Raw))
			var last *ValuePoint
			for k, p := range ts.Raw {
				x := nsToS(p.TNs)
				xs = append(xs, x)
				q := pt{x: x, y: math.NaN(), lo: math.NaN(), hi: math.NaN()}
				if !p.Gap {
					v, u := float64(p.ValueNs), float64(p.UNs)
					q = pt{x: x, y: v, lo: v - u, hi: v + u}
					if p.UNs > 0 {
						us = append(us, p.UNs)
					}
					last = &ts.Raw[k]
				}
				pts = append(pts, q)
				groups = append(groups, p.Group)
			}
			maxStep = gapStep(cadence(xs, ts.IntervalS))
			if last != nil {
				le.label += ": last " + FormatUncertain(last.ValueNs, last.UNs)
			}
		}
		runs, n := grouped(pts, groups, maxStep)
		gaps += n
		c.series = append(c.series, chartSeries{runs: runs, colour: i, dash: le.dash, band: withBands})
		c.legend = append(c.legend, le)
	}
	// The finest tick step: the resolution of the typical u (BandChart).
	c.floor = float64(ResolutionFor(median(us)))
	if raw {
		if withBands {
			c.notes = append(c.notes, "Raw: line "+sym+", band "+sym+" ± u of each measurement.")
		} else {
			c.notes = append(c.notes, "Raw: line "+sym+" of each measurement; the "+sym+" ± u bands are omitted so the scale fits the lines (the legend gives the last "+sym+" ± u; bands=1 draws them).")
		}
	}
	if agg {
		what := "θ of the minimum-delay sample"
		if sym == "Δ" {
			what = "Δ of the row with the smallest u"
		}
		if withBands {
			c.notes = append(c.notes, "Aggregated per "+strings.Join(buckets, ", ")+": band "+sym+" min–max of the bucket, line "+what+" (minimum-delay semantics).")
		} else {
			c.notes = append(c.notes, "Aggregated per "+strings.Join(buckets, ", ")+": line "+what+" (minimum-delay semantics); the "+sym+" min–max bands are omitted so the scale fits the lines (bands=1 draws them).")
		}
	}
	return c
}

// buildSimple builds a chart of plain value series (rates, SNMP metrics).
// With join (device gauges), missing polls are joined and the count returned
// is of missing polls; otherwise lines break and it counts gaps.
func buildSimple(join bool, labels []string, sets [][]MetricPoint, intervals []float64, dashes [][]float64, colours []int) (*chart, int) {
	c := &chart{xLabel: "time (UTC)"}
	gaps := 0
	for i, set := range sets {
		pts := make([]pt, 0, len(set))
		xs := make([]float64, 0, len(set))
		for _, p := range set {
			x := nsToS(p.TNs)
			xs = append(xs, x)
			pts = append(pts, pt{x: x, y: p.V, lo: p.V, hi: p.V})
		}
		var runs [][]pt
		var n int
		if join {
			runs, n = joinRuns(pts, cadence(xs, intervals[i]))
		} else {
			runs, n = splitRuns(pts, 1.5*cadence(xs, intervals[i]))
		}
		gaps += n
		c.series = append(c.series, chartSeries{runs: runs, colour: colours[i], dash: dashes[i]})
		c.legend = append(c.legend, legendEntry{label: labels[i], colour: colours[i], dash: dashes[i]})
	}
	return c, gaps
}

func metricSets(join bool, ms []MetricSeries) (j bool, labels []string, sets [][]MetricPoint, iv []float64, dashes [][]float64, colours []int) {
	j = join
	for i, s := range ms {
		labels = append(labels, s.Label)
		sets = append(sets, s.Points)
		iv = append(iv, s.IntervalS)
		colours = append(colours, i)
		if len(ms) > 1 {
			dashes = append(dashes, DashFor(i))
		} else {
			dashes = append(dashes, nil)
		}
	}
	return
}

func integral(sets [][]MetricPoint) bool {
	for _, s := range sets {
		for _, p := range s {
			if p.V != math.Trunc(p.V) {
				return false
			}
		}
	}
	return true
}

var statLabels = map[stats.Kind]struct{ name, axis, short string }{
	stats.OADEV: {"OADEV", "σy(τ), overlapping Allan deviation", "σy(τ)"},
	stats.MDEV:  {"MDEV", "mod σy(τ), modified Allan deviation", "mod σy(τ)"},
	stats.TDEV:  {"TDEV", "σx(τ) / s, time deviation", "σx(τ) / s"},
	stats.MTIE:  {"MTIE", "MTIE(τ) / s", "MTIE(τ) / s"},
}

func buildStability(d StabilityData) (*chart, error) {
	lab, ok := statLabels[d.Stat]
	if !ok {
		return nil, fmt.Errorf("%w: unknown statistic %d", ErrInvalid, d.Stat)
	}
	c := &chart{yKind: axisLog, logX: true, xLabel: "τ / s", yLabel: lab.axis, yShort: lab.short}
	omitted, endsOmitted := 0, 0
	multi := len(d.Series) > 1
	for i, s := range d.Series {
		// A single series takes series colour 1, as the web chart does
		// (StabilityChart: t.series[1]); overlays take colour i.
		colour := i
		if !multi {
			colour = 1
		}
		pts := make([]pt, 0, len(s.Points))
		for _, p := range s.Points {
			// Log axes take only finite values > 0: anything else is
			// omitted (and breaks the line), never clamped.
			if !(finite(p.TauS, p.Value) && p.TauS > 0 && p.Value > 0) {
				omitted++
				pts = append(pts, pt{x: p.TauS, y: math.NaN(), lo: math.NaN(), hi: math.NaN()})
				continue
			}
			pts = append(pts, pt{x: p.TauS, y: p.Value, lo: p.Value, hi: p.Value})
			if p.HasCI {
				b := ciBar{x: p.TauS, v: p.Value, lo: p.Value, hi: p.Value}
				if finite(p.Lo) && p.Lo > 0 && p.Lo <= p.Value {
					b.lo, b.loOK = p.Lo, true
				} else {
					endsOmitted++
				}
				if finite(p.Hi) && p.Hi >= p.Value {
					b.hi, b.hiOK = p.Hi, true
				} else {
					endsOmitted++
				}
				c.bars = append(c.bars, b)
				c.barColours = append(c.barColours, colour)
			}
		}
		runs, _ := splitRuns(pts, math.Inf(1))
		var dash []float64
		if multi {
			dash = DashFor(i)
		}
		c.series = append(c.series, chartSeries{runs: runs, colour: colour, dash: dash, markers: true})
		c.legend = append(c.legend, legendEntry{label: s.Label, colour: colour, dash: dash})

		var b strings.Builder
		fmt.Fprintf(&b, "%s: %s, N = %d, τ0 = %s s", s.Label, lab.name, s.N, FormatCount(s.Tau0S, 3))
		if s.Tau0OrigS > 0 && s.Tau0OrigS != s.Tau0S {
			fmt.Fprintf(&b, " (decimated from %s s)", FormatCount(s.Tau0OrigS, 3))
		}
		if d.Stat == stats.MTIE {
			b.WriteString(", no CI")
		} else {
			fmt.Fprintf(&b, ", CI %s %% (bars)", strconv.FormatFloat(d.CILevel*100, 'f', 2, 64))
		}
		if s.Source != "" {
			fmt.Fprintf(&b, ", source %s", s.Source)
		}
		if s.Domain != "" {
			fmt.Fprintf(&b, ", domain %s", s.Domain)
		}
		if s.Approximate {
			b.WriteString(", approximate")
		}
		b.WriteString(".")
		c.notes = append(c.notes, b.String())
	}
	if omitted > 0 {
		c.notes = append(c.notes, fmt.Sprintf("Log axes: %d points with a value ≤ 0 or undefined omitted.", omitted))
	}
	if endsOmitted > 0 {
		c.notes = append(c.notes, fmt.Sprintf("Log axes: %d CI ends omitted (≤ 0, undefined or not enclosing the value); open arrows mark them.", endsOmitted))
	}
	if omitted > 0 && allOmitted(c) {
		c.emptyMsg = "No positive values to plot on log axes"
	} else if tooFew(d.Series) {
		c.emptyMsg = "Not enough data in this range"
	}
	return c, nil
}

// tooFew reports whether there are samples but no τ point in any series:
// too few samples for even the smallest τ (the dashboard says "Not enough
// data"), as opposed to no samples at all.
func tooFew(ss []StabilitySeries) bool {
	n := 0
	for _, s := range ss {
		if len(s.Points) > 0 {
			return false
		}
		n += s.N
	}
	return n > 0
}

func (r *Renderer) build(def Definition, win Window, data Data) (*chart, error) {
	if !def.Type.Valid() {
		return nil, fmt.Errorf("%w: unknown type %q", ErrInvalid, def.Type)
	}
	if def.Theme != "" && def.Theme != ThemeDark && def.Theme != ThemeLight {
		return nil, fmt.Errorf("%w: unknown theme %q", ErrInvalid, def.Theme)
	}
	if data == nil || data.graphType() != def.Type {
		return nil, fmt.Errorf("%w: data does not match type %q", ErrInvalid, def.Type)
	}
	if win.ToNs <= win.FromNs {
		return nil, fmt.Errorf("%w: empty time window", ErrInvalid)
	}
	var c *chart
	switch d := data.(type) {
	case OffsetData:
		c = buildTime(d.Series, "θ", def.Bands)
		c.yLabel, c.yShort = "θ (offset)", "θ"
		c.notes = append([]string{"θ: offset of each server as measured by this monitor."}, c.notes...)
	case ComparisonData:
		c = buildTime(d.Series, "Δ", def.Bands)
		c.yLabel, c.yShort = "Δ", "Δ"
		base := "the reference server"
		if d.BaseLabel != "" {
			base += " " + d.BaseLabel
		}
		if d.Mode == ModeEnsemble {
			base = "the ensemble median"
		}
		c.notes = append([]string{"Δ = θ − θ of " + base + "."}, c.notes...)
		c.notes = append(c.notes, "Common view: a monitor clock error shared by both θ cancels in Δ; path asymmetry does not, so servers on different networks keep their asymmetry difference in Δ.")
	case ReqRateData:
		ms := make([]MetricSeries, len(d.Series))
		for i, rs := range d.Series {
			ms[i] = MetricSeries{Label: rs.Label, IntervalS: rs.IntervalS, Points: make([]MetricPoint, len(rs.Points))}
			for k, p := range rs.Points {
				ms[i].Points[k] = MetricPoint{TNs: p.TNs, V: p.PerSecond}
			}
		}
		c, _ = buildSimple(metricSets(true, ms))
		c.yKind, c.floor, c.yLabel, c.yShort = axisPlain, 0.01, "requests / s", "req/s"
		c.notes = []string{"NTP requests per second served by the device, averaged over each SNMP poll window."}
	case RefclockData:
		// The device's own reading: joined across missing polls like the
		// other device readings (the poll interval may change over time).
		c, _ = buildSimple(metricSets(true, d.Series))
		c.yKind, c.floor, c.yLabel, c.yShort = axisNs, 1, "refclock offset", "offset"
		c.notes = []string{"Refclock offset as reported by the device over SNMP (device-internal domain), not measured by this monitor."}
	case TemperatureData:
		_, labels, sets, iv, dashes, colours := metricSets(true, d.Series)
		c, _ = buildSimple(true, labels, sets, iv, dashes, colours)
		c.yKind, c.floor, c.yLabel, c.yShort = axisPlain, 0.1, "temperature / °C", "°C"
		if integral(sets) {
			c.floor = 1
		}
		switch d.Source {
		case SourceAPI:
			c.notes = []string{"Antenna board temperature as reported by the device's REST API (meinbergOS), in °C."}
		case SourceMixed:
			c.notes = []string{"Device temperature as reported over SNMP, and antenna board temperature (lines named \"antenna\") from the device's REST API, in °C."}
		default:
			c.notes = []string{"Device temperature as reported over SNMP, in °C."}
		}
	case SatellitesData:
		var labels []string
		var sets [][]MetricPoint
		var iv []float64
		var dashes [][]float64
		var colours []int
		// Receiver i: good and in view take dash patterns 2i and 2i+1 (one
		// receiver: solid and dashed), so line style tells the receivers
		// and the two counts apart without colour; the legend names each.
		for i, s := range d.Series {
			labels = append(labels, s.Label+": good", s.Label+": in view")
			sets = append(sets, s.Good, s.InView)
			iv = append(iv, s.IntervalS, s.IntervalS)
			dashes = append(dashes, DashFor(2*i), DashFor(2*i+1))
			colours = append(colours, 2*i, 2*i+1)
		}
		c, _ = buildSimple(true, labels, sets, iv, dashes, colours)
		c.yKind, c.floor, c.yLabel, c.yShort = axisPlain, 1, "satellites", "sats"
		via := "over SNMP"
		switch d.Source {
		case SourceAPI:
			via = "by the device's REST API (good: used for the solution, all constellations)"
		case SourceMixed:
			via = "over SNMP or by the device's REST API (good: used for the solution)"
		}
		note := "Satellites reported by the receiver " + via + ": good (usable, solid) and in view (dashed)."
		if len(d.Series) > 1 {
			note = "Satellites reported by each receiver " + via + ": good (usable) and in view, one line style each as named in the legend."
		}
		c.notes = []string{note}
	case StabilityData:
		var err error
		if c, err = buildStability(d); err != nil {
			return nil, err
		}
	}
	if c.yKind != axisLog {
		c.xmin, c.xmax = nsToS(win.FromNs), nsToS(win.ToNs)
	}
	c.notes = append(c.notes, def.Notes...)
	return c, nil
}

// rangeLine is the first footer line: site, window and render time.
func (r *Renderer) rangeLine(def Definition, win Window) string {
	now := time.Now
	if r.Now != nil {
		now = r.Now
	}
	f := func(ns int64) string {
		t := time.Unix(0, ns).UTC()
		if t.Second() != 0 || t.Nanosecond() != 0 {
			return t.Format("2006-01-02 15:04:05")
		}
		return t.Format("2006-01-02 15:04")
	}
	s := f(win.FromNs) + " to " + f(win.ToNs) + " UTC"
	if def.Range != "" {
		s += " (" + def.Range + ")"
	}
	var parts []string
	if r.Site != "" {
		parts = append(parts, r.Site)
	}
	parts = append(parts, s, "rendered "+now().UTC().Format("2006-01-02 15:04:05")+" UTC")
	return strings.Join(parts, " · ")
}

// Footer returns the footer lines of a graph (before wrapping): what the
// image prints below the plot.
func (r *Renderer) Footer(def Definition, win Window, data Data) ([]string, error) {
	c, err := r.build(def, win, data)
	if err != nil {
		return nil, err
	}
	return append([]string{r.rangeLine(def, win)}, c.notes...), nil
}

// Render draws the graph as a PNG. It returns ErrBounds for a size outside
// the size bounds and an error wrapping ErrInvalid for an unknown type, theme
// or statistic, data of another type, or an empty window (both map to
// 400). No data is not an error: the plot says so.
func (r *Renderer) Render(def Definition, win Window, data Data) ([]byte, error) {
	w, h, err := Size(def.Width, def.Height)
	if err != nil {
		return nil, err
	}
	c, err := r.build(def, win, data)
	if err != nil {
		return nil, err
	}
	pal := PaletteFor(def.Theme)
	cv := vgimg.NewWith(vgimg.UseWH(px(float64(w)), px(float64(h))), vgimg.UseDPI(dpi), vgimg.UseBackgroundColor(mustHex(pal.Surface)))
	dc := draw.New(cv)
	l := newLayout(w, h, pal)
	if err := l.draw(dc, def.Title, c, append([]string{r.rangeLine(def, win)}, c.notes...)); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if _, err := (vgimg.PngCanvas{Canvas: cv}).WriteTo(&buf); err != nil {
		return nil, fmt.Errorf("graph: encode png: %w", err)
	}
	return buf.Bytes(), nil
}

// layout holds the sizes and styles of one image.
type layout struct {
	w, h                          float64 // px
	scale                         float64
	pal                           Palette
	text, muted, rule, background color.Color
	hdlr                          text.Plain
}

func newLayout(w, h int, pal Palette) *layout {
	// Text grows with large images, but never below its 800×400 size
	// minus 10 % (small embeds stay readable). Large images are mostly shown
	// scaled down, so the cap lets their text keep its size relative to the
	// plot (2000×1200 is 2.5 times the reference).
	s := math.Min(float64(w)/ReferenceWidth, float64(h)/ReferenceHeight)
	s = math.Max(0.9, math.Min(s, 2.25))
	return &layout{
		w: float64(w), h: float64(h), scale: s, pal: pal,
		text: mustHex(pal.Text), muted: mustHex(pal.TextMuted), rule: mustHex(pal.Rule),
		background: mustHex(pal.Surface), hdlr: textHandler(),
	}
}

func (l *layout) style(sizePx float64, c color.Color) text.Style {
	return text.Style{Color: c, Font: sansFont(px(sizePx * l.scale)), XAlign: draw.XLeft, YAlign: draw.YTop, Handler: l.hdlr}
}

func (l *layout) px(v float64) vg.Length { return px(v * l.scale) }

// unkern draws spaces as no-break spaces: Liberation Sans kerns the space
// against A, T, Y and Δ (both sides), which at these sizes makes "in Δ" or
// "Overlapping Allan" read as one word. The no-break space has the same
// advance and no kerning pairs. Applied after wrapping.
func unkern(s string) string { return strings.ReplaceAll(s, " ", "\u00a0") }

// wrap breaks s into lines no wider than width, at ASCII spaces.
func wrap(sty text.Style, s string, width vg.Length) []string {
	var lines []string
	cur := ""
	for _, w := range strings.Split(s, " ") {
		if w == "" {
			continue
		}
		try := w
		if cur != "" {
			try = cur + " " + w
		}
		if cur != "" && sty.Width(unkern(try)) > width {
			lines = append(lines, unkern(cur))
			cur = w
			continue
		}
		cur = try
	}
	if cur != "" {
		lines = append(lines, unkern(cur))
	}
	return lines
}

func lineHeight(sty text.Style) vg.Length {
	e := sty.FontExtents()
	return e.Height
}

func (l *layout) draw(dc draw.Canvas, title string, c *chart, footer []string) error {
	margin := l.px(10)
	inner := dc.Max.X - dc.Min.X - 2*margin
	top := dc.Max.Y - margin

	// Title.
	if title != "" {
		ts := l.style(14, l.text)
		for _, ln := range wrap(ts, title, inner) {
			dc.FillText(ts, vg.Point{X: margin, Y: top}, ln)
			top -= lineHeight(ts)
		}
		top -= l.px(2)
	}

	// Legend: a swatch (band and line, with the series' dash) and the label.
	ls := l.style(11, l.text)
	lh := lineHeight(ls)
	x := margin
	sw := l.px(22)
	for _, e := range c.legend {
		e.label = unkern(e.label)
		wd := sw + l.px(5) + ls.Width(e.label)
		if x > margin && x+wd > margin+inner {
			x = margin
			top -= lh
		}
		mid := top - lh/2
		col := l.pal.SeriesColor(e.colour)
		if e.band {
			dc.FillPolygon(withAlpha(col, l.bandAlpha(len(c.legend))), []vg.Point{
				{X: x, Y: mid - lh*0.3}, {X: x + sw, Y: mid - lh*0.3}, {X: x + sw, Y: mid + lh*0.3}, {X: x, Y: mid + lh*0.3},
			})
		}
		dc.StrokeLine2(l.lineStyle(col, e.dash), x, mid, x+sw, mid)
		dc.FillText(ls, vg.Point{X: x + sw + l.px(5), Y: top}, e.label)
		x += wd + l.px(16)
	}
	if len(c.legend) > 0 {
		top -= lh + l.px(4)
	}
	// The top tick label is centred on the plot's top edge: half of it
	// stands above the plot, so leave it room clear of the legend.
	top -= l.px(6)

	// Footer, from the bottom up. Nothing in it is ever dropped: when it
	// would leave the plot less than 45 % of the image, it is set as one
	// paragraph in a smaller face (9, then 8 px at the reference size,
	// scaled like the rest of the text, never below 8 px).
	lines, fs := l.footerLines(footer, inner, top-dc.Min.Y-margin)
	fh := lineHeight(fs)
	bottom := dc.Min.Y + margin + fh*vg.Length(len(lines))
	for i, ln := range lines {
		dc.FillText(fs, vg.Point{X: margin, Y: bottom - fh*vg.Length(i)}, ln)
	}
	bottom += l.px(6)

	if top-bottom < l.px(30) {
		return nil // no room left for a plot: the text says what would be shown
	}
	area := draw.Crop(dc, margin-dc.Min.X, -(dc.Max.X - (margin + inner)), bottom-dc.Min.Y, -(dc.Max.Y - top))
	return l.plot(area, c)
}

// footerLines wraps the footer for the space below the header (avail).
func (l *layout) footerLines(footer []string, width, avail vg.Length) ([]string, text.Style) {
	want := px(l.h * 0.45)
	var lines []string
	var fs text.Style
	for i, size := range []float64{10 * l.scale, math.Max(8, 9*l.scale), math.Max(8, 8*l.scale)} {
		fs = text.Style{Color: l.muted, Font: sansFont(px(size)), XAlign: draw.XLeft, YAlign: draw.YTop, Handler: l.hdlr}
		lines = lines[:0]
		if i == 0 {
			for _, f := range footer {
				lines = append(lines, wrap(fs, f, width)...)
			}
		} else {
			lines = wrap(fs, strings.Join(footer, " · "), width)
		}
		if avail-lineHeight(fs)*vg.Length(len(lines)) >= want {
			break
		}
	}
	return lines, fs
}

func (l *layout) bandAlpha(n int) float64 {
	// Overlaid bands (bands=1) are faint, as on the web Compare chart, so
	// where they overlap the lines stay the focus and the fills do not mix
	// into a muddy block.
	if n > 1 {
		return 0.07
	}
	return 0.25
}

// lineStyle is a data line. Its width and dashes grow with the image like
// the text, but only up to 1.75 times the reference: a thicker line turns
// dense, noisy runs into a solid ribbon.
func (l *layout) lineStyle(c color.Color, dash []float64) draw.LineStyle {
	s := math.Min(l.scale, 1.75)
	st := draw.LineStyle{Color: c, Width: px(1.5 * s)}
	for _, d := range dash {
		st.Dashes = append(st.Dashes, px(d*s))
	}
	return st
}

func (l *layout) styleAxis(a *plot.Axis, label string) {
	rule := draw.LineStyle{Color: l.rule, Width: px(1)}
	a.LineStyle = rule
	a.Padding = 0
	a.Label.Text = unkern(label)
	a.Label.TextStyle.Color = l.muted
	a.Label.TextStyle.Font = sansFont(px(11 * l.scale))
	a.Label.TextStyle.Handler = l.hdlr
	a.Label.Padding = l.px(4)
	a.Tick.Label.Color = l.muted
	a.Tick.Label.Font = sansFont(px(10 * l.scale))
	a.Tick.Label.Handler = l.hdlr
	a.Tick.LineStyle = rule
	a.Tick.Length = l.px(4)
}

// plot draws the axes and data of c into area.
func (l *layout) plot(area draw.Canvas, c *chart) error {
	p := plot.New()
	p.BackgroundColor = nil
	p.TextHandler = l.hdlr
	p.Legend.TextStyle.Handler = l.hdlr
	p.Legend.TextStyle.Font = sansFont(px(10))
	wpx, hpx := float64(area.Max.X-area.Min.X)*dpi/72, float64(area.Max.Y-area.Min.Y)*dpi/72
	xl, yl := c.xLabel, c.yLabel
	if hpx < 140 {
		// Small plot: the axis labels would take the room of the data. The
		// time axis loses its label (the ticks and the footer say UTC); the
		// y label gets its short form.
		if !c.logX {
			xl = ""
		}
		yl = c.yShort
	}
	l.styleAxis(&p.X, xl)
	l.styleAxis(&p.Y, yl)

	// Data range.
	ymin, ymax := math.Inf(1), math.Inf(-1)
	xmin, xmax := math.Inf(1), math.Inf(-1)
	for _, s := range c.series {
		for _, r := range s.runs {
			for _, q := range r {
				lo, hi := q.y, q.y
				if s.band { // a series drawn without its band: the scale fits the line
					lo, hi = math.Min(q.y, q.lo), math.Max(q.y, q.hi)
				}
				ymin, ymax = math.Min(ymin, lo), math.Max(ymax, hi)
				xmin, xmax = math.Min(xmin, q.x), math.Max(xmax, q.x)
			}
		}
	}
	for _, b := range c.bars {
		ymin, ymax = math.Min(ymin, b.lo), math.Max(ymax, b.hi) // omitted ends equal v
	}
	empty := math.IsInf(ymin, 1)
	var x0, x1, y0, y1 float64

	if c.yKind == axisLog {
		if empty {
			l.noData(area, c.emptyMsg)
			return nil
		}
		p.X.Scale, p.Y.Scale = plot.LogScale{}, plot.LogScale{}
		p.X.Tick.Marker, p.Y.Tick.Marker = logAxis{}, logAxis{}
		if xmin == xmax {
			xmin, xmax = xmin/2, xmax*2
		}
		if ymin == ymax {
			ymin, ymax = ymin/2, ymax*2
		}
		x0, x1 = logRange(xmin, xmax)
		y0, y1 = logRange(ymin, ymax)
	} else {
		p.X.Tick.Marker = timeAxis{maxTicks: int(wpx / 95)}
		x0, x1 = c.xmin, c.xmax
		va := valueAxis{floor: c.floor, maxTicks: int(hpx / 40), ns: c.yKind == axisNs}
		if empty {
			y0, y1 = 0, 1
			p.Y.Tick.Marker = plot.ConstantTicks(nil)
		} else {
			y0, y1 = va.rangeFor(ymin, ymax)
			p.Y.Tick.Marker = va
		}
	}

	grid := plotter.NewGrid()
	grid.Vertical = draw.LineStyle{Color: l.rule, Width: px(1)}
	grid.Horizontal = grid.Vertical
	p.Add(grid)

	n := len(c.series)
	cols := int(wpx) // pixel columns for decimation (linear time axes only)
	if c.logX {
		cols = 0
	}
	for _, s := range c.series {
		col := l.pal.SeriesColor(s.colour)
		if s.band {
			for _, r := range s.runs {
				r = envelope(r, x0, x1, cols)
				if len(r) < 2 {
					// One measurement between gaps: its band as a
					// vertical bar.
					line, err := plotter.NewLine(plotter.XYs{{X: r[0].x, Y: r[0].lo}, {X: r[0].x, Y: r[0].hi}})
					if err != nil {
						return err
					}
					line.LineStyle = draw.LineStyle{Color: withAlpha(col, 0.6), Width: l.px(1)}
					p.Add(line)
					continue
				}
				ring := make(plotter.XYs, 0, 2*len(r))
				for _, q := range r {
					ring = append(ring, plotter.XY{X: q.x, Y: q.lo})
				}
				for k := len(r) - 1; k >= 0; k-- {
					ring = append(ring, plotter.XY{X: r[k].x, Y: r[k].hi})
				}
				poly, err := plotter.NewPolygon(ring)
				if err != nil {
					return err
				}
				poly.Color = withAlpha(col, l.bandAlpha(n))
				poly.LineStyle.Width = 0
				p.Add(poly)
			}
		}
	}
	for i, b := range c.bars {
		p.Add(&barPlotter{bar: b, style: draw.LineStyle{Color: l.pal.SeriesColor(c.barColours[i]), Width: px(1)}, capW: l.px(3), open: l.px(10)})
	}
	for _, s := range c.series {
		col := l.pal.SeriesColor(s.colour)
		for _, r := range s.runs {
			r = m4(r, x0, x1, cols)
			xys := make(plotter.XYs, len(r))
			for k, q := range r {
				xys[k] = plotter.XY{X: q.x, Y: q.y}
			}
			if len(r) >= 2 {
				line, err := plotter.NewLine(xys)
				if err != nil {
					return err
				}
				line.LineStyle = l.lineStyle(col, s.dash)
				p.Add(line)
			}
			if len(r) < 2 || s.markers {
				// Isolated measurements are drawn as dots, not dropped.
				sc, err := plotter.NewScatter(xys)
				if err != nil {
					return err
				}
				sc.GlyphStyle = draw.GlyphStyle{Color: col, Radius: l.px(2), Shape: draw.CircleGlyph{}}
				p.Add(sc)
			}
		}
	}
	// The ranges are set last: Add widens them to the data, and the axes
	// must show the requested window, not the span of the data.
	p.X.Min, p.X.Max, p.Y.Min, p.Y.Max = x0, x1, y0, y1
	p.Draw(area)
	if empty {
		l.noData(p.DataCanvas(area), c.emptyMsg)
	}
	return nil
}

// Decimation. A run with more points than 4 per pixel column draws the
// same image from fewer points, which keeps 100k-point renders fast (the
// rasteriser's cost grows with the segments per pixel row). Runs are
// decimated after the gap split, so gaps are unaffected.

// column is the pixel column of x on an axis [x0, x1] of n columns.
func column(x, x0, x1 float64, n int) int {
	return min(n-1, max(0, int((x-x0)/(x1-x0)*float64(n))))
}

// m4 keeps, per pixel column, the first, last, lowest and highest point
// (in their original order): the rasterised line is the same, every
// extreme is kept (M4 aggregation).
func m4(r []pt, x0, x1 float64, n int) []pt {
	if n <= 0 || len(r) <= 4*n {
		return r
	}
	out := make([]pt, 0, 4*n)
	for i := 0; i < len(r); {
		c := column(r[i].x, x0, x1, n)
		j, lo, hi := i, i, i
		for j < len(r) && column(r[j].x, x0, x1, n) == c {
			if r[j].y < r[lo].y {
				lo = j
			}
			if r[j].y > r[hi].y {
				hi = j
			}
			j++
		}
		keep := []int{i, lo, hi, j - 1}
		slices.Sort(keep)
		for k, idx := range keep {
			if k == 0 || idx != keep[k-1] {
				out = append(out, r[idx])
			}
		}
		i = j
	}
	return out
}

// envelope replaces the band of a dense run by, per pixel column, its
// lowest lo and highest hi at the column's first and last x: never
// narrower than the data's band.
func envelope(r []pt, x0, x1 float64, n int) []pt {
	if n <= 0 || len(r) <= 4*n {
		return r
	}
	out := make([]pt, 0, 2*n)
	for i := 0; i < len(r); {
		c := column(r[i].x, x0, x1, n)
		j := i
		lo, hi := r[i].lo, r[i].hi
		for j < len(r) && column(r[j].x, x0, x1, n) == c {
			lo, hi = math.Min(lo, r[j].lo), math.Max(hi, r[j].hi)
			j++
		}
		out = append(out, pt{x: r[i].x, y: r[i].y, lo: lo, hi: hi})
		if j-1 > i {
			out = append(out, pt{x: r[j-1].x, y: r[j-1].y, lo: lo, hi: hi})
		}
		i = j
	}
	return out
}

// allOmitted reports whether no series has a point left to draw.
func allOmitted(c *chart) bool {
	for _, s := range c.series {
		if len(s.runs) > 0 {
			return false
		}
	}
	return true
}

func (l *layout) noData(c draw.Canvas, msg string) {
	if msg == "" {
		msg = "No data in this range"
	}
	st := l.style(12, l.muted)
	st.XAlign, st.YAlign = draw.XCenter, draw.YCenter
	c.FillText(st, c.Center(), msg)
}

// barPlotter draws one CI error bar. A real end gets a cap; an omitted end
// gets an open arrow of length open pointing outwards from the value, so
// no bound is asserted where none is known.
type barPlotter struct {
	bar        ciBar
	style      draw.LineStyle
	capW, open vg.Length
}

func (b *barPlotter) Plot(c draw.Canvas, p *plot.Plot) {
	trX, trY := p.Transforms(&c)
	c.StrokeLines(b.style, c.ClipLinesXY(b.lines(trX(b.bar.x), trY)...)...)
}

// lines is the bar's geometry in canvas coordinates.
func (b *barPlotter) lines(x vg.Length, trY func(float64) vg.Length) [][]vg.Point {
	v := trY(b.bar.v)
	var lines [][]vg.Point
	end := func(ok bool, y float64, dir vg.Length) {
		if ok {
			ty := trY(y)
			lines = append(lines, []vg.Point{{X: x, Y: v}, {X: x, Y: ty}}, []vg.Point{{X: x - b.capW, Y: ty}, {X: x + b.capW, Y: ty}})
			return
		}
		tip := v + dir*b.open
		back := tip - dir*b.capW
		lines = append(lines, []vg.Point{{X: x, Y: v}, {X: x, Y: tip}},
			[]vg.Point{{X: x - b.capW, Y: back}, {X: x, Y: tip}, {X: x + b.capW, Y: back}})
	}
	end(b.bar.loOK, b.bar.lo, -1)
	end(b.bar.hiOK, b.bar.hi, +1)
	return lines
}
