package graph

import (
	"math"
	"strconv"
	"strings"
	"time"

	"gonum.org/v1/plot"
)

// Axis tickers. Steps are 1, 2 and 5 × 10^k and never finer than the data's
// resolution (as on the web: format.ts axisIncrs), so a tick label never
// shows a digit the data cannot support.

// niceStep is the smallest 1/2/5 × 10^k step ≥ floor that puts at most
// maxTicks steps into span.
func niceStep(span, floor float64, maxTicks int) float64 {
	if floor <= 0 {
		floor = 1e-9
	}
	maxTicks = max(maxTicks, 2)
	e := math.Floor(math.Log10(floor))
	for range 40 {
		for _, m := range []float64{1, 2, 5} {
			s := m * math.Pow(10, e)
			if s < floor*(1-1e-9) {
				continue
			}
			if span/s <= float64(maxTicks) {
				return s
			}
		}
		e++
	}
	return span
}

// stepTicks are the multiples of step in [lo, hi], labelled by label.
func stepTicks(lo, hi, step float64, label func([]float64, float64) []string) []plot.Tick {
	var vals []float64
	for k := math.Ceil(lo/step - 1e-9); k*step <= hi+step*1e-9; k++ {
		vals = append(vals, k*step)
	}
	labels := label(vals, step)
	ticks := make([]plot.Tick, len(vals))
	for i, v := range vals {
		ticks[i] = plot.Tick{Value: v, Label: labels[i]}
	}
	return ticks
}

// valueAxis is a linear y axis: its range and its ticker.
type valueAxis struct {
	floor    float64 // finest step (data resolution)
	maxTicks int
	ns       bool // values are ns: labels with a unit (formatAxisNs)
}

// rangeFor is the axis range for data in [mn, mx]: 5 % padding, widened to
// at least four resolution steps, snapped outward to the resolution (as
// format.ts nsAxisRange).
func (a valueAxis) rangeFor(mn, mx float64) (float64, float64) {
	r := a.floor
	if math.IsInf(mn, 0) || math.IsInf(mx, 0) || math.IsNaN(mn) || math.IsNaN(mx) {
		return -2 * r, 2 * r
	}
	pad := (mx - mn) * 0.05
	lo, hi := mn-pad, mx+pad
	if hi-lo < 4*r {
		c := (lo + hi) / 2
		lo, hi = c-2*r, c+2*r
	}
	return math.Floor(lo/r) * r, math.Ceil(hi/r) * r
}

func (a valueAxis) Ticks(lo, hi float64) []plot.Tick {
	step := niceStep(hi-lo, a.floor, a.maxTicks)
	if a.ns {
		return stepTicks(lo, hi, step, formatAxisNs)
	}
	return stepTicks(lo, hi, step, formatAxisPlain)
}

// timeAxis ticks Unix seconds in UTC: "HH:MM" (seconds for steps under a
// minute) with the date "MM-DD" below the first tick and at day changes;
// for steps of a day or more "MM-DD" with the year at the first tick and at
// year changes (as format.ts formatTimeTicks).
type timeAxis struct{ maxTicks int }

var timeSteps = []int64{
	1, 2, 5, 10, 15, 30, 60, 120, 300, 600, 900, 1800,
	3600, 2 * 3600, 3 * 3600, 6 * 3600, 12 * 3600,
	86400, 2 * 86400, 7 * 86400, 14 * 86400, 28 * 86400, 56 * 86400, 112 * 86400, 364 * 86400,
}

func (a timeAxis) Ticks(lo, hi float64) []plot.Tick {
	span := hi - lo
	step := timeSteps[len(timeSteps)-1]
	for _, s := range timeSteps {
		if span/float64(s) <= float64(max(a.maxTicks, 2)) {
			step = s
			break
		}
	}
	// Multiples of the step since the Unix epoch, which is 00:00 UTC, so
	// sub-day steps fall on round UTC times and day steps on midnights.
	var ticks []plot.Tick
	prevDay, prevYear := "", ""
	for k := int64(math.Ceil(lo / float64(step))); float64(k*step) <= hi; k++ {
		t := time.Unix(k*step, 0).UTC()
		day, year := t.Format("01-02"), t.Format("2006")
		var label string
		if step >= 86400 {
			label = day
			if year != prevYear {
				label += "\n" + year
			}
		} else {
			clock := t.Format("15:04")
			if step < 60 {
				clock = t.Format("15:04:05")
			}
			label = clock
			if day != prevDay {
				label += "\n" + day
			}
		}
		prevDay, prevYear = day, year
		ticks = append(ticks, plot.Tick{Value: float64(k * step), Label: label})
	}
	return ticks
}

// logAxis ticks a log10 axis: labelled decades, unlabelled minor ticks at
// 2..9 × 10ⁿ. When fewer than two decades fall inside, the 2 and 5
// multiples are labelled too, and if that still gives fewer than two
// labels, every multiple is. logRange guarantees at least two multiples
// inside the range, so an axis always carries at least two labelled ticks.
type logAxis struct{}

// logLabel is m × 10^e as a number: plain decimals for 10^-3 .. 10^5
// (τ in seconds reads 10, 100, 1000, 10000), else "me±n" with a true minus
// sign.
// (The embedded font has no superscript digits beyond ¹²³.)
func logLabel(m, e int) string {
	if e >= -3 && e <= 5 {
		return strconv.FormatFloat(float64(m)*math.Pow(10, float64(e)), 'f', max(0, -e), 64)
	}
	return strconv.Itoa(m) + "e" + strings.Replace(strconv.Itoa(e), "-", minus, 1)
}

func (logAxis) Ticks(lo, hi float64) []plot.Tick {
	if !(lo > 0) || !(hi > lo) {
		return nil
	}
	e0, e1 := int(math.Floor(math.Log10(lo))), int(math.Ceil(math.Log10(hi)))
	every := 1
	if n := e1 - e0; n > 8 {
		every = (n + 7) / 8
	}
	type cand struct {
		v    float64
		m, e int
	}
	var all []cand
	for e := e0; e <= e1; e++ {
		base := math.Pow(10, float64(e))
		for m := 1; m <= 9; m++ {
			if v := float64(m) * base; v >= lo*(1-1e-9) && v <= hi*(1+1e-9) {
				all = append(all, cand{v, m, e})
			}
		}
	}
	// The coarsest labelling that puts at least two labels inside.
	levels := []func(c cand) bool{
		func(c cand) bool { return c.m == 1 && c.e%every == 0 },
		func(c cand) bool { return c.m == 1 || c.m == 2 || c.m == 5 },
		func(cand) bool { return true },
	}
	pick := levels[len(levels)-1]
	for _, lv := range levels {
		n := 0
		for _, c := range all {
			if lv(c) {
				n++
			}
		}
		if n >= 2 {
			pick = lv
			break
		}
	}
	ticks := make([]plot.Tick, len(all))
	for i, c := range all {
		ticks[i] = plot.Tick{Value: c.v}
		if pick(c) {
			ticks[i].Label = logLabel(c.m, c.e)
		}
	}
	return ticks
}

// logRange is the axis range for positive data in [mn, mx]: padded by a
// factor of 1.25 either side, then widened outward to the nearest m × 10ⁿ
// (m = 1..9) until at least two of them lie inside, so the ticker always has
// two ticks to label.
func logRange(mn, mx float64) (float64, float64) {
	lo, hi := mn/1.25, mx*1.25
	below := func(v float64) float64 { // largest m × 10ⁿ ≤ v
		e := math.Floor(math.Log10(v))
		b := math.Pow(10, e)
		return math.Floor(v/b*(1+1e-12)) * b
	}
	above := func(v float64) float64 { // smallest m × 10ⁿ ≥ v
		e := math.Floor(math.Log10(v))
		b := math.Pow(10, e)
		return math.Ceil(v/b*(1-1e-12)) * b
	}
	inside := 0
	for e := math.Floor(math.Log10(lo)); e <= math.Ceil(math.Log10(hi)) && inside < 2; e++ {
		b := math.Pow(10, e)
		for m := 1.0; m <= 9; m++ {
			if v := m * b; v >= lo && v <= hi {
				inside++
			}
		}
	}
	if inside < 2 {
		lo, hi = below(lo), above(hi)
	}
	return lo, hi
}
