package series

import (
	"context"
	"math"
	"runtime"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/scheduler"
	"sixtopia.net/ticktrace/internal/stats"
	"sixtopia.net/ticktrace/internal/store"
)

// Realistic clock: ~1.795e18 ns, aligned to an hour so epoch and hour grids
// are easy to reason about. k0 is the epoch index of base.
var (
	base = int64(1_795_000_000_000_000_000) - int64(1_795_000_000_000_000_000)%int64(time.Hour)
	k0   = scheduler.Index(base)
)

type fakeStore struct {
	ret      map[store.Series]time.Duration
	samples  []store.EpochOffset
	deltas   []store.EpochDelta
	cycles   []store.Cycle
	cyclesBy map[int64][]store.Cycle // per-server cycles; f.cycles for servers not listed
	sawSNMP  [2]int64
	sampAgg  []store.AggRow
	compAgg  []store.ComparisonAggRow
	target   *store.SNMPTarget
	metrics  []store.SNMPMetricPoint
	sawAgg   string
	sawBound [2]int64
	timed    []store.TimedOffset // SampleOffsets rows (sub-epoch series)
}

func (f *fakeStore) CycleIntervalRange(_ context.Context, id int64, from, to int64) (int, int, bool, error) {
	cs, _ := f.Cycles(context.Background(), id, from, to)
	lo, hi, unknown := 0, 0, false
	for _, c := range cs {
		iv := c.IntervalS
		if iv == 0 {
			iv = c.Mult * scheduler.EpochS
		}
		if iv == 0 {
			unknown = true
			continue
		}
		if lo == 0 || iv < lo {
			lo = iv
		}
		hi = max(hi, iv)
	}
	return lo, hi, unknown, nil
}
func (f *fakeStore) SampleOffsets(_ context.Context, _ int64, from, to int64) ([]store.TimedOffset, error) {
	var out []store.TimedOffset
	for _, r := range f.timed {
		if r.TNs >= from && r.TNs < to {
			out = append(out, r)
		}
	}
	return out, nil
}

func (f *fakeStore) Retention(context.Context) (map[store.Series]time.Duration, error) {
	return f.ret, nil
}
func (f *fakeStore) SampleEpochOffsets(_ context.Context, _ int64, from, to int64) ([]store.EpochOffset, error) {
	f.sawBound = [2]int64{from, to}
	var out []store.EpochOffset
	for _, s := range f.samples {
		if s.Epoch >= from && s.Epoch < to {
			out = append(out, s)
		}
	}
	return out, nil
}
func (f *fakeStore) ComparisonEpochDeltas(_ context.Context, _ int64, _ string, from, to int64) ([]store.EpochDelta, error) {
	var out []store.EpochDelta
	for _, s := range f.deltas {
		if s.Epoch >= from && s.Epoch < to {
			out = append(out, s)
		}
	}
	return out, nil
}
func (f *fakeStore) Cycles(_ context.Context, id int64, from, to int64) ([]store.Cycle, error) {
	var out []store.Cycle
	src := f.cycles
	if c, ok := f.cyclesBy[id]; ok {
		src = c
	}
	for _, c := range src {
		if c.Epoch >= from && c.Epoch < to {
			out = append(out, c)
		}
	}
	return out, nil
}
func (f *fakeStore) HasSNMPIntBetween(_ context.Context, _ int64, _, _ string, lo, hi int64) (bool, error) {
	for _, p := range f.metrics {
		if p.Int != nil && p.AtNs >= lo && p.AtNs < hi {
			return true, nil
		}
	}
	return false, nil
}
func (f *fakeStore) EarliestSampleNs(_ context.Context, _, lo, hi int64) (int64, bool, error) {
	var ns []int64
	for _, s := range f.samples {
		ns = append(ns, scheduler.Start(s.Epoch))
	}
	return earliestOf(ns, lo, hi)
}
func (f *fakeStore) EarliestComparisonNs(_ context.Context, _ int64, _ string, lo, hi int64) (int64, bool, error) {
	var ns []int64
	for _, d := range f.deltas {
		ns = append(ns, scheduler.Start(d.Epoch))
	}
	return earliestOf(ns, lo, hi)
}
func earliestOf(ns []int64, lo, hi int64) (int64, bool, error) {
	best, ok := int64(0), false
	for _, n := range ns {
		if n >= lo && n < hi && (!ok || n < best) {
			best, ok = n, true
		}
	}
	return best, ok, nil
}
func (f *fakeStore) SampleAgg(_ context.Context, _ int64, bucket string, _, _ int64) ([]store.AggRow, error) {
	f.sawAgg = bucket
	return f.sampAgg, nil
}
func (f *fakeStore) ComparisonAgg(_ context.Context, _ int64, _, bucket string, _, _ int64) ([]store.ComparisonAggRow, error) {
	f.sawAgg = bucket
	return f.compAgg, nil
}
func (f *fakeStore) GetSNMPTarget(context.Context, int64) (store.SNMPTarget, bool, error) {
	if f.target == nil {
		return store.SNMPTarget{}, false, nil
	}
	return *f.target, true, nil
}
func (f *fakeStore) SNMPMetricSeries(_ context.Context, _ int64, key, idx string, from, to int64) ([]store.SNMPMetricPoint, error) {
	f.sawSNMP = [2]int64{from, to}
	if key != "mbgLtNgNtpRefclockOffset" || idx != "0" {
		return nil, nil
	}
	var out []store.SNMPMetricPoint
	for _, p := range f.metrics {
		if p.AtNs >= from && p.AtNs < to {
			out = append(out, p)
		}
	}
	return out, nil
}

// fullRetention keeps every series for 90 days.
func fullRetention() map[store.Series]time.Duration {
	return map[store.Series]time.Duration{
		store.SeriesNTPSample: 90 * 24 * time.Hour, store.SeriesComparison: 90 * 24 * time.Hour,
		store.SeriesSNMPMetric: 90 * 24 * time.Hour,
	}
}

func nowAt(ns int64) func() int64 { return func() int64 { return ns } }

func epochNs(k int64) int64 { return scheduler.Start(k) }

func TestOffsetSeriesOnEpochGrid(t *testing.T) {
	f := &fakeStore{ret: fullRetention()}
	// Epochs k0..k0+9 attempted; epochs +3 and +4 have no sample.
	for i := int64(0); i < 10; i++ {
		f.cycles = append(f.cycles, store.Cycle{Epoch: k0 + i})
		if i != 3 && i != 4 {
			f.samples = append(f.samples, store.EpochOffset{Epoch: k0 + i, OffsetNs: 1_000_000 * (i + 1)})
		}
	}
	s, err := buildAt(context.Background(), f, 1, KindOffset, epochNs(k0), epochNs(k0+10), nowAt(base+int64(time.Hour)))
	require.NoError(t, err)
	require.Len(t, s.X, 10)
	require.Equal(t, 2, s.Gaps)
	require.True(t, math.IsNaN(s.X[3]) && math.IsNaN(s.X[4]))
	require.Equal(t, 0.001, s.X[0])
	require.Equal(t, 0.010, s.X[9])
	require.Equal(t, 64.0, s.Tau0S)
	require.Equal(t, 64.0, s.Tau0OrigS)
	require.Equal(t, epochNs(k0), s.StartNs)
	require.Equal(t, "raw", s.Source)
	require.Equal(t, "monitor", s.Domain)
}

func TestEdgeGapsTrimmedAndNotCounted(t *testing.T) {
	f := &fakeStore{ret: fullRetention()}
	for i := int64(0); i < 10; i++ {
		f.cycles = append(f.cycles, store.Cycle{Epoch: k0 + i})
	}
	f.samples = []store.EpochOffset{{Epoch: k0 + 2, OffsetNs: 5}, {Epoch: k0 + 4, OffsetNs: 7}}
	s, err := buildAt(context.Background(), f, 1, KindOffset, epochNs(k0), epochNs(k0+10), nowAt(base+int64(time.Hour)))
	require.NoError(t, err)
	require.Len(t, s.X, 3)
	require.Equal(t, 1, s.Gaps)
	require.Equal(t, epochNs(k0+2), s.StartNs)
}

func TestNanosecondPrecisionOnRealisticClock(t *testing.T) {
	f := &fakeStore{ret: fullRetention()}
	f.cycles = []store.Cycle{{Epoch: k0}, {Epoch: k0 + 1}}
	f.samples = []store.EpochOffset{{Epoch: k0, OffsetNs: 123_456_789}, {Epoch: k0 + 1, OffsetNs: -987}}
	s, err := buildAt(context.Background(), f, 1, KindOffset, epochNs(k0), epochNs(k0+2), nowAt(base+int64(time.Hour)))
	require.NoError(t, err)
	require.Equal(t, 0.123456789, s.X[0])
	require.Equal(t, -9.87e-7, s.X[1])
}

func TestDecimationPicksSamples(t *testing.T) {
	f := &fakeStore{ret: fullRetention()}
	// Epochs 0..39 every epoch (multiplier 1), then every 4th (multiplier 4).
	val := func(i int64) int64 { return 1000 + i*7 }
	var want []float64
	add := func(i int64) {
		f.cycles = append(f.cycles, store.Cycle{Epoch: k0 + i})
		f.samples = append(f.samples, store.EpochOffset{Epoch: k0 + i, OffsetNs: val(i)})
	}
	// Align so that residue class 0 relative to absolute epoch index is used:
	// shift to the first epoch whose index is divisible by 4.
	shift := (4 - k0%4) % 4
	for i := shift; i < shift+40; i++ {
		add(i)
	}
	for i := shift + 40; i < shift+80; i += 4 {
		add(i)
	}
	for _, sm := range f.samples {
		if sm.Epoch%4 == 0 {
			want = append(want, float64(sm.OffsetNs)/1e9)
		}
	}
	s, err := buildAt(context.Background(), f, 1, KindOffset, epochNs(k0+shift), epochNs(k0+shift+80), nowAt(base+2*int64(time.Hour)))
	require.NoError(t, err)
	require.Equal(t, want, s.X, "exactly the kept residue class's samples, no averaging")
	require.Equal(t, 0, s.Gaps)
	require.Equal(t, 256.0, s.Tau0S)
	require.Equal(t, 64.0, s.Tau0OrigS)
}

func TestUniformMultiplierIsNotADecimation(t *testing.T) {
	f := &fakeStore{ret: fullRetention()}
	// A steady multiplier 2: attempts at every second epoch only.
	shift := k0 % 2
	for i := int64(0); i < 20; i += 2 {
		e := k0 + i - shift
		f.cycles = append(f.cycles, store.Cycle{Epoch: e})
		f.samples = append(f.samples, store.EpochOffset{Epoch: e, OffsetNs: i})
	}
	s, err := buildAt(context.Background(), f, 1, KindOffset, epochNs(k0), epochNs(k0+20), nowAt(base+int64(time.Hour)))
	require.NoError(t, err)
	require.Equal(t, 128.0, s.Tau0S)
	require.Equal(t, 128.0, s.Tau0OrigS, "uniform spacing is not a decimation")
}

func TestIsolatedOutageIsNotAMultiplierChange(t *testing.T) {
	f := &fakeStore{ret: fullRetention()}
	for i := int64(0); i < 30; i++ {
		if i == 10 || i == 11 || i == 12 { // service down for 3 epochs
			continue
		}
		f.cycles = append(f.cycles, store.Cycle{Epoch: k0 + i})
		f.samples = append(f.samples, store.EpochOffset{Epoch: k0 + i, OffsetNs: i})
	}
	s, err := buildAt(context.Background(), f, 1, KindOffset, epochNs(k0), epochNs(k0+30), nowAt(base+int64(time.Hour)))
	require.NoError(t, err)
	require.Equal(t, 64.0, s.Tau0S)
	require.Equal(t, 3, s.Gaps)
}

func TestMultiplierFromSamplesWhenNoCycles(t *testing.T) {
	f := &fakeStore{ret: fullRetention()}
	shift := (4 - k0%4) % 4
	for i := int64(0); i < 40; i += 4 {
		f.samples = append(f.samples, store.EpochOffset{Epoch: k0 + shift + i, OffsetNs: i})
	}
	s, err := buildAt(context.Background(), f, 1, KindOffset, epochNs(k0), epochNs(k0+60), nowAt(base+int64(time.Hour)))
	require.NoError(t, err)
	require.Equal(t, 256.0, s.Tau0S)
	require.Len(t, s.X, 10)
	require.Equal(t, 0, s.Gaps)
}

func TestAggSourceBeyondRawRetention(t *testing.T) {
	f := &fakeStore{ret: fullRetention()}
	f.ret[store.SeriesNTPSample] = 2 * 24 * time.Hour
	h := int64(time.Hour)
	// Buckets at hours 0,1,3 of the window (hour 2 missing).
	f.sampAgg = []store.AggRow{
		{BucketNs: base, MinDelayOffsetNs: 1_500_000},
		{BucketNs: base + h, MinDelayOffsetNs: -2_000_000},
		{BucketNs: base + 3*h, MinDelayOffsetNs: 4_000_000},
	}
	now := base + 10*24*h
	s, err := buildAt(context.Background(), f, 1, KindOffset, base, base+4*h, nowAt(now))
	require.NoError(t, err)
	require.Equal(t, "agg_1h", s.Source)
	require.Equal(t, "1h", f.sawAgg)
	require.Equal(t, 3600.0, s.Tau0S)
	require.Equal(t, 3600.0, s.Tau0OrigS)
	require.Equal(t, base, s.StartNs)
	require.Equal(t, 1, s.Gaps)
	require.Equal(t, 0.0015, s.X[0])
	require.Equal(t, -0.002, s.X[1])
	require.True(t, math.IsNaN(s.X[2]))
	require.Equal(t, 0.004, s.X[3])
}

func TestRawUsedWhenWindowWithinRetention(t *testing.T) {
	f := &fakeStore{ret: fullRetention()}
	f.ret[store.SeriesNTPSample] = 2 * 24 * time.Hour
	f.cycles = []store.Cycle{{Epoch: k0}}
	f.samples = []store.EpochOffset{{Epoch: k0, OffsetNs: 1}}
	s, err := buildAt(context.Background(), f, 1, KindOffset, epochNs(k0), epochNs(k0+1), nowAt(base+24*int64(time.Hour)))
	require.NoError(t, err)
	require.Equal(t, "raw", s.Source)
	require.Empty(t, f.sawAgg)
}

func TestForeverRetentionAlwaysRaw(t *testing.T) {
	f := &fakeStore{ret: map[store.Series]time.Duration{store.SeriesNTPSample: 0}}
	f.cycles = []store.Cycle{{Epoch: k0}}
	f.samples = []store.EpochOffset{{Epoch: k0, OffsetNs: 1}}
	s, err := buildAt(context.Background(), f, 1, KindOffset, epochNs(k0), epochNs(k0+1), nowAt(base+3000*24*int64(time.Hour)))
	require.NoError(t, err)
	require.Equal(t, "raw", s.Source)
}

func TestDeltaSeriesExcludesGaps(t *testing.T) {
	f := &fakeStore{ret: fullRetention()}
	ref := int64(9)
	for i := int64(0); i < 6; i++ {
		f.cycles = append(f.cycles, store.Cycle{Epoch: k0 + i})
		if i == 2 { // comparison gap row: the store excludes it
			continue
		}
		f.deltas = append(f.deltas, store.EpochDelta{Epoch: k0 + i, RefServerID: &ref, DeltaNs: 2_000_000 + i})
	}
	s, err := buildAt(context.Background(), f, 1, KindDeltaReference, epochNs(k0), epochNs(k0+6), nowAt(base+int64(time.Hour)))
	require.NoError(t, err)
	require.Len(t, s.X, 6)
	require.Equal(t, 1, s.Gaps)
	require.True(t, math.IsNaN(s.X[2]), "gap row is NaN, not 0")
	require.Equal(t, 0.002000001, s.X[1])
	require.Equal(t, "monitor", s.Domain)
}

func TestDeltaReferenceUsesDominantReference(t *testing.T) {
	f := &fakeStore{ret: fullRetention()}
	a, b := int64(9), int64(10)
	for i := int64(0); i < 6; i++ {
		f.cycles = append(f.cycles, store.Cycle{Epoch: k0 + i})
		r := &a
		if i >= 4 {
			r = &b
		}
		f.deltas = append(f.deltas, store.EpochDelta{Epoch: k0 + i, RefServerID: r, DeltaNs: i})
	}
	s, err := buildAt(context.Background(), f, 1, KindDeltaReference, epochNs(k0), epochNs(k0+6), nowAt(base+int64(time.Hour)))
	require.NoError(t, err)
	require.Len(t, s.X, 4, "rows of the minority reference are not spliced in")
}

func TestDeltaEnsembleAggBeyondRaw(t *testing.T) {
	f := &fakeStore{ret: fullRetention()}
	f.ret[store.SeriesComparison] = 24 * time.Hour
	h := int64(time.Hour)
	f.compAgg = []store.ComparisonAggRow{{AggRow: store.AggRow{BucketNs: base, MinDelayOffsetNs: 5}}}
	s, err := buildAt(context.Background(), f, 1, KindDeltaEnsemble, base, base+h, nowAt(base+30*24*h))
	require.NoError(t, err)
	require.Equal(t, "agg_1h", s.Source)
	require.Equal(t, []float64{5e-9}, s.X)
}

func snmpTarget(iv int) *store.SNMPTarget { return &store.SNMPTarget{PollIntervalS: iv} }

func intPoint(at, ns int64) store.SNMPMetricPoint {
	return store.SNMPMetricPoint{AtNs: at, SNMPMetricRow: store.SNMPMetricRow{Key: "mbgLtNgNtpRefclockOffset", Idx: "0", Int: &ns}}
}

func textPoint(at int64, v string) store.SNMPMetricPoint {
	return store.SNMPMetricPoint{AtNs: at, SNMPMetricRow: store.SNMPMetricRow{Key: "mbgLtNgNtpRefclockOffset", Idx: "0", Text: &v}}
}

func TestSNMPSeriesBinning(t *testing.T) {
	f := &fakeStore{ret: fullRetention(), target: snmpTarget(10)}
	sec := int64(time.Second)
	from := base + 5*sec // window start is not hour aligned: bins are relative to it
	f.metrics = []store.SNMPMetricPoint{
		textPoint(from+1*sec, "9"),        // change-only text rows are ignored
		intPoint(from+1*sec, -1079),       // bin 0
		intPoint(from+4*sec, 500),         // bin 0 again: first wins
		intPoint(from+10*sec, 1),          // bin 1 (exact edge)
		intPoint(from+35*sec, 12_500_000), // bin 3 (bin 2 empty)
		textPoint(from+41*sec, "7"),       // bin 4 has only a text row: NaN
		intPoint(from+52*sec, 1_000_000),  // bin 5
	}
	s, err := buildAt(context.Background(), f, 1, KindSNMPRefclockOffset, from, from+100*sec, nowAt(from+200*sec))
	require.NoError(t, err)
	require.Equal(t, "device_internal", s.Domain)
	require.Equal(t, "raw", s.Source)
	require.False(t, s.HistorySparse)
	require.Equal(t, 10.0, s.Tau0S)
	require.Equal(t, 10.0, s.Tau0OrigS)
	require.Equal(t, from, s.StartNs)
	require.Equal(t, 6, len(s.X))
	require.Equal(t, -1.079e-6, s.X[0])
	require.Equal(t, 1e-9, s.X[1])
	require.True(t, math.IsNaN(s.X[2]))
	require.Equal(t, 12.5e-3, s.X[3])
	require.True(t, math.IsNaN(s.X[4]))
	require.Equal(t, 1e-3, s.X[5])
	require.Equal(t, 2, s.Gaps)
}

func TestSNMPIdenticalPollsEveryBin(t *testing.T) {
	// The poller stores an int row on every poll, also when the value is
	// unchanged: no gaps, no carry-forward needed.
	f := &fakeStore{ret: fullRetention(), target: snmpTarget(60)}
	sec := int64(time.Second)
	for i := int64(0); i < 5; i++ {
		f.metrics = append(f.metrics, intPoint(base+i*60*sec+3*sec, -1079))
	}
	s, err := buildAt(context.Background(), f, 1, KindSNMPRefclockOffset, base, base+300*sec, nowAt(base+int64(time.Hour)))
	require.NoError(t, err)
	require.Len(t, s.X, 5)
	require.Equal(t, 0, s.Gaps)
	require.False(t, s.HistorySparse)
	for _, v := range s.X {
		require.Equal(t, -1.079e-6, v)
	}
}

func TestSNMPHistorySparseLabel(t *testing.T) {
	sec := int64(time.Second)
	win := func(f *fakeStore) Series {
		s, err := buildAt(context.Background(), f, 1, KindSNMPRefclockOffset, base, base+600*sec, nowAt(base+int64(time.Hour)))
		require.NoError(t, err)
		return s
	}
	// Only text rows: no int history at all.
	f := &fakeStore{ret: fullRetention(), target: snmpTarget(60)}
	f.metrics = []store.SNMPMetricPoint{textPoint(base+sec, "1")}
	s := win(f)
	require.True(t, s.HistorySparse)
	require.Empty(t, s.X)

	// The int history starts mid-window, beyond the first poll interval.
	f.metrics = []store.SNMPMetricPoint{intPoint(base+300*sec, 5)}
	s = win(f)
	require.True(t, s.HistorySparse)
	require.Len(t, s.X, 1)

	// An int row inside the first poll interval of the window.
	f.metrics = []store.SNMPMetricPoint{intPoint(base+59*sec, 5)}
	require.False(t, win(f).HistorySparse)

	// An int row within the lookback (max(2 x interval, 1 h)) before the window.
	f.metrics = []store.SNMPMetricPoint{intPoint(base-59*60*sec, 5), intPoint(base+300*sec, 5)}
	require.False(t, win(f).HistorySparse)

	// An int row older than the lookback does not count.
	f.metrics = []store.SNMPMetricPoint{intPoint(base-61*60*sec, 5), intPoint(base+300*sec, 5)}
	require.True(t, win(f).HistorySparse)
}

func TestSNMPNoTarget(t *testing.T) {
	f := &fakeStore{ret: fullRetention()}
	_, err := buildAt(context.Background(), f, 1, KindSNMPRefclockOffset, base, base+int64(time.Hour), nowAt(base))
	require.ErrorIs(t, err, ErrNoSNMPTarget)
}

func TestUnknownKind(t *testing.T) {
	f := &fakeStore{ret: fullRetention()}
	_, err := buildAt(context.Background(), f, 1, Kind("bogus"), base, base+1, nowAt(base))
	require.Error(t, err)
}

func TestEmptyWindow(t *testing.T) {
	f := &fakeStore{ret: fullRetention()}
	s, err := buildAt(context.Background(), f, 1, KindOffset, epochNs(k0), epochNs(k0+5), nowAt(base+int64(time.Hour)))
	require.NoError(t, err)
	require.Empty(t, s.X)
	require.Equal(t, 0, s.Gaps)
}

func recorded(f *fakeStore, epoch int64, mult int, offset int64) {
	f.cycles = append(f.cycles, store.Cycle{Epoch: epoch, Mult: mult})
	f.samples = append(f.samples, store.EpochOffset{Epoch: epoch, OffsetNs: offset})
}

func TestDecimationFromRecordedMultipliers(t *testing.T) {
	f := &fakeStore{ret: fullRetention()}
	shift := (4 - k0%4) % 4
	var want []float64
	// Multiplier 1 for 40 epochs, then 4: the recorded values decide, with
	// no spacing heuristic involved.
	for i := shift; i < shift+40; i++ {
		recorded(f, k0+i, 1, 1000+i*7)
	}
	for i := shift + 40; i < shift+80; i += 4 {
		recorded(f, k0+i, 4, 1000+i*7)
	}
	for _, sm := range f.samples {
		if sm.Epoch%4 == 0 {
			want = append(want, float64(sm.OffsetNs)/1e9)
		}
	}
	s, err := buildAt(context.Background(), f, 1, KindOffset, epochNs(k0+shift), epochNs(k0+shift+80), nowAt(base+2*int64(time.Hour)))
	require.NoError(t, err)
	require.Equal(t, want, s.X)
	require.Equal(t, 256.0, s.Tau0S)
	require.Equal(t, 64.0, s.Tau0OrigS)
	require.False(t, s.IntervalInferred)
}

func TestRecordedMultiplierBeatsSpacing(t *testing.T) {
	// A single recorded multiplier of 2 with an irregular attempt pattern
	// (outages): tau0 is still 128 s and nothing is inferred.
	f := &fakeStore{ret: fullRetention()}
	shift := k0 % 2
	for _, i := range []int64{0, 2, 4, 10, 12, 14, 16} {
		recorded(f, k0-shift+i, 2, i)
	}
	s, err := buildAt(context.Background(), f, 1, KindOffset, epochNs(k0), epochNs(k0+20), nowAt(base+int64(time.Hour)))
	require.NoError(t, err)
	require.Equal(t, 128.0, s.Tau0S)
	require.Equal(t, 128.0, s.Tau0OrigS)
	require.False(t, s.IntervalInferred)
}

func TestHeuristicFallbackIsLabelled(t *testing.T) {
	f := &fakeStore{ret: fullRetention()}
	shift := (4 - k0%4) % 4
	for i := int64(0); i < 40; i += 4 { // NULL mult: history
		f.cycles = append(f.cycles, store.Cycle{Epoch: k0 + shift + i})
		f.samples = append(f.samples, store.EpochOffset{Epoch: k0 + shift + i, OffsetNs: i})
	}
	s, err := buildAt(context.Background(), f, 1, KindOffset, epochNs(k0), epochNs(k0+60), nowAt(base+int64(time.Hour)))
	require.NoError(t, err)
	require.Equal(t, 256.0, s.Tau0S)
	require.True(t, s.IntervalInferred)
}

func TestMixedWindowUsesRecordedAndInfersOnlyNullSpan(t *testing.T) {
	f := &fakeStore{ret: fullRetention()}
	shift := (4 - k0%4) % 4
	// NULL span with steady spacing 1, then recorded multiplier 4.
	for i := shift; i < shift+10; i++ {
		f.cycles = append(f.cycles, store.Cycle{Epoch: k0 + i})
		f.samples = append(f.samples, store.EpochOffset{Epoch: k0 + i, OffsetNs: i})
	}
	for i := shift + 12; i < shift+40; i += 4 {
		recorded(f, k0+i, 4, i)
	}
	s, err := buildAt(context.Background(), f, 1, KindOffset, epochNs(k0+shift), epochNs(k0+shift+40), nowAt(base+int64(time.Hour)))
	require.NoError(t, err)
	require.Equal(t, 256.0, s.Tau0S)
	require.Equal(t, 64.0, s.Tau0OrigS, "the NULL span contributes its inferred multiplier 1")
	require.True(t, s.IntervalInferred)
}

func TestRefServerIDCarried(t *testing.T) {
	f := &fakeStore{ret: fullRetention()}
	a, b := int64(9), int64(10)
	for i := int64(0); i < 6; i++ {
		f.cycles = append(f.cycles, store.Cycle{Epoch: k0 + i})
		r := &a
		if i >= 4 {
			r = &b
		}
		f.deltas = append(f.deltas, store.EpochDelta{Epoch: k0 + i, RefServerID: r, DeltaNs: i})
	}
	s, err := buildAt(context.Background(), f, 1, KindDeltaReference, epochNs(k0), epochNs(k0+6), nowAt(base+int64(time.Hour)))
	require.NoError(t, err)
	require.NotNil(t, s.RefServerID)
	require.Equal(t, a, *s.RefServerID)

	f.ret[store.SeriesComparison] = time.Hour
	f.compAgg = []store.ComparisonAggRow{{AggRow: store.AggRow{BucketNs: base, N: 5}, RefServerID: &b}}
	s, err = buildAt(context.Background(), f, 1, KindDeltaReference, base, base+int64(time.Hour), nowAt(base+30*24*int64(time.Hour)))
	require.NoError(t, err)
	require.Equal(t, "agg_1h", s.Source)
	require.NotNil(t, s.RefServerID)
	require.Equal(t, b, *s.RefServerID)

	e, err := buildAt(context.Background(), &fakeStore{ret: fullRetention()}, 1, KindOffset, epochNs(k0), epochNs(k0+1), nowAt(base))
	require.NoError(t, err)
	require.Nil(t, e.RefServerID)
}

func TestFollowingReferenceSeriesHasNoSchedulingGaps(t *testing.T) {
	// The other servers run at mult 4 with phases p1 and p2; the reference
	// is probed whenever one of them is due and records mult 4. Its series
	// is the regular 256 s grid of one residue class: no scheduling gaps,
	// the probes of the other class are dropped, not averaged.
	f := &fakeStore{ret: fullRetention()}
	ref := int64(9)
	const p1, p2 = 1, 3
	var want []float64
	r := -1
	for e := k0; e < k0+80; e++ {
		if m := int(e % 4); m != p1 && m != p2 {
			continue
		}
		f.cycles = append(f.cycles, store.Cycle{Epoch: e, Mult: 4})
		f.deltas = append(f.deltas, store.EpochDelta{Epoch: e, RefServerID: &ref, DeltaNs: 1000 + e%1000})
	}
	// Residue class with the most deltas, ties to the smallest.
	counts := [4]int{}
	for _, d := range f.deltas {
		counts[d.Epoch%4]++
	}
	r = p1
	if counts[p2] > counts[p1] {
		r = p2
	}
	for _, d := range f.deltas {
		if int(d.Epoch%4) == r {
			want = append(want, float64(d.DeltaNs)/1e9)
		}
	}
	s, err := buildAt(context.Background(), f, 1, KindDeltaReference, epochNs(k0), epochNs(k0+80), nowAt(base+2*int64(time.Hour)))
	require.NoError(t, err)
	require.Equal(t, 256.0, s.Tau0S)
	require.Equal(t, 256.0, s.Tau0OrigS)
	require.Equal(t, 0, s.Gaps)
	require.Equal(t, want, s.X)
	require.False(t, s.IntervalInferred)
}

func TestRawUsedOnlyWhenItReachesWindowStart(t *testing.T) {
	h := int64(time.Hour)
	// Retention was raised recently: it allows the window, but raw data
	// only starts 5 days after the window start.
	young := func() *fakeStore {
		f := &fakeStore{ret: fullRetention()}
		kLate := k0 + 5*24*3600/64
		f.cycles = []store.Cycle{{Epoch: kLate}}
		f.samples = []store.EpochOffset{{Epoch: kLate, OffsetNs: 7}}
		return f
	}
	now := base + 10*24*h

	f := young()
	f.sampAgg = []store.AggRow{{BucketNs: base, MinDelayOffsetNs: 3}}
	s, err := buildAt(context.Background(), f, 1, KindOffset, base, base+6*24*h, nowAt(now))
	require.NoError(t, err)
	require.Equal(t, "agg_1h", s.Source, "the aggregate holds data older than the raw rows")
	require.Equal(t, 3600.0, s.Tau0S)

	// A young server: the aggregate has nothing older, so raw is kept.
	f = young()
	s, err = buildAt(context.Background(), f, 1, KindOffset, base, base+6*24*h, nowAt(now))
	require.NoError(t, err)
	require.Equal(t, "raw", s.Source)
	require.Len(t, s.X, 1)

	// Comparison series follow the same rule.
	f = &fakeStore{ret: fullRetention()}
	ref := int64(2)
	f.deltas = []store.EpochDelta{{Epoch: k0 + 5*24*3600/64, RefServerID: &ref, DeltaNs: 1}}
	f.compAgg = []store.ComparisonAggRow{{AggRow: store.AggRow{BucketNs: base, MinDelayOffsetNs: 4}, RefServerID: &ref}}
	s, err = buildAt(context.Background(), f, 1, KindDeltaReference, base, base+6*24*h, nowAt(now))
	require.NoError(t, err)
	require.Equal(t, "agg_1h", s.Source)

	// Raw reaching the window start (within one epoch) stays raw even if the aggregate has data.
	f = &fakeStore{ret: fullRetention()}
	f.cycles = []store.Cycle{{Epoch: k0}}
	f.samples = []store.EpochOffset{{Epoch: k0, OffsetNs: 1}}
	f.sampAgg = []store.AggRow{{BucketNs: base, MinDelayOffsetNs: 3}}
	s, err = buildAt(context.Background(), f, 1, KindOffset, epochNs(k0)-int64(scheduler.Epoch), epochNs(k0+10), nowAt(now))
	require.NoError(t, err)
	require.Equal(t, "raw", s.Source)
}

func TestWindowBeforeRawHistoryUsesAggregate(t *testing.T) {
	h := int64(time.Hour)
	now := base + 300*24*h
	// Raw history starts 250 days after the window (retention raised late).
	late := k0 + 250*24*3600/64
	mk := func() *fakeStore {
		f := &fakeStore{ret: fullRetention()}
		f.ret[store.SeriesNTPSample] = 365 * 24 * time.Hour
		f.ret[store.SeriesComparison] = 365 * 24 * time.Hour
		f.cycles = []store.Cycle{{Epoch: late}}
		f.samples = []store.EpochOffset{{Epoch: late, OffsetNs: 1}}
		ref := int64(2)
		f.deltas = []store.EpochDelta{{Epoch: late, RefServerID: &ref, DeltaNs: 1}}
		return f
	}
	f := mk()
	f.sampAgg = []store.AggRow{{BucketNs: base, MinDelayOffsetNs: 3}}
	s, err := buildAt(context.Background(), f, 1, KindOffset, base, base+2*h, nowAt(now))
	require.NoError(t, err)
	require.Equal(t, "agg_1h", s.Source)
	require.Equal(t, []float64{3e-9}, s.X)

	f = mk()
	ref := int64(2)
	f.compAgg = []store.ComparisonAggRow{{AggRow: store.AggRow{BucketNs: base, MinDelayOffsetNs: 4}, RefServerID: &ref}}
	s, err = buildAt(context.Background(), f, 1, KindDeltaReference, base, base+2*h, nowAt(now))
	require.NoError(t, err)
	require.Equal(t, "agg_1h", s.Source)

	// Nothing in the aggregate either: raw (empty), not an error.
	s, err = buildAt(context.Background(), mk(), 1, KindOffset, base, base+2*h, nowAt(now))
	require.NoError(t, err)
	require.Equal(t, "raw", s.Source)
	require.Empty(t, s.X)
}

// allocated returns the bytes allocated while fn runs.
func allocated(fn func()) uint64 {
	var a, b runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&a)
	fn()
	runtime.ReadMemStats(&b)
	return b.TotalAlloc - a.TotalAlloc
}

func TestSNMPEmptyLongWindowAllocatesLittle(t *testing.T) {
	// 3660 days at 10 s polls is 31.6 M bins; with no data the series must
	// not allocate a grid for them.
	f := &fakeStore{ret: fullRetention(), target: snmpTarget(10)}
	to := base
	from := to - 3660*24*int64(time.Hour)
	var s Series
	var err error
	n := allocated(func() {
		s, err = buildAt(context.Background(), f, 1, KindSNMPRefclockOffset, from, to, nowAt(to))
	})
	require.NoError(t, err)
	require.Empty(t, s.X)
	t.Logf("allocated %d bytes", n)
	require.Less(t, n, uint64(1<<20), "allocated %d bytes", n)

	// Two points far apart: the grid covers only the span between them.
	sec := int64(time.Second)
	f.metrics = []store.SNMPMetricPoint{intPoint(to-100*sec, 1), intPoint(to-50*sec, 2)}
	n = allocated(func() {
		s, err = buildAt(context.Background(), f, 1, KindSNMPRefclockOffset, from, to, nowAt(to))
	})
	require.NoError(t, err)
	require.Len(t, s.X, 6)
	require.Equal(t, 4, s.Gaps)
	require.Equal(t, to-100*sec, s.StartNs)
	t.Logf("allocated %d bytes", n)
	require.Less(t, n, uint64(1<<20), "allocated %d bytes", n)
}

func TestRawGridOnlySpansPresentData(t *testing.T) {
	// A 140-day raw window (inside retention, below the raw cap) with data
	// in its first hour only: the grid covers that hour, not 189 000 epochs.
	f := &fakeStore{ret: fullRetention()}
	f.ret[store.SeriesNTPSample] = 365 * 24 * time.Hour
	for i := int64(0); i < 50; i++ {
		recorded(f, k0+i, 1, 1000+i)
	}
	to := epochNs(k0) + 140*24*int64(time.Hour)
	var s Series
	var err error
	n := allocated(func() {
		s, err = buildAt(context.Background(), f, 1, KindOffset, epochNs(k0), to, nowAt(to))
	})
	require.NoError(t, err)
	require.Equal(t, "raw", s.Source)
	require.Len(t, s.X, 50)
	t.Logf("allocated %d bytes", n)
	require.Less(t, n, uint64(1<<20), "allocated %d bytes", n)
}

func TestFutureToIsClamped(t *testing.T) {
	now := epochNs(k0+100) + 17*int64(time.Second) // mid-epoch
	f := &fakeStore{ret: fullRetention()}
	recorded(f, k0, 1, 1)
	_, err := buildAt(context.Background(), f, 1, KindOffset, epochNs(k0), now+10*24*int64(time.Hour), nowAt(now))
	require.NoError(t, err)
	require.Equal(t, k0+100, f.sawBound[1], "to is clamped to the start of the current epoch")

	f = &fakeStore{ret: fullRetention(), target: snmpTarget(10)}
	_, err = buildAt(context.Background(), f, 1, KindSNMPRefclockOffset, epochNs(k0), now+10*24*int64(time.Hour), nowAt(now))
	require.NoError(t, err)
	require.Equal(t, epochNs(k0+100), f.sawSNMP[1])

	// A window entirely in the future is empty, not an error.
	s, err := buildAt(context.Background(), &fakeStore{ret: fullRetention()}, 1, KindOffset, now+int64(time.Hour), now+2*int64(time.Hour), nowAt(now))
	require.NoError(t, err)
	require.Empty(t, s.X)
}

func TestRawCapSwitchesToAggregate(t *testing.T) {
	h := int64(time.Hour)
	mk := func() *fakeStore {
		f := &fakeStore{ret: fullRetention()}
		f.ret[store.SeriesNTPSample] = 365 * 24 * time.Hour
		f.ret[store.SeriesComparison] = 365 * 24 * time.Hour
		recorded(f, k0, 1, 1) // raw reaches the window start
		ref := int64(9)
		f.deltas = []store.EpochDelta{{Epoch: k0, RefServerID: &ref, DeltaNs: 1}}
		f.sampAgg = []store.AggRow{{BucketNs: base, MinDelayOffsetNs: 3}, {BucketNs: base + 2*h, MinDelayOffsetNs: 4}}
		f.compAgg = []store.ComparisonAggRow{{AggRow: store.AggRow{BucketNs: base, MinDelayOffsetNs: 5, N: 1}, RefServerID: &ref}}
		return f
	}
	// 200 000 epochs is the cap: exactly at the cap stays raw.
	atCap := epochNs(k0) + MaxRawPoints*int64(scheduler.Epoch)
	f := mk()
	s, err := buildAt(context.Background(), f, 1, KindOffset, epochNs(k0), atCap, nowAt(atCap))
	require.NoError(t, err)
	require.Equal(t, "raw", s.Source)
	require.False(t, s.RawCapped)

	// One epoch more: the aggregate, labelled raw_capped, without reading raw rows.
	for _, kind := range []Kind{KindOffset, KindDeltaReference} {
		f = mk()
		s, err = buildAt(context.Background(), f, 1, kind, epochNs(k0), atCap+int64(scheduler.Epoch), nowAt(atCap+int64(scheduler.Epoch)))
		require.NoError(t, err)
		require.Equal(t, "agg_1h", s.Source, kind)
		require.True(t, s.RawCapped, kind)
		require.Equal(t, 3600.0, s.Tau0S)
		require.Equal(t, [2]int64{}, f.sawBound, "raw rows are not read")
	}
	require.NotNil(t, s.RefServerID)

	// Beyond retention is agg_1h for retention, not the cap.
	f = mk()
	f.ret[store.SeriesNTPSample] = 24 * time.Hour
	s, err = buildAt(context.Background(), f, 1, KindOffset, epochNs(k0), atCap+int64(scheduler.Epoch), nowAt(atCap+int64(scheduler.Epoch)))
	require.NoError(t, err)
	require.Equal(t, "agg_1h", s.Source)
	require.False(t, s.RawCapped)
}

func TestAggGridOnlySpansPresentData(t *testing.T) {
	h := int64(time.Hour)
	f := &fakeStore{ret: fullRetention()}
	f.ret[store.SeriesNTPSample] = 24 * time.Hour
	to := base + 3660*24*h
	f.sampAgg = []store.AggRow{{BucketNs: to - 3*h, MinDelayOffsetNs: 1}, {BucketNs: to - h, MinDelayOffsetNs: 2}}
	s, err := buildAt(context.Background(), f, 1, KindOffset, base, to, nowAt(to))
	require.NoError(t, err)
	require.Equal(t, "agg_1h", s.Source)
	require.Len(t, s.X, 3)
	require.Equal(t, 1, s.Gaps)
	require.Equal(t, to-3*h, s.StartNs)
}

// computable reports whether MDEV, TDEV and MTIE all return points for s.
func requireComputable(t *testing.T, s Series) {
	t.Helper()
	for _, k := range []stats.Kind{stats.MDEV, stats.TDEV, stats.MTIE} {
		require.NotEmpty(t, stats.Compute(k, s.X, s.Tau0S), "stat %v", k)
	}
}

func TestDeltaReferenceFollowsReferenceCadence(t *testing.T) {
	// X runs at mult 1 (probed every epoch); the reference is at RATE
	// backoff 2 and records mult 2, so a Δ exists every second epoch. The Δ
	// series is a 128 s grid without gaps, not a 64 s grid that is half NaN.
	ref := int64(9)
	f := &fakeStore{ret: fullRetention(), cyclesBy: map[int64][]store.Cycle{}}
	start := k0 + (2-k0%2)%2
	for e := start; e < start+400; e++ {
		f.cyclesBy[1] = append(f.cyclesBy[1], store.Cycle{Epoch: e, Mult: 1})
		if e%2 == 0 {
			f.cyclesBy[ref] = append(f.cyclesBy[ref], store.Cycle{Epoch: e, Mult: 2})
			f.deltas = append(f.deltas, store.EpochDelta{Epoch: e, RefServerID: &ref, DeltaNs: 1000 + (e*7919)%5000})
		}
	}
	to := epochNs(start + 400)
	s, err := buildAt(context.Background(), f, 1, KindDeltaReference, epochNs(start), to, nowAt(to))
	require.NoError(t, err)
	require.Equal(t, 128.0, s.Tau0S)
	require.Equal(t, 128.0, s.Tau0OrigS)
	require.Equal(t, 0, s.Gaps)
	require.Len(t, s.X, 200)
	require.False(t, s.IntervalInferred)
	requireComputable(t, s)
}

func TestDeltaEnsembleSpacingFromPresentEpochs(t *testing.T) {
	// X records mult 1, but the ensemble Δ only exists every second epoch
	// for the first half and every fourth epoch for the second half (the
	// peers run at mixed multipliers). The most frequent Δ spacing (2
	// epochs) decides: the series stays on the 128 s grid and the missing
	// points of the second half are honest gaps, labelled inferred.
	f := &fakeStore{ret: fullRetention()}
	start := k0 + (4-k0%4)%4
	present := 0
	for e := start; e < start+800; e++ {
		f.cycles = append(f.cycles, store.Cycle{Epoch: e, Mult: 1})
		if (e < start+400 && e%2 == 0) || e%4 == 0 {
			f.deltas = append(f.deltas, store.EpochDelta{Epoch: e, DeltaNs: 1000 + (e*7919)%5000})
			present++
		}
	}
	to := epochNs(start + 800)
	s, err := buildAt(context.Background(), f, 1, KindDeltaEnsemble, epochNs(start), to, nowAt(to))
	require.NoError(t, err)
	require.Equal(t, 128.0, s.Tau0S)
	require.Equal(t, 128.0, s.Tau0OrigS)
	require.Equal(t, len(s.X)-present, s.Gaps)
	require.Equal(t, 99, s.Gaps)
	require.True(t, s.IntervalInferred)
	requireComputable(t, s)
}

func TestDeltaEnsembleAtMult2(t *testing.T) {
	// The ensemble truly runs every second epoch (X records mult 1): τ0 = 128 s.
	f := &fakeStore{ret: fullRetention()}
	start := k0 + (2-k0%2)%2
	for e := start; e < start+400; e++ {
		f.cycles = append(f.cycles, store.Cycle{Epoch: e, Mult: 1})
		if e%2 == 0 {
			f.deltas = append(f.deltas, store.EpochDelta{Epoch: e, DeltaNs: 1000 + (e*7919)%5000})
		}
	}
	to := epochNs(start + 400)
	s, err := buildAt(context.Background(), f, 1, KindDeltaEnsemble, epochNs(start), to, nowAt(to))
	require.NoError(t, err)
	require.Equal(t, 128.0, s.Tau0S)
	require.Equal(t, 128.0, s.Tau0OrigS)
	require.Equal(t, 0, s.Gaps)
	require.Len(t, s.X, 200)
	require.True(t, s.IntervalInferred)
	requireComputable(t, s)
}

func TestDeltaEnsembleIsolatedMissesStayOnFineGrid(t *testing.T) {
	// 2000 epochs at mult 1 with the ensemble Δ missing at i = 1001 and
	// i = 1003: spacing 2 occurs twice in a row by chance, but the series
	// must stay on the 64 s grid with two gaps, not be decimated.
	f := &fakeStore{ret: fullRetention()}
	n := int64(2000)
	for i := int64(0); i < n; i++ {
		f.cycles = append(f.cycles, store.Cycle{Epoch: k0 + i, Mult: 1})
		if i == 1001 || i == 1003 {
			continue
		}
		f.deltas = append(f.deltas, store.EpochDelta{Epoch: k0 + i, DeltaNs: (i * 7919) % 100000})
	}
	from, to := epochNs(k0), epochNs(k0+n)
	s, err := buildAt(context.Background(), f, 1, KindDeltaEnsemble, from, to, nowAt(to+int64(time.Hour)))
	require.NoError(t, err)
	require.Equal(t, 64.0, s.Tau0S)
	require.Equal(t, 64.0, s.Tau0OrigS)
	require.Equal(t, 2, s.Gaps)
	require.Len(t, s.X, 2000)
	require.True(t, s.IntervalInferred)
	require.NotEmpty(t, stats.Compute(stats.MDEV, s.X, s.Tau0S))
}

// An offset series of a server probed every 2 s is built on the 2 s
// grid (τ0 = 2 s, the real sampling interval), not on the epoch grid.
func TestOffsetSeriesSubEpochTau0(t *testing.T) {
	f := &fakeStore{ret: fullRetention()}
	step := 2 * int64(time.Second)
	for k := k0; k < k0+3; k++ {
		f.cycles = append(f.cycles, store.Cycle{Epoch: k, Mult: 1, IntervalS: 2})
		f.samples = append(f.samples, store.EpochOffset{Epoch: k})
		for i := int64(0); i < 32; i++ {
			if k == k0+1 && (i == 5 || i == 6) {
				continue // two missed cycles
			}
			n := (k-k0)*32 + i
			// T1 lies a little after the slot (jitter).
			f.timed = append(f.timed, store.TimedOffset{TNs: scheduler.Start(k) + i*step + 50_000_000, OffsetNs: n * 1000, DelayNs: 500_000})
		}
	}
	// A second sample in one cell (a late cycle): the minimum delay wins.
	f.timed = append(f.timed, store.TimedOffset{TNs: scheduler.Start(k0) + 10*step + 900_000_000, OffsetNs: 999_999, DelayNs: 100_000})
	sortTimed(f.timed)
	s, err := buildAt(context.Background(), f, 1, KindOffset, epochNs(k0), epochNs(k0+3), nowAt(base+int64(time.Hour)))
	require.NoError(t, err)
	require.Equal(t, 2.0, s.Tau0S)
	require.Equal(t, 2.0, s.Tau0OrigS)
	require.Len(t, s.X, 96)
	require.Equal(t, 2, s.Gaps)
	require.True(t, math.IsNaN(s.X[32+5]) && math.IsNaN(s.X[32+6]))
	require.Equal(t, 999_999e-9, s.X[10])
	require.Equal(t, 95*1000e-9, s.X[95])
	require.Equal(t, epochNs(k0), s.StartNs)
	require.Equal(t, SourceRaw, s.Source)
	require.False(t, s.RawCapped)

	// τ0 reaches the estimators: the first ADEV point is at τ = 2 s.
	pts := stats.Compute(stats.OADEV, s.X, s.Tau0S)
	require.NotEmpty(t, pts)
	require.Equal(t, 2.0, pts[0].TauS)
}

// A window mixing 1 s and 2 s cycles uses the 2 s grid, decimated from 1 s.
func TestOffsetSeriesSubEpochMixed(t *testing.T) {
	f := &fakeStore{ret: fullRetention()}
	f.cycles = []store.Cycle{{Epoch: k0, Mult: 1, IntervalS: 1}, {Epoch: k0 + 1, Mult: 1, IntervalS: 2}}
	f.samples = []store.EpochOffset{{Epoch: k0}, {Epoch: k0 + 1}}
	for i := int64(0); i < 64; i++ {
		f.timed = append(f.timed, store.TimedOffset{TNs: scheduler.Start(k0) + i*int64(time.Second), OffsetNs: i, DelayNs: 1000 - i%2})
	}
	s, err := buildAt(context.Background(), f, 1, KindOffset, epochNs(k0), epochNs(k0+2), nowAt(base+int64(time.Hour)))
	require.NoError(t, err)
	require.Equal(t, 2.0, s.Tau0S)
	require.Equal(t, 1.0, s.Tau0OrigS)
	require.Len(t, s.X, 32)
	require.Equal(t, 1e-9, s.X[0], "the odd second has the smaller delay")
}

// A sub-epoch window longer than MaxRawPoints slots of the shortest
// interval uses the 1 h aggregate and says so; the Δ series of the same
// server stays on the epoch grid.
func TestSubEpochRawCap(t *testing.T) {
	f := &fakeStore{ret: fullRetention()}
	days := int64(7)
	n := days * 24 * 3600 / 64
	for k := k0; k < k0+n; k++ {
		f.cycles = append(f.cycles, store.Cycle{Epoch: k, Mult: 1, IntervalS: 1})
	}
	f.samples = []store.EpochOffset{{Epoch: k0}}
	f.sampAgg = []store.AggRow{{BucketNs: base, N: 3600, MinDelayOffsetNs: 5}}
	now := nowAt(epochNs(k0+n) + int64(time.Hour))
	s, err := buildAt(context.Background(), f, 1, KindOffset, epochNs(k0), epochNs(k0+n), now)
	require.NoError(t, err)
	require.True(t, s.RawCapped, "604 800 one-second slots exceed the cap")
	require.Equal(t, SourceAgg1h, s.Source)
	require.Equal(t, 3600.0, s.Tau0S)

	// Two days at 1 s (172 800 slots) stay raw.
	f.timed = []store.TimedOffset{{TNs: epochNs(k0), OffsetNs: 1, DelayNs: 1}, {TNs: epochNs(k0) + int64(time.Second), OffsetNs: 2, DelayNs: 1}}
	s, err = buildAt(context.Background(), f, 1, KindOffset, epochNs(k0), epochNs(k0)+2*24*int64(time.Hour), now)
	require.NoError(t, err)
	require.False(t, s.RawCapped)
	require.Equal(t, 1.0, s.Tau0S)
	require.Len(t, s.X, 2)
}

func sortTimed(rs []store.TimedOffset) {
	sort.Slice(rs, func(i, j int) bool { return rs[i].TNs < rs[j].TNs })
}
