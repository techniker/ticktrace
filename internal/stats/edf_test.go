package stats

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

type edfExampleRow struct {
	M                 int      `json:"m"`
	N                 int      `json:"N"`
	Alpha             int      `json:"alpha"`
	Published         string   `json:"published"`
	Allantools        float64  `json:"allantools"`
	IndependentCase21 *float64 `json:"independent_case21"`
	KnownDiscrepancy  bool     `json:"known_discrepancy"`
}

type edfOldRow struct {
	M         int     `json:"m"`
	N         int     `json:"N"`
	Alpha     int     `json:"alpha"`
	Published string  `json:"published"`
	MPrimeInf float64 `json:"independent_case21_mprime_inf"`
}

type edfEntry struct {
	Estimator      string  `json:"estimator"`
	Alpha          int     `json:"alpha"`
	D              int     `json:"d"`
	M              int     `json:"m"`
	N              int     `json:"N"`
	Overlapping    bool    `json:"overlapping"`
	Modified       bool    `json:"modified"`
	ExpectedDigits string  `json:"expected_digits"`
	EDF            float64 `json:"edf"`
	Reason         string  `json:"reason"`
}

type edfGolden struct {
	Example   []edfExampleRow `json:"greenhall_2003_example"`
	OldEDF    []edfOldRow     `json:"greenhall_2003_old_edf"`
	SP1065M10 []edfEntry      `json:"sp1065_1000pt_m10"`
	Entries   []edfEntry      `json:"entries"`
	Skipped   []edfEntry      `json:"skipped"`
}

func loadJSON(t *testing.T, name string, v any) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "golden", name))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatal(err)
	}
}

// fs returns Greenhall's filter and stride factors for a golden entry
// (allantools: F = 1 if modified else m; S = m if overlapping else 1).
func (e edfEntry) fs() (F, S int) {
	F, S = e.M, 1
	if e.Modified {
		F = 1
	}
	if e.Overlapping {
		S = e.M
	}
	return F, S
}

// decimals returns the number of digits after the decimal point in a
// printed value.
func decimals(s string) int {
	if i := strings.IndexByte(s, '.'); i >= 0 {
		return len(s) - i - 1
	}
	return 0
}

// TestEDFGreenhallPublishedTable checks Greenhall & Riley, PTTI 2003, §4,
// p. 274: overlapped Allan variance, white FM (alpha = 0), N = 1025, at the
// printed digits.
func TestEDFGreenhallPublishedTable(t *testing.T) {
	want := []struct {
		m   int
		pub string
	}{{1, "801"}, {2, "554"}, {4, "314"}, {8, "170.0"}, {16, "88.5"},
		{32, "44.4"}, {64, "21.8"}, {128, "9.83"}, {256, "4.00"}, {512, "1"}}
	for _, w := range want {
		v, err := EDF(0, 2, w.m, w.m, w.m, 1025)
		if err != nil {
			t.Fatalf("m=%d: %v", w.m, err)
		}
		dec := decimals(w.pub)
		got := strconv.FormatFloat(v, 'f', dec, 64)
		if w.m == 4 {
			// Greenhall & Riley, PTTI 2003, §4, p. 274 prints 314. The paper's
			// own algorithm (eq. 7-13, case 2 with J <= J_max) gives 313.47, as
			// do allantools 2024.6 and the independent transcription in
			// tools/stats-oracle. Tolerance for this point only: one unit in the
			// last printed digit.
			pub, _ := strconv.ParseFloat(w.pub, 64)
			if math.Abs(math.Round(v)-pub) > 1 {
				t.Errorf("m=4: got %.6f, want 314 +/- 1", v)
			}
			if got == w.pub {
				t.Errorf("m=4: %s now rounds to the printed value; remove the exception", got)
			}
			continue
		}
		if got != w.pub {
			t.Errorf("m=%d: got %s (%.10g), published %s", w.m, got, v, w.pub)
		}
	}
}

var edfMaxErr = map[string]float64{}

func TestEDFGolden(t *testing.T) {
	var g edfGolden
	loadJSON(t, "edf_greenhall.json", &g)
	check := func(set string, e edfEntry) {
		t.Helper()
		F, S := e.fs()
		v, err := EDF(e.Alpha, e.D, e.M, F, S, e.N)
		if err != nil {
			t.Errorf("%s %+v: %v", set, e, err)
			return
		}
		r := relErr(v, e.EDF)
		if r > edfMaxErr[set] {
			edfMaxErr[set] = r
		}
		if r > 1e-9 {
			t.Errorf("%s %s alpha=%d m=%d N=%d: got %.17g want %.17g (rel %.2e)",
				set, e.Estimator, e.Alpha, e.M, e.N, v, e.EDF, r)
		}
	}
	if len(g.Entries) == 0 || len(g.SP1065M10) != 2 || len(g.Example) != 10 {
		t.Fatalf("golden file incomplete: %d entries, %d m10, %d example", len(g.Entries), len(g.SP1065M10), len(g.Example))
	}
	for _, e := range g.Entries {
		check("entries", e)
	}
	for _, e := range g.SP1065M10 {
		check("sp1065_1000pt_m10", e)
		F, S := e.fs()
		v, _ := EDF(e.Alpha, e.D, e.M, F, S, e.N)
		if got := strconv.FormatFloat(v, 'f', decimals(e.ExpectedDigits), 64); got != e.ExpectedDigits {
			t.Errorf("1000-point %s m=10: %s, want %s", e.Estimator, got, e.ExpectedDigits)
		}
	}
	for _, r := range g.Example {
		check("greenhall_2003_example", edfEntry{Estimator: "oadev", Alpha: r.Alpha, D: 2, M: r.M, N: r.N,
			Overlapping: true, EDF: r.Allantools})
	}
	// Skipped by allantools: OADEV, white PM, Case 4 with K <= d (§3.6). All
	// three have M = 1 (N = L), so K = 1, the sum is empty and edf = M = 1.
	if len(g.Skipped) != 3 {
		t.Fatalf("skipped: %d entries, want 3", len(g.Skipped))
	}
	for _, e := range g.Skipped {
		F, S := e.fs()
		v, err := EDF(e.Alpha, e.D, e.M, F, S, e.N)
		if err != nil || v != 1 {
			t.Errorf("skipped %+v: got %v, %v; want 1", e, v, err)
		}
	}
	// The paper's "old edf" row (§4): case 2 with m' = infinity, M and J from
	// the actual F = m. This pins the reading of the case 2 formula.
	for _, r := range g.OldEDF {
		S, L := r.M, 1+2*r.M
		M := 1 + S*(r.N-L)/r.M
		J := min(M, 3*S)
		v := 1 / invEDFBasic(J, float64(M), float64(S), math.Inf(1), r.Alpha, 2)
		if e := relErr(v, r.MPrimeInf); e > 1e-9 {
			t.Errorf("old edf m=%d: got %.17g want %.17g", r.M, v, r.MPrimeInf)
		}
		if got := strconv.FormatFloat(v, 'f', decimals(r.Published), 64); got != r.Published {
			t.Errorf("old edf m=%d: %s, published %s", r.M, got, r.Published)
		}
	}
	if testing.Verbose() {
		for k, v := range edfMaxErr {
			t.Logf("maxrel edf %s %.3e", k, v)
		}
	}
}

// TestEDFCase4KLeD checks Greenhall & Riley §3.6 Case 4 (unmodified variance,
// alpha = 2) with K = ceil(r) <= d, which allantools 2024.6 does not
// implement:
//
//	1/edf = (1/M) [1 + (2/C(2d,d)^2) sum_{k=1}^{K-1} (1 - k/r) C(2d,d-k)^2]
func TestEDFCase4KLeD(t *testing.T) {
	cases := []struct {
		name    string
		d, m, n int
		want    float64
		note    string
	}{
		// Expected values are exact rationals computed independently with
		// Python fractions in the stats-oracle image
		// (ticktrace-stats-oracle:allantools-2024.6, linux/amd64):
		//   d=2 m=2 N=7  M=3 r=3/2 K=2 edf=81/35
		//   d=2 m=4 N=14 M=6 r=3/2 K=2 edf=162/35
		//   d=2 m=2 N=8  M=4 r=2   K=2 edf=36/13
		//   d=3 m=2 N=11 M=5 r=5/2 K=3 edf=5000/1711
		//   d=1 m=4 N=5  M=1 r=1/4 K=1 edf=1
		// By hand, d = 2, m = 2, N = 7: C(4,2) = 6, C(4,1) = 4, L = 1 + 2m = 5,
		// M = 1 + floor(2*(7-5)/2) = 3, r = 1.5, K = 2,
		// 1/edf = (1/3)[1 + (2/36)(1 - 1/1.5)*16] = (1/3)(35/27).
		{"d2 m2 N7", 2, 2, 7, 81.0 / 35, "M=3 r=1.5"},
		{"d2 m4 N14", 2, 4, 14, 162.0 / 35, "M=6 r=1.5"},
		{"d2 m2 N8", 2, 2, 8, 36.0 / 13, "M=4 r=2 (K = d)"},
		{"d3 m2 N11", 3, 2, 11, 5000.0 / 1711, "M=5 r=2.5 (K = d)"},
		{"d1 m4 N5", 1, 4, 5, 1, "M=1 r=0.25"},
	}
	for _, c := range cases {
		v, err := EDF(2, c.d, c.m, c.m, c.m, c.n)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if e := relErr(v, c.want); e > 1e-12 {
			t.Errorf("%s (%s): got %.17g want %.17g (rel %.2e)", c.name, c.note, v, c.want, e)
		}
	}
}

// TestEDFBranchAtRBoundary checks that r = d+1 takes the table branch, as in
// Greenhall & Riley §3.6 (r >= d+1). allantools tests r > d+1 instead.
func TestEDFBranchAtRBoundary(t *testing.T) {
	// MDEV (F = 1, S = m), m = 64, N = 383: L = 3m = 192, M = 1 + 383 - 192 =
	// 192 = 3m, r = 3, J = min(192, 192) > J_max. Case 1, Table 1 (alpha 0, d 2).
	v, err := EDF(0, 2, 64, 1, 64, 383)
	if err != nil {
		t.Fatal(err)
	}
	if want := 1 / ((1.0 / 3) * (1.033 - 0.607/3)); relErr(v, want) > 1e-12 {
		t.Errorf("case 1 boundary: got %.17g want %.17g", v, want)
	}
	// OADEV (F = S = m), m = 64, N = 320: L = 129, M = 192, r = 3, J = 192.
	// Case 2, Table 2 (alpha 0, d 2): a0 = 2/3, a1 = 1/3.
	v, err = EDF(0, 2, 64, 64, 64, 320)
	if err != nil {
		t.Fatal(err)
	}
	if want := 1 / ((1.0 / 3) * (2.0/3 - 1.0/3/3)); relErr(v, want) > 1e-12 {
		t.Errorf("case 2 boundary: got %.17g want %.17g", v, want)
	}
}

func TestEDFRejectsInvalid(t *testing.T) {
	bad := []struct {
		name                 string
		alpha, d, m, F, S, n int
	}{
		{"alpha+2d=1", -3, 2, 1, 1, 1, 100},
		{"alpha+2d=1 d1", -1, 1, 1, 1, 1, 100},
		{"alpha+2d<1", -4, 2, 4, 4, 4, 100},
		{"N<L oadev", 0, 2, 8, 8, 8, 16},
		{"N<L mdev", 0, 2, 8, 1, 8, 23},
		{"alpha>2", 3, 2, 1, 1, 1, 100},
		{"alpha<-4", -5, 3, 1, 1, 1, 100},
		{"d=0", 2, 0, 1, 1, 1, 100},
		{"d=4", 2, 4, 1, 1, 1, 100},
		{"m=0", 0, 2, 0, 1, 1, 100},
		{"F not 1 or m", 0, 2, 4, 2, 4, 100},
		{"S not 1 or m", 0, 2, 4, 4, 2, 100},
	}
	for _, b := range bad {
		if v, err := EDF(b.alpha, b.d, b.m, b.F, b.S, b.n); err == nil {
			t.Errorf("%s: got %v, want error", b.name, v)
		}
	}
	// N = L is the smallest valid length.
	if _, err := EDF(0, 2, 8, 8, 8, 17); err != nil {
		t.Errorf("N = L: %v", err)
	}
}

// TestEDFTableCells reaches every cell of Greenhall & Riley §3.7 Tables 1-3
// through the J > J_max, r >= d+1 branch of §3.6, with m = 64 and r = 2(d+1).
// The table literals below are typed again from the paper,
// independently of edf.go.
func TestEDFTableCells(t *testing.T) {
	type cell struct {
		alpha, d int
		a0, a1   float64
	}
	table1 := []cell{ // modified variances
		{2, 1, 2.0 / 3, 1.0 / 3}, {1, 1, 0.840, 0.345}, {0, 1, 1.079, 0.368},
		{2, 2, 7.0 / 9, 1.0 / 2}, {1, 2, 0.997, 0.616}, {0, 2, 1.033, 0.607},
		{-1, 2, 1.048, 0.534}, {-2, 2, 1.302, 0.535},
		{2, 3, 22.0 / 25, 2.0 / 3}, {1, 3, 1.141, 0.843}, {0, 3, 1.184, 0.848},
		{-1, 3, 1.180, 0.816}, {-2, 3, 1.175, 0.777}, {-3, 3, 1.194, 0.703},
		{-4, 3, 1.489, 0.702},
	}
	table2 := []cell{ // unmodified variances
		{2, 1, 3.0 / 2, 1.0 / 2}, {1, 1, 78.6, 25.2}, {0, 1, 2.0 / 3, 1.0 / 6},
		{2, 2, 35.0 / 18, 1}, {1, 2, 790, 410}, {0, 2, 2.0 / 3, 1.0 / 3},
		{-1, 2, 0.852, 0.375}, {-2, 2, 1.079, 0.368},
		{2, 3, 231.0 / 100, 3.0 / 2}, {1, 3, 9950, 6520}, {0, 3, 7.0 / 9, 1.0 / 2},
		{-1, 3, 0.997, 0.617}, {-2, 3, 1.033, 0.607}, {-3, 3, 1.053, 0.553},
		{-4, 3, 1.302, 0.535},
	}
	table3 := map[int][2]float64{1: {6, 4}, 2: {15.23, 12}, 3: {47.8, 40}}
	const m = 64

	check := func(name string, c cell, F, n int, want func(r float64) float64) {
		t.Helper()
		L := m/F + m*c.d
		M := 1 + m*(n-L)/m
		J := min(M, (c.d+1)*m)
		r := float64(M) / m
		if J <= 100 || r < float64(c.d+1) || r != float64(2*(c.d+1)) {
			t.Fatalf("%s alpha=%d d=%d: N=%d gives J=%d r=%v, not the table branch", name, c.alpha, c.d, n, J, r)
		}
		v, err := EDF(c.alpha, c.d, m, F, m, n)
		if err != nil {
			t.Fatalf("%s alpha=%d d=%d: %v", name, c.alpha, c.d, err)
		}
		if w := 1 / want(r); relErr(v, w) > 1e-12 {
			t.Errorf("%s alpha=%d d=%d N=%d: got %.17g want %.17g", name, c.alpha, c.d, n, v, w)
		}
	}
	for _, c := range table1 {
		// Case 1 (F = 1, S = m): L = m(d+1), M = 1 + N - L = 2m(d+1).
		n := 3*m*(c.d+1) - 1
		check("case 1 / table 1", c, 1, n, func(r float64) float64 { return (1 / r) * (c.a0 - c.a1/r) })
	}
	for _, c := range table2 {
		// F = S = m: L = 1 + md, M = N - md = 2m(d+1).
		n := 2*m*(c.d+1) + m*c.d
		switch {
		case c.alpha <= 0: // Case 2
			check("case 2 / table 2", c, m, n, func(r float64) float64 { return (1 / r) * (c.a0 - c.a1/r) })
		case c.alpha == 1: // Case 3, with Table 3
			b := table3[c.d]
			check("case 3 / tables 2+3", c, m, n, func(r float64) float64 {
				bm := b[0] + b[1]*math.Log(m)
				return (c.a0 - c.a1/r) / (bm * bm * r)
			})
		default: // Case 4, K > d: the exact a0, a1 equal the paper's Table 2 row
			check("case 4 / table 2 row 2", c, m, n, func(r float64) float64 {
				M := r * m
				return (1 / M) * (c.a0 - c.a1/r)
			})
		}
	}
}
