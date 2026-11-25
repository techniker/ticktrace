// Package status derives a server's public status from protocol facts and
// the operator's limits, and records status changes.
//
// The status is the most severe applicable state, in this order:
//
//	refused            the server sent a kiss-o'-death DENY or RSTR
//	unreachable        no valid response in the latest attempted cycle (a
//	                   kiss-o'-death RATE is a response: the server answered)
//	unsynchronized     LI = 3, stratum 16, or the device reports not synchronized
//	rate_limited       a kiss-o'-death RATE backed probing off
//	refclock_degraded  the Meinberg refclock is not in a fully synchronized state
//	outside_limit      an operator limit is exceeded beyond doubt
//	synchronized       none of the above
//
// outside_limit is the operator's declared policy, not a protocol fault.
package status

import (
	"fmt"
	"strings"
	"time"

	"sixtopia.net/ticktrace/internal/scheduler"
	"sixtopia.net/ticktrace/internal/snmp/meinberg"
	"sixtopia.net/ticktrace/internal/store"
)

// State is a server status, as stored in status_event.state.
type State string

// The states, most severe first.
const (
	StateRefused          State = "refused"
	StateUnreachable      State = "unreachable"
	StateUnsynchronized   State = "unsynchronized"
	StateRateLimited      State = "rate_limited"
	StateRefclockDegraded State = "refclock_degraded"
	StateOutsideLimit     State = "outside_limit"
	StateSynchronized     State = "synchronized"
)

// Names of the limits that can be inconclusive (Result.WithinUncertaintyOfLimit).
const (
	LimitOffset = "offset" // |θ|
	LimitDelta  = "delta"  // |Δ| of the configured comparison mode (see Result.LimitBasis)
)

// ReasonRefused is the reason of the refused state.
const ReasonRefused = "kiss-o'-death DENY or RSTR received; probing stopped until re-enabled"

// Input is everything one evaluation looks at.
type Input struct {
	// Server carries the kiss-o'-death state (State, BackoffMult) and the
	// operator limits.
	Server store.Server
	// HasCycle is false when no attempted cycle was found for the server.
	HasCycle bool
	// LastCycleHasSample reports whether the latest attempted cycle produced
	// a usable sample; Last is that sample. LastCycleReason is why it did
	// not (the ntp_cycle reason, e.g. "timeout").
	LastCycleHasSample bool
	LastCycleReason    string
	// LastCycleKiss is the kiss code that ended the latest cycle, if any.
	LastCycleKiss string
	Last          *store.SampleRow
	// Snapshot is the latest Meinberg SNMP snapshot, or nil when there is
	// none or it is stale; stale device data is never judged.
	Snapshot *meinberg.Snapshot
	// DeltaNs and DeltaUNs are Δ ± u of the configured comparison mode
	// (DeltaMode: "reference" or "ensemble") for the latest cycle; nil when
	// there is no value.
	DeltaNs, DeltaUNs *int64
	DeltaMode         string
	// AsOfNs is the start of the evaluated cycle's epoch; 0 when there is no
	// cycle (the evaluator then uses the evaluation time).
	AsOfNs int64
}

// Bases of the offset limit (Result.LimitBasis).
const (
	BasisTheta          = "theta"
	BasisDeltaReference = "delta_reference"
	BasisDeltaEnsemble  = "delta_ensemble"
)

// Result is the evaluated status. Reason is a stable text (no measured
// values), so a status_event is written only when the condition changes.
// WithinUncertaintyOfLimit names the limits (LimitOffset, LimitDelta) the
// measurement neither proves exceeded nor proves kept; it is filled for
// every state judged from a valid sample (rate_limited and below).
// LimitBasis names the quantity the offset limit was checked on
// (BasisTheta, BasisDeltaReference, BasisDeltaEnsemble); "" when it was not
// checked (no offset limit, or no valid sample).
type Result struct {
	State                    State
	Reason                   string
	WithinUncertaintyOfLimit []string
	LimitBasis               string
}

// Evaluate returns the status of one server. It is pure.
//
// Limits (all optional, nil = none):
//   - Limits.OffsetNs applies to |Δ| with the comparison's u when a Δ value
//     exists (Δ removes the monitor clock's own error, so a breach blames
//     the server, not the monitor), otherwise to |θ| with u = the sample's
//     uncertainty (e.g. the reference server itself, or a comparison gap).
//     Never both. It is exceeded only when proven including uncertainty,
//     |v| − u > limit; |v| − u ≤ limit < |v| + u is "within uncertainty of
//     limit".
//   - Limits.RootDistNs applies to root_delay/2 + root_disp, Limits.DelayNs
//     to δ, Limits.TempC to the device temperature (whole °C, SNMP). These
//     are compared directly (value > limit): the root distance is
//     self-reported by the server and carries no measurement uncertainty of
//     ours, δ is measured directly, and the temperature is a device reading.
func Evaluate(in Input) Result {
	if in.Server.State == "refused" {
		return Result{State: StateRefused, Reason: ReasonRefused}
	}
	if in.HasCycle && !in.LastCycleHasSample && in.LastCycleKiss == "RATE" {
		return rateKissed(in)
	}
	if !in.LastCycleHasSample || in.Last == nil {
		if !in.HasCycle {
			return Result{State: StateUnreachable, Reason: "no measurement yet"}
		}
		reason := "no valid response in the last cycle"
		if in.LastCycleReason != "" {
			reason += " (" + in.LastCycleReason + ")"
		}
		return Result{State: StateUnreachable, Reason: reason}
	}
	if r := unsynchronized(in.Last, in.Snapshot); len(r) > 0 {
		return Result{State: StateUnsynchronized, Reason: strings.Join(r, "; ")}
	}
	breaches, within, basis := limits(in)
	res := Result{WithinUncertaintyOfLimit: within, LimitBasis: basis}
	switch {
	case in.Server.BackoffMult > 1:
		res.State = StateRateLimited
		res.Reason = fmt.Sprintf("kiss-o'-death RATE: probing backed off ×%d", in.Server.BackoffMult)
	case len(degraded(in.Snapshot)) > 0:
		res.State = StateRefclockDegraded
		res.Reason = strings.Join(degraded(in.Snapshot), "; ")
	case len(breaches) > 0:
		res.State = StateOutsideLimit
		res.Reason = strings.Join(breaches, "; ")
	default:
		res.State = StateSynchronized
	}
	return res
}

// rateKissed evaluates a server whose latest cycle ended in a kiss-o'-death
// RATE without a sample. The server answered, so it is reachable; with no
// sample only the device's state can still say it is unsynchronized, and
// no limit is judged. The collector raises BackoffMult on RATE; should that
// write not have landed yet, the kiss itself still makes it rate_limited.
func rateKissed(in Input) Result {
	if r := snapshotUnsynchronized(in.Snapshot); len(r) > 0 {
		return Result{State: StateUnsynchronized, Reason: strings.Join(r, "; ")}
	}
	reason := "kiss-o'-death RATE received"
	if in.Server.BackoffMult > 1 {
		reason = fmt.Sprintf("kiss-o'-death RATE: probing backed off ×%d", in.Server.BackoffMult)
	}
	return Result{State: StateRateLimited, Reason: reason}
}

// unsynchronized lists why the server or its device is not synchronized.
// The sample's unsync flag is derived from LI and stratum, so it is named
// only when neither of those already says so.
func unsynchronized(s *store.SampleRow, snap *meinberg.Snapshot) []string {
	var r []string
	if s.LI == 3 {
		r = append(r, "leap indicator 3 (not synchronized)")
	}
	if s.Stratum == 16 {
		r = append(r, "stratum 16 (not synchronized)")
	}
	if s.Unsync && len(r) == 0 {
		r = append(r, "server reports not synchronized")
	}
	return append(r, snapshotUnsynchronized(snap)...)
}

// snapshotUnsynchronized lists why the device reports not synchronized.
func snapshotUnsynchronized(snap *meinberg.Snapshot) []string {
	if snap == nil {
		return nil
	}
	var r []string
	// LTNG labels the state notSynchronized, MEINBERG-OS notSync.
	if st := snap.NTP.State; st == "notSynchronized" || st == "notSync" {
		r = append(r, "device NTP state "+st)
	}
	for _, rc := range snap.Refclocks {
		if rc.Usage == "primary" && rc.State == "notSynchronized" {
			r = append(r, fmt.Sprintf("primary refclock %d notSynchronized", rc.Index))
		}
	}
	return r
}

// degraded lists why the device's reference clocks are degraded:
//   - a synchronized refclock whose substate is not a synchronized value.
//     Synchronized substates end in "Sync" (gpsSync, lwSync, mrsGpsSync, …)
//     or are mrsSyncE (synchronized to SyncE); "notAvailable" means the
//     refclock type has no substate and is not judged, nor is an absent one;
//   - usage labels present but no refclock with usage primary (the device
//     runs without its primary reference). A secondary next to a primary is
//     normal;
//
// The device's list of pending alarms is not judged: it holds system-wide
// notifications (on the LANTIME M400 for example 25 and 26, from the
// MIB's reserved "External Events" range, and 79, "SyncMon Alert", which
// concerns the device's monitoring of other time sources), not the state of
// its own reference clock. The card shows the list as reported.
func degraded(snap *meinberg.Snapshot) []string {
	if snap == nil {
		return nil
	}
	var r []string
	for _, rc := range snap.Refclocks {
		if rc.State == "synchronized" && !syncSubstate(rc.Substate) {
			r = append(r, fmt.Sprintf("refclock %d substate %s", rc.Index, rc.Substate))
		}
	}
	var usages []string
	primary := false
	for _, rc := range snap.Refclocks {
		if rc.Usage == "" {
			continue
		}
		primary = primary || rc.Usage == "primary"
		usages = append(usages, fmt.Sprintf("refclock %d usage %s", rc.Index, rc.Usage))
	}
	if len(usages) > 0 && !primary {
		r = append(r, "no primary refclock ("+strings.Join(usages, ", ")+")")
	}
	return r
}

func syncSubstate(s string) bool {
	return s == "" || s == "notAvailable" || strings.HasSuffix(s, "Sync") || s == "mrsSyncE"
}

// limits evaluates the operator limits; see Evaluate.
func limits(in Input) (breaches, within []string, basis string) {
	l := in.Server.Limits
	s := in.Last
	if l.OffsetNs != nil {
		v, u, name, text := s.OffsetNs, s.UncertaintyNs, LimitOffset, "|θ|"
		basis = BasisTheta
		if in.DeltaNs != nil && in.DeltaUNs != nil {
			v, u, name, text = *in.DeltaNs, *in.DeltaUNs, LimitDelta, "|Δ|"
			basis = BasisDeltaReference
			if in.DeltaMode == "ensemble" {
				basis = BasisDeltaEnsemble
			}
		}
		switch proven(v, u, *l.OffsetNs) {
		case exceeded:
			breaches = append(breaches, text+" beyond limit including uncertainty")
		case inconclusive:
			within = append(within, name)
		}
	}
	if l.RootDistNs != nil && s.RootDelayNs/2+s.RootDispNs > *l.RootDistNs {
		breaches = append(breaches, "root distance above limit")
	}
	if l.DelayNs != nil && s.DelayNs > *l.DelayNs {
		breaches = append(breaches, "δ above limit")
	}
	if l.TempC != nil && in.Snapshot != nil && in.Snapshot.TempC != nil && *in.Snapshot.TempC > *l.TempC {
		breaches = append(breaches, "device temperature above limit")
	}
	return breaches, within, basis
}

type verdict int

const (
	kept verdict = iota
	inconclusive
	exceeded
)

// proven compares |v| ± u with limit: exceeded when |v| − u > limit,
// inconclusive when additionally |v| + u > limit, kept otherwise. u < 0 is
// treated as 0. The comparisons are arranged so nothing overflows for
// non-negative limits.
func proven(v, u, limit int64) verdict {
	a := v
	if a < 0 {
		a = -a
		if a < 0 { // math.MinInt64
			a = 1<<63 - 1
		}
	}
	u = max(u, 0)
	switch {
	case a-u > limit:
		return exceeded
	case a > limit-u:
		return inconclusive
	}
	return kept
}

// StaleAfter is how old the evaluated cycle (as_of) of a server probed
// every interval may be before its status counts as stale: two probing
// intervals plus one epoch. Status is evaluated once per epoch on the
// epoch grid (as_of is an epoch start), so an interval shorter than an
// epoch counts as one epoch here: a 1 s server is stale after 192 s, like
// a 64 s one, not after 66 s, which every as_of would already exceed.
func StaleAfter(interval time.Duration) time.Duration {
	return 2*max(interval, scheduler.Epoch) + scheduler.Epoch
}
