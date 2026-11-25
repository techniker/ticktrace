package stats

import (
	"math"
	"testing"
)

type noiseIDEntry struct {
	M        int     `json:"m"`
	Tau      float64 `json:"tau"`
	Points   int     `json:"points"`
	AlphaInt int     `json:"alpha_int"`
	Alpha    float64 `json:"alpha"`
	D        int     `json:"d"`
	Delta    float64 `json:"delta"`
	Skipped  string  `json:"skipped"`
}

type noiseFile struct {
	goldFile
	NoiseID    []noiseIDEntry `json:"noise_id"`
	NoiseIDM10 *noiseIDEntry  `json:"noise_id_m10"`
}

var noiseMaxErr = map[string]float64{}

func checkNoiseID(t *testing.T, file string, x []float64, w noiseIDEntry) {
	t.Helper()
	r := noiseID(x, w.M)
	if r.points != w.Points {
		t.Errorf("%s m=%d: %d points, want %d", file, w.M, r.points, w.Points)
	}
	if !r.ok {
		t.Errorf("%s m=%d: not identified", file, w.M)
		return
	}
	alpha := -2*(r.delta+float64(r.d)) + 2
	ed, ea := relErr(r.delta, w.Delta), relErr(alpha, w.Alpha)
	noiseMaxErr[file+"/delta"] = max(noiseMaxErr[file+"/delta"], ed)
	noiseMaxErr[file+"/alpha"] = max(noiseMaxErr[file+"/alpha"], ea)
	if r.alpha != w.AlphaInt || r.d != w.D || ed > 1e-9 || ea > 1e-9 {
		t.Errorf("%s m=%d: alpha_int %d d %d delta %.17g alpha %.17g; want %d %d %.17g %.17g (rel %.2e %.2e)",
			file, w.M, r.alpha, r.d, r.delta, alpha, w.AlphaInt, w.D, w.Delta, w.Alpha, ed, ea)
	}
	if a, ok := NoiseAlpha(x, w.M); !ok || a != w.AlphaInt {
		t.Errorf("%s m=%d: NoiseAlpha = %d, %v; want %d", file, w.M, a, ok, w.AlphaInt)
	}
}

// TestNoiseIDGolden compares the raw (unclamped) alpha with allantools
// autocorr_noise_id wherever at least 32 decimated points exist.
func TestNoiseIDGolden(t *testing.T) {
	for _, f := range []string{"noise_wpm.json", "noise_fpm.json", "noise_wfm.json", "noise_rwfm.json"} {
		var g noiseFile
		loadJSON(t, f, &g)
		x := g.x()
		checked := 0
		for _, w := range g.NoiseID {
			if w.Skipped != "" || w.Points < 32 {
				if a, ok := NoiseAlpha(x, w.M); ok {
					t.Errorf("%s m=%d (%d points): got alpha %d, want ok=false", f, w.M, w.Points, a)
				}
				continue
			}
			checkNoiseID(t, f, x, w)
			checked++
		}
		if checked < 8 {
			t.Errorf("%s: only %d noise-ID points checked", f, checked)
		}
	}
	// SP 1065 1000-point set (white FM) at m = 10: alpha = 0.
	var s noiseFile
	loadJSON(t, "sp1065_1000pt_tau0_1.json", &s)
	if s.NoiseIDM10 == nil || s.NoiseIDM10.AlphaInt != 0 {
		t.Fatalf("golden noise_id_m10 missing or not alpha 0: %+v", s.NoiseIDM10)
	}
	checkNoiseID(t, "sp1065_1000pt", s.x(), *s.NoiseIDM10)
	if a, ok := NoiseAlpha(lcgPhase(1), 10); !ok || a != 0 {
		t.Errorf("1000-point m=10: got %d, %v; want 0", a, ok)
	}
	if testing.Verbose() {
		for k, v := range noiseMaxErr {
			t.Logf("maxrel noise %s %.3e", k, v)
		}
	}
}

func TestNoiseIDShortSeriesReusesPrevious(t *testing.T) {
	var g noiseFile
	loadJSON(t, "noise_wfm.json", &g)
	x := g.x()
	ms := Taus(len(x), OADEV) // 1 ... 1024; m = 128 leaves 33 points, m = 256 leaves 17
	est := NoiseAlphas(x, ms)
	if len(est) != len(ms) {
		t.Fatalf("%d estimates for %d taus", len(est), len(ms))
	}
	a128, ok := NoiseAlpha(x, 128)
	if !ok {
		t.Fatal("m=128 (33 points) must be identified")
	}
	if _, ok := NoiseAlpha(x, 256); ok {
		t.Fatal("m=256 (17 points) must not be identified")
	}
	for i, e := range est {
		if e.M != ms[i] || !e.OK {
			t.Errorf("m=%d: %+v", ms[i], e)
		}
		a, ok := NoiseAlpha(x, ms[i])
		switch {
		case ms[i] <= 128:
			if e.Reused || !ok || e.Alpha != a {
				t.Errorf("m=%d: %+v, own alpha %d", ms[i], e, a)
			}
		default:
			if !e.Reused || e.Alpha != a128 {
				t.Errorf("m=%d: %+v, want reused alpha %d from m=128", ms[i], e, a128)
			}
		}
	}

	// No previous tau: fewer than 32 points even at m = 1 gives no alpha.
	short := whiteFM(31)
	est = NoiseAlphas(short, []int{1, 2})
	for _, e := range est {
		if e.OK || e.Reused {
			t.Errorf("31-point series m=%d: %+v, want no alpha", e.M, e)
		}
	}
	// Exactly 32 decimated points is enough (SP 1065 p. 47).
	if _, ok := NoiseAlpha(whiteFM(32), 1); !ok {
		t.Error("32 points: want ok")
	}
	// Decimation keeps x[0], x[m], x[2m], ...: 63 points at m = 2 leave 32,
	// 62 points leave 31.
	if _, ok := NoiseAlpha(whiteFM(63), 2); !ok {
		t.Error("63 points at m=2 (32 decimated): want ok")
	}
	if _, ok := NoiseAlpha(whiteFM(62), 2); ok {
		t.Error("62 points at m=2 (31 decimated): want ok=false")
	}
}

// noiseIDPlain is the gap-free algorithm with no NaN handling: decimate,
// remove the quadratic, then the SP 1065 Fig. 21 loop with a plain lag-1
// autocorrelation summed in the same order as lag1.
func noiseIDPlain(x []float64, m int) noiseResult {
	var z []float64
	for i := 0; i < len(x); i += m {
		z = append(z, x[i])
	}
	res := noiseResult{points: len(z)}
	if len(z) < minNoiseIDPoints || !detrendQuadratic(z) {
		return res
	}
	for d := 0; ; d++ {
		var sum float64
		for _, v := range z {
			sum += v
		}
		mu := sum / float64(len(z))
		var a, b float64
		for i, v := range z {
			b += (v - mu) * (v - mu)
			if i+1 < len(z) {
				a += (v - mu) * (z[i+1] - mu)
			}
		}
		r1 := a / b
		delta := r1 / (1 + r1)
		if delta < 0.25 || d >= noiseIDDMax {
			res.alpha = -int(math.RoundToEven(2*delta)) - 2*d + 2
			res.d, res.delta, res.ok = d, delta, true
			return res
		}
		next := make([]float64, len(z)-1)
		for i := range next {
			next[i] = z[i+1] - z[i]
		}
		z = next
	}
}

// TestNoiseIDGapFreeEquivalence: on gap-free data the gap-aware code path
// gives bit-for-bit the result of the plain algorithm, and gaps at samples
// that decimation discards change nothing.
func TestNoiseIDGapFreeEquivalence(t *testing.T) {
	for _, f := range []string{"noise_wpm.json", "noise_fpm.json", "noise_wfm.json", "noise_rwfm.json", "sp1065_1000pt_tau0_1.json"} {
		var g noiseFile
		loadJSON(t, f, &g)
		x := g.x()
		for _, m := range append(Taus(len(x), OADEV), 10) {
			got, want := noiseID(x, m), noiseIDPlain(x, m)
			if got != want {
				t.Errorf("%s m=%d: gap-aware %+v, plain %+v", f, m, got, want)
			}
			if m < 2 || !want.ok {
				continue
			}
			y := append([]float64(nil), x...)
			for i := 1; i < len(y); i += m {
				y[i] = math.NaN() // never a decimated sample (those are multiples of m)
			}
			if got := noiseID(y, m); got != want {
				t.Errorf("%s m=%d: NaN off the decimation grid changed %+v to %+v", f, m, want, got)
			}
		}
	}
}

// TestNoiseIDGapped checks the gap handling: with gaps, r1 uses the consecutive
// pairs where both samples are present and the mean over present samples;
// the trend is fitted to the present samples. There is no external oracle
// for this rule; as a consistency check, the gapped golden series must
// identify the same noise type as their gap-free source at m <= 8, where the
// gap patterns leave the decimated series nearly intact.
func TestNoiseIDGapped(t *testing.T) {
	for _, n := range []string{"wpm", "fpm", "wfm", "rwfm"} {
		var full noiseFile
		loadJSON(t, "noise_"+n+".json", &full)
		for _, p := range []string{"single", "random5"} {
			g := loadGolden(t, "gapped_"+n+"_"+p+".json")
			x := g.x()
			for _, w := range full.NoiseID {
				if w.Skipped != "" || w.M > 8 {
					continue
				}
				a, ok := NoiseAlpha(x, w.M)
				if !ok || a != w.AlphaInt {
					t.Errorf("gapped_%s_%s m=%d: got %d, %v; gap-free alpha %d", n, p, w.M, a, ok, w.AlphaInt)
				}
			}
		}
	}
	// Fewer than 32 present samples after decimation: not identified.
	x := whiteFM(40)
	for i := 0; i < 9; i++ {
		x[3*i+1] = math.NaN()
	}
	if _, ok := NoiseAlpha(x, 1); ok {
		t.Error("31 present samples: want ok=false")
	}
}

func TestNoiseIDDegenerate(t *testing.T) {
	// A constant series leaves an exactly zero residual: r1 is undefined.
	x := make([]float64, 64)
	if a, ok := NoiseAlpha(x, 1); ok {
		t.Errorf("constant: got alpha %d, want ok=false", a)
	}
	if _, ok := NoiseAlpha(whiteFM(64), 0); ok {
		t.Error("m=0: want ok=false")
	}
}
