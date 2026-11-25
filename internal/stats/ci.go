package stats

import (
	"fmt"
	"math"

	"gonum.org/v1/gonum/stat/distuv"
)

// CILevel is the confidence level of every interval, erf(1/sqrt 2) = 68.27 %
// (one sigma), as the correctly rounded float64 (allantools ONE_SIGMA_CI).
// Go's math.Erf(1/math.Sqrt2) is one ulp above it.
const CILevel = 0.6826894921370859

// ciLevel is CILevel as a variable, so that the tails below are evaluated in
// float64 arithmetic (as allantools does) rather than exactly.
var ciLevel float64 = CILevel

// Tail probabilities of the interval (SP 1065 eq. 45): ciQLo =
// (1 - erf(1/sqrt 2))/2 and ciQHi = 1 - ciQLo.
var (
	ciQLo = (1 - ciLevel) / 2
	ciQHi = 1 - ciQLo
)

// ChiSquareQuantile returns the q-quantile of the chi-squared distribution
// with nu (not necessarily integer) degrees of freedom.
func ChiSquareQuantile(q, nu float64) float64 {
	return distuv.ChiSquared{K: nu}.Quantile(q)
}

// Interval is a 68.27 % confidence interval for a deviation.
type Interval struct {
	Lo, Hi float64 // bounds, in the unit of the deviation
	EDF    float64 // Greenhall equivalent degrees of freedom
	// Alpha is the power-law exponent used for the EDF, after clamping.
	Alpha int
	// AlphaRaw is the identified (or reused) exponent before clamping: the
	// measured noise type, for display. It equals Alpha unless AlphaClamped.
	AlphaRaw int
	// AlphaReused: alpha was taken from the previous averaging factor
	// (SP 1065 p. 38) because identification failed at this one: fewer than
	// 32 decimated points, or the lag-1 autocorrelation r1 (or delta =
	// r1/(1+r1)) was undefined, for example an identically zero residual.
	AlphaReused bool
	// AlphaClamped: the identified alpha lay outside [-2, 2] and was clamped,
	// because Greenhall's algorithm with d = 2 requires alpha + 2d > 1 and
	// alpha <= 2 is the white-PM end of the power-law model.
	AlphaClamped bool
	// Approximate: the series has gaps. Greenhall's N is defined for
	// gap-free data; N is then the count of present samples.
	Approximate bool
}

// bounds is SP 1065 eq. 45 for a deviation:
// lo = dev sqrt(edf / chi2(1-p, edf)), hi = dev sqrt(edf / chi2(p, edf)).
func bounds(dev, edf float64) (lo, hi float64) {
	lo = dev * math.Sqrt(edf/ChiSquareQuantile(ciQHi, edf))
	hi = dev * math.Sqrt(edf/ChiSquareQuantile(ciQLo, edf))
	return lo, hi
}

// CI returns the 68.27 % interval of deviation dev of the given kind at
// averaging factor m, for noise exponent alpha and nPhase phase samples
// (gapped: the count of present samples, and the interval is flagged
// approximate). alpha is clamped to [-2, 2] and the clamp is flagged. OADEV
// uses d = 2, F = m, S = m; MDEV and TDEV use d = 2, F = 1, S = m (TDEV
// takes the MDEV EDF). MTIE has no interval.
func CI(kind Kind, dev float64, alpha, m, nPhase int, gapped bool) (Interval, error) {
	var F int
	switch kind {
	case OADEV:
		F = m
	case MDEV, TDEV:
		F = 1
	default:
		return Interval{}, fmt.Errorf("stats: no confidence interval for estimator %d", kind)
	}
	if !(dev >= 0) || math.IsInf(dev, 0) {
		return Interval{}, fmt.Errorf("stats: deviation %v is not finite and non-negative", dev)
	}
	iv := Interval{Alpha: min(max(alpha, -2), 2), AlphaRaw: alpha, Approximate: gapped}
	iv.AlphaClamped = iv.Alpha != alpha
	edf, err := EDF(iv.Alpha, 2, m, F, m, nPhase)
	if err != nil {
		return Interval{}, err
	}
	iv.EDF = edf
	iv.Lo, iv.Hi = bounds(dev, edf)
	return iv, nil
}

// Intervals returns the interval for each point computed by Compute(kind, x,
// tau0): alpha comes from NoiseAlphas on x, N is the number of present
// samples and the interval is approximate when x has gaps. An entry is nil
// when no interval exists: no alpha (fewer than 32 decimated points and no
// previous averaging factor to reuse) or too few present samples for
// Greenhall's L. MTIE has no intervals (nil slice).
func Intervals(kind Kind, x []float64, pts []Point) []*Interval {
	if kind != OADEV && kind != MDEV && kind != TDEV {
		return nil
	}
	present := 0
	for _, v := range x {
		if !math.IsNaN(v) {
			present++
		}
	}
	gapped := present < len(x)
	ms := make([]int, len(pts))
	for i, p := range pts {
		ms[i] = p.M
	}
	est := NoiseAlphas(x, ms)
	out := make([]*Interval, len(pts))
	for i, p := range pts {
		if !est[i].OK {
			continue
		}
		iv, err := CI(kind, p.Dev, est[i].Alpha, p.M, present, gapped)
		if err != nil {
			continue
		}
		iv.AlphaReused = est[i].Reused
		out[i] = &iv
	}
	return out
}
