// Package scheduler decides which servers are probed in each 64 s epoch
// and, for intervals shorter than an epoch, at which grid times inside it.
// The reference server is probed in every epoch in which any other server is
// probed, so that comparisons are simultaneous (common-view), except when
// its own RATE back-off requires a longer gap since its last probe.
package scheduler

import (
	"hash/fnv"
	"sort"
	"strconv"
	"time"
)

// Epoch is the length of one scheduling epoch.
const Epoch = 64 * time.Second

// Index returns floor(ns / Epoch), rounding toward negative infinity.
func Index(ns int64) int64 {
	e := int64(Epoch)
	k := ns / e
	if ns%e < 0 {
		k--
	}
	return k
}

// Start returns the start of epoch k in nanoseconds.
func Start(k int64) int64 { return k * int64(Epoch) }

// Entry is a schedulable server. Mult is the number of epochs between its
// probe epochs, MultOf(EffectiveIntervalS(...)) (1 for a sub-epoch
// interval); values <= 0 are treated as 1. Backoff is the RATE back-off in
// epochs, BackoffEpochs(...) (<= 1 means none). It matters mostly for the
// reference, which otherwise follows the other servers' epochs (see Due).
type Entry struct {
	ID          int64
	Mult        int
	Backoff     int
	IsReference bool
	// LastProbed is the last epoch the entry was probed in; HasLast
	// reports whether it is known. Used only for a reference with a RATE
	// back-off (see Due).
	LastProbed int64
	HasLast    bool
}

func (e Entry) mult() int {
	if e.Mult <= 0 {
		return 1
	}
	return e.Mult
}

// Phase returns the epoch offset of server id within a cycle of mult epochs
// (FNV-1a 64 of the decimal id, modulo mult). mult <= 1 yields 0.
func Phase(id int64, mult int) int64 {
	if mult <= 1 {
		return 0
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(strconv.FormatInt(id, 10)))
	return int64(h.Sum64() % uint64(mult))
}

func dueSelf(k int64, e Entry) bool {
	m := int64(e.mult())
	return ((k%m)+m)%m == Phase(e.ID, e.mult())
}

// backoffAllows reports whether e's RATE back-off lets it be probed in k:
// at least Backoff epochs must have passed since its last known probe.
func backoffAllows(k int64, e Entry) bool {
	if e.Backoff <= 1 || !e.HasLast {
		return true
	}
	return k-e.LastProbed >= int64(e.Backoff)
}

// Due returns the ids to probe in epoch k, sorted ascending.
//
// Any entry with a RATE back-off (Backoff > 1) and a known LastProbed is
// excluded until at least Backoff epochs have passed since that probe, so a
// back-off is never shortened (e.g. when a kiss moves an entry to a new
// phase, or the reference switches between modes).
//
// A non-reference entry is due when k mod Mult equals its phase. The
// reference is due iff at least one non-reference entry is due; it then
// takes the first eligible epoch in which another server is due, so while
// the other entries and their Mults stay the same and the clock moves
// forward, consecutive reference probes are at least Backoff and at most
// Backoff + m - 1 epochs apart (m: the smallest other Mult). With no
// non-reference entries it follows its own Mult.
func Due(k int64, entries []Entry) []int64 {
	out := []int64{}
	anyOther, hasOther := false, false
	for _, e := range entries {
		if e.IsReference {
			continue
		}
		hasOther = true
		if dueSelf(k, e) && backoffAllows(k, e) {
			anyOther = true
			out = append(out, e.ID)
		}
	}
	for _, e := range entries {
		if !e.IsReference {
			continue
		}
		if (hasOther && anyOther && backoffAllows(k, e)) || (!hasOther && dueSelf(k, e) && backoffAllows(k, e)) {
			out = append(out, e.ID)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// MaxMult caps the effective multiplier: 128 epochs = 8192 s = 2^13 s, the
// longest interval allowed (RATE backoff included).
const MaxMult = 128

// EpochS is the epoch length in seconds.
const EpochS = int(Epoch / time.Second)

// MaxIntervalS is the longest effective probing interval in seconds
// (MaxMult epochs).
const MaxIntervalS = MaxMult * EpochS

// MinIntervalS is the shortest configurable probing interval in seconds.
const MinIntervalS = 1

// EffectiveIntervalS returns intervalS x backoffMult in seconds
// (non-positive values count as 64 s and 1), capped at MaxIntervalS.
func EffectiveIntervalS(intervalS, backoffMult int) int {
	if intervalS <= 0 {
		intervalS = EpochS
	}
	return min(intervalS*max(backoffMult, 1), MaxIntervalS)
}

// SubEpoch reports whether an effective interval is shorter than one epoch.
// Sub-epoch servers are probed several times per epoch, at the grid times
// of SlotOffsets.
func SubEpoch(effectiveS int) bool { return effectiveS > 0 && effectiveS < EpochS }

// MultOf returns the number of epochs between the epochs in which a server
// with the given effective interval is probed: effectiveS / 64, at least 1
// (a sub-epoch server is due in every epoch).
func MultOf(effectiveS int) int {
	return max(1, min(effectiveS, MaxIntervalS)/EpochS)
}

// BackoffEpochs is the RATE back-off expressed in epochs, for Entry.Backoff:
// the minimum number of epochs between two probe epochs that the back-off
// imposes. For a configured interval of at least one epoch it is the
// back-off multiplier itself (as before sub-epoch intervals existed); for a
// sub-epoch interval it is the effective interval in whole epochs (1, i.e.
// no epoch gate, while the backed-off interval is still shorter than an
// epoch; the spacing inside an epoch is then kept by the slot grid).
func BackoffEpochs(intervalS, backoffMult int) int {
	b := max(backoffMult, 1)
	if intervalS <= 0 || intervalS >= EpochS {
		return b
	}
	return MultOf(EffectiveIntervalS(intervalS, b))
}

// SlotOffsets returns the offsets from the epoch start at which a server
// with the given effective interval is probed within an epoch it is due
// in: 0, I, 2I, ... < 64 s for a sub-epoch interval I (64/I slots, since
// allowed intervals are powers of two that divide 64 s), else just 0.
func SlotOffsets(effectiveS int) []time.Duration {
	if !SubEpoch(effectiveS) {
		return []time.Duration{0}
	}
	n := EpochS / effectiveS
	out := make([]time.Duration, 0, n)
	for i := range n {
		out = append(out, time.Duration(i*effectiveS)*time.Second)
	}
	return out
}

// Interval returns the nominal probing interval reported to users.
//
// A non-reference server is probed every EffectiveIntervalS(intervalS,
// backoffMult) seconds (several times per epoch for a sub-epoch interval).
// The reference, when followsOthers is set (some other server is probed,
// so comparison makes it follow their epochs; see Due), is probed in the
// epochs the others are due in: at its own sub-epoch interval when that is
// shorter than an epoch, else once per such epoch, reported as one epoch
// times BackoffEpochs (at least 1). That is its rate when the others cover
// every epoch, and an upper bound on its rate otherwise. A configured
// interval of an epoch or more then has no effect. A reference probed
// alone follows its own effective interval.
func Interval(intervalS, backoffMult int, isReference, followsOthers bool) time.Duration {
	e := EffectiveIntervalS(intervalS, backoffMult)
	if isReference && followsOthers && !SubEpoch(e) {
		return Epoch * time.Duration(min(BackoffEpochs(intervalS, backoffMult), MaxMult))
	}
	return time.Duration(e) * time.Second
}
