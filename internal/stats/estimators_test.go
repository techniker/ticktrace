package stats

import (
	"encoding/json"
	"fmt"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

type goldPoint struct {
	M          int      `json:"m"`
	Tau        float64  `json:"tau"`
	N          int      `json:"n"`
	Suppressed bool     `json:"suppressed"`
	Oracle     *float64 `json:"oracle"`
	Published  string   `json:"published"`
	Gradev     *float64 `json:"gradev"`
	GradevN    *int     `json:"gradev_n"`
}

type goldFile struct {
	Tau0      float64                `json:"tau0"`
	Phase     []*float64             `json:"phase"`
	Results   map[string][]goldPoint `json:"results"`
	Published map[string][]goldPoint `json:"published"`
}

func (g goldFile) x() []float64 {
	x := make([]float64, len(g.Phase))
	for i, p := range g.Phase {
		if p == nil {
			x[i] = math.NaN()
		} else {
			x[i] = *p
		}
	}
	return x
}

func loadGolden(t *testing.T, name string) goldFile {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "golden", name))
	if err != nil {
		t.Fatal(err)
	}
	var g goldFile
	if err := json.Unmarshal(b, &g); err != nil {
		t.Fatal(err)
	}
	return g
}

var kinds = []struct {
	k    Kind
	name string
}{{OADEV, "oadev"}, {MDEV, "mdev"}, {TDEV, "tdev"}, {MTIE, "mtie"}}

func relErr(got, want float64) float64 {
	if want == 0 {
		return math.Abs(got)
	}
	return math.Abs(got-want) / math.Abs(want)
}

// lcgPhase builds the SP 1065 1000-point set (eq. 73): frequency values
// n_i/2147483647 integrated to 1001 phase points.
func lcgPhase(tau0 float64) []float64 {
	const mod = 2147483647
	n := int64(1234567890)
	x := make([]float64, 1001)
	for i := 0; i < 1000; i++ {
		// n0 is the seed itself (normalised 0.5748904732).
		x[i+1] = x[i] + float64(n)/mod*tau0
		n = n * 16807 % mod
	}
	return x
}

func find(pts []Point, m int) (Point, bool) {
	for _, p := range pts {
		if p.M == m {
			return p, true
		}
	}
	return Point{}, false
}

func TestNBS1000Table31(t *testing.T) {
	x := lcgPhase(1)
	want := map[Kind][3]string{
		OADEV: {"2.922319e-01", "9.159953e-02", "3.241343e-02"},
		MDEV:  {"2.922319e-01", "6.172376e-02", "2.170921e-02"},
		TDEV:  {"1.687202e-01", "3.563623e-01", "1.253382e+00"},
	}
	for k, vals := range want {
		pts := Compute(k, x, 1)
		for i, m := range []int{1, 10, 100} {
			// m = 10 and 100 are not octaves; evaluate directly.
			var dev float64
			if p, ok := find(pts, m); ok {
				dev = p.Dev
			} else {
				dev = direct(k, x, m, 1)
			}
			w, _ := strconv.ParseFloat(vals[i], 64)
			if e := relErr(dev, w); e > 5e-7 {
				t.Errorf("kind %d m=%d: got %.7e want %s (rel %.2e)", k, m, dev, vals[i], e)
			}
		}
	}
}

// direct evaluates one arbitrary m through the internal functions.
func direct(k Kind, x []float64, m int, tau0 float64) float64 {
	tau := float64(m) * tau0
	switch k {
	case OADEV:
		d, _ := oadev(x, m, tau)
		return d
	case MDEV:
		d, _ := mdev(x, m, tau)
		return d
	case TDEV:
		d, _ := mdev(x, m, tau)
		return tau * d / math.Sqrt(3)
	}
	d, _ := mtie(x, m)
	return d
}

func TestNBS9Point(t *testing.T) {
	freq := []float64{892, 809, 823, 798, 671, 644, 883, 903, 677}
	x := make([]float64, 10)
	for i, y := range freq {
		x[i+1] = x[i] + y
	}
	want := map[Kind][2]string{
		OADEV: {"91.22945", "85.95287"},
		MDEV:  {"91.22945", "74.78849"},
		TDEV:  {"52.67135", "86.35831"},
	}
	for k, vals := range want {
		pts := compute(k, x, 1, false)
		for i, m := range []int{1, 2} {
			p, ok := find(pts, m)
			if !ok {
				t.Fatalf("kind %d m=%d missing", k, m)
			}
			w, _ := strconv.ParseFloat(vals[i], 64)
			if e := relErr(p.Dev, w); e > 5e-7 {
				t.Errorf("kind %d m=%d: got %.7g want %s", k, m, p.Dev, vals[i])
			}
		}
	}
	if len(Compute(OADEV, x, 1)) != 0 {
		t.Error("9-point set must be fully suppressed")
	}
}

func TestMDEVEqualsOADEVAtM1(t *testing.T) {
	for _, name := range []string{"noise_wpm.json", "noise_rwfm.json"} {
		g := loadGolden(t, name)
		x := g.x()
		a, _ := oadev(x, 1, g.Tau0)
		m, _ := mdev(x, 1, g.Tau0)
		if a != m {
			t.Errorf("%s: oadev %v mdev %v", name, a, m)
		}
	}
}

var maxErr = map[string]float64{}

func record(file, kind string, e float64) {
	k := file + "/" + kind
	if e > maxErr[k] {
		maxErr[k] = e
	}
}

func checkAgainst(t *testing.T, file string, g goldFile, checkGradev bool) {
	t.Helper()
	x := g.x()
	for _, kd := range kinds {
		want := g.Results[kd.name]
		got := Compute(kd.k, x, g.Tau0)
		var exp []goldPoint
		for _, w := range want {
			if !w.Suppressed {
				exp = append(exp, w)
			}
		}
		if len(got) != len(exp) {
			t.Fatalf("%s %s: %d points, want %d", file, kd.name, len(got), len(exp))
		}
		for i, w := range exp {
			p := got[i]
			if p.M != w.M || p.Terms != w.N || p.TauS != w.Tau {
				t.Errorf("%s %s[%d]: got m=%d n=%d tau=%v want m=%d n=%d tau=%v",
					file, kd.name, i, p.M, p.Terms, p.TauS, w.M, w.N, w.Tau)
				continue
			}
			e := relErr(p.Dev, *w.Oracle)
			record(file, kd.name, e)
			if e > 1e-9 {
				t.Errorf("%s %s m=%d: got %.17g want %.17g (rel %.2e)", file, kd.name, w.M, p.Dev, *w.Oracle, e)
			}
			if checkGradev && kd.k == OADEV && w.Gradev != nil {
				if p.Dev != 0 && relErr(p.Dev, *w.Gradev) > 1e-9 || p.Terms != *w.GradevN {
					t.Errorf("%s gradev m=%d: dev %v/%v n %d/%d", file, w.M, p.Dev, *w.Gradev, p.Terms, *w.GradevN)
				}
			}
		}
		// Every oracle point flagged suppressed must have fewer than 10 terms,
		// and every reported one at least 10.
		for _, w := range want {
			if w.Suppressed != (w.N < minTerms) {
				t.Errorf("%s %s m=%d: suppressed=%v with n=%d", file, kd.name, w.M, w.Suppressed, w.N)
			}
		}
	}
}

func TestGoldenGapFree(t *testing.T) {
	for _, f := range []string{"noise_wpm.json", "noise_fpm.json", "noise_wfm.json", "noise_rwfm.json",
		"sp1065_1000pt_tau0_1.json", "sp1065_1000pt_tau0_64.json"} {
		checkAgainst(t, f, loadGolden(t, f), false)
	}
	// 9-point set: all points suppressed, but values must still match.
	g := loadGolden(t, "sp1065_9pt.json")
	x := g.x()
	for _, kd := range kinds {
		for _, w := range g.Results[kd.name] {
			if w.Oracle == nil {
				continue
			}
			pts := compute(kd.k, x, g.Tau0, false)
			p, ok := find(pts, w.M)
			if !ok || p.Terms != w.N || relErr(p.Dev, *w.Oracle) > 1e-9 {
				t.Errorf("9pt %s m=%d: %+v want %v n=%d", kd.name, w.M, p, *w.Oracle, w.N)
			}
		}
	}
}

func TestGappedAgainstOracle(t *testing.T) {
	files, _ := filepath.Glob(filepath.Join("testdata", "golden", "gapped_*.json"))
	if len(files) != 12 {
		t.Fatalf("expected 12 gapped files, got %d", len(files))
	}
	for _, f := range files {
		name := filepath.Base(f)
		checkAgainst(t, name, loadGolden(t, name), true)
	}
}

func TestBlockRemovalTermCounts(t *testing.T) {
	g := loadGolden(t, "noise_wfm.json")
	x := g.x()
	N := len(x)
	const start, B = 1500, 256
	y := append([]float64(nil), x...)
	for i := start; i < start+B; i++ {
		y[i] = math.NaN()
	}
	for _, m := range Taus(N, OADEV) {
		// Term i touches i, i+m, i+2m. Count terms hitting the block directly.
		want := 0
		for i := 0; i+2*m < N; i++ {
			hit := false
			for _, j := range []int{i, i + m, i + 2*m} {
				if j >= start && j < start+B {
					hit = true
				}
			}
			if !hit {
				want++
			}
		}
		a, _ := find(Compute(OADEV, x, 1), m)
		b, ok := find(Compute(OADEV, y, 1), m)
		if !ok {
			t.Fatalf("m=%d missing", m)
		}
		if b.Terms != want {
			t.Errorf("m=%d terms %d want %d", m, b.Terms, want)
		}
		// Closed form by inclusion-exclusion: term i is lost when i+d lies in
		// the block for some d in {0, m, 2m}. Each set is an interval of i,
		// clipped to the valid range [0, N-2m).
		if lost := a.Terms - b.Terms; lost != unionLost(N, m, start, B) {
			t.Errorf("m=%d lost %d closed form %d", m, lost, unionLost(N, m, start, B))
		}
	}
	// No NaN: term counts are the gap-free closed forms.
	for _, kd := range kinds {
		for _, p := range Compute(kd.k, x, 64) {
			want := map[Kind]int{OADEV: N - 2*p.M, MDEV: N - 3*p.M + 1, TDEV: N - 3*p.M + 1, MTIE: N - p.M}[kd.k]
			if p.Terms != want {
				t.Errorf("%s m=%d terms %d want %d", kd.name, p.M, p.Terms, want)
			}
		}
	}
	// MTIE is a max/min selection and one subtraction, so on gap-free data it
	// must equal the correctly rounded oracle bit for bit.
	got := Compute(MTIE, x, g.Tau0)
	i := 0
	for _, w := range g.Results["mtie"] {
		if w.Suppressed {
			continue
		}
		if got[i].M != w.M || got[i].Dev != *w.Oracle {
			t.Errorf("mtie m=%d: %v want %v (bit for bit)", w.M, got[i].Dev, *w.Oracle)
		}
		i++
	}
}

// unionLost is |union over d in {0,m,2m} of {i in [0,N-2m): start <= i+d < start+B}|.
func unionLost(N, m, start, B int) int {
	type iv struct{ lo, hi int } // half-open
	clip := func(a iv) iv {
		if a.lo < 0 {
			a.lo = 0
		}
		if a.hi > N-2*m {
			a.hi = N - 2*m
		}
		if a.hi < a.lo {
			a.hi = a.lo
		}
		return a
	}
	meet := func(a, b iv) iv {
		r := iv{max(a.lo, b.lo), min(a.hi, b.hi)}
		if r.hi < r.lo {
			r.hi = r.lo
		}
		return r
	}
	size := func(a iv) int { return a.hi - a.lo }
	s := [3]iv{}
	for k, d := range []int{0, m, 2 * m} {
		s[k] = clip(iv{start - d, start - d + B})
	}
	u := size(s[0]) + size(s[1]) + size(s[2])
	u -= size(meet(s[0], s[1])) + size(meet(s[0], s[2])) + size(meet(s[1], s[2]))
	u += size(meet(meet(s[0], s[1]), s[2]))
	return u
}

func TestTau0Scaling(t *testing.T) {
	g1, g64 := loadGolden(t, "sp1065_1000pt_tau0_1.json"), loadGolden(t, "sp1065_1000pt_tau0_64.json")
	for _, kd := range kinds {
		a, b := Compute(kd.k, g1.x(), g1.Tau0), Compute(kd.k, g64.x(), g64.Tau0)
		if len(a) != len(b) || len(a) == 0 {
			t.Fatalf("%s: len %d vs %d", kd.name, len(a), len(b))
		}
		f := 1.0
		if kd.k == TDEV || kd.k == MTIE {
			f = 64
		}
		for i := range a {
			if relErr(b[i].Dev, a[i].Dev*f) > 1e-12 || a[i].Terms != b[i].Terms || b[i].TauS != 64*a[i].TauS {
				t.Errorf("%s m=%d: %v vs %v", kd.name, a[i].M, a[i].Dev*f, b[i].Dev)
			}
		}
	}
}

func TestSuppressFewTerms(t *testing.T) {
	// N=16: m=1,2,4 give 14, 12, 8 OADEV terms; m=4 is suppressed.
	x := lcgPhase(1)[:16]
	pts := Compute(OADEV, x, 1)
	if len(pts) != 2 || pts[1].M != 2 || pts[1].Terms != 12 {
		t.Errorf("N=16: %+v", pts)
	}
	all := compute(OADEV, x, 1, false)
	if len(all) != 3 || all[2].M != 4 || all[2].Terms != 8 {
		t.Errorf("unsuppressed N=16: %+v", all)
	}
	// N=18: m=4 has exactly 10 terms and is kept.
	pts = Compute(OADEV, lcgPhase(1)[:18], 1)
	if p, ok := find(pts, 4); !ok || p.Terms != 10 {
		t.Errorf("boundary 10 terms must be kept: %+v %v", p, ok)
	}
	// A fully NaN series yields nothing.
	nan := make([]float64, 100)
	for i := range nan {
		nan[i] = math.NaN()
	}
	for _, kd := range kinds {
		if len(Compute(kd.k, nan, 1)) != 0 {
			t.Errorf("%s: NaN series produced points", kd.name)
		}
	}
}

func TestMTIEInclusiveWindow(t *testing.T) {
	x := []float64{0, 3, 1, 4, 1, 5, 9, 2, 6, 5, 3, 5}
	// n = 2: windows of 3 samples. Brute force by hand for the extremes:
	// [1,5,9] -> 8, [5,9,2] -> 7, [9,2,6] -> 7; maximum 8, N-n = 10 windows.
	v, n := mtie(x, 2)
	if v != 8 || n != 10 {
		t.Errorf("n=2: got %v,%d want 8,10", v, n)
	}
	// n = 1: adjacent pairs; max adjacent difference is |9-2| = 7.
	v, n = mtie(x, 1)
	if v != 7 || n != 11 {
		t.Errorf("n=1: got %v,%d want 7,11", v, n)
	}
	// A NaN removes every window that contains it.
	y := append([]float64(nil), x...)
	y[6] = math.NaN() // removes the 3 windows holding it; the rest peak at 4
	v, n = mtie(y, 2)
	if n != 7 || v != 4 {
		t.Errorf("gapped n=2: got %v,%d want 4,7", v, n)
	}
	// Window must be inclusive: n=3 on {0,0,0,10} spans samples 0..3.
	if v, _ := mtie([]float64{0, 0, 0, 10}, 3); v != 10 {
		t.Errorf("inclusive window: got %v", v)
	}
	if v, c := mtie([]float64{0, 0, 0, 10}, 2); v != 10 || c != 2 {
		t.Errorf("got %v,%d", v, c)
	}
}

func TestMaxErrorSummary(t *testing.T) {
	if testing.Verbose() {
		for k, v := range maxErr {
			fmt.Printf("maxrel %s %.3e\n", k, v)
		}
	}
}

// whiteFM returns a deterministic white-FM phase series of n points (random
// walk of phase) from a seeded generator.
func whiteFM(n int) []float64 {
	r := rand.New(rand.NewPCG(1, 2))
	x := make([]float64, n)
	for i := 1; i < n; i++ {
		x[i] = x[i-1] + r.NormFloat64()*1e-9
	}
	return x
}

func TestLargeSeriesBound(t *testing.T) {
	if testing.Short() {
		t.Skip("timing guard skipped in short mode")
	}
	x := whiteFM(121000)
	start := time.Now()
	for _, kd := range kinds {
		if len(Compute(kd.k, x, 64)) == 0 {
			t.Fatalf("%s: no points", kd.name)
		}
	}
	el := time.Since(start)
	t.Logf("121000 points, all four kinds, octave tau: %v", el)
	if el > 10*time.Second {
		t.Errorf("took %v, limit 10s", el)
	}
}

func BenchmarkComputeAll121k(b *testing.B) {
	x := whiteFM(121000)
	for _, kd := range kinds {
		b.Run(kd.name, func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				Compute(kd.k, x, 64)
			}
		})
	}
}

// TestSlidingMatchesDirectSum checks the sliding window against a plain
// O(N*m) evaluation of eq. 14 on a long random-walk series with random gaps.
func TestSlidingMatchesDirectSum(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 8))
	x := make([]float64, 20000)
	f := 0.0
	for i := 1; i < len(x); i++ {
		f += r.NormFloat64() * 1e-12
		x[i] = x[i-1] + f
	}
	for i := 0; i < 1000; i++ {
		x[r.IntN(len(x))] = math.NaN()
	}
	for m := 1; m <= len(x)/4; m *= 2 {
		var sum float64
		n := 0
		for j := 0; j+3*m <= len(x); j++ {
			var inner float64
			ok := true
			for i := j; i < j+m; i++ {
				v := x[i+2*m] - 2*x[i+m] + x[i]
				if math.IsNaN(v) {
					ok = false
					break
				}
				inner += v
			}
			if ok {
				sum += inner * inner
				n++
			}
		}
		got, gn := mdev(x, m, float64(m))
		if gn != n {
			t.Fatalf("m=%d terms %d want %d", m, gn, n)
		}
		if n == 0 {
			continue
		}
		want := math.Sqrt(sum/(2*float64(m*m)*float64(n))) / float64(m)
		if e := relErr(got, want); e > 1e-9 {
			t.Errorf("m=%d rel %.2e", m, e)
		}
	}
}

func TestInvalidTau0(t *testing.T) {
	x := lcgPhase(1)
	for _, tau0 := range []float64{0, -1, math.NaN(), math.Inf(1)} {
		for _, kd := range kinds {
			if pts := Compute(kd.k, x, tau0); len(pts) != 0 {
				t.Errorf("%s tau0=%v: got %d points, want none", kd.name, tau0, len(pts))
			}
		}
	}
}
