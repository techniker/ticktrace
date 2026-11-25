// Package compare computes the common-view comparison of each monitored
// server against a reference server (mode b) and against the median of the
// healthy ensemble (mode c). All values are int64 nanoseconds; there is no
// floating point and no substitute value: where a comparison cannot be made
// the result carries no delta and records the reason.
package compare

import (
	"math"
	"math/big"
	"sort"
)

// windowNs is the epoch window length: a sample belongs to epoch k only if
// its burst centre lies in [start, start+10 s].
const windowNs = int64(10_000_000_000)

// Sample is one stored measurement (one cycle) of a server in an epoch.
type Sample struct {
	ServerID      int64
	TNs           int64 // time of the selected request (t1)
	OffsetNs      int64 // θ
	DelayNs       int64 // δ
	UncertaintyNs int64 // u
	CenterNs      int64 // burst centre
	LI, Stratum   uint8
	TxUser        bool
}

// Reason says why a result has no delta.
type Reason string

const (
	ReasonNone                 Reason = ""
	ReasonReferenceUnavailable Reason = "reference_unavailable"
	ReasonTooFew               Reason = "ensemble_too_few"
	ReasonOutsideWindow        Reason = "outside_window"
	ReasonNoSample             Reason = "no_sample"
	ReasonUnhealthy            Reason = "unhealthy"
	ReasonOverflow             Reason = "overflow"         // a result does not fit int64
	ReasonDuplicate            Reason = "duplicate_sample" // more than one sample for the server
)

// Result is the comparison of one server in one epoch.
type Result struct {
	ServerID int64
	DeltaNs  *int64 // nil on a gap
	UNs      *int64 // nil on a gap
	Reason   Reason
	Members  int // mode c: ensemble size; mode b: 0
}

// InWindow reports whether the sample's burst centre lies in
// [epochStartNs, epochStartNs+10 s].
// The comparison is overflow-free: if the window end exceeds int64, every
// centre at or after the start is inside.
func InWindow(s Sample, epochStartNs int64) bool {
	if s.CenterNs < epochStartNs {
		return false
	}
	if epochStartNs > math.MaxInt64-windowNs {
		return true
	}
	return s.CenterNs <= epochStartNs+windowNs
}

// SelectEpoch reduces the samples of one epoch to at most one per server,
// the NTP clock-filter choice: the sample with the minimum delay δ, whose
// asymmetry error bound (u ≈ δ/2) is the smallest. Candidates are taken
// from the best non-empty class, in order: in the epoch window and healthy
// (LI != 3, stratum 1-15); in the window; any. Keeping the window as the
// first criterion preserves common view: every sample compared lies within
// the same 10 s of the epoch, whatever the probing rates of the server and
// the reference. A server whose samples all lie outside the window still
// gets one (ModeB/ModeC then report outside_window). Ties go to the
// earliest sample. counts holds the number of samples per server in the
// epoch. The result is sorted by ServerID.
func SelectEpoch(epochStartNs int64, samples []Sample) (selected []Sample, counts map[int64]int) {
	counts = map[int64]int{}
	class := func(s Sample) int {
		switch {
		case InWindow(s, epochStartNs) && sane(s):
			return 0
		case InWindow(s, epochStartNs):
			return 1
		}
		return 2
	}
	best := map[int64]int{} // server -> index into samples
	for i, s := range samples {
		counts[s.ServerID]++
		j, ok := best[s.ServerID]
		if !ok {
			best[s.ServerID] = i
			continue
		}
		b := samples[j]
		ci, cj := class(s), class(b)
		if ci < cj || (ci == cj && (s.DelayNs < b.DelayNs || (s.DelayNs == b.DelayNs && s.TNs < b.TNs))) {
			best[s.ServerID] = i
		}
	}
	selected = make([]Sample, 0, len(best))
	for _, i := range best {
		selected = append(selected, samples[i])
	}
	sort.Slice(selected, func(i, j int) bool { return selected[i].ServerID < selected[j].ServerID })
	return selected, counts
}

func subOK(a, b int64) (int64, bool) {
	d := a - b
	if (b > 0 && d > a) || (b < 0 && d < a) {
		return 0, false
	}
	return d, true
}

func addOK(a, b int64) (int64, bool) {
	d := a + b
	if (b > 0 && d < a) || (b < 0 && d > a) {
		return 0, false
	}
	return d, true
}

// unique splits samples into those whose server appears exactly once
// (sorted by ServerID) and the set of server IDs that appear more than once.
func unique(samples []Sample) ([]Sample, map[int64]bool) {
	count := map[int64]int{}
	for _, s := range samples {
		count[s.ServerID]++
	}
	dup := map[int64]bool{}
	var uniq []Sample
	for _, s := range samples {
		if count[s.ServerID] > 1 {
			dup[s.ServerID] = true
		} else {
			uniq = append(uniq, s)
		}
	}
	return uniq, dup
}

// merge returns results for the unique samples plus one duplicate result per
// duplicated server (except skip), sorted by ServerID.
func finish(rs []Result, dup map[int64]bool, skip int64, hasSkip bool, members int, setMembers bool) []Result {
	for id := range dup {
		if hasSkip && id == skip {
			continue
		}
		r := Result{ServerID: id, Reason: ReasonDuplicate}
		if setMembers {
			r.Members = members
		}
		rs = append(rs, r)
	}
	sort.Slice(rs, func(i, j int) bool { return rs[i].ServerID < rs[j].ServerID })
	return rs
}

// sane reports the LI and stratum health rule: LI != 3 and stratum 1-15.
func sane(s Sample) bool {
	return s.LI != 3 && s.Stratum >= 1 && s.Stratum <= 15
}

func ptr(v int64) *int64 { return &v }

// ModeB compares every non-reference server present in samples with the
// reference: Δ = θ_S − θ_ref, u = u_S + u_ref. If the reference sample is
// missing, outside the window, has LI 3 or a stratum outside 1-15, every
// result is a gap with ReasonReferenceUnavailable. Results are sorted by
// ServerID.
//
// Contract: at most one sample per server. A server with several samples gets
// a single result with ReasonDuplicate and no delta; a duplicated reference
// makes every result reference_unavailable. A delta or uncertainty that does
// not fit int64 is a gap with ReasonOverflow.
func ModeB(epochStartNs int64, refID int64, samples []Sample) []Result {
	refOK := RefAvailable(epochStartNs, refID, samples)
	samples, dup := unique(samples)
	var ref *Sample
	for i := range samples {
		if samples[i].ServerID == refID {
			ref = &samples[i]
			break
		}
	}
	var out []Result
	for _, s := range samples {
		if s.ServerID == refID {
			continue
		}
		r := Result{ServerID: s.ServerID}
		switch {
		case !refOK:
			r.Reason = ReasonReferenceUnavailable
		case !InWindow(s, epochStartNs):
			r.Reason = ReasonOutsideWindow
		default:
			d, ok1 := subOK(s.OffsetNs, ref.OffsetNs)
			u, ok2 := addOK(s.UncertaintyNs, ref.UncertaintyNs)
			if ok1 && ok2 {
				r.DeltaNs, r.UNs = ptr(d), ptr(u)
			} else {
				r.Reason = ReasonOverflow
			}
		}
		out = append(out, r)
	}
	return finish(out, dup, refID, true, 0, false)
}

// RefAvailable reports whether the reference can anchor mode b in the
// epoch: exactly one sample of refID, in the window, with LI != 3 and a
// stratum of 1-15. ModeB gives reference_unavailable exactly when it is false.
func RefAvailable(epochStartNs, refID int64, samples []Sample) bool {
	var ref *Sample
	n := 0
	for i := range samples {
		if samples[i].ServerID == refID {
			ref = &samples[i]
			n++
		}
	}
	return n == 1 && InWindow(*ref, epochStartNs) && sane(*ref)
}

// ModeC compares every server present in samples with the median offset of
// the healthy in-window servers: Δ = θ_S − median, u = u_S + u_m. At least
// three members are required. Results are sorted by ServerID.
//
// Contract: at most one sample per server. A server with several samples gets
// a single result with ReasonDuplicate and no delta and is excluded from the
// ensemble. A delta or uncertainty that does not fit int64 is a gap with
// ReasonOverflow.
func ModeC(epochStartNs int64, samples []Sample) []Result {
	samples, dup := unique(samples)
	// Candidates pass the window, LI and stratum rules.
	cand := map[int64]bool{}
	anyKernel := false
	for _, s := range samples {
		if InWindow(s, epochStartNs) && sane(s) {
			cand[s.ServerID] = true
			if !s.TxUser {
				anyKernel = true
			}
		}
	}
	var members []Sample
	for _, s := range samples {
		if cand[s.ServerID] && (!s.TxUser || !anyKernel) {
			members = append(members, s)
		}
	}
	n := len(members)
	sort.Slice(members, func(i, j int) bool {
		if members[i].OffsetNs != members[j].OffsetNs {
			return members[i].OffsetNs < members[j].OffsetNs
		}
		return members[i].ServerID < members[j].ServerID
	})
	var um int64
	// medA, medB are the middle θ; equal for odd N.
	var medA, medB int64
	if n >= 3 {
		medA, medB = members[n/2].OffsetNs, members[n/2].OffsetNs
		if n%2 == 1 {
			um = members[n/2].UncertaintyNs
		} else {
			medA = members[n/2-1].OffsetNs
			um = members[n/2-1].UncertaintyNs
			if u := members[n/2].UncertaintyNs; u > um {
				um = u
			}
		}
	}
	isMember := map[int64]bool{}
	for _, m := range members {
		isMember[m.ServerID] = true
	}
	var out []Result
	for _, s := range samples {
		r := Result{ServerID: s.ServerID, Members: n}
		switch {
		case !InWindow(s, epochStartNs):
			r.Reason = ReasonOutsideWindow
		case !isMember[s.ServerID]:
			r.Reason = ReasonUnhealthy
		case n < 3:
			r.Reason = ReasonTooFew
		default:
			d, ok1 := ensembleDelta(s.OffsetNs, medA, medB)
			u, ok2 := addOK(s.UncertaintyNs, um)
			if ok1 && ok2 {
				r.DeltaNs, r.UNs = ptr(d), ptr(u)
			} else {
				r.Reason = ReasonOverflow
			}
		}
		out = append(out, r)
	}
	return finish(out, dup, 0, false, n, true)
}

// Median returns the median of an ascending slice. For even N it is
// (a+b)/2 of the two middle values, exact in int64 and rounded half away
// from zero. It panics on an empty slice.
//
// The result is the rounded median for display only. A delta must always come
// from the exact difference (see ModeC), because a rounded median is not
// shift-invariant: adding a common constant to all values can change the
// rounding.
func Median(sorted []int64) int64 {
	n := len(sorted)
	if n%2 == 1 {
		return sorted[n/2]
	}
	a, b := sorted[n/2-1], sorted[n/2]
	// a/2 + b/2 cannot overflow; the remainders (each -1, 0 or 1, Go
	// truncates toward zero) carry the missing half units.
	q := a/2 + b/2
	r := a%2 + b%2
	switch r {
	case 2:
		return q + 1
	case -2:
		return q - 1
	case 0:
		return q
	}
	// r is ±1: the exact value is q ± 0.5. Round away from zero.
	s := int64(1)
	if q < 0 || (q == 0 && r < 0) {
		s = -1
	}
	if (r > 0) == (s > 0) {
		return q + s
	}
	return q
}

// ensembleDelta returns θ − (a+b)/2 as the exact rational (2θ − a − b)/2
// rounded half away from zero (for odd N, a == b and the result is exact).
// The exact value is invariant to a common offset on all θ, so the rounded
// value is too. big.Int keeps the arithmetic free of int64 overflow.
func ensembleDelta(theta, a, b int64) (int64, bool) {
	n := big.NewInt(theta)
	n.Lsh(n, 1)
	n.Sub(n, big.NewInt(a))
	n.Sub(n, big.NewInt(b))
	q, m := new(big.Int).QuoRem(n, big.NewInt(2), new(big.Int)) // truncated
	if m.Sign() > 0 {
		q.Add(q, big.NewInt(1))
	} else if m.Sign() < 0 {
		q.Sub(q, big.NewInt(1))
	}
	if !q.IsInt64() {
		return 0, false
	}
	return q.Int64(), true
}
