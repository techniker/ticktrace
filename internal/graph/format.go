package graph

import (
	"math"
	"strconv"
	"strings"
)

// Number formatting for labels, legends and footers, mirroring
// web/src/lib/format.ts so a PNG never shows more precision than the web
// card for the same data:
//   - θ ± u: the resolution r is two significant digits of u; θ is rounded
//     to the nearest multiple of r (θ′), and the shown u is u plus the
//     distance that rounding moved θ, rounded UP to a multiple of r:
//     u′ = ceil_r(u + |θ − θ′|). So [θ′ − u′, θ′ + u′] always contains the
//     measured [θ − u, θ + u];
//   - digits come from integer arithmetic on the ns value, so float
//     rounding neither adds nor drops precision.

// minus is the minus sign used in numbers (U+2212), as on the web.
const minus = "−"

type unit struct {
	exp  int
	name string
}

var units = []unit{{0, "ns"}, {3, "µs"}, {6, "ms"}, {9, "s"}}

// unitFor is the unit in which a magnitude (ns, ≥ 0) reads with 1 to 3
// integer digits.
func unitFor(mag int64) unit {
	switch {
	case mag >= 1e9:
		return units[3]
	case mag >= 1e6:
		return units[2]
	case mag >= 1e3:
		return units[1]
	}
	return units[0]
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// digits is the number of decimal digits of |n| (0 has one).
func digits(n int64) int { return len(strconv.FormatInt(abs64(n), 10)) }

func pow10(e int) int64 {
	r := int64(1)
	for range e {
		r *= 10
	}
	return r
}

func sign(v int64) string {
	switch {
	case v > 0:
		return "+"
	case v < 0:
		return minus
	}
	return ""
}

// scaled is |ns| in the unit 10^unitExp ns with exactly `decimals` fraction
// digits; digits beyond them are cut (callers pass values already rounded).
func scaled(ns int64, unitExp, decimals int) string {
	s := strconv.FormatInt(abs64(ns), 10)
	if unitExp == 0 {
		return s
	}
	for len(s) < unitExp+1 {
		s = "0" + s
	}
	in, frac := s[:len(s)-unitExp], s[len(s)-unitExp:]
	if decimals <= 0 {
		return in
	}
	return in + "." + frac[:decimals]
}

// ResolutionFor is the display resolution (ns, a power of ten ≥ 1) for an
// uncertainty u: two significant digits of u.
func ResolutionFor(uNs int64) int64 {
	if uNs <= 0 {
		return 1
	}
	if e := digits(uNs) - 2; e > 0 {
		return pow10(e)
	}
	return 1
}

// roundTo rounds v to the nearest multiple of r, half away from zero.
func roundTo(v, r int64) int64 {
	q := (abs64(v)*2 + r) / (2 * r) * r
	if v < 0 {
		return -q
	}
	return q
}

// FormatUncertain is "θ ± u unit", see the file comment. u must be ≥ 0.
func FormatUncertain(valueNs, uNs int64) string {
	u := max(uNs, 0)
	r := ResolutionFor(u)
	rExp := digits(r) - 1
	vDisp := roundTo(valueNs, r)
	// u padded by the rounding of θ, then up to r (see the file comment).
	pad := u + abs64(valueNs-vDisp)
	uDisp := (pad + r - 1) / r * r
	un := unitFor(max(abs64(vDisp), uDisp))
	dec := max(0, un.exp-rExp)
	return sign(vDisp) + scaled(vDisp, un.exp, dec) + " ± " + scaled(uDisp, un.exp, dec) + " " + un.name
}

// FormatSig is a magnitude (ns) at `sig` significant digits in a readable
// unit (e.g. a band width or a delay).
func FormatSig(ns int64, sig int) string {
	d := digits(ns)
	r := int64(1)
	if d > sig {
		r = pow10(d - sig)
	}
	v := roundTo(ns, r)
	// Rounding can carry into a new digit (999 500 → 1 000 000): one more
	// digit of resolution keeps it at sig significant digits.
	if digits(v) > max(d, sig) {
		r *= 10
		v = roundTo(ns, r)
	}
	un := unitFor(abs64(v))
	dec := max(0, un.exp-(digits(r)-1))
	s := scaled(v, un.exp, dec) + " " + un.name
	if v < 0 {
		return minus + s
	}
	return s
}

// FormatCount is a plain number at `sig` significant digits (rates, τ);
// integers beyond sig digits are shown whole, as on the web.
func FormatCount(v float64, sig int) string {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return "—"
	}
	if v == 0 {
		return "0"
	}
	x, _ := strconv.ParseFloat(strconv.FormatFloat(v, 'e', sig-1, 64), 64)
	var s string
	if math.Abs(x) >= math.Pow(10, float64(sig)) {
		s = strconv.FormatFloat(math.Round(x), 'f', 0, 64)
	} else {
		s = strconv.FormatFloat(x, 'f', -1, 64)
	}
	return strings.Replace(s, "-", minus, 1)
}

// formatAxisNs labels ticks of an ns axis: one unit for the whole axis (by
// the largest tick) and the decimals of the step in that unit, so no tick
// shows a digit finer than the step. Ticks are rounded to the step.
func formatAxisNs(ticks []float64, stepNs float64) []string {
	step := max(int64(1), int64(math.Round(stepNs)))
	vals := make([]int64, len(ticks))
	var mx int64
	for i, v := range ticks {
		vals[i] = int64(math.Round(v/float64(step))) * step
		mx = max(mx, abs64(vals[i]))
	}
	un := unitFor(mx)
	dec := max(0, un.exp-(digits(step)-1))
	out := make([]string, len(vals))
	for i, v := range vals {
		out[i] = sign(v) + scaled(v, un.exp, dec) + " " + un.name
	}
	return out
}

// formatAxisPlain labels ticks of a plain axis with the decimals of the
// step (never finer).
func formatAxisPlain(ticks []float64, step float64) []string {
	dec := max(0, int(-math.Floor(math.Log10(step)+1e-9)))
	out := make([]string, len(ticks))
	for i, v := range ticks {
		s := strconv.FormatFloat(math.Round(v/step)*step, 'f', dec, 64)
		if s == "-0" || strings.HasPrefix(s, "-0.") && strings.Trim(s[1:], "0.") == "" {
			s = s[1:]
		}
		out[i] = strings.Replace(s, "-", minus, 1)
	}
	return out
}
