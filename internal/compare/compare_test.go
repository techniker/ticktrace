package compare

import (
	"math"
	"math/big"
	"math/rand"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const start = int64(1_000_000_000_000)

func smp(id, theta, u int64) Sample {
	return Sample{ServerID: id, OffsetNs: theta, UncertaintyNs: u, CenterNs: start + 5_000_000_000, LI: 0, Stratum: 2}
}

func byID(rs []Result) map[int64]Result {
	m := map[int64]Result{}
	for _, r := range rs {
		m[r.ServerID] = r
	}
	return m
}

func TestModeB(t *testing.T) {
	rs := ModeB(start, 1, []Sample{smp(1, 1000, 300), smp(2, 1500, 200)})
	if len(rs) != 1 {
		t.Fatalf("results %d", len(rs))
	}
	r := rs[0]
	if r.ServerID != 2 || r.DeltaNs == nil || *r.DeltaNs != 500 || *r.UNs != 500 || r.Reason != ReasonNone {
		t.Fatalf("%+v", r)
	}
}

func TestModeBReferenceUnavailable(t *testing.T) {
	li := smp(1, 1000, 300)
	li.LI = 3
	s16 := smp(1, 1000, 300)
	s16.Stratum = 16
	s0 := smp(1, 1000, 300)
	s0.Stratum = 0
	out := smp(1, 1000, 300)
	out.CenterNs = start + 11_000_000_000
	for name, in := range map[string][]Sample{
		"li3":     {li, smp(2, 1, 1)},
		"s16":     {s16, smp(2, 1, 1)},
		"s0":      {s0, smp(2, 1, 1)},
		"outside": {out, smp(2, 1, 1)},
		"missing": {smp(2, 1, 1), smp(3, 1, 1)},
	} {
		rs := ModeB(start, 1, in)
		if len(rs) == 0 {
			t.Fatalf("%s: no results", name)
		}
		for _, r := range rs {
			if r.DeltaNs != nil || r.UNs != nil || r.Reason != ReasonReferenceUnavailable {
				t.Fatalf("%s: %+v", name, r)
			}
		}
	}
}

func TestModeBServerLI3StillCompared(t *testing.T) {
	s := smp(2, 1500, 200)
	s.LI = 3
	rs := ModeB(start, 1, []Sample{smp(1, 1000, 300), s})
	if rs[0].DeltaNs == nil || *rs[0].DeltaNs != 500 {
		t.Fatalf("%+v", rs[0])
	}
}

func TestModeCTooFew(t *testing.T) {
	rs := ModeC(start, []Sample{smp(1, 1, 1), smp(2, 2, 1)})
	for _, r := range rs {
		if r.DeltaNs != nil || r.Reason != ReasonTooFew || r.Members != 2 {
			t.Fatalf("%+v", r)
		}
	}
}

func TestModeCOddEven(t *testing.T) {
	// N=3
	rs := byID(ModeC(start, []Sample{smp(1, -5, 10), smp(2, 2, 20), smp(3, 9, 30)}))
	if d := *rs[1].DeltaNs; d != -7 || *rs[1].UNs != 10+20 {
		t.Fatalf("%+v", rs[1])
	}
	if d := *rs[2].DeltaNs; d != 0 || *rs[2].UNs != 40 {
		t.Fatalf("%+v", rs[2])
	}
	if rs[3].Members != 3 || *rs[3].DeltaNs != 7 {
		t.Fatalf("%+v", rs[3])
	}
	// N=4, median 4 (3.5 away from zero), u_m = max(u of 2, u of 5)
	rs = byID(ModeC(start, []Sample{smp(1, 1, 1), smp(2, 2, 7), smp(3, 5, 4), smp(4, 9, 1)}))
	if *rs[1].DeltaNs != -3 || *rs[1].UNs != 1+7 || *rs[4].DeltaNs != 6 {
		t.Fatalf("%+v %+v", rs[1], rs[4])
	}
	// negative
	rs = byID(ModeC(start, []Sample{smp(1, -9, 1), smp(2, -5, 2), smp(3, -2, 9), smp(4, 1, 1)}))
	if *rs[1].DeltaNs != -6 || *rs[4].DeltaNs != 5 || *rs[1].UNs != 1+9 {
		t.Fatalf("%+v %+v", rs[1], rs[4])
	}
}

func TestModeCHealth(t *testing.T) {
	li := smp(1, 0, 1)
	li.LI = 3
	s0 := smp(2, 0, 1)
	s0.Stratum = 0
	s16 := smp(3, 0, 1)
	s16.Stratum = 16
	u := smp(4, 0, 1)
	u.TxUser = true
	rs := byID(ModeC(start, []Sample{li, s0, s16, u, smp(5, 1, 1), smp(6, 2, 1), smp(7, 3, 1)}))
	if len(rs) != 7 {
		t.Fatal(len(rs))
	}
	for _, id := range []int64{1, 2, 3, 4} {
		if rs[id].DeltaNs != nil || rs[id].Reason != ReasonUnhealthy {
			t.Fatalf("%d %+v", id, rs[id])
		}
	}
	if rs[5].Members != 3 || *rs[5].DeltaNs != -1 {
		t.Fatalf("%+v", rs[5])
	}
	// all user: included
	a, b, c := smp(1, 1, 1), smp(2, 2, 1), smp(3, 3, 1)
	a.TxUser, b.TxUser, c.TxUser = true, true, true
	for _, r := range ModeC(start, []Sample{a, b, c}) {
		if r.DeltaNs == nil {
			t.Fatalf("%+v", r)
		}
	}
}

func TestOutsideWindow(t *testing.T) {
	in := smp(1, 0, 1)
	in.CenterNs = start + 10_000_000_000
	out := smp(2, 0, 1)
	out.CenterNs = start + 10_000_000_000 + 1
	outC := out
	outC.ServerID = 4
	early := smp(3, 0, 1)
	early.CenterNs = start - 1
	if !InWindow(in, start) || InWindow(out, start) || InWindow(early, start) {
		t.Fatal("InWindow")
	}
	rs := byID(ModeB(start, 9, []Sample{smp(9, 0, 1), in, out, early}))
	if rs[2].Reason != ReasonOutsideWindow || rs[2].DeltaNs != nil || rs[1].DeltaNs == nil {
		t.Fatalf("%+v", rs)
	}
	rc := byID(ModeC(start, []Sample{smp(1, 0, 1), smp(2, 0, 1), smp(3, 0, 1), outC}))
	if rc[4].Reason != ReasonOutsideWindow || rc[4].DeltaNs != nil || rc[1].Members != 3 {
		t.Fatalf("%+v", rc)
	}
}

func TestMedianOverflowAndRounding(t *testing.T) {
	const big62 = int64(1) << 62
	vals := []int64{math.MinInt64, math.MinInt64 + 1, -big62 - 1, -big62, -big62 + 1, -3, -2, -1, 0, 1, 2, 3,
		big62 - 1, big62, big62 + 1, math.MaxInt64 - 1, math.MaxInt64}
	for _, a := range vals {
		for _, b := range vals {
			got := Median([]int64{a, b})
			// exact oracle: round half away from zero of (a+b)/2
			s := new(big.Int).Add(big.NewInt(a), big.NewInt(b))
			two := big.NewInt(2)
			q, m := new(big.Int).QuoRem(s, two, new(big.Int)) // truncated
			if m.Sign() != 0 {
				if s.Sign() > 0 {
					q.Add(q, big.NewInt(1))
				} else {
					q.Sub(q, big.NewInt(1))
				}
			}
			if got != q.Int64() {
				t.Fatalf("Median(%d,%d)=%d want %s", a, b, got, q)
			}
		}
	}
	if Median([]int64{1, 2, 5, 9}) != 4 || Median([]int64{-9, -5, -2, 1}) != -4 || Median([]int64{-5, 2, 9}) != 2 {
		t.Fatal("median basics")
	}
}

func TestCommonOffsetCancels(t *testing.T) {
	rng := rand.New(rand.NewSource(42))
	for i := 0; i < 1000; i++ {
		n := 3 + rng.Intn(10)
		c := rng.Int63n(2_000_000_000) - 1_000_000_000
		base := make([]Sample, n)
		shifted := make([]Sample, n)
		for j := range base {
			base[j] = smp(int64(j+1), rng.Int63n(2_000_000)-1_000_000, 1+rng.Int63n(1000))
			shifted[j] = base[j]
			shifted[j].OffsetNs += c
		}
		for name, f := range map[string]func([]Sample) []Result{
			"b": func(s []Sample) []Result { return ModeB(start, 1, s) },
			"c": func(s []Sample) []Result { return ModeC(start, s) },
		} {
			r1, r2 := f(base), f(shifted)
			if len(r1) != len(r2) {
				t.Fatal("len")
			}
			for k := range r1 {
				if r1[k].DeltaNs == nil || r2[k].DeltaNs == nil || *r1[k].UNs != *r2[k].UNs ||
					*r1[k].DeltaNs != *r2[k].DeltaNs {
					t.Fatalf("mode %s case %d (n=%d): %+v vs %+v", name, i, n, r1[k], r2[k])
				}
			}
		}
	}
}

func TestEnsembleDeltaExactNearLimits(t *testing.T) {
	const b62 = int64(1) << 62
	vals := []int64{-b62, -b62 + 1, -3, -1, 0, 1, 2, 3, b62 - 1, b62}
	for _, th := range vals {
		for _, a := range vals {
			for _, b := range vals {
				n := new(big.Rat).SetFrac(big.NewInt(0).Sub(big.NewInt(0).Mul(big.NewInt(2), big.NewInt(th)), big.NewInt(0).Add(big.NewInt(a), big.NewInt(b))), big.NewInt(2))
				num, den := n.Num(), n.Denom() // den is 1 or 2
				q, m := new(big.Int).QuoRem(num, den, new(big.Int))
				if m.Sign() > 0 {
					q.Add(q, big.NewInt(1))
				} else if m.Sign() < 0 {
					q.Sub(q, big.NewInt(1))
				}
				if !q.IsInt64() {
					continue
				}
				if got, ok := ensembleDelta(th, a, b); !ok || got != q.Int64() {
					t.Fatalf("ensembleDelta(%d,%d,%d)=%d want %s", th, a, b, got, q)
				}
			}
		}
	}
}

func TestEnsembleDeltaOverflow(t *testing.T) {
	if _, ok := ensembleDelta(math.MaxInt64, math.MinInt64, math.MinInt64); ok {
		t.Fatal("expected overflow")
	}
	if _, ok := ensembleDelta(math.MinInt64, math.MaxInt64, math.MaxInt64); ok {
		t.Fatal("expected overflow")
	}
}

func TestOverflowGaps(t *testing.T) {
	rs := ModeB(start, 1, []Sample{smp(1, math.MinInt64, 1), smp(2, math.MaxInt64, 1), smp(3, 0, math.MaxInt64)})
	m := byID(rs)
	if m[2].Reason != ReasonOverflow || m[2].DeltaNs != nil || m[2].UNs != nil {
		t.Fatalf("delta overflow %+v", m[2])
	}
	// u overflow in mode b
	m = byID(ModeB(start, 1, []Sample{smp(1, 0, math.MaxInt64), smp(2, 0, 1)}))
	if m[2].Reason != ReasonOverflow || m[2].DeltaNs != nil {
		t.Fatalf("u overflow %+v", m[2])
	}
	// mode c: median MinInt64, so the delta of the MaxInt64 server overflows
	m = byID(ModeC(start, []Sample{smp(1, math.MinInt64, 1), smp(2, math.MinInt64, 1), smp(3, math.MaxInt64, 1)}))
	if m[3].Reason != ReasonOverflow || m[3].DeltaNs != nil || m[1].Reason != ReasonNone || *m[1].DeltaNs != 0 {
		t.Fatalf("mode c delta overflow %+v %+v", m[1], m[3])
	}
	m = byID(ModeC(start, []Sample{smp(1, 0, 1), smp(2, 1, math.MaxInt64), smp(3, 2, 1)}))
	if m[1].Reason != ReasonOverflow || m[1].DeltaNs != nil {
		t.Fatalf("mode c u overflow %+v", m[1])
	}
	// window end beyond int64 must not wrap
	s := smp(1, 0, 1)
	s.CenterNs = math.MaxInt64
	if !InWindow(s, math.MaxInt64-5) || InWindow(smp(1, 0, 1), math.MaxInt64-5) {
		t.Fatal("InWindow near max")
	}
}

func TestDuplicateSamples(t *testing.T) {
	m := byID(ModeB(start, 1, []Sample{smp(1, 0, 1), smp(2, 5, 1), smp(2, 6, 1), smp(3, 7, 1)}))
	if len(m) != 2 || m[2].Reason != ReasonDuplicate || m[2].DeltaNs != nil || *m[3].DeltaNs != 7 {
		t.Fatalf("%+v", m)
	}
	rs := ModeB(start, 1, []Sample{smp(1, 0, 1), smp(1, 1, 1), smp(2, 5, 1)})
	if len(rs) != 1 || rs[0].Reason != ReasonReferenceUnavailable || rs[0].DeltaNs != nil {
		t.Fatalf("%+v", rs)
	}
	// mode c: the duplicate is excluded from the ensemble (3 unique remain)
	m = byID(ModeC(start, []Sample{smp(1, 1, 1), smp(2, 2, 1), smp(3, 3, 1), smp(4, 100, 1), smp(4, 200, 1)}))
	if len(m) != 4 || m[4].Reason != ReasonDuplicate || m[4].DeltaNs != nil || m[1].Members != 3 || *m[3].DeltaNs != 1 {
		t.Fatalf("%+v", m)
	}
	// with the duplicate excluded only two remain
	m = byID(ModeC(start, []Sample{smp(1, 1, 1), smp(2, 2, 1), smp(3, 3, 1), smp(3, 4, 1)}))
	if m[1].Reason != ReasonTooFew || m[3].Reason != ReasonDuplicate || m[1].Members != 2 {
		t.Fatalf("%+v", m)
	}
}

func TestTxUserKeptWhenOnlyKernelSampleExcluded(t *testing.T) {
	mk := func(k Sample) []Sample {
		a, b, c := smp(2, 1, 1), smp(3, 2, 1), smp(4, 3, 1)
		a.TxUser, b.TxUser, c.TxUser = true, true, true
		return []Sample{k, a, b, c}
	}
	li := smp(1, 0, 1)
	li.LI = 3
	out := smp(1, 0, 1)
	out.CenterNs = start + 11_000_000_000
	for name, k := range map[string]Sample{"li3": li, "outside": out} {
		m := byID(ModeC(start, mk(k)))
		if m[1].DeltaNs != nil || m[2].DeltaNs == nil || m[3].DeltaNs == nil || m[4].DeltaNs == nil || m[2].Members != 3 {
			t.Fatalf("%s: %+v", name, m)
		}
	}
}

func TestRefAvailable(t *testing.T) {
	ok := smp(1, 1000, 300)
	li := ok
	li.LI = 3
	s16 := ok
	s16.Stratum = 16
	out := ok
	out.CenterNs = start + 11_000_000_000
	cases := []struct {
		name string
		in   []Sample
		want bool
	}{
		{"healthy", []Sample{ok, smp(2, 0, 1)}, true},
		{"missing", []Sample{smp(2, 0, 1)}, false},
		{"li3", []Sample{li}, false},
		{"stratum16", []Sample{s16}, false},
		{"outside window", []Sample{out}, false},
		{"duplicate", []Sample{ok, ok}, false},
	}
	for _, c := range cases {
		if got := RefAvailable(start, 1, c.in); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
		// Consistency with ModeB: a present other server is a gap exactly when unavailable.
		rs := byID(ModeB(start, 1, append(c.in, smp(9, 0, 1))))
		if (rs[9].Reason == ReasonReferenceUnavailable) == c.want {
			t.Errorf("%s: ModeB disagrees: %+v", c.name, rs[9])
		}
	}
}

func TestSelectEpochMinimumDelay(t *testing.T) {
	const start = int64(1_800_000_000_000_000_000)
	at := func(id, off, delay int64, secs float64) Sample {
		c := start + int64(secs*1e9)
		return Sample{ServerID: id, TNs: c, OffsetNs: off, DelayNs: delay, UncertaintyNs: (delay + 1) / 2, CenterNs: c, Stratum: 1}
	}
	samples := []Sample{
		// server 1 at 1 s: the minimum delay in the window wins; a smaller
		// delay outside the window does not.
		at(1, 10, 900, 0), at(1, 20, 300, 4), at(1, 30, 500, 8), at(1, 40, 100, 30),
		// server 2 at 64 s: its only sample.
		at(2, 50, 700, 0.4),
		// server 3: all outside the window, the minimum delay is kept.
		at(3, 60, 400, 20), at(3, 70, 200, 40),
		// server 4: tie on delay goes to the earliest.
		at(4, 80, 300, 2), at(4, 90, 300, 1),
	}
	// server 5: an unhealthy in-window sample loses to a healthy one with
	// a larger delay.
	bad := at(5, 100, 50, 1)
	bad.LI = 3
	samples = append(samples, bad, at(5, 110, 600, 5))

	sel, counts := SelectEpoch(start, samples)
	got := map[int64]int64{}
	for _, s := range sel {
		got[s.ServerID] = s.OffsetNs
	}
	assert.Equal(t, map[int64]int64{1: 20, 2: 50, 3: 70, 4: 90, 5: 110}, got)
	assert.Equal(t, map[int64]int{1: 4, 2: 1, 3: 2, 4: 2, 5: 2}, counts)
	for i := 1; i < len(sel); i++ {
		assert.Less(t, sel[i-1].ServerID, sel[i].ServerID)
	}

	// Mixed rates: a 1 s server against a 64 s reference compares its
	// in-window minimum-delay sample; no duplicate_sample any more.
	rs := ModeB(start, 2, sel)
	var r1 Result
	for _, r := range rs {
		if r.ServerID == 1 {
			r1 = r
		}
		assert.NotEqual(t, ReasonDuplicate, r.Reason)
	}
	require.NotNil(t, r1.DeltaNs)
	assert.Equal(t, int64(20-50), *r1.DeltaNs)
	assert.Equal(t, int64(150+350), *r1.UNs)

	sel, counts = SelectEpoch(start, nil)
	assert.Empty(t, sel)
	assert.Empty(t, counts)
}
