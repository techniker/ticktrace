package status

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"sixtopia.net/ticktrace/internal/scheduler"
	"sixtopia.net/ticktrace/internal/snmp/meinberg"
	"sixtopia.net/ticktrace/internal/snmppoll"
	"sixtopia.net/ticktrace/internal/store"
)

// defaultStoreTimeout bounds every store call.
const defaultStoreTimeout = 5 * time.Second

// wakeOffset is the delay after an epoch start at which a pass runs: after
// the comparer's pass (Start(k) + 20 s), so the comparisons of the
// completed epoch are stored.
const wakeOffset = 30 * time.Second

// snapshotMaxAgePolls is how many poll intervals old an SNMP snapshot may
// be and still count. An older one is ignored: status is never judged from
// stale device data.
const snapshotMaxAgePolls = 3

// settingComparisonMode names the setting holding the comparison mode whose
// Δ the offset limit is checked against (default "reference").
const settingComparisonMode = "comparison_mode"

// Store is the subset of the repository the evaluator uses.
type Store interface {
	ListServers(ctx context.Context) ([]store.Server, error)
	ListSNMPTargets(ctx context.Context) ([]store.SNMPTarget, error)
	Setting(ctx context.Context, key string) (string, bool, error)
	CurrentStatuses(ctx context.Context) (map[int64]store.StatusEvent, error)
	InsertStatusEvent(ctx context.Context, e store.StatusEvent) error
	UpsertStatusCurrent(ctx context.Context, c store.StatusCurrent) error
	LatestCycle(ctx context.Context, serverID, fromNs, maxEpoch int64) (store.CycleInfo, bool, error)
	EpochSample(ctx context.Context, serverID, epoch int64) (store.SampleRow, bool, error)
	EpochComparison(ctx context.Context, serverID int64, mode string, epoch int64) (store.ComparisonRow, bool, error)
	LatestSNMPSnapshot(ctx context.Context, serverID int64) (atNs int64, profile string, snapshot []byte, ok bool, err error)
}

// Deps are the evaluator's collaborators. Unset fields get production
// defaults in New.
type Deps struct {
	Store      Store
	Now        func() time.Time
	SleepUntil func(ctx context.Context, t time.Time) error
	Log        *slog.Logger
	// StoreTimeout bounds every store call (default 5 s).
	StoreTimeout time.Duration
}

// Evaluator evaluates every enabled server once per epoch and records each
// status change as a status_event. Like the comparer it shares only the
// store with the collector, the SNMP poller and the comparer, runs in its
// own goroutine and never delays them: every store call has a deadline, and
// a failure is logged and retried at the next epoch.
type Evaluator struct {
	d Deps
	// behind holds the servers whose newest stored event lies after the
	// monitor clock (a backward clock step), so that is logged once.
	behind map[int64]bool
}

// errSkip marks a server that is not judged in this pass (logged at debug
// level only; the next pass looks again).
var errSkip = errors.New("skipped this pass")

// New returns an evaluator, filling unset dependencies with defaults.
func New(d Deps) *Evaluator {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.SleepUntil == nil {
		d.SleepUntil = sleepUntil
	}
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	if d.StoreTimeout <= 0 {
		d.StoreTimeout = defaultStoreTimeout
	}
	return &Evaluator{d: d, behind: map[int64]bool{}}
}

func sleepUntil(ctx context.Context, t time.Time) error {
	d := time.Until(t)
	if d <= 0 {
		return ctx.Err()
	}
	tm := time.NewTimer(d)
	defer tm.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-tm.C:
		return nil
	}
}

// nextWake returns the first Start(k)+30 s strictly after now.
func nextWake(now time.Time) time.Time {
	ns := now.UnixNano()
	k := scheduler.Index(ns)
	w := scheduler.Start(k) + int64(wakeOffset)
	if w <= ns {
		w = scheduler.Start(k+1) + int64(wakeOffset)
	}
	return time.Unix(0, w)
}

// Run evaluates at Start(k)+30 s of every epoch k, until ctx ends. Each
// pass evaluates as of the completed epoch k−1. There is no immediate pass
// at startup: the first runs at the first Start(k)+30 s after start, so it
// never races the comparer's startup pass for the comparisons of k−1.
func (e *Evaluator) Run(ctx context.Context) {
	for {
		if err := e.d.SleepUntil(ctx, nextWake(e.d.Now())); err != nil || ctx.Err() != nil {
			return
		}
		e.pass(ctx, scheduler.Index(e.d.Now().UnixNano()))
	}
}

// pass evaluates every enabled server as of epoch k−1 and writes a
// status_event for each server whose state or reason differs from its
// newest stored event. Disabled servers are not monitored and get no
// events.
//
// A monitor-side gap is not a server fact: a server that has a stored
// status but no cycle in its window (monitor outage, collector stall)
// keeps its state, and nothing is written. A server with no attempted
// cycle and no stored status (just added, its first cycle not yet run)
// gets nothing either, so the API reports "no status yet" rather than
// "unreachable" for it. A refused server is judged without cycles.
//
// After a backward clock step the evaluation time can lie before a
// server's newest stored event; then nothing is written for that server
// (logged once) until the clock passes that event.
//
// If a pass-level read fails (servers, stored statuses, SNMP targets,
// comparison mode), the whole pass is skipped: evaluating with part of the
// inputs missing could record changes that did not happen. If a server's
// own reads fail, only that server is skipped. Both are retried at the next
// epoch, as is a failed insert (the stored state is then unchanged).
func (e *Evaluator) pass(ctx context.Context, k int64) {
	if ctx.Err() != nil {
		return
	}
	ep := k - 1
	nowNs := e.d.Now().UnixNano()

	var servers []store.Server
	var current map[int64]store.StatusEvent
	var targets []store.SNMPTarget
	var mode string
	err := e.call(ctx, func(c context.Context) (err error) { servers, err = e.d.Store.ListServers(c); return })
	if err == nil {
		err = e.call(ctx, func(c context.Context) (err error) { current, err = e.d.Store.CurrentStatuses(c); return })
	}
	if err == nil {
		err = e.call(ctx, func(c context.Context) (err error) { targets, err = e.d.Store.ListSNMPTargets(c); return })
	}
	if err == nil {
		err = e.call(ctx, func(c context.Context) error {
			v, ok, err := e.d.Store.Setting(c, settingComparisonMode)
			mode = "reference"
			if ok && v == "ensemble" {
				mode = v
			}
			return err
		})
	}
	if err != nil {
		e.warn(ctx, "status pass skipped; retried next epoch", "err", err)
		return
	}

	pollS := map[int64]int{}
	for _, t := range targets {
		pollS[t.ServerID] = snmppoll.EffectiveIntervalS(t.PollIntervalS)
	}
	follows := store.FollowsOthers(servers)
	for _, sv := range servers {
		if ctx.Err() != nil {
			return
		}
		if !sv.Enabled {
			continue
		}
		in, err := e.input(ctx, sv, ep, follows, mode, pollS, nowNs)
		if errors.Is(err, errSkip) {
			e.d.Log.Debug("status not evaluated this pass", "server", sv.ID, "why", err)
			continue
		}
		if err != nil {
			e.warn(ctx, "status evaluation failed; retried next epoch", "server", sv.ID, "err", err)
			continue
		}
		cur, hasCur := current[sv.ID]
		if sv.State != "refused" && !in.HasCycle {
			// A monitor-side gap keeps the stored state; a server with no
			// attempted cycle yet (just added) gets no status until one ran.
			continue
		}
		res := Evaluate(in)
		// The current row is rewritten on every real evaluation, but only
		// once the event decision is settled, so state and since_ns cannot
		// disagree: a held or failed event write skips it for this pass, as
		// does the monitor gap above (its as_of then ages and the API
		// reports stale).
		asOf := in.AsOfNs
		if asOf == 0 {
			asOf = nowNs
		}
		cs := store.StatusCurrent{ServerID: sv.ID, State: string(res.State), Reason: res.Reason,
			WithinUncertaintyOfLimit: res.WithinUncertaintyOfLimit, LimitBasis: res.LimitBasis,
			AsOfNs: asOf, EvaluatedNs: nowNs}
		changed := !hasCur || cur.State != string(res.State) || cur.Reason != res.Reason
		if changed {
			if hasCur && nowNs < cur.TNs {
				if !e.behind[sv.ID] {
					e.behind[sv.ID] = true
					e.warn(ctx, "monitor clock is before the newest status event; status changes held until it passes",
						"server", sv.ID, "now_ns", nowNs, "event_ns", cur.TNs)
				}
				continue
			}
			delete(e.behind, sv.ID)
			ev := store.StatusEvent{ServerID: sv.ID, TNs: nowNs, State: string(res.State), Reason: res.Reason}
			if err := e.call(ctx, func(c context.Context) error { return e.d.Store.InsertStatusEvent(c, ev) }); err != nil {
				e.warn(ctx, "writing status change failed; retried next epoch", "server", sv.ID, "err", err)
				continue
			}
		}
		if err := e.call(ctx, func(c context.Context) error { return e.d.Store.UpsertStatusCurrent(c, cs) }); err != nil {
			e.warn(ctx, "writing current status failed; retried next epoch", "server", sv.ID, "err", err)
		}
	}
}

// input gathers the evaluation input of one server as of epoch ep.
//
//   - The latest attempted cycle is looked up within StaleAfter(interval)
//     before Start(ep); none there leaves HasCycle false.
//   - The sample is the one of that cycle's epoch (its minimum-delay
//     sample when a sub-epoch interval gave several, as in the comparison). If the cycle has a
//     sample but its row is missing (a retention edge), the server is
//     skipped this pass (errSkip) rather than judged.
//   - Δ is the comparison row of the configured mode for exactly that
//     epoch. A missing row is treated like a gap row: no Δ, and the offset
//     limit falls back to θ. An older epoch's Δ is never paired with this
//     sample.
//   - The SNMP snapshot counts only for a server with an SNMP target and
//     when it is at most 3 poll intervals old; an unreadable snapshot is
//     logged and ignored.
func (e *Evaluator) input(ctx context.Context, sv store.Server, ep int64, follows bool, mode string,
	pollS map[int64]int, nowNs int64) (Input, error) {
	in := Input{Server: sv}
	if sv.State == "refused" {
		return in, nil // nothing else is looked at
	}
	window := StaleAfter(scheduler.Interval(sv.IntervalS, sv.BackoffMult, sv.IsReference, follows))
	fromNs := scheduler.Start(ep) - int64(window)

	var cyc store.CycleInfo
	var ok bool
	if err := e.call(ctx, func(c context.Context) (err error) {
		cyc, ok, err = e.d.Store.LatestCycle(c, sv.ID, fromNs, ep)
		return
	}); err != nil {
		return in, err
	}
	if !ok {
		return in, nil
	}
	in.AsOfNs = scheduler.Start(cyc.Epoch)
	in.HasCycle, in.LastCycleHasSample, in.LastCycleReason, in.LastCycleKiss = true, cyc.HasSample, cyc.Reason, cyc.Kiss
	if cyc.HasSample {
		var smp store.SampleRow
		if err := e.call(ctx, func(c context.Context) (err error) {
			smp, ok, err = e.d.Store.EpochSample(c, sv.ID, cyc.Epoch)
			return
		}); err != nil {
			return in, err
		}
		if !ok {
			return in, fmt.Errorf("%w: sample of epoch %d missing", errSkip, cyc.Epoch)
		}
		in.Last = &smp
		var cmp store.ComparisonRow
		if err := e.call(ctx, func(c context.Context) (err error) {
			cmp, ok, err = e.d.Store.EpochComparison(c, sv.ID, mode, cyc.Epoch)
			return
		}); err != nil {
			return in, err
		}
		if ok && cmp.DeltaNs != nil && cmp.UNs != nil {
			in.DeltaNs, in.DeltaUNs, in.DeltaMode = cmp.DeltaNs, cmp.UNs, mode
		}
	}

	poll, hasTarget := pollS[sv.ID]
	if !hasTarget {
		return in, nil
	}
	var atNs int64
	var raw []byte
	if err := e.call(ctx, func(c context.Context) (err error) {
		atNs, _, raw, ok, err = e.d.Store.LatestSNMPSnapshot(c, sv.ID)
		return
	}); err != nil {
		return in, err
	}
	if !ok || nowNs-atNs > snapshotMaxAgePolls*int64(poll)*int64(time.Second) {
		return in, nil
	}
	var snap meinberg.Snapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		e.warn(ctx, "unreadable SNMP snapshot ignored for status", "server", sv.ID, "err", err)
		return in, nil
	}
	in.Snapshot = &snap
	return in, nil
}

// call runs fn with a context bounded by the store timeout.
func (e *Evaluator) call(ctx context.Context, fn func(context.Context) error) error {
	c, cancel := context.WithTimeout(ctx, e.d.StoreTimeout)
	defer cancel()
	if err := fn(c); err != nil {
		return fmt.Errorf("status: %w", err)
	}
	return nil
}

// warn logs unless ctx has ended (errors on shutdown are expected).
func (e *Evaluator) warn(ctx context.Context, msg string, args ...any) {
	if ctx.Err() == nil {
		e.d.Log.Warn(msg, args...)
	}
}
