// Package comparer computes the common-view comparisons. Once per 64 s
// epoch it (re)computes mode b (against the reference server) and mode c
// (against the ensemble median) for the last 15 epochs from stored samples
// and upserts the results, so samples that arrive late (a collector buffer
// flush after a database outage) replace earlier gaps. Each pass also
// recomputes older epochs of the last 24 h in which some sampled server has
// no comparison yet, so a flush after a long outage is covered too, also
// when it wrote an epoch in parts. It shares
// only the store with the collector and the SNMP poller and never delays
// either.
package comparer

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"sixtopia.net/ticktrace/internal/compare"
	"sixtopia.net/ticktrace/internal/scheduler"
	"sixtopia.net/ticktrace/internal/store"
)

// storeCallTimeout bounds every store call.
const storeCallTimeout = 5 * time.Second

// lookback is the number of past epochs recomputed on every pass.
const lookback = 15

// healWindow is how far back a pass looks for epochs that have samples but
// no comparisons: the late-data horizon of the window set, which the
// aggregate refresh windows are sized for. healLimit caps how many of them
// one pass computes.
const (
	healWindow = store.LateDataHorizon
	healLimit  = 200
)

// wakeOffset is the delay after an epoch start at which a pass runs, so the
// bursts of the previous epoch (start + jitter + burst) are written.
const wakeOffset = 20 * time.Second

// Comparison modes as stored.
const (
	ModeReference = "reference"
	ModeEnsemble  = "ensemble"
)

// Store is the subset of the repository the comparer uses.
type Store interface {
	ListServers(ctx context.Context) ([]store.Server, error)
	EpochSamples(ctx context.Context, epoch int64) ([]compare.Sample, error)
	// EpochCycles returns the servers with an ntp_cycle row (an attempted
	// probe, failed or not) in the epoch.
	EpochCycles(ctx context.Context, epoch int64) ([]int64, error)
	EpochsMissingComparisons(ctx context.Context, fromNs, toNs int64, limit int) ([]int64, error)
	UpsertComparisons(ctx context.Context, rows []store.ComparisonRow) error
}

// Deps are the comparer's collaborators. Nil function fields get production
// defaults in New.
type Deps struct {
	Store      Store
	Now        func() time.Time
	SleepUntil func(ctx context.Context, t time.Time) error
	Log        *slog.Logger
}

// Comparer runs the comparison loop.
type Comparer struct {
	d Deps
}

// New returns a comparer, filling unset dependencies with defaults.
func New(d Deps) *Comparer {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.SleepUntil == nil {
		d.SleepUntil = sleepUntil
	}
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	return &Comparer{d: d}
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

// nextWake returns the first Start(k)+20 s strictly after now.
func nextWake(now time.Time) time.Time {
	ns := now.UnixNano()
	k := scheduler.Index(ns)
	w := scheduler.Start(k) + int64(wakeOffset)
	if w <= ns {
		w = scheduler.Start(k+1) + int64(wakeOffset)
	}
	return time.Unix(0, w)
}

// Run computes the last 15 epochs once at startup, then at Start(k)+20 s of
// every epoch k computes epochs k−15 … k−1, until ctx ends. The window is
// always taken relative to the current clock, so it never includes the
// current or a future epoch, even after a clock step (a backward step is
// logged).
func (c *Comparer) Run(ctx context.Context) {
	last := scheduler.Index(c.d.Now().UnixNano())
	c.pass(ctx, last)
	for {
		if err := c.d.SleepUntil(ctx, nextWake(c.d.Now())); err != nil || ctx.Err() != nil {
			return
		}
		k := scheduler.Index(c.d.Now().UnixNano())
		if k < last {
			c.d.Log.Warn("monitor clock stepped back", "epochs", last-k, "last", last, "now", k)
		}
		last = k
		c.pass(ctx, k)
	}
}

// pass computes epochs k−15 … k−1, then up to 200 older epochs of the last
// 24 h (before Start(k)) in which a sampled server has no comparison,
// oldest first. A failed epoch is logged and retried by a later pass.
func (c *Comparer) pass(ctx context.Context, k int64) {
	if ctx.Err() != nil {
		return
	}
	servers, err := c.listServers(ctx)
	if err != nil {
		c.warn(ctx, "comparison pass skipped; retried next pass", "err", err)
		return
	}
	for e := k - lookback; e < k; e++ {
		if ctx.Err() != nil {
			return
		}
		if err := c.computeEpoch(ctx, e, servers); err != nil {
			c.warn(ctx, "comparison failed; retried next pass", "epoch", e, "err", err)
		}
	}
	if ctx.Err() != nil {
		return
	}
	toNs := scheduler.Start(k)
	mctx, cancel := context.WithTimeout(ctx, storeCallTimeout)
	missing, err := c.d.Store.EpochsMissingComparisons(mctx, toNs-int64(healWindow), toNs, healLimit)
	cancel()
	if err != nil {
		c.warn(ctx, "listing epochs without comparisons failed; retried next pass", "err", err)
		return
	}
	for _, e := range missing {
		if e >= k-lookback {
			continue // the lookback covers it
		}
		if ctx.Err() != nil {
			return
		}
		if err := c.computeEpoch(ctx, e, servers); err != nil {
			c.warn(ctx, "comparison failed; retried next pass", "epoch", e, "err", err)
		}
	}
}

// warn logs unless ctx has ended (errors on shutdown are expected).
func (c *Comparer) warn(ctx context.Context, msg string, args ...any) {
	if ctx.Err() == nil {
		c.d.Log.Warn(msg, args...)
	}
}

func (c *Comparer) listServers(ctx context.Context) ([]store.Server, error) {
	lctx, cancel := context.WithTimeout(ctx, storeCallTimeout)
	defer cancel()
	servers, err := c.d.Store.ListServers(lctx)
	if err != nil {
		return nil, fmt.Errorf("comparer: list servers: %w", err)
	}
	return servers, nil
}

// ComputeEpoch computes both modes of epoch k from stored samples and
// attempted cycles and upserts the rows in one call (see Rows).
func (c *Comparer) ComputeEpoch(ctx context.Context, k int64) error {
	servers, err := c.listServers(ctx)
	if err != nil {
		return err
	}
	return c.computeEpoch(ctx, k, servers)
}

func (c *Comparer) computeEpoch(ctx context.Context, k int64, servers []store.Server) error {
	sctx, cancel := context.WithTimeout(ctx, storeCallTimeout)
	samples, err := c.d.Store.EpochSamples(sctx, k)
	cancel()
	if err != nil {
		return fmt.Errorf("comparer: epoch %d samples: %w", k, err)
	}
	cctx, cancel := context.WithTimeout(ctx, storeCallTimeout)
	attempted, err := c.d.Store.EpochCycles(cctx, k)
	cancel()
	if err != nil {
		return fmt.Errorf("comparer: epoch %d cycles: %w", k, err)
	}
	rows := Rows(k, servers, attempted, samples)
	if len(rows) == 0 {
		return nil
	}
	uctx, cancel := context.WithTimeout(ctx, storeCallTimeout)
	err = c.d.Store.UpsertComparisons(uctx, rows)
	cancel()
	if err != nil {
		return fmt.Errorf("comparer: epoch %d upsert: %w", k, err)
	}
	return nil
}

// Rows builds the comparison rows of epoch k.
//
//   - Mode b runs only when a reference server exists (the current
//     IsReference). If the reference is unavailable in the epoch (no
//     sample, i.e. not probed or failed; unhealthy; outside the window;
//     duplicated), every mode b row is reference_unavailable, including
//     those of attempted servers without a sample.
//   - Mode c always runs.
//   - A server gets a no_sample row only if the collector attempted a probe
//     in epoch k (attempted, from ntp_cycle) and it has no usable sample.
//     Due-ness is never recomputed from the current interval or back-off
//     multipliers, which change over time; a server not probed in the
//     epoch gets no row.
//   - Results of servers with a sample are kept regardless of the server's
//     current state, since the measurement was real.
//   - A server probed at a sub-epoch interval has several samples in the
//     epoch; compare.SelectEpoch keeps the minimum-delay one in the epoch
//     window (clock filter), and every row of the server records how many
//     samples it had (Samples).
func Rows(k int64, servers []store.Server, attempted []int64, samples []compare.Sample) []store.ComparisonRow {
	start := scheduler.Start(k)
	samples, counts := compare.SelectEpoch(start, samples)
	has := map[int64]bool{}
	for _, s := range samples {
		has[s.ServerID] = true
	}
	var gaps []int64 // attempted without a sample, ascending, unique
	seen := map[int64]bool{}
	for _, id := range attempted {
		if !has[id] && !seen[id] {
			seen[id] = true
			gaps = append(gaps, id)
		}
	}
	slices.Sort(gaps)
	var ref *store.Server
	for i := range servers {
		if servers[i].IsReference {
			ref = &servers[i]
			break
		}
	}
	row := func(mode string, refID *int64, r compare.Result) store.ComparisonRow {
		return store.ComparisonRow{
			Epoch: k, TNs: start, ServerID: r.ServerID, Mode: mode, RefServerID: refID,
			DeltaNs: r.DeltaNs, UNs: r.UNs, Reason: string(r.Reason), Members: r.Members,
			Samples: counts[r.ServerID],
		}
	}
	var rows []store.ComparisonRow

	if ref != nil {
		refID := ref.ID
		for _, r := range compare.ModeB(start, refID, samples) {
			rows = append(rows, row(ModeReference, &refID, r))
		}
		gapReason := compare.ReasonNoSample
		if !compare.RefAvailable(start, refID, samples) {
			gapReason = compare.ReasonReferenceUnavailable
		}
		for _, id := range gaps {
			if id != refID {
				rows = append(rows, row(ModeReference, &refID, compare.Result{ServerID: id, Reason: gapReason}))
			}
		}
	}

	members := 0
	for _, r := range compare.ModeC(start, samples) {
		members = r.Members
		rows = append(rows, row(ModeEnsemble, nil, r))
	}
	for _, id := range gaps {
		rows = append(rows, row(ModeEnsemble, nil, compare.Result{ServerID: id, Reason: compare.ReasonNoSample, Members: members}))
	}
	return rows
}
