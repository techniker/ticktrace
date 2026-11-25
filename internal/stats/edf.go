package stats

import (
	"errors"
	"fmt"
	"math"
)

// Equivalent degrees of freedom after C.A. Greenhall and W.J. Riley,
// "Uncertainty of Stability Variances Based on Finite Differences", Proc.
// 35th PTTI Meeting (2003), pp. 267-279 (NASA NTRS 20050061319). Section,
// equation and table numbers below refer to that paper.
//
// Two deliberate differences from allantools 2024.6 (allantools/ci.py), both
// following the paper: the J > J_max branches test r >= d+1 (allantools:
// r > d+1), and Case 4 with K <= d is implemented (allantools raises).

// jMax is the suggested J_max of §3.3.
const jMax = 100

// sw is s_w(t, alpha), eq. (7). The logarithmic entries are 0 at t = 0.
func sw(t float64, alpha int) float64 {
	switch alpha {
	case 2:
		return -math.Abs(t)
	case 1:
		if t == 0 {
			return 0
		}
		return t * t * math.Log(math.Abs(t))
	case 0:
		return math.Abs(t * t * t)
	case -1:
		if t == 0 {
			return 0
		}
		return -t * t * t * t * math.Log(math.Abs(t))
	case -2:
		return -math.Abs(t * t * t * t * t)
	case -3:
		if t == 0 {
			return 0
		}
		return t * t * t * t * t * t * math.Log(math.Abs(t))
	case -4:
		return math.Abs(t * t * t * t * t * t * t)
	}
	panic(fmt.Sprintf("stats: s_w undefined for alpha %d", alpha))
}

// sx is s_x(t, F, alpha), eq. (8). F = +Inf selects the limit
// s_x(t, inf, alpha) = s_w(t, alpha+2), defined for alpha <= 0.
func sx(t, F float64, alpha int) float64 {
	if math.IsInf(F, 1) {
		return sw(t, alpha+2)
	}
	return F * F * (2*sw(t, alpha) - sw(t-1/F, alpha) - sw(t+1/F, alpha))
}

// sz is s_z(t, F, alpha, d) = (Delta_1 Delta_-1)^d s_x, eq. (9).
func sz(t, F float64, alpha, d int) float64 {
	switch d {
	case 1:
		return 2*sx(t, F, alpha) - sx(t-1, F, alpha) - sx(t+1, F, alpha)
	case 2:
		return 6*sx(t, F, alpha) - 4*sx(t-1, F, alpha) - 4*sx(t+1, F, alpha) +
			sx(t-2, F, alpha) + sx(t+2, F, alpha)
	case 3:
		return 20*sx(t, F, alpha) - 15*sx(t-1, F, alpha) - 15*sx(t+1, F, alpha) +
			6*sx(t-2, F, alpha) + 6*sx(t+2, F, alpha) -
			sx(t-3, F, alpha) - sx(t+3, F, alpha)
	}
	panic(fmt.Sprintf("stats: s_z undefined for d %d", d))
}

// basicSum is BasicSum(J, M, S, F, alpha, d), eq. (10):
// s_z^2(0) + (1 - J/M) s_z^2(J/S) + 2 sum_{j=1}^{J-1} (1 - j/M) s_z^2(j/S).
func basicSum(J int, M, S, F float64, alpha, d int) float64 {
	sq := func(t float64) float64 { v := sz(t, F, alpha, d); return v * v }
	sum := sq(0) + (1-float64(J)/M)*sq(float64(J)/S)
	for j := 1; j < J; j++ {
		sum += 2 * (1 - float64(j)/M) * sq(float64(j)/S)
	}
	return sum
}

// invEDFBasic is BasicSum(J, M, S, F, alpha, d) / (s_z^2(0, F, alpha, d) M),
// the form of eq. (13).
func invEDFBasic(J int, M, S, F float64, alpha, d int) float64 {
	z0 := sz(0, F, alpha, d)
	return basicSum(J, M, S, F, alpha, d) / (z0 * z0 * M)
}

// Tables 1-3 of §3.7. Table 1 is indexed [2-alpha][d-1] (alpha 2 ... -4);
// Table 2 is indexed [1-alpha][d-1] (alpha 1 ... -4). NaN marks "–"
// (combinations excluded by alpha + 2d > 1).
var (
	nan = math.NaN()

	// Table 1: modified variances, (a0, a1).
	greenhallTable1 = [7][3][2]float64{
		{{2.0 / 3, 1.0 / 3}, {7.0 / 9, 1.0 / 2}, {22.0 / 25, 2.0 / 3}},
		{{0.840, 0.345}, {0.997, 0.616}, {1.141, 0.843}},
		{{1.079, 0.368}, {1.033, 0.607}, {1.184, 0.848}},
		{{nan, nan}, {1.048, 0.534}, {1.180, 0.816}},
		{{nan, nan}, {1.302, 0.535}, {1.175, 0.777}},
		{{nan, nan}, {nan, nan}, {1.194, 0.703}},
		{{nan, nan}, {nan, nan}, {1.489, 0.702}},
	}
	// Table 2: unmodified variances, (a0, a1). The paper's alpha = 2 row
	// (3/2, 1/2; 35/18, 1; 231/100, 3/2) is omitted: Case 4 computes white
	// PM exactly, with a0 = C(4d,2d)/C(2d,d)^2 and a1 = d/2, which are the
	// same numbers.
	greenhallTable2 = [6][3][2]float64{
		{{78.6, 25.2}, {790, 410}, {9950, 6520}},
		{{2.0 / 3, 1.0 / 6}, {2.0 / 3, 1.0 / 3}, {7.0 / 9, 1.0 / 2}},
		{{nan, nan}, {0.852, 0.375}, {0.997, 0.617}},
		{{nan, nan}, {1.079, 0.368}, {1.033, 0.607}},
		{{nan, nan}, {nan, nan}, {1.053, 0.553}},
		{{nan, nan}, {nan, nan}, {1.302, 0.535}},
	}
	// Table 3: alpha = 1, unmodified variances, (b0, b1).
	greenhallTable3 = [3][2]float64{{6, 4}, {15.23, 12}, {47.8, 40}}
)

// binom returns the binomial coefficient C(n, k) for small n.
func binom(n, k int) float64 {
	if k < 0 || k > n {
		return 0
	}
	c := 1.0
	for i := 1; i <= k; i++ {
		c = c * float64(n-k+i) / float64(i)
	}
	return c
}

// ErrInsufficientData is returned when N < L (§3.4: not enough data).
var ErrInsufficientData = errors.New("stats: not enough phase samples for this averaging factor (N < L)")

// EDF returns Greenhall's equivalent degrees of freedom (full version, §3.6)
// for a variance with power-law exponent alpha (2 white PM ... -4 random-run
// FM), difference order d (1, 2 Allan, 3 Hadamard), averaging factor m,
// filter factor F (1 modified, m unmodified), stride factor S (1
// non-overlapped, m overlapped) and n phase samples.
//
// OADEV uses d = 2, F = m, S = m. MDEV uses d = 2, F = 1, S = m; TDEV takes
// the MDEV value.
func EDF(alpha, d, m, F, S, n int) (float64, error) {
	// §3.1 inputs and restriction.
	switch {
	case alpha < -4 || alpha > 2:
		return 0, fmt.Errorf("stats: alpha %d outside [-4, 2]", alpha)
	case d < 1 || d > 3:
		return 0, fmt.Errorf("stats: d %d outside [1, 3]", d)
	case alpha+2*d <= 1:
		return 0, fmt.Errorf("stats: alpha + 2d = %d, Greenhall requires > 1", alpha+2*d)
	case m < 1:
		return 0, fmt.Errorf("stats: m %d < 1", m)
	case F != 1 && F != m:
		return 0, fmt.Errorf("stats: F %d must be 1 or m", F)
	case S != 1 && S != m:
		return 0, fmt.Errorf("stats: S %d must be 1 or m", S)
	}

	// §3.4 initial steps. L = m/F + m d is an integer because F is 1 or m.
	L := m/F + m*d
	if n < L {
		return 0, ErrInsufficientData
	}
	M := 1 + S*(n-L)/m   // eq. (11), floor of a non-negative quotient
	J := min(M, (d+1)*S) // eq. (12)
	Mf, Sf := float64(M), float64(S)
	r := Mf / Sf
	col := d - 1

	table := func(a [2]float64) (float64, float64, error) {
		if math.IsNaN(a[0]) {
			return 0, 0, fmt.Errorf("stats: no Greenhall table entry for alpha %d, d %d", alpha, d)
		}
		return a[0], a[1], nil
	}

	var inv float64
	switch {
	case F == 1:
		// §3.6 Case 1: modified variances (F = 1), all alpha. It also covers
		// unmodified variances with F = m = 1.
		switch {
		case J <= jMax:
			inv = invEDFBasic(J, Mf, Sf, 1, alpha, d)
		case r >= float64(d+1):
			a0, a1, err := table(greenhallTable1[2-alpha][col])
			if err != nil {
				return 0, err
			}
			inv = (1 / r) * (a0 - a1/r)
		default:
			mp := jMax / r
			inv = invEDFBasic(jMax, jMax, mp, 1, alpha, d)
		}

	case alpha <= 0:
		// §3.6 Case 2: unmodified variances (F = m), alpha <= 0.
		switch {
		case J <= jMax:
			mp := float64(m)
			if m*(d+1) > jMax {
				mp = math.Inf(1)
			}
			inv = invEDFBasic(J, Mf, Sf, mp, alpha, d)
		case r >= float64(d+1):
			a0, a1, err := table(greenhallTable2[1-alpha][col])
			if err != nil {
				return 0, err
			}
			inv = (1 / r) * (a0 - a1/r)
		default:
			mp := jMax / r
			inv = invEDFBasic(jMax, jMax, mp, math.Inf(1), alpha, d)
		}

	case alpha == 1:
		// §3.6 Case 3: unmodified variances (F = m), alpha = 1 (flicker PM).
		// The paper notes m should stay below about 1e6 to avoid roundoff in
		// the J <= J_max branch.
		b0, b1 := greenhallTable3[col][0], greenhallTable3[col][1]
		bm := b0 + b1*math.Log(float64(m))
		switch {
		case J <= jMax:
			inv = invEDFBasic(J, Mf, Sf, float64(m), 1, d)
		case r >= float64(d+1):
			a0, a1, err := table(greenhallTable2[1-alpha][col])
			if err != nil {
				return 0, err
			}
			inv = (a0 - a1/r) / (bm * bm * r)
		default:
			mp := jMax / r
			inv = basicSum(jMax, jMax, mp, mp, 1, d) / (bm * bm * jMax)
		}

	default:
		// §3.6 Case 4: unmodified variances (F = m), alpha = 2 (white PM),
		// exact. K = ceil(r).
		K := int(math.Ceil(r))
		c := binom(2*d, d)
		if K <= d {
			// 1/edf = (1/M)[1 + (2/C(2d,d)^2) sum_{k=1}^{K-1} (1 - k/r) C(2d,d-k)^2]
			var s float64
			for k := 1; k <= K-1; k++ {
				b := binom(2*d, d-k)
				s += (1 - float64(k)/r) * b * b
			}
			inv = (1 / Mf) * (1 + 2/(c*c)*s)
		} else {
			// 1/edf = (1/M)(a0 - a1/r), a0 = C(4d,2d)/C(2d,d)^2, a1 = d/2.
			a0 := binom(4*d, 2*d) / (c * c)
			a1 := float64(d) / 2
			inv = (1 / Mf) * (a0 - a1/r)
		}
	}
	return 1 / inv, nil
}
