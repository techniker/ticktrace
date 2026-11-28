package gnssenv

import (
	"encoding/json"
	"math"
	"math/rand"
	"sort"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/store"
)

// A synthetic sky: per system a few satellites at fixed positions, C/N0
// rising with elevation (normal sky). drop lowers the C/N0 of the groups
// named, by dB.
type sat struct {
	sys    string
	sv     int
	el, az int
}

var sky = []sat{
	{"GPS", 1, 70, 20}, {"GPS", 2, 50, 120}, {"GPS", 3, 35, 200}, {"GPS", 4, 25, 300}, {"GALILEO", 5, 60, 80}, {"GALILEO", 6, 20, 160},
	{"GLONASS", 7, 65, 10}, {"GLONASS", 8, 45, 100}, {"GLONASS", 9, 30, 220}, {"GLONASS", 10, 18, 330},
	{"BEIDOU", 11, 75, 40}, {"BEIDOU", 12, 55, 140}, {"BEIDOU", 13, 40, 250}, {"BEIDOU", 14, 22, 310},
}

func normalCN0(el int) int { return 30 + int(math.Round(18*math.Sin(float64(el)*math.Pi/180))) }

const tBase = int64(1795515060) * 1e9

func epoch(i int, drop map[Group]int, sats []sat) Epoch {
	t := tBase + int64(i)*60e9
	ep := Epoch{TNs: t}
	for _, s := range sats {
		cn := normalCN0(s.el)
		g, _ := GroupOf(s.sys)
		cn -= drop[g]
		ep.Obs = append(ep.Obs, Obs{TNs: t, System: s.sys, SV: s.sv, El: s.el, Az: s.az, CN0: cn, Locked: true, Source: "poll"})
	}
	return ep
}

// baselineOf builds baseline cells from observations as the SQL does
// (median of locked observations per cell, and per elevation bin).
func baselineOf(obs []Obs) []store.GNSSBaselineCell {
	type k struct {
		sys    string
		el, az int
	}
	vals := map[k][]float64{}
	for _, o := range obs {
		if !o.Locked || o.El < 0 {
			continue
		}
		eb, ab := CellOf(o.El, o.Az)
		vals[k{o.System, eb, ab}] = append(vals[k{o.System, eb, ab}], float64(o.CN0))
		vals[k{o.System, eb, -1}] = append(vals[k{o.System, eb, -1}], float64(o.CN0))
	}
	var out []store.GNSSBaselineCell
	for key, v := range vals {
		out = append(out, store.GNSSBaselineCell{System: key.sys, ElBin: key.el, AzBin: key.az, CN0: Median(v), N: len(v)})
	}
	return out
}

func normalBaseline() *Baseline {
	var obs []Obs
	for i := 0; i < MinCellSamples; i++ {
		obs = append(obs, epoch(i, nil, sky).Obs...)
	}
	return NewBaseline(baselineOf(obs), MinCellSamples)
}

func TestGroupsAndCells(t *testing.T) {
	for sys, g := range map[string]Group{"GPS": L1, "galileo": L1, "SBAS": L1, "WAAS": L1, "EGNOS": L1, "QZSS": L1, "GLONASS": G1, "BEIDOU": B1} {
		got, ok := GroupOf(sys)
		assert.True(t, ok, sys)
		assert.Equal(t, g, got, sys)
	}
	_, ok := GroupOf("LBAND")
	assert.False(t, ok)
	for _, c := range []struct{ el, az, eb, ab int }{{0, 0, 0, 0}, {4, 9, 0, 0}, {5, 10, 1, 1}, {89, 359, 17, 35}, {90, 360, 17, 0}, {-3, -10, 0, 35}} {
		eb, ab := CellOf(c.el, c.az)
		assert.Equal(t, []int{c.eb, c.ab}, []int{eb, ab}, "%+v", c)
	}
	assert.InDelta(t, 2.5, Quantile([]float64{4, 1, 3, 2}, 0.5), 1e-9)
	assert.True(t, math.IsNaN(Median(nil)))
}

func TestIndexNormalSkyIsZero(t *testing.T) {
	p := Index(epoch(100, nil, sky), normalBaseline())
	assert.Equal(t, map[Group]float64{L1: 0, G1: 0, B1: 0}, p.Values)
	assert.Equal(t, map[Group]int{L1: 6, G1: 4, B1: 4}, p.N)
	assert.Equal(t, 14, p.Locked)
}

// runDetector feeds epochs and collects the last state of every event.
func runDetector(t *testing.T, d *Detector, b *Baseline, eps []Epoch) []Event {
	t.Helper()
	byStart := map[int64]Event{}
	var order []int64
	for _, ep := range eps {
		for _, e := range d.Step(Index(ep, b), -1) {
			if _, ok := byStart[e.StartNs]; !ok {
				order = append(order, e.StartNs)
			}
			byStart[e.StartNs] = e
		}
		// The state survives a round trip through JSON (stored between runs).
		raw, err := json.Marshal(d)
		require.NoError(t, err)
		*d = Detector{}
		require.NoError(t, json.Unmarshal(raw, d))
	}
	var out []Event
	for _, s := range order {
		out = append(out, byStart[s])
	}
	return out
}

func scenario(normalBefore, dropped, normalAfter int, drop map[Group]int, sats []sat) []Epoch {
	var eps []Epoch
	i := 0
	for ; i < normalBefore; i++ {
		eps = append(eps, epoch(i, nil, sats))
	}
	for ; i < normalBefore+dropped; i++ {
		eps = append(eps, epoch(i, drop, sats))
	}
	for ; i < normalBefore+dropped+normalAfter; i++ {
		eps = append(eps, epoch(i, nil, sats))
	}
	return eps
}

func TestScenarioWidebandDrop(t *testing.T) {
	var d Detector
	evs := runDetector(t, &d, normalBaseline(), scenario(5, 4, 4, map[Group]int{L1: 8, G1: 8, B1: 9}, sky))
	require.Len(t, evs, 1)
	e := evs[0]
	assert.Equal(t, KindWideband, e.Kind)
	assert.Equal(t, []Group{L1, G1, B1}, e.Groups)
	assert.Equal(t, -9.0, e.WorstDB)
	assert.Equal(t, tBase+5*60e9, e.StartNs, "starts at the first low observation")
	assert.Equal(t, tBase+9*60e9, e.EndNs, "ends where recovery began")
	assert.False(t, e.Open())
	assert.Equal(t, "Wideband interference suspected", e.Title())
	assert.Equal(t, "C/N0 fell 9 dB on all signals for 7 observations", e.Summary())
	assert.Nil(t, d.Event)
}

func TestScenarioNarrowbandOneGroup(t *testing.T) {
	var d Detector
	evs := runDetector(t, &d, normalBaseline(), scenario(5, 5, 0, map[Group]int{G1: 12}, sky))
	require.Len(t, evs, 1)
	e := evs[0]
	assert.True(t, e.Open())
	assert.Equal(t, KindNarrowband, e.Kind)
	assert.Equal(t, []Group{G1}, e.Groups)
	assert.Equal(t, []Group{L1, G1, B1}, e.Seen)
	assert.Equal(t, "Narrowband interference suspected (G1)", e.Title())
	assert.Equal(t, "C/N0 fell 12 dB on G1 for 5 observations", e.Summary())
	require.NotNil(t, d.Event, "still open")
}

func TestScenarioShortDipOpensNothing(t *testing.T) {
	var d Detector
	assert.Empty(t, runDetector(t, &d, normalBaseline(), scenario(5, 2, 5, map[Group]int{L1: 20, G1: 20, B1: 20}, sky)))
}

func TestScenarioTooFewSatellites(t *testing.T) {
	// Three BeiDou satellites only (and nothing else): no index, no event.
	few := []sat{sky[10], sky[11], sky[12]}
	b := normalBaseline()
	p := Index(epoch(1, map[Group]int{B1: 15}, few), b)
	assert.Empty(t, p.Values)
	var d Detector
	assert.Empty(t, runDetector(t, &d, b, scenario(3, 6, 0, map[Group]int{B1: 15}, few)))
}

func TestScenarioLowAndUnlockedSatellitesIgnored(t *testing.T) {
	low := []sat{{"GPS", 20, 10, 10}, {"GPS", 21, 12, 100}, {"GPS", 22, 5, 200}, {"GPS", 23, 14, 300}}
	ep := epoch(1, nil, low)
	b := NewBaseline(baselineOf(ep.Obs), 1)
	assert.Empty(t, Index(ep, b).Values, "below 15° elevation")
	ep = epoch(1, nil, sky[:4])
	for i := range ep.Obs {
		ep.Obs[i].Locked = false
	}
	assert.Empty(t, Index(ep, normalBaseline()).Values, "not locked")
}

func TestScenarioThinBaseline(t *testing.T) {
	// The cell has too few samples: its elevation bin stands in.
	cells := []store.GNSSBaselineCell{
		{System: "GPS", ElBin: 9, AzBin: 1, CN0: 30, N: MinCellSamples - 1},
		{System: "GPS", ElBin: 9, AzBin: -1, CN0: 44, N: 3 * MinCellSamples},
	}
	b := NewBaseline(cells, MinCellSamples)
	v, ok := b.Lookup("gps", 47, 15)
	require.True(t, ok)
	assert.Equal(t, 44.0, v)
	// Both thin: no baseline there, and the satellite does not count.
	cells[1].N = 2
	b = NewBaseline(cells, MinCellSamples)
	_, ok = b.Lookup("GPS", 47, 15)
	assert.False(t, ok)
	assert.True(t, b.Empty())
	var nb *Baseline
	_, ok = nb.Lookup("GPS", 47, 15)
	assert.False(t, ok)
}

func TestDetectorStaleGapClosesEvent(t *testing.T) {
	b := normalBaseline()
	var d Detector
	eps := scenario(3, 4, 0, map[Group]int{L1: 10, G1: 10, B1: 10}, sky)
	late := epoch(200, map[Group]int{L1: 10, G1: 10, B1: 10}, sky)
	evs := runDetector(t, &d, b, append(eps, late))
	require.Len(t, evs, 1)
	assert.Equal(t, eps[len(eps)-1].TNs, evs[0].EndNs, "closed at the last observation before the gap")
	assert.Nil(t, d.Event)
}

func TestDetectorLocksAndUsedDropped(t *testing.T) {
	b := normalBaseline()
	var d Detector
	for i := 0; i < 5; i++ {
		d.Step(Index(epoch(i, nil, sky), b), 20)
	}
	var last []Event
	for i := 5; i < 9; i++ {
		ep := epoch(i, map[Group]int{L1: 10, G1: 10, B1: 10}, sky)
		for j := 0; j < 6; j++ {
			ep.Obs[j].Locked = false // some locks lost
		}
		last = d.Step(Index(ep, b), 12)
	}
	require.Len(t, last, 1)
	assert.True(t, last[0].LocksDropped)
	assert.True(t, last[0].UsedDropped)
	assert.Equal(t, 14, last[0].RefLocked)
	assert.Equal(t, 20, last[0].RefUsed)
}

func TestSingleBandKind(t *testing.T) {
	gpsOnly := sky[:6]
	var d Detector
	evs := runDetector(t, &d, normalBaseline(), scenario(3, 4, 0, map[Group]int{L1: 7}, gpsOnly))
	require.Len(t, evs, 1)
	assert.Equal(t, KindSingleBand, evs[0].Kind)
	assert.Equal(t, "Interference suspected (L1; no other band observed)", evs[0].Title())
}

func f(v float64) *float64 { return &v }

func cellStat(sys string, el, az, n, nl int, med float64, rms *float64, prn int) store.GNSSCellStat {
	return store.GNSSCellStat{System: sys, ElBin: el, AzBin: az, N: n, NLocked: nl, MedianCN0: f(med), PRResRMS: rms, PRResN: prn}
}

func TestScenarioObstructionAndMultipathCells(t *testing.T) {
	refs := []store.GNSSElBinStat{{System: "GPS", ElBin: 4, P90: 42, N: 500}, {System: "GALILEO", ElBin: 4, P90: 40, N: 500}}
	cells := []store.GNSSCellStat{
		cellStat("GPS", 4, 0, 100, 98, 41, f(10), 90),      // clear
		cellStat("GPS", 4, 1, 100, 99, 40, f(12), 90),      // clear
		cellStat("GPS", 4, 2, 100, 60, 27, f(11), 50),      // fixed obstruction: -15 dB, 60 % locked
		cellStat("GPS", 4, 3, 100, 97, 37, f(40), 90),      // multipath: -5 dB, residual RMS 4x
		cellStat("GPS", 4, 4, 100, 30, 40, nil, 0),         // rarely locked at all: obstruction
		cellStat("GPS", 4, 5, 5, 5, 20, nil, 0),            // thin
		cellStat("GALILEO", 4, 3, 100, 100, 35, f(40), 90), // joins cell (4,3)
	}
	m := SkyMap(cells, refs, MinCellSamples)
	byAz := map[int]MapCell{}
	for _, c := range m {
		byAz[c.AzBin] = c
	}
	assert.Empty(t, byAz[0].Class)
	assert.Empty(t, byAz[1].Class)
	assert.Equal(t, ClassObstruction, byAz[2].Class)
	assert.Equal(t, 15.0, *byAz[2].DeficitDB)
	assert.Equal(t, 0.6, byAz[2].LockRatio)
	assert.Equal(t, ClassMultipath, byAz[3].Class)
	assert.Equal(t, 5.0, *byAz[3].DeficitDB, "GPS 5 dB and Galileo 5 dB, weighted")
	assert.Equal(t, []string{"GALILEO", "GPS"}, byAz[3].Systems)
	assert.Equal(t, ClassObstruction, byAz[4].Class)
	assert.True(t, byAz[5].Thin)
	assert.Empty(t, byAz[5].Class)
	assert.Nil(t, byAz[4].PRResRMS)
	w := WorstCells(m, 2)
	require.Len(t, w, 2)
	assert.Equal(t, 2, w[0].AzBin)
	assert.Equal(t, 3, w[1].AzBin)
}

func TestRepeatability(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	geom := map[string][]ResPoint{}
	noise := map[string][]ResPoint{}
	for sv := 1; sv <= 4; sv++ {
		k := strconv.Itoa(sv)
		for i := 0; i < 120; i++ {
			pattern := 3 * math.Sin(float64(i)/7+float64(sv))
			for _, dayN := range []int64{0, 1} {
				tn := tBase + dayN*SiderealDayS*1e9 + int64(i)*60e9
				geom[k] = append(geom[k], ResPoint{TNs: tn, Res: pattern + 0.2*rng.NormFloat64()})
				noise[k] = append(noise[k], ResPoint{TNs: tn, Res: rng.NormFloat64()})
			}
		}
	}
	r, ok := Repeatability(geom)
	require.True(t, ok)
	assert.Greater(t, r.Value, 0.9)
	assert.Equal(t, 4, r.Sats)
	r, ok = Repeatability(noise)
	require.True(t, ok)
	assert.Less(t, math.Abs(r.Value), 0.3)
	_, ok = Repeatability(map[string][]ResPoint{"1": geom["1"]})
	assert.False(t, ok, "one satellite is not enough")
}

func TestScenarioUniformCN0Spoof(t *testing.T) {
	// Every satellite at about the same C/N0 regardless of elevation.
	var recent []Epoch
	for i := 0; i < HintEpochs; i++ {
		ep := epoch(i, nil, sky)
		for j := range ep.Obs {
			ep.Obs[j].CN0 = 45 + (j % 2)
		}
		recent = append(recent, ep)
	}
	h := SpreadHint(recent)
	assert.Equal(t, HintIndication, h.Status)
	assert.Equal(t, 14.0, h.Values["sats"])
	assert.Less(t, h.Values["iqr_db"], SpreadIQRMaxDB)
	base := 0.8
	e := ElevationHint(recent, &base)
	assert.Equal(t, HintIndication, e.Status, e.Detail)

	// The normal sky: no indication from either.
	var normal []Epoch
	for i := 0; i < HintEpochs; i++ {
		normal = append(normal, epoch(i, nil, sky))
	}
	assert.Equal(t, HintNone, SpreadHint(normal).Status)
	assert.Equal(t, HintNone, ElevationHint(normal, &base).Status)
	rho, ok := MedianRho(normal)
	require.True(t, ok)
	assert.Greater(t, rho, 0.9)
	assert.Equal(t, HintUnavailable, ElevationHint(normal, nil).Status)
	assert.Equal(t, HintUnavailable, SpreadHint([]Epoch{epoch(1, nil, sky[:3])}).Status)
}

func TestPositionAndDeltaHints(t *testing.T) {
	var pos []LatLon
	for i := 0; i < 20; i++ {
		pos = append(pos, LatLon{Lat: 50 + float64(i%3)*1e-6, Lon: 8})
	}
	h := PositionHint(pos)
	assert.Equal(t, HintNone, h.Status)
	assert.NotContains(t, h.Detail, "50.0", "no coordinate in the text")
	jumped := append(pos, LatLon{Lat: 50.001, Lon: 8}) // about 111 m north
	h = PositionHint(jumped)
	assert.Equal(t, HintIndication, h.Status)
	assert.InDelta(t, 111, h.Values["distance_m"], 2)
	assert.Equal(t, HintUnavailable, PositionHint(nil).Status)

	var before []DeltaPt
	for i := 0; i < 50; i++ {
		before = append(before, DeltaPt{DeltaNs: float64(1000 + (i%5)*20), UNs: 100})
	}
	steady := []DeltaPt{{1010, 100}, {1030, 100}, {990, 100}}
	assert.Equal(t, HintNone, DeltaHint(steady, before, "reference server").Status)
	stepped := []DeltaPt{{50000, 100}, {50100, 100}, {49900, 100}}
	d := DeltaHint(stepped, before, "reference server")
	assert.Equal(t, HintIndication, d.Status)
	assert.Contains(t, d.Detail, "µs")
	assert.Equal(t, HintUnavailable, DeltaHint(nil, before, "ensemble median").Status)
}

func TestRanksAndIQR(t *testing.T) {
	assert.Equal(t, []float64{1.5, 1.5, 3, 4}, ranks([]float64{2, 2, 5, 9}))
	assert.InDelta(t, 2, IQR([]float64{1, 2, 3, 4, 5}), 1e-9)
}

func TestCoverage(t *testing.T) {
	var times []store.GNSSObsTime
	for i := 0; i < 10; i++ {
		times = append(times, store.GNSSObsTime{TNs: tBase + int64(i)*60e9, Poll: i%2 == 0})
	}
	times = append(times, store.GNSSObsTime{TNs: tBase + 3600e9, Poll: true})
	c := CoverageOf(times, 180)
	assert.Equal(t, 11, c.Observations)
	assert.Equal(t, 1, c.Gaps)
	assert.Equal(t, 3060.0, c.LargestGapS)
	assert.Equal(t, 0.55, c.PollShare)
	assert.Equal(t, 0.45, c.HistoryShare)
	assert.Equal(t, Coverage{}, CoverageOf(nil, 180))
	assert.Equal(t, 180.0, GapThresholdS(30))
	assert.Equal(t, 300.0, GapThresholdS(100))
}

func TestWorstSatsAndViews(t *testing.T) {
	w := WorstSats([]store.GNSSSatResidual{{System: "GPS", SV: 1, MedianDB: -2, N: 100}, {System: "GPS", SV: 2, MedianDB: -7.26, N: 100},
		{System: "GPS", SV: 3, MedianDB: 1, N: 100}, {System: "GPS", SV: 4, MedianDB: -9, N: 3}}, 5)
	require.Len(t, w, 2)
	assert.Equal(t, SatResidual{System: "GPS", SV: 2, MedianDB: -7.3, N: 100}, w[0])

	end := int64(5)
	v := ViewOf(store.GNSSEvent{ID: 3, StartNs: 1, EndNs: &end, LastNs: 4, WorstDB: -8, Groups: []string{"L1", "G1", "B1"},
		Seen: []string{"L1", "G1", "B1"}, Kind: KindWideband, NObs: 3})
	assert.False(t, v.Open)
	assert.Equal(t, "C/N0 fell 8 dB on all signals for 3 observations", v.Summary)
	assert.Equal(t, "5", *v.EndNs)
	assert.Equal(t, "C/N0 −8 dB · all signals", AlertOf(store.GNSSEvent{WorstDB: -8.04, Kind: KindWideband, Groups: []string{"L1"}}))
	assert.Equal(t, "C/N0 −6.5 dB · G1", AlertOf(store.GNSSEvent{WorstDB: -6.5, Kind: KindNarrowband, Groups: []string{"G1"}}))
}

func TestUsedAtAndBaselineDays(t *testing.T) {
	pts := []store.DeviceAPIPoint{{AtNs: 100e9, Value: 10}, {AtNs: 160e9, Value: 12}}
	assert.Equal(t, 12, usedAt(pts, 150e9))
	assert.Equal(t, 10, usedAt(pts, 110e9))
	assert.Equal(t, -1, usedAt(pts, 1000e9))
	assert.Equal(t, -1, usedAt(nil, 1))
	for _, v := range []string{"2", "31", "x", ""} {
		_, err := ValidBaselineDays(v)
		assert.Error(t, err, v)
	}
	d, err := ValidBaselineDays(" 7 ")
	require.NoError(t, err)
	assert.Equal(t, 7, d)
	_, ok := WindowDur("30d")
	assert.False(t, ok)
	w, ok := WindowDur("7d")
	require.True(t, ok)
	assert.Equal(t, 7*24*time.Hour, w)
	assert.Equal(t, time.Minute, timelineBucket(24*time.Hour))
	assert.Equal(t, 20*time.Minute, timelineBucket(14*24*time.Hour))
}

func TestEpochsSorted(t *testing.T) {
	obs := []Obs{{TNs: 3}, {TNs: 1}, {TNs: 3}, {TNs: 2}}
	eps := Epochs(obs)
	ts := []int64{}
	for _, e := range eps {
		ts = append(ts, e.TNs)
	}
	assert.True(t, sort.SliceIsSorted(ts, func(i, j int) bool { return ts[i] < ts[j] }))
	assert.Len(t, eps, 3)
	assert.Len(t, eps[2].Obs, 2)
}
