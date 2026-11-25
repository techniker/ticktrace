// Package stats implements gap-resistant time and frequency stability
// estimators on phase data (NIST SP 1065).
//
// Gap rule: a term (one second difference for OADEV, one inner m-sum for MDEV
// and TDEV, one window for MTIE) is skipped when any phase sample it touches
// is NaN. Each estimator divides by its count of valid terms.
package stats

import "math"

// minTerms is the smallest valid-term count at which a point is reported.
const minTerms = 10

// Point is one estimator value at tau = M*tau0.
type Point struct {
	M     int
	TauS  float64
	Dev   float64
	Terms int
}

// Compute evaluates kind on phase x (seconds, NaN = gap, grid spacing tau0S
// seconds) at the octave averaging factors of Taus. Points with fewer than 10
// valid terms are omitted. tau0S must be finite and greater than zero; for any
// other value (zero, negative, NaN, Inf) no points are returned.
func Compute(kind Kind, x []float64, tau0S float64) []Point {
	return compute(kind, x, tau0S, true)
}

func compute(kind Kind, x []float64, tau0S float64, suppress bool) []Point {
	if !(tau0S > 0) || math.IsInf(tau0S, 0) {
		return nil
	}
	var out []Point
	for _, m := range Taus(len(x), kind) {
		var dev float64
		var terms int
		tau := float64(m) * tau0S
		switch kind {
		case OADEV:
			dev, terms = oadev(x, m, tau)
		case MDEV:
			dev, terms = mdev(x, m, tau)
		case TDEV:
			dev, terms = mdev(x, m, tau)
			dev = tau * dev / math.Sqrt(3)
		case MTIE:
			dev, terms = mtie(x, m)
		}
		if terms == 0 || (suppress && terms < minTerms) {
			continue
		}
		out = append(out, Point{M: m, TauS: tau, Dev: dev, Terms: terms})
	}
	return out
}

// oadev is SP 1065 eq. 11 with the skip rule.
func oadev(x []float64, m int, tau float64) (float64, int) {
	var sum float64
	n := 0
	for i := 0; i+2*m < len(x); i++ {
		a, b, c := x[i], x[i+m], x[i+2*m]
		if math.IsNaN(a) || math.IsNaN(b) || math.IsNaN(c) {
			continue
		}
		d := c - 2*b + a
		sum += d * d
		n++
	}
	if n == 0 {
		return 0, 0
	}
	return math.Sqrt(sum/(2*float64(n))) / tau, n
}

// mdev is SP 1065 eq. 14 (denominator 2 m^2 tau^2 n) with the skip rule. The
// outer term j touches x[j .. j+3m-1], which is exactly the union of the
// samples of the second differences d[j .. j+m-1], so the term is valid iff
// none of those m differences is invalid.
//
// The inner sum S_j = d[j] + ... + d[j+m-1] is a sliding window: O(N) per tau.
// Invalid differences enter the sum as 0 and are counted separately, so the
// skip rule stays exact. S is recomputed from scratch every m steps, which
// bounds the accumulated rounding to at most m add/subtract updates.
func mdev(x []float64, m int, tau float64) (float64, int) {
	N := len(x)
	if N < 3*m {
		return 0, 0
	}
	// d[i] = x[i+2m] - 2x[i+m] + x[i], 0 where a sample is missing.
	d := make([]float64, N-2*m)
	invalid := make([]bool, len(d))
	for i := range d {
		v := x[i+2*m] - 2*x[i+m] + x[i]
		if math.IsNaN(v) {
			invalid[i] = true
			continue
		}
		d[i] = v
	}
	var sum, s float64
	bad, n := 0, 0
	for j := 0; j+3*m <= N; j++ {
		if j%m == 0 {
			// Exact restart of the window j .. j+m-1.
			s, bad = 0, 0
			for i := j; i < j+m; i++ {
				s += d[i]
				if invalid[i] {
					bad++
				}
			}
		} else {
			// Slide: d[j-1] leaves, d[j+m-1] enters.
			s += d[j+m-1] - d[j-1]
			if invalid[j-1] {
				bad--
			}
			if invalid[j+m-1] {
				bad++
			}
		}
		if bad != 0 {
			continue
		}
		sum += s * s
		n++
	}
	if n == 0 {
		return 0, 0
	}
	fm := float64(m)
	return math.Sqrt(sum/(2*fm*fm*float64(n))) / tau, n
}

// mtie is SP 1065 eq. 35: the maximum over windows of n+1 samples (inclusive)
// of max-min, computed with monotone deques in O(N). Windows containing a NaN
// are skipped. The result is in the unit of x and independent of tau0.
func mtie(x []float64, n int) (float64, int) {
	N := len(x)
	maxQ := make([]int, 0, n+1) // indices, values decreasing
	minQ := make([]int, 0, n+1) // indices, values increasing
	validFrom := 0              // first index after the latest NaN
	best := math.Inf(-1)
	count := 0
	for e := 0; e < N; e++ {
		v := x[e]
		if math.IsNaN(v) {
			maxQ, minQ = maxQ[:0], minQ[:0]
			validFrom = e + 1
			continue
		}
		for len(maxQ) > 0 && x[maxQ[len(maxQ)-1]] <= v {
			maxQ = maxQ[:len(maxQ)-1]
		}
		maxQ = append(maxQ, e)
		for len(minQ) > 0 && x[minQ[len(minQ)-1]] >= v {
			minQ = minQ[:len(minQ)-1]
		}
		minQ = append(minQ, e)
		if e-n < validFrom {
			continue // window [e-n, e] is incomplete or touches a NaN
		}
		for maxQ[0] < e-n {
			maxQ = maxQ[1:]
		}
		for minQ[0] < e-n {
			minQ = minQ[1:]
		}
		if t := x[maxQ[0]] - x[minQ[0]]; t > best {
			best = t
		}
		count++
	}
	if count == 0 {
		return 0, 0
	}
	return best, count
}
