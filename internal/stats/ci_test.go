package stats

import (
	"math"
	"testing"
)

type chi2Golden struct {
	ConfidenceLevel float64   `json:"confidence_level"`
	Q               []float64 `json:"q"`
	Entries         []struct {
		Q   float64 `json:"q"`
		Nu  float64 `json:"nu"`
		PPF float64 `json:"ppf"`
	} `json:"entries"`
}

func TestChiSquareQuantileGolden(t *testing.T) {
	var g chi2Golden
	loadJSON(t, "chi2_ppf.json", &g)
	if len(g.Entries) != 16 || len(g.Q) != 2 {
		t.Fatalf("golden incomplete: %d entries", len(g.Entries))
	}
	// Bit-exact with scipy/allantools: q_lo = (1 - erf(1/sqrt 2))/2.
	if ciQLo != g.Q[0] || ciQHi != g.Q[1] || CILevel != g.ConfidenceLevel {
		t.Errorf("tails %.17g %.17g level %.17g; want %.17g %.17g %.17g", ciQLo, ciQHi, CILevel, g.Q[0], g.Q[1], g.ConfidenceLevel)
	}
	if e := math.Erf(1 / math.Sqrt2); relErr(e, CILevel) > 2.3e-16 {
		t.Errorf("CILevel %.17g vs erf(1/sqrt 2) %.17g", CILevel, e)
	}
	var worst float64
	for _, e := range g.Entries {
		got := ChiSquareQuantile(e.Q, e.Nu)
		r := relErr(got, e.PPF)
		worst = max(worst, r)
		if r > 1e-9 {
			t.Errorf("q=%.17g nu=%v: got %.17g want %.17g (rel %.2e)", e.Q, e.Nu, got, e.PPF, r)
		}
	}
	t.Logf("maxrel chi2_ppf %.3e", worst)
}

// TestCIBounds: SP 1065 1000-point set, m = 10 (white FM, alpha 0, N = 1001).
func TestCIBounds(t *testing.T) {
	var g edfGolden
	loadJSON(t, "edf_greenhall.json", &g)
	var c chi2Golden
	loadJSON(t, "chi2_ppf.json", &c)
	ppf := func(q, nu float64) float64 {
		for _, e := range c.Entries {
			if e.Q == q && e.Nu == nu {
				return e.PPF
			}
		}
		t.Fatalf("no golden ppf for q=%v nu=%v", q, nu)
		return 0
	}
	x := lcgPhase(1)
	for _, e := range g.SP1065M10 {
		kinds := []Kind{OADEV}
		if e.Estimator == "mdev" {
			kinds = []Kind{MDEV, TDEV}
		}
		for _, k := range kinds {
			var dev float64
			switch k {
			case OADEV:
				dev, _ = oadev(x, 10, 10)
			case MDEV:
				dev, _ = mdev(x, 10, 10)
			case TDEV:
				dev, _ = mdev(x, 10, 10)
				dev = 10 * dev / math.Sqrt(3)
			}
			iv, err := CI(k, dev, 0, 10, 1001, false)
			if err != nil {
				t.Fatalf("%v: %v", k, err)
			}
			if relErr(iv.EDF, e.EDF) > 1e-9 {
				t.Errorf("kind %v: edf %.17g want %.17g", k, iv.EDF, e.EDF)
			}
			if !(iv.Lo < dev && dev < iv.Hi) || iv.Alpha != 0 || iv.AlphaClamped || iv.Approximate || iv.AlphaReused {
				t.Errorf("kind %v: %+v dev %v", k, iv, dev)
			}
			// SP 1065 eq. 45.
			lo := dev * math.Sqrt(iv.EDF/ChiSquareQuantile(ciQHi, iv.EDF))
			hi := dev * math.Sqrt(iv.EDF/ChiSquareQuantile(ciQLo, iv.EDF))
			if relErr(iv.Lo, lo) > 1e-15 || relErr(iv.Hi, hi) > 1e-15 {
				t.Errorf("kind %v: %v %v want %v %v", k, iv.Lo, iv.Hi, lo, hi)
			}
			// The golden chi2 grid carries nu = 135.07 and 94.634 (the
			// printed digits): the bounds at those nu use scipy's values.
			nu := map[string]float64{"oadev": 135.07, "mdev": 94.634}[e.Estimator]
			blo, bhi := bounds(dev, nu)
			wlo := dev * math.Sqrt(nu/ppf(c.Q[1], nu))
			whi := dev * math.Sqrt(nu/ppf(c.Q[0], nu))
			if relErr(blo, wlo) > 1e-9 || relErr(bhi, whi) > 1e-9 {
				t.Errorf("kind %v nu=%v: bounds %.17g %.17g want %.17g %.17g", k, nu, blo, bhi, wlo, whi)
			}
		}
	}
}

func TestCIApproximateWhenGapped(t *testing.T) {
	iv, err := CI(OADEV, 1e-9, 0, 4, 1000, true)
	if err != nil || !iv.Approximate {
		t.Errorf("gapped: %+v %v", iv, err)
	}
	iv, err = CI(OADEV, 1e-9, 0, 4, 1000, false)
	if err != nil || iv.Approximate {
		t.Errorf("gap-free: %+v %v", iv, err)
	}

	// Intervals on a gapped series: N = number of present samples.
	g := loadGolden(t, "gapped_wfm_random5.json")
	x := g.x()
	present := 0
	for _, v := range x {
		if !math.IsNaN(v) {
			present++
		}
	}
	for _, k := range []Kind{OADEV, MDEV, TDEV} {
		pts := Compute(k, x, g.Tau0)
		ivs := Intervals(k, x, pts)
		if len(ivs) != len(pts) {
			t.Fatalf("%v: %d intervals for %d points", k, len(ivs), len(pts))
		}
		est := NoiseAlphas(x, pointMs(pts))
		for i, p := range pts {
			iv := ivs[i]
			if iv == nil {
				t.Errorf("%v m=%d: no interval", k, p.M)
				continue
			}
			F := p.M
			if k != OADEV {
				F = 1
			}
			a := min(max(est[i].Alpha, -2), 2)
			want, err := EDF(a, 2, p.M, F, p.M, present)
			if err != nil || iv.EDF != want || !iv.Approximate || iv.AlphaReused != est[i].Reused {
				t.Errorf("%v m=%d: %+v, want edf %v (N=%d) approximate", k, p.M, iv, want, present)
			}
		}
	}
	if Intervals(MTIE, x, Compute(MTIE, x, g.Tau0)) != nil {
		t.Error("MTIE: want no intervals")
	}
}

func TestCIClampsAlpha(t *testing.T) {
	for _, c := range []struct{ in, used int }{{-3, -2}, {-4, -2}, {3, 2}, {4, 2}} {
		iv, err := CI(MDEV, 1e-9, c.in, 8, 4097, false)
		if err != nil {
			t.Fatal(err)
		}
		want, _ := EDF(c.used, 2, 8, 1, 8, 4097)
		if iv.Alpha != c.used || iv.AlphaRaw != c.in || !iv.AlphaClamped || iv.EDF != want {
			t.Errorf("alpha %d: %+v, want alpha %d clamped edf %v", c.in, iv, c.used, want)
		}
	}
	for a := -2; a <= 2; a++ {
		iv, _ := CI(MDEV, 1e-9, a, 8, 4097, false)
		if iv.AlphaClamped || iv.Alpha != a || iv.AlphaRaw != a {
			t.Errorf("alpha %d: %+v, want unclamped", a, iv)
		}
	}
}

func TestCIRejectsInvalid(t *testing.T) {
	if _, err := CI(MTIE, 1, 0, 1, 100, false); err == nil {
		t.Error("MTIE: want error")
	}
	for _, d := range []float64{math.NaN(), math.Inf(1), -1} {
		if _, err := CI(OADEV, d, 0, 1, 100, false); err == nil {
			t.Errorf("dev %v: want error", d)
		}
	}
	if _, err := CI(OADEV, 1, 0, 64, 100, false); err == nil {
		t.Error("N < L: want error")
	}
}

func TestIntervalsReuseFlag(t *testing.T) {
	var g noiseFile
	loadJSON(t, "noise_wfm.json", &g)
	x := g.x()
	pts := Compute(OADEV, x, g.Tau0)
	ivs := Intervals(OADEV, x, pts)
	for i, p := range pts {
		if ivs[i] == nil {
			t.Fatalf("m=%d: no interval", p.M)
		}
		if (p.M > 128) != ivs[i].AlphaReused || ivs[i].Approximate {
			t.Errorf("m=%d: %+v", p.M, ivs[i])
		}
		if !(ivs[i].Lo < p.Dev && p.Dev < ivs[i].Hi) {
			t.Errorf("m=%d: %v not inside [%v, %v]", p.M, p.Dev, ivs[i].Lo, ivs[i].Hi)
		}
	}
	// No previous tau to borrow from: no interval at all.
	short := whiteFM(31)
	pts = []Point{{M: 1, TauS: 1, Dev: 1, Terms: 29}}
	if ivs := Intervals(OADEV, short, pts); len(ivs) != 1 || ivs[0] != nil {
		t.Errorf("31 points: %v, want one nil interval", ivs)
	}
}

func pointMs(pts []Point) []int {
	ms := make([]int, len(pts))
	for i, p := range pts {
		ms[i] = p.M
	}
	return ms
}

// TestIntervalsAlphaRaw: noise_rwfm identifies raw alpha -3 at m = 32 and 64
// (golden noise_id); the CI uses -2 and keeps the measured -3 in AlphaRaw.
func TestIntervalsAlphaRaw(t *testing.T) {
	var g noiseFile
	loadJSON(t, "noise_rwfm.json", &g)
	x := g.x()
	raw := map[int]int{}
	for _, w := range g.NoiseID {
		if w.Skipped == "" {
			raw[w.M] = w.AlphaInt
		}
	}
	pts := Compute(MDEV, x, g.Tau0)
	ivs := Intervals(MDEV, x, pts)
	seen := 0
	for i, p := range pts {
		want, ok := raw[p.M]
		if !ok {
			continue
		}
		iv := ivs[i]
		if iv == nil || iv.AlphaRaw != want || iv.Alpha != min(max(want, -2), 2) || iv.AlphaClamped != (want < -2) {
			t.Errorf("m=%d: %+v, want raw %d", p.M, iv, want)
		}
		if want == -3 {
			seen++
		}
	}
	if seen != 2 {
		t.Errorf("expected the two raw -3 points (m = 32, 64), saw %d", seen)
	}
}
