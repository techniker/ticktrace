package stats

import "math"

// Power-law noise identification by the lag-1 autocorrelation: W.J. Riley and
// C.A. Greenhall, "Power Law Noise Identification Using the Lag 1
// Autocorrelation", Proc. 18th EFTF (2004); NIST SP 1065 §5.5.4-5.5.6 and
// Fig. 21, pp. 45-47.
//
// Preprocessing matches allantools 2024.6 autocorr_noise_id for phase data:
// the phase is decimated by m (x[0], x[m], x[2m], ...), never averaged, and
// a least-squares quadratic (phase offset, frequency offset, drift) is
// removed (SP 1065 p. 47: remove deterministic components first).
//
// Gapped data (a TickTrace choice, not from the sources): the
// quadratic is fitted to the present samples, the mean is taken over present
// samples, the r1 numerator runs over consecutive pairs where both samples are
// present, and a difference involving a gap is itself a gap. Results on
// gapped data are approximate; the CI carries that flag.

const (
	// minNoiseIDPoints is the shortest decimated series for which SP 1065
	// p. 47 reports acceptable results (N >= 32). allantools accepts 30.
	minNoiseIDPoints = 32
	// noiseIDDMax is d_max for Allan-type (two-sample) variances.
	noiseIDDMax = 2
)

type noiseResult struct {
	alpha  int     // raw alpha = -round(2 delta) - 2d + 2, unclamped
	d      int     // differences taken
	delta  float64 // r1/(1+r1) at the stopping d
	points int     // decimated length, gaps included
	ok     bool
}

// NoiseAlpha identifies the power-law exponent alpha (2 white PM, 1 flicker
// PM, 0 white FM, -1 flicker FM, -2 random-walk FM, ...) of phase x at
// averaging factor m. The value is raw: it is not clamped to Greenhall's
// valid range (CI does that). ok is false when fewer than 32 present samples
// remain after decimation, or when r1 is undefined (for example a residual
// that is identically zero).
func NoiseAlpha(x []float64, m int) (alpha int, ok bool) {
	r := noiseID(x, m)
	return r.alpha, r.ok
}

func noiseID(x []float64, m int) noiseResult {
	if m < 1 {
		return noiseResult{}
	}
	n := (len(x) + m - 1) / m
	res := noiseResult{points: n}
	z := make([]float64, n)
	present := 0
	for i := range z {
		z[i] = x[i*m]
		if !math.IsNaN(z[i]) {
			present++
		}
	}
	if present < minNoiseIDPoints || !detrendQuadratic(z) {
		return res
	}
	for d := 0; ; d++ {
		r1, ok := lag1(z)
		if !ok {
			return res
		}
		delta := r1 / (1 + r1)
		if math.IsNaN(delta) || math.IsInf(delta, 0) {
			return res
		}
		// SP 1065 Fig. 21: stop when delta < 0.25 or d >= d_max; then
		// p = -round(2 delta) - 2d and alpha = p + 2 for phase data.
		// Rounding is half to even, as numpy.round in allantools.
		if delta < 0.25 || d >= noiseIDDMax {
			res.alpha = -int(math.RoundToEven(2*delta)) - 2*d + 2
			res.d, res.delta, res.ok = d, delta, true
			return res
		}
		for i := 0; i < len(z)-1; i++ {
			z[i] = z[i+1] - z[i] // NaN if either sample is a gap
		}
		z = z[:len(z)-1]
	}
}

// lag1 is r1 = sum (z_i - mean)(z_{i+1} - mean) / sum (z_i - mean)^2 over the
// present samples (Riley & Greenhall 2004 eq. 2).
func lag1(z []float64) (float64, bool) {
	var sum float64
	cnt := 0
	for _, v := range z {
		if !math.IsNaN(v) {
			sum += v
			cnt++
		}
	}
	if cnt < 2 {
		return 0, false
	}
	mu := sum / float64(cnt)
	var a, b float64
	pairs := 0
	for i, v := range z {
		if math.IsNaN(v) {
			continue
		}
		b += (v - mu) * (v - mu)
		if i+1 < len(z) && !math.IsNaN(z[i+1]) {
			a += (v - mu) * (z[i+1] - mu)
			pairs++
		}
	}
	if pairs == 0 || !(b > 0) || math.IsInf(b, 0) {
		return 0, false
	}
	return a / b, true
}

// detrendQuadratic subtracts the least-squares quadratic in the sample index
// from the present samples of z, in place. The fit uses a centred and scaled
// abscissa and Householder QR, so it stays well conditioned for long series.
func detrendQuadratic(z []float64) bool {
	var idx []int
	for i, v := range z {
		if !math.IsNaN(v) {
			idx = append(idx, i)
		}
	}
	n := len(idx)
	if n < 3 {
		return false
	}
	c := float64(idx[0]+idx[n-1]) / 2
	h := float64(idx[n-1]-idx[0]) / 2
	if h == 0 {
		return false
	}
	// Columns 1, s, s^2 and the right-hand side.
	a := make([][4]float64, n)
	for k, i := range idx {
		s := (float64(i) - c) / h
		a[k] = [4]float64{1, s, s * s, z[i]}
	}
	// Householder QR on the 3 columns, applied to the right-hand side too.
	for j := 0; j < 3; j++ {
		var norm float64
		for k := j; k < n; k++ {
			norm = math.Hypot(norm, a[k][j])
		}
		if norm == 0 {
			return false
		}
		if a[j][j] > 0 {
			norm = -norm
		}
		// v = a[j:, j] - norm e1, stored in place; beta = -1/(norm v1).
		a[j][j] -= norm
		v1 := a[j][j]
		for col := j + 1; col < 4; col++ {
			var dot float64
			for k := j; k < n; k++ {
				dot += a[k][j] * a[k][col]
			}
			f := dot / (norm * v1)
			for k := j; k < n; k++ {
				a[k][col] += f * a[k][j]
			}
		}
		a[j][j] = norm // R diagonal
	}
	// Back substitution R b = (Q^T y)[0:3].
	var b [3]float64
	for j := 2; j >= 0; j-- {
		s := a[j][3]
		for col := j + 1; col < 3; col++ {
			s -= a[j][col] * b[col]
		}
		b[j] = s / a[j][j]
	}
	for _, i := range idx {
		s := (float64(i) - c) / h
		z[i] -= b[0] + s*(b[1]+s*b[2])
	}
	return true
}

// AlphaEstimate is the noise type used for the CI at one averaging factor.
type AlphaEstimate struct {
	M      int
	Alpha  int  // raw alpha (unclamped)
	Reused bool // taken from the previous averaging factor
	OK     bool // false: no alpha available, so no CI for this point
}

// NoiseAlphas identifies alpha at each averaging factor in ms (ascending).
// Where identification fails (fewer than 32 decimated points, or r1
// undefined), the alpha of the previous averaging factor is reused, as SP
// 1065 p. 38 does for the last averaging factor, and flagged. When there is
// no previous alpha, the estimate is not OK and the point gets no CI.
func NoiseAlphas(x []float64, ms []int) []AlphaEstimate {
	out := make([]AlphaEstimate, len(ms))
	prev, have := 0, false
	for i, m := range ms {
		out[i].M = m
		if a, ok := NoiseAlpha(x, m); ok {
			out[i].Alpha, out[i].OK = a, true
			prev, have = a, true
		} else if have {
			out[i].Alpha, out[i].OK, out[i].Reused = prev, true, true
		}
	}
	return out
}
