// Package series turns stored measurements into the phase series the
// statistics engine consumes: float64 seconds on an equally spaced grid,
// NaN where a grid point has no measurement.
//
// Nothing here interpolates, carries values forward or averages. A missing
// cycle is NaN. Decimation keeps every M-th grid point and drops the
// rest; it never combines samples. Nanoseconds become seconds exactly once,
// when X is filled (float64(ns)/1e9).
package series

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"sixtopia.net/ticktrace/internal/scheduler"
	"sixtopia.net/ticktrace/internal/store"
)

// Kind selects which measurement becomes the phase series.
type Kind string

// The series kinds.
const (
	KindOffset             Kind = "offset"
	KindDeltaReference     Kind = "delta_reference"
	KindDeltaEnsemble      Kind = "delta_ensemble"
	KindSNMPRefclockOffset Kind = "snmp_refclock_offset"
)

// Source labels.
const (
	SourceRaw    = "raw"
	SourceAgg1h  = "agg_1h"
	DomainMon    = "monitor"
	DomainDevice = "device_internal"
)

// The SNMP object of the snmp_refclock_offset series.
const (
	SNMPRefclockKey = "mbgLtNgNtpRefclockOffset"
	SNMPRefclockIdx = "0"
)

// SNMP refclock offset object (a decimal ms string, written on change only).
const (
	snmpRefclockKey = SNMPRefclockKey
	snmpRefclockIdx = SNMPRefclockIdx
	hourNs          = int64(time.Hour)
)

// ErrNoSNMPTarget is returned for an SNMP series of a server without an SNMP target.
var ErrNoSNMPTarget = errors.New("series: server has no snmp target")

// Series is a phase series on an equally spaced grid.
type Series struct {
	// X is phase in seconds, NaN for a grid point without a measurement.
	// Leading and trailing NaN are trimmed; Gaps counts the NaN between data.
	X []float64
	// Tau0S is the grid spacing in seconds; Tau0OrigS the spacing before
	// decimation (equal to Tau0S when not decimated).
	Tau0S, Tau0OrigS float64
	StartNs          int64 // time of X[0], Unix ns
	// Decimation note: the kept grid is one residue class mod the
	// largest multiplier M, filled only by real probes of that class. If
	// servers run at mixed multipliers and a following reference has a
	// backoff b with 1 < b < m, its probes need not cover the class: e.g.
	// S at mult 4 phase 0, T at mult 8 phase 3, b = 2 gives reference
	// probes at 0, 3, 8, 11, ... so the class is only partly filled. The
	// missing points stay NaN (nothing is invented) and Gaps shows it.
	Gaps   int    // NaN count in X
	Source string // "raw" | "agg_1h"
	Domain string // "monitor" | "device_internal"
	// RefServerID is the reference server of a delta_reference series (the
	// dominant one if it changed inside the window); nil otherwise.
	RefServerID *int64
	// IntervalInferred: tau0 was inferred from the spacing of probe attempts
	// because (part of) the window predates recorded interval multipliers,
	// or, for delta_ensemble, from the spacing of the Δ epochs present (the
	// ensemble's cadence is never recorded).
	IntervalInferred bool
	// HistorySparse: "no int row near the window start". An SNMP series for
	// which no integer refclock-offset row exists in
	// [from − max(2 x poll interval, 1 h), from + poll interval). The poller
	// stores an int row every poll, so a window that starts after the int
	// history began always has one there; an older window only has
	// change-only text rows, which are not used. It is a start-of-window
	// heuristic: it does not detect later outages (those show in Gaps).
	HistorySparse bool
	// RawCapped: the window is inside raw retention but its raw grid would
	// exceed MaxRawPoints, so the 1 h aggregate was used instead (Source is
	// agg_1h).
	RawCapped bool
}

// MaxRawPoints caps the raw path: a window spanning more epochs than this
// (about 148 days at 64 s), or for a sub-epoch offset series more slots of
// its shortest interval (about 2.3 days at 1 s, 4.6 days at 2 s), uses the
// 1 h aggregate (RawCapped), so one request cannot read or allocate
// millions of raw points however long raw retention is.
const MaxRawPoints = 200_000

// Store is the data access Build needs; *store.Store implements it.
type Store interface {
	Retention(ctx context.Context) (map[store.Series]time.Duration, error)
	SampleEpochOffsets(ctx context.Context, serverID, fromEpoch, toEpoch int64) ([]store.EpochOffset, error)
	ComparisonEpochDeltas(ctx context.Context, serverID int64, mode string, fromEpoch, toEpoch int64) ([]store.EpochDelta, error)
	Cycles(ctx context.Context, serverID, fromEpoch, toEpoch int64) ([]store.Cycle, error)
	CycleIntervalRange(ctx context.Context, serverID, fromEpoch, toEpoch int64) (minS, maxS int, unknown bool, err error)
	SampleOffsets(ctx context.Context, serverID, fromNs, toNs int64) ([]store.TimedOffset, error)
	SampleAgg(ctx context.Context, serverID int64, bucket string, fromNs, toNs int64) ([]store.AggRow, error)
	ComparisonAgg(ctx context.Context, serverID int64, mode, bucket string, fromNs, toNs int64) ([]store.ComparisonAggRow, error)
	GetSNMPTarget(ctx context.Context, serverID int64) (store.SNMPTarget, bool, error)
	SNMPMetricSeries(ctx context.Context, serverID int64, key, idx string, fromNs, toNs int64) ([]store.SNMPMetricPoint, error)
	HasSNMPIntBetween(ctx context.Context, serverID int64, key, idx string, loNs, hiNs int64) (bool, error)
	EarliestSampleNs(ctx context.Context, serverID, loNs, hiNs int64) (int64, bool, error)
	EarliestComparisonNs(ctx context.Context, serverID int64, mode string, loNs, hiNs int64) (int64, bool, error)
}

// Build builds the series of one server and kind for the window
// [fromNs, toNs).
//
// Source choice: a window entirely inside the raw retention of the underlying series
// uses the per-epoch raw rows; otherwise the 1 h aggregate's minimum-delay
// value per hour (τ0 = 3600 s, source agg_1h). The retention setting alone
// is not trusted (it may have been raised recently): inside retention, raw
// is used only if raw data actually reaches back to the window start, i.e.
// a raw row exists at most one epoch after fromNs (looked for from one day
// before fromNs on, a bound that exceeds the longest probe interval). If
// not, the aggregate is used when it holds data older than the earliest raw
// row in the window, or anywhere in the window when there is no raw row in
// it (a window entirely before the raw history). A young server has no
// older aggregate and keeps its raw series. A window spanning more than
// MaxRawPoints epochs uses the aggregate as well (RawCapped). SNMP has no
// aggregate and is always raw.
//
// Sub-epoch intervals: an offset series whose window holds only cycles
// recorded with intervals shorter than an epoch is built on that interval's
// own grid (buildRawSub, τ0 = the interval), not on the epoch grid; the cap
// then counts slots of the shortest interval. Every other series (Δ, which
// exists once per epoch, and windows with longer or unrecorded intervals)
// stays on the epoch grid with the minimum-delay sample of each epoch.
//
// toNs is clamped to the start of the current epoch: no data exists after
// it, and a far-future end must not size anything. Grids are built only over
// the span between the first and the last present value, so allocation
// follows the data, not the requested window.
func Build(ctx context.Context, st Store, serverID int64, kind Kind, fromNs, toNs int64) (Series, error) {
	return buildAt(ctx, st, serverID, kind, fromNs, toNs, func() int64 { return time.Now().UnixNano() })
}

func buildAt(ctx context.Context, st Store, serverID int64, kind Kind, fromNs, toNs int64, now func() int64) (Series, error) {
	nowNs := now()
	if limit := scheduler.Start(scheduler.Index(nowNs)); toNs > limit {
		toNs = limit
	}
	if toNs < fromNs {
		toNs = fromNs // a window entirely in the future is empty
	}
	switch kind {
	case KindSNMPRefclockOffset:
		return buildSNMP(ctx, st, serverID, fromNs, toNs)
	case KindOffset, KindDeltaReference, KindDeltaEnsemble:
	default:
		return Series{}, fmt.Errorf("series: unknown kind %q", kind)
	}
	rawSeries := store.SeriesNTPSample
	if kind != KindOffset {
		rawSeries = store.SeriesComparison
	}
	ret, err := st.Retention(ctx)
	if err != nil {
		return Series{}, err
	}
	if keep := ret[rawSeries]; keep > 0 && fromNs < nowNs-int64(keep) {
		return buildAgg(ctx, st, serverID, kind, fromNs, toNs)
	}
	kFrom, kTo := ceilDiv(fromNs, int64(scheduler.Epoch)), ceilDiv(toNs, int64(scheduler.Epoch))
	points := kTo - kFrom
	subStep, subMin := 0, 0
	if kind == KindOffset {
		lo, hi, unknown, err := st.CycleIntervalRange(ctx, serverID, kFrom, kTo)
		if err != nil {
			return Series{}, err
		}
		if !unknown && lo > 0 && scheduler.SubEpoch(hi) {
			subStep, subMin = hi, lo
			points = (toNs - fromNs) / (int64(lo) * int64(time.Second))
		}
	}
	if points > MaxRawPoints {
		s, err := buildAgg(ctx, st, serverID, kind, fromNs, toNs)
		s.RawCapped = true
		return s, err
	}
	agg, err := rawMissingButAggHas(ctx, st, serverID, kind, fromNs, toNs)
	if err != nil {
		return Series{}, err
	}
	if agg {
		return buildAgg(ctx, st, serverID, kind, fromNs, toNs)
	}
	if subStep > 0 {
		return buildRawSub(ctx, st, serverID, fromNs, toNs, subStep, subMin)
	}
	return buildRaw(ctx, st, serverID, kind, fromNs, toNs)
}

// buildRawSub is the offset series of a server probed at sub-epoch
// intervals only (the shortest minS, the longest stepS seconds). The grid
// has spacing stepS (τ0), aligned to the epoch grid (stepS divides 64 s);
// each grid cell holds the offset of its minimum-delay sample, the same
// clock-filter choice as the per-epoch selection, and NaN without one.
// With one interval throughout every cell holds exactly one cycle's
// sample. Tau0OrigS is minS: a window that mixes intervals is decimated to
// the longest one. The grid spans the first to the last sample only.
func buildRawSub(ctx context.Context, st Store, serverID int64, fromNs, toNs int64, stepS, minS int) (Series, error) {
	empty := Series{Tau0S: float64(stepS), Tau0OrigS: float64(minS), Source: SourceRaw, Domain: DomainMon}
	rows, err := st.SampleOffsets(ctx, serverID, fromNs, toNs)
	if err != nil {
		return Series{}, err
	}
	if len(rows) == 0 {
		return empty, nil
	}
	step := int64(stepS) * int64(time.Second)
	cell := func(t int64) int64 {
		c := t / step
		if t%step < 0 {
			c--
		}
		return c
	}
	first, last := cell(rows[0].TNs), cell(rows[len(rows)-1].TNs)
	x := make([]float64, last-first+1)
	delay := make([]int64, len(x))
	for i := range x {
		x[i] = math.NaN()
	}
	for _, r := range rows {
		i := cell(r.TNs) - first
		if math.IsNaN(x[i]) || r.DelayNs < delay[i] {
			x[i], delay[i] = float64(r.OffsetNs)/1e9, r.DelayNs
		}
	}
	s := finish(x, first*step, step)
	s.Tau0S, s.Tau0OrigS = float64(stepS), float64(minS)
	s.Source, s.Domain = SourceRaw, DomainMon
	return s, nil
}

// rawLookback is how far before the window start a raw row may lie and
// still count as raw reaching the start; it exceeds the longest interval
// (scheduler.MaxMult epochs = 8192 s).
const rawLookback = 24 * time.Hour

// rawMissingButAggHas reports whether raw rows do not reach back to fromNs
// while the 1 h aggregate has buckets before the earliest raw row (or, with
// no raw row in the window, in the window).
func rawMissingButAggHas(ctx context.Context, st Store, serverID int64, kind Kind, fromNs, toNs int64) (bool, error) {
	var earliest int64
	var ok bool
	var err error
	mode := "reference"
	switch kind {
	case KindOffset:
		earliest, ok, err = st.EarliestSampleNs(ctx, serverID, fromNs-int64(rawLookback), toNs)
	case KindDeltaEnsemble:
		mode = "ensemble"
		fallthrough
	default:
		earliest, ok, err = st.EarliestComparisonNs(ctx, serverID, mode, fromNs-int64(rawLookback), toNs)
	}
	if err != nil {
		return false, err
	}
	if ok && earliest <= fromNs+int64(scheduler.Epoch) {
		return false, nil // raw reaches the window start
	}
	end := toNs // no raw row in the window: any bucket of the window
	if ok {
		end = earliest / hourNs * hourNs // buckets entirely before the earliest raw row
	}
	if end <= fromNs {
		return false, nil
	}
	if kind == KindOffset {
		rows, err := st.SampleAgg(ctx, serverID, "1h", fromNs, end)
		return len(rows) > 0, err
	}
	rows, err := st.ComparisonAgg(ctx, serverID, mode, "1h", fromNs, end)
	return len(rows) > 0, err
}

func ceilDiv(a, b int64) int64 {
	q := a / b
	if a%b != 0 && (a > 0) == (b > 0) {
		q++
	}
	return q
}

func mod(a int64, m int) int { return int(((a % int64(m)) + int64(m)) % int64(m)) }

// buildRaw is the epoch-grid series.
func buildRaw(ctx context.Context, st Store, serverID int64, kind Kind, fromNs, toNs int64) (Series, error) {
	kFrom, kTo := ceilDiv(fromNs, int64(scheduler.Epoch)), ceilDiv(toNs, int64(scheduler.Epoch))
	var epochs []int64
	var vals map[int64]int64
	var ref *int64
	switch kind {
	case KindOffset:
		rows, err := st.SampleEpochOffsets(ctx, serverID, kFrom, kTo)
		if err != nil {
			return Series{}, err
		}
		vals = make(map[int64]int64, len(rows))
		for _, r := range rows {
			epochs = append(epochs, r.Epoch)
			vals[r.Epoch] = r.OffsetNs
		}
	default:
		mode := "reference"
		if kind == KindDeltaEnsemble {
			mode = "ensemble"
		}
		rows, err := st.ComparisonEpochDeltas(ctx, serverID, mode, kFrom, kTo)
		if err != nil {
			return Series{}, err
		}
		ref = dominantRef(rows)
		vals = make(map[int64]int64, len(rows))
		for _, r := range rows {
			if !sameRef(r.RefServerID, ref) {
				continue
			}
			epochs = append(epochs, r.Epoch)
			vals[r.Epoch] = r.DeltaNs
		}
	}
	if len(epochs) == 0 {
		return Series{Tau0S: scheduler.Epoch.Seconds(), Tau0OrigS: scheduler.Epoch.Seconds(), Source: SourceRaw, Domain: DomainMon}, nil
	}

	cycles, err := st.Cycles(ctx, serverID, kFrom, kTo)
	if err != nil {
		return Series{}, err
	}
	mMin, mMax, inferred := intervals(cycles, epochs)
	switch kind {
	case KindDeltaReference:
		// A Δ needs a probe of X and of the reference in the same epoch,
		// so its spacing is the larger of the two. The reference's recorded
		// multipliers reflect its real spacing (RATE backoff included).
		if ref != nil {
			refCycles, err := st.Cycles(ctx, *ref, kFrom, kTo)
			if err != nil {
				return Series{}, err
			}
			if lo, hi, ok := recordedRange(refCycles); ok {
				mMin, mMax = max(mMin, lo), max(mMax, hi)
			}
		}
	case KindDeltaEnsemble:
		// The ensemble's spacing is not recorded anywhere: infer it from
		// the most frequent spacing of the present Δ epochs, floored at
		// X's multipliers. A chance run of missing Δ (two misses two
		// epochs apart) does not outvote the regular spacing, and a mixed
		// cadence stays on the finer grid with its holes as gaps.
		if m, ok := modalSpacing(epochs); ok {
			mMin, mMax = max(mMin, m), max(mMax, m)
		}
		inferred = true
	}
	mMin = min(mMin, mMax)

	// Decimation: keep the residue class k ≡ r (mod mMax) with the most values;
	// ties go to the smallest r. With mixed multipliers and a reference
	// backoff 1 < b < m the class can be only partly filled; the holes are
	// NaN and counted in Gaps (see Series).
	counts := make([]int, mMax)
	for _, e := range epochs {
		counts[mod(e, mMax)]++
	}
	r := 0
	for i, c := range counts {
		if c > counts[r] {
			r = i
		}
	}

	// The grid spans the first to the last value of the class only (what
	// finish would keep anyway), so it is sized by the data present.
	first, last := int64(0), int64(0)
	found := false
	for _, e := range epochs {
		if mod(e, mMax) != r {
			continue
		}
		if !found || e < first {
			first = e
		}
		if !found || e > last {
			last = e
		}
		found = true
	}
	x := make([]float64, (last-first)/int64(mMax)+1)
	for i := range x {
		if v, ok := vals[first+int64(i)*int64(mMax)]; ok {
			x[i] = float64(v) / 1e9
		} else {
			x[i] = math.NaN()
		}
	}
	s := finish(x, scheduler.Start(first), int64(mMax)*int64(scheduler.Epoch))
	s.Tau0S = float64(mMax) * scheduler.Epoch.Seconds()
	s.Tau0OrigS = float64(mMin) * scheduler.Epoch.Seconds()
	if mMin == mMax {
		s.Tau0OrigS = s.Tau0S
	}
	s.Source, s.Domain = SourceRaw, DomainMon
	s.RefServerID, s.IntervalInferred = ref, inferred
	return s, nil
}

// intervals returns the smallest and largest interval multiplier in the
// window and whether any of it was inferred.
//
// Recorded multipliers (ntp_cycle.mult, the collector's intent at probe
// time) are used as they are. Cycle rows without one (history before the
// column existed) are covered by the spacing heuristic (Multipliers), run
// separately over each contiguous stretch of such rows; a stretch too short
// to show a steady spacing contributes nothing when recorded values exist.
// If no cycle row carries a multiplier, the heuristic runs over all of
// them, or over the epochs of the present values when there are fewer than
// two cycle rows. Any use of the heuristic sets inferred.
func intervals(cycles []store.Cycle, valueEpochs []int64) (mMin, mMax int, inferred bool) {
	fold := func(lo, hi int) {
		if mMin == 0 || lo < mMin {
			mMin = lo
		}
		if hi > mMax {
			mMax = hi
		}
	}
	var seg []int64
	recorded := false
	flush := func() {
		if lo, hi, ok := steady(seg); ok {
			fold(lo, hi)
		}
		if len(seg) > 0 {
			inferred = true
		}
		seg = seg[:0]
	}
	for _, c := range cycles {
		if c.Mult > 0 {
			flush()
			recorded = true
			fold(c.Mult, c.Mult)
		} else {
			seg = append(seg, c.Epoch)
		}
	}
	flush()
	if !recorded {
		epochs := valueEpochs
		if len(cycles) >= 2 {
			epochs = epochs[:0:0]
			for _, c := range cycles {
				epochs = append(epochs, c.Epoch)
			}
		}
		lo, hi := Multipliers(epochs)
		return lo, hi, true
	}
	return mMin, mMax, inferred
}

// modalSpacing returns the most frequent spacing between consecutive
// epochs (ascending) among the powers of two up to scheduler.MaxMult; ties
// go to the smaller spacing. ok is false when no such spacing occurs.
func modalSpacing(epochs []int64) (int, bool) {
	var counts [scheduler.MaxMult + 1]int
	for i := 1; i < len(epochs); i++ {
		if d := epochs[i] - epochs[i-1]; d >= 1 && d <= scheduler.MaxMult && d&(d-1) == 0 {
			counts[d]++
		}
	}
	best := 0
	for d := 1; d <= scheduler.MaxMult; d *= 2 {
		if counts[d] > counts[best] {
			best = d
		}
	}
	return best, best > 0
}

// recordedRange returns the smallest and largest recorded multiplier of
// cycles; ok is false when none is recorded.
func recordedRange(cycles []store.Cycle) (lo, hi int, ok bool) {
	for _, c := range cycles {
		if c.Mult <= 0 {
			continue
		}
		if !ok || c.Mult < lo {
			lo = c.Mult
		}
		if c.Mult > hi {
			hi = c.Mult
		}
		ok = true
	}
	return lo, hi, ok
}

// finish trims leading and trailing NaN (a gap needs data on both sides),
// moves StartNs accordingly and counts the interior NaN.
func finish(x []float64, startNs, stepNs int64) Series {
	lo, hi := 0, len(x)
	for lo < hi && math.IsNaN(x[lo]) {
		lo++
	}
	for hi > lo && math.IsNaN(x[hi-1]) {
		hi--
	}
	x = x[lo:hi]
	gaps := 0
	for _, v := range x {
		if math.IsNaN(v) {
			gaps++
		}
	}
	return Series{X: x, StartNs: startNs + int64(lo)*stepNs, Gaps: gaps}
}

func sameRef(a, b *int64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// dominantRef is the reference server with the most rows (nil for none or
// for ensemble rows). A change of reference inside the window must not
// splice two different references into one series.
func dominantRef(rows []store.EpochDelta) *int64 {
	counts := map[int64]int{}
	var order []int64
	nilCount := 0
	for _, r := range rows {
		if r.RefServerID == nil {
			nilCount++
			continue
		}
		if counts[*r.RefServerID] == 0 {
			order = append(order, *r.RefServerID)
		}
		counts[*r.RefServerID]++
	}
	var best *int64
	bestN := nilCount
	for _, id := range order {
		if counts[id] > bestN {
			id := id
			best, bestN = &id, counts[id]
		}
	}
	return best
}

// Multipliers infers the interval multiplier from the epochs in which a
// server was probed (ascending). A spacing counts when it is a power of two
// up to scheduler.MaxMult and occurs at least twice in a row; a lone
// deviating spacing is a service outage, not a configuration. It returns
// the smallest and the largest such spacing, or 1, 1 when none is steady.
func Multipliers(attempts []int64) (mMin, mMax int) {
	if lo, hi, ok := steady(attempts); ok {
		return lo, hi
	}
	return 1, 1
}

// steady is Multipliers without the default: ok is false when no spacing
// is steady.
func steady(attempts []int64) (mMin, mMax int, ok bool) {
	runLen, runD := 0, int64(0)
	note := func(d int64) {
		m := int(d)
		if mMin == 0 || m < mMin {
			mMin = m
		}
		if m > mMax {
			mMax = m
		}
	}
	for i := 1; i < len(attempts); i++ {
		d := attempts[i] - attempts[i-1]
		if d == runD {
			runLen++
		} else {
			runD, runLen = d, 1
		}
		if runLen == 2 && d >= 1 && d <= scheduler.MaxMult && d&(d-1) == 0 {
			note(d)
		}
	}
	return mMin, mMax, mMax > 0
}

// buildAgg is the hourly series from the 1 h aggregate: per hour the
// offset (or Δ) of the minimum-delay (minimum-u) sample.
func buildAgg(ctx context.Context, st Store, serverID int64, kind Kind, fromNs, toNs int64) (Series, error) {
	first := ceilDiv(fromNs, hourNs) * hourNs
	var buckets []store.AggRow
	var ref *int64
	switch kind {
	case KindOffset:
		rows, err := st.SampleAgg(ctx, serverID, "1h", first, toNs)
		if err != nil {
			return Series{}, err
		}
		buckets = rows
	default:
		mode := "reference"
		if kind == KindDeltaEnsemble {
			mode = "ensemble"
		}
		rows, err := st.ComparisonAgg(ctx, serverID, mode, "1h", first, toNs)
		if err != nil {
			return Series{}, err
		}
		total := map[int64]int64{}
		var nilN int64
		var order []int64
		for _, r := range rows {
			if r.RefServerID == nil {
				nilN += r.N
				continue
			}
			if _, ok := total[*r.RefServerID]; !ok {
				order = append(order, *r.RefServerID)
			}
			total[*r.RefServerID] += r.N
		}
		best := nilN
		for _, id := range order {
			if total[id] > best {
				id := id
				ref, best = &id, total[id]
			}
		}
		for _, r := range rows {
			if sameRef(r.RefServerID, ref) {
				buckets = append(buckets, r.AggRow)
			}
		}
	}
	// The grid spans the first to the last bucket present only.
	inWindow := func(b store.AggRow) bool {
		return b.BucketNs >= first && b.BucketNs < toNs && (b.BucketNs-first)%hourNs == 0
	}
	lo, hi := int64(0), int64(-1)
	for _, b := range buckets {
		if !inWindow(b) {
			continue
		}
		if hi < lo || b.BucketNs < lo {
			lo = b.BucketNs
		}
		if b.BucketNs > hi {
			hi = b.BucketNs
		}
	}
	var x []float64
	if hi >= lo {
		x = make([]float64, (hi-lo)/hourNs+1)
		for i := range x {
			x[i] = math.NaN()
		}
		for _, b := range buckets {
			if inWindow(b) {
				x[(b.BucketNs-lo)/hourNs] = float64(b.MinDelayOffsetNs) / 1e9
			}
		}
	} else {
		lo = first
	}
	s := finish(x, lo, hourNs)
	s.Tau0S, s.Tau0OrigS = time.Hour.Seconds(), time.Hour.Seconds()
	s.Source, s.Domain = SourceAgg1h, DomainMon
	s.RefServerID = ref
	return s, nil
}

// buildSNMP is the device-internal refclock offset series.
//
// The grid is the target's poll interval, anchored at the window start:
// bin = floor((t − from)/interval); the first stored value of a bin is kept
// and empty bins are NaN. Values are the exact integer-ns rows (int_v) the
// poller writes on every successful poll. The older change-only text rows
// are not used, so a window that starts before the int history began is
// sparse or empty there: it is labelled HistorySparse (no int row within
// a bounded lookback of the window start, see Series.HistorySparse). Nothing is carried forward.
func buildSNMP(ctx context.Context, st Store, serverID int64, fromNs, toNs int64) (Series, error) {
	tgt, ok, err := st.GetSNMPTarget(ctx, serverID)
	if err != nil {
		return Series{}, err
	}
	if !ok {
		return Series{}, ErrNoSNMPTarget
	}
	if tgt.PollIntervalS <= 0 {
		return Series{}, fmt.Errorf("series: snmp poll interval %d s is not positive", tgt.PollIntervalS)
	}
	step := int64(tgt.PollIntervalS) * int64(time.Second)
	pts, err := st.SNMPMetricSeries(ctx, serverID, snmpRefclockKey, snmpRefclockIdx, fromNs, toNs)
	if err != nil {
		return Series{}, err
	}
	// The grid spans the first to the last bin with a value only, so its
	// size follows the data, not the window.
	use := func(p store.SNMPMetricPoint) bool {
		return p.Int != nil && p.AtNs >= fromNs && p.AtNs < toNs // text rows are change-only
	}
	binLo, binHi := int64(0), int64(-1)
	for _, p := range pts {
		if !use(p) {
			continue
		}
		i := (p.AtNs - fromNs) / step
		if binHi < binLo || i < binLo {
			binLo = i
		}
		if i > binHi {
			binHi = i
		}
	}
	var x []float64
	if binHi >= binLo {
		x = make([]float64, binHi-binLo+1)
		for i := range x {
			x[i] = math.NaN()
		}
		seen := make([]bool, len(x))
		for _, p := range pts {
			if !use(p) {
				continue
			}
			i := (p.AtNs-fromNs)/step - binLo
			if seen[i] {
				continue // the first stored value of a bin is kept
			}
			seen[i] = true
			x[i] = float64(*p.Int) / 1e9
		}
	} else {
		binLo = 0
	}
	lookback := max(2*step, hourNs)
	covered, err := st.HasSNMPIntBetween(ctx, serverID, snmpRefclockKey, snmpRefclockIdx, fromNs-lookback, fromNs+step)
	if err != nil {
		return Series{}, err
	}
	s := finish(x, fromNs+binLo*step, step)
	s.HistorySparse = !covered
	s.Tau0S, s.Tau0OrigS = float64(tgt.PollIntervalS), float64(tgt.PollIntervalS)
	s.Source, s.Domain = SourceRaw, DomainDevice
	return s, nil
}
