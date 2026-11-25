package status

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/scheduler"
	"sixtopia.net/ticktrace/internal/snmp/meinberg"
	"sixtopia.net/ticktrace/internal/store"
)

const k0 = int64(28_046_875) // Start(k0) ≈ 1.795e18 ns

// fakeStore serves one cycle, sample and comparison per server, and records
// inserted events. fail makes the named method fail; block makes it wait
// for its context to end.
type fakeStore struct {
	mu         sync.Mutex
	servers    []store.Server
	events     map[int64]store.StatusEvent // current
	inserted   []store.StatusEvent
	currents   map[int64]store.StatusCurrent
	cycles     map[int64]store.CycleInfo
	samples    map[int64]store.SampleRow
	cmps       map[int64]store.ComparisonRow
	targets    []store.SNMPTarget
	snaps      map[int64]snapRow
	mode       string
	fail       map[string]bool
	block      map[string]bool
	noDeadline []string // calls made without a deadline
	cycleArgs  []cycleCall
	cmpModes   []string
}

type snapRow struct {
	atNs int64
	raw  []byte
}

type cycleCall struct{ id, fromNs, maxEpoch int64 }

func newFake(servers ...store.Server) *fakeStore {
	return &fakeStore{servers: servers, events: map[int64]store.StatusEvent{}, cycles: map[int64]store.CycleInfo{},
		samples: map[int64]store.SampleRow{}, cmps: map[int64]store.ComparisonRow{}, snaps: map[int64]snapRow{},
		fail: map[string]bool{}, block: map[string]bool{}}
}

// call records the deadline and applies fail/block for method m.
func (f *fakeStore) call(ctx context.Context, m string) error {
	f.mu.Lock()
	if _, ok := ctx.Deadline(); !ok {
		f.noDeadline = append(f.noDeadline, m)
	}
	fail, block := f.fail[m], f.block[m]
	f.mu.Unlock()
	if block {
		<-ctx.Done()
		return ctx.Err()
	}
	if fail {
		return errors.New("db down")
	}
	return nil
}

func (f *fakeStore) ListServers(ctx context.Context) ([]store.Server, error) {
	if err := f.call(ctx, "ListServers"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]store.Server(nil), f.servers...), nil
}

func (f *fakeStore) ListSNMPTargets(ctx context.Context) ([]store.SNMPTarget, error) {
	if err := f.call(ctx, "ListSNMPTargets"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]store.SNMPTarget(nil), f.targets...), nil
}

func (f *fakeStore) Setting(ctx context.Context, key string) (string, bool, error) {
	if err := f.call(ctx, "Setting"); err != nil {
		return "", false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if key != "comparison_mode" || f.mode == "" {
		return "", false, nil
	}
	return f.mode, true, nil
}

func (f *fakeStore) CurrentStatuses(ctx context.Context) (map[int64]store.StatusEvent, error) {
	if err := f.call(ctx, "CurrentStatuses"); err != nil {
		return nil, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[int64]store.StatusEvent{}
	for k, v := range f.events {
		out[k] = v
	}
	return out, nil
}

func (f *fakeStore) InsertStatusEvent(ctx context.Context, e store.StatusEvent) error {
	if err := f.call(ctx, "InsertStatusEvent"); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inserted = append(f.inserted, e)
	f.events[e.ServerID] = e
	return nil
}

func (f *fakeStore) UpsertStatusCurrent(ctx context.Context, c store.StatusCurrent) error {
	if err := f.call(ctx, "UpsertStatusCurrent"); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.currents == nil {
		f.currents = map[int64]store.StatusCurrent{}
	}
	f.currents[c.ServerID] = c
	return nil
}

func (f *fakeStore) LatestCycle(ctx context.Context, id, fromNs, maxEpoch int64) (store.CycleInfo, bool, error) {
	if err := f.call(ctx, "LatestCycle"); err != nil {
		return store.CycleInfo{}, false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cycleArgs = append(f.cycleArgs, cycleCall{id, fromNs, maxEpoch})
	c, ok := f.cycles[id]
	return c, ok, nil
}

func (f *fakeStore) EpochSample(ctx context.Context, id, epoch int64) (store.SampleRow, bool, error) {
	if err := f.call(ctx, "EpochSample"); err != nil {
		return store.SampleRow{}, false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.samples[id]
	return s, ok, nil
}

func (f *fakeStore) EpochComparison(ctx context.Context, id int64, mode string, epoch int64) (store.ComparisonRow, bool, error) {
	if err := f.call(ctx, "EpochComparison"); err != nil {
		return store.ComparisonRow{}, false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cmpModes = append(f.cmpModes, mode)
	c, ok := f.cmps[id]
	if !ok || c.Epoch != epoch {
		return store.ComparisonRow{}, false, nil
	}
	return c, true, nil
}

func (f *fakeStore) LatestSNMPSnapshot(ctx context.Context, id int64) (int64, string, []byte, bool, error) {
	if err := f.call(ctx, "LatestSNMPSnapshot"); err != nil {
		return 0, "", nil, false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.snaps[id]
	return s.atNs, "ltng", s.raw, ok, nil
}

func (f *fakeStore) set(fn func(f *fakeStore)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *fakeStore) takeInserted() []store.StatusEvent {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.inserted
	f.inserted = nil
	return out
}

func srv(id int64) store.Server {
	return store.Server{ID: id, Enabled: true, State: "active", IntervalS: 64, BackoffMult: 1}
}

func good(epoch int64) (store.CycleInfo, store.SampleRow) {
	return store.CycleInfo{Epoch: epoch, HasSample: true},
		store.SampleRow{TNs: scheduler.Start(epoch) + 3e8, OffsetNs: 1000, DelayNs: 1_000_000, UncertaintyNs: 500_000, Stratum: 1}
}

type logBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func newEval(fs *fakeStore, now time.Time, logs *logBuf) *Evaluator {
	d := Deps{Store: fs, Now: func() time.Time { return now }}
	if logs != nil {
		d.Log = slog.New(slog.NewTextHandler(logs, nil))
	}
	return New(d)
}

func TestEvaluatorWritesOnChangeOnly(t *testing.T) {
	ctx := context.Background()
	fs := newFake(srv(1), srv(2))
	c, s := good(k0 - 1)
	fs.cycles[1], fs.samples[1] = c, s
	now := time.Unix(0, scheduler.Start(k0)+30e9)
	ev := newEval(fs, now, nil)

	ev.pass(ctx, k0)
	got := fs.takeInserted()
	require.Len(t, got, 1, "server 2 has no attempted cycle yet: no status")
	assert.Equal(t, store.StatusEvent{ServerID: 1, TNs: now.UnixNano(), State: "synchronized"}, got[0])

	// Nothing changed: no rows.
	ev.pass(ctx, k0)
	assert.Empty(t, fs.takeInserted())

	// Server 2's first attempted cycle times out: its first status.
	fs.set(func(f *fakeStore) { f.cycles[2] = store.CycleInfo{Epoch: k0 - 1, Reason: "timeout"} })
	ev.pass(ctx, k0)
	got = fs.takeInserted()
	require.Len(t, got, 1)
	assert.Equal(t, store.StatusEvent{ServerID: 2, TNs: now.UnixNano(), State: "unreachable",
		Reason: "no valid response in the last cycle (timeout)"}, got[0])

	// A reason change alone is a change.
	fs.set(func(f *fakeStore) { f.cycles[2] = store.CycleInfo{Epoch: k0 - 1, Reason: "refused"} })
	ev.pass(ctx, k0)
	got = fs.takeInserted()
	require.Len(t, got, 1)
	assert.Equal(t, "no valid response in the last cycle (refused)", got[0].Reason)

	// A state change of server 1.
	fs.set(func(f *fakeStore) { f.servers[0].BackoffMult = 2 })
	ev.pass(ctx, k0)
	got = fs.takeInserted()
	require.Len(t, got, 1)
	assert.Equal(t, store.StatusEvent{ServerID: 1, TNs: now.UnixNano(), State: "rate_limited", Reason: "kiss-o'-death RATE: probing backed off ×2"}, got[0])

	// A restarted evaluator starts from the stored state: still no rows.
	newEval(fs, now, nil).pass(ctx, k0)
	assert.Empty(t, fs.takeInserted())
}

func TestEvaluatorInputs(t *testing.T) {
	ctx := context.Background()
	ref := srv(1)
	ref.IsReference = true
	slow := srv(2)
	slow.IntervalS = 256
	slow.Limits.OffsetNs = p64(800_000)
	disabled := srv(3)
	disabled.Enabled = false
	fs := newFake(ref, slow, disabled)
	fs.mode = "ensemble"
	c, s := good(k0 - 3)
	fs.cycles[2], fs.samples[2] = c, s
	fs.cmps[2] = store.ComparisonRow{Epoch: k0 - 3, DeltaNs: p64(-1_200_000), UNs: p64(300_000)}
	now := time.Unix(0, scheduler.Start(k0)+30e9)
	newEval(fs, now, nil).pass(ctx, k0)

	got := fs.takeInserted()
	require.Len(t, got, 1, "the disabled server is not evaluated; the reference has no cycle yet")
	assert.Equal(t, int64(2), got[0].ServerID)
	assert.Equal(t, "outside_limit", got[0].State)
	assert.Equal(t, "|Δ| beyond limit including uncertainty", got[0].Reason)
	assert.Equal(t, []string{"ensemble"}, fs.cmpModes, "the configured mode; comparison read only with a sample")

	// The pass evaluates the completed epoch k0−1; the window covers two
	// intervals plus one epoch. The reference follows the 4-epoch server,
	// whose own interval is 4 epochs.
	require.Len(t, fs.cycleArgs, 2)
	ep := int64(scheduler.Epoch)
	assert.Equal(t, cycleCall{1, scheduler.Start(k0-1) - 3*ep, k0 - 1}, fs.cycleArgs[0])
	assert.Equal(t, cycleCall{2, scheduler.Start(k0-1) - 9*ep, k0 - 1}, fs.cycleArgs[1])
	assert.Empty(t, fs.noDeadline, "every store call has a deadline")

	// The kiss of the latest cycle reaches Evaluate: RATE counts as reachable.
	fs.set(func(f *fakeStore) {
		f.servers[1].BackoffMult = 2
		f.cycles[2] = store.CycleInfo{Epoch: k0 - 1, Kiss: "RATE"}
	})
	newEval(fs, now, nil).pass(ctx, k0)
	got = fs.takeInserted()
	require.Len(t, got, 1)
	assert.Equal(t, store.StatusEvent{ServerID: 2, TNs: now.UnixNano(), State: "rate_limited", Reason: "kiss-o'-death RATE: probing backed off ×2"}, got[0])
}

func TestEvaluatorComparisonGapNotJudged(t *testing.T) {
	fs := newFake(srv(1))
	fs.servers[0].Limits.OffsetNs = p64(800_000)
	c, s := good(k0 - 1)
	fs.cycles[1], fs.samples[1] = c, s
	fs.cmps[1] = store.ComparisonRow{Epoch: k0 - 1, Reason: "reference_unavailable"}
	newEval(fs, time.Unix(0, scheduler.Start(k0)+30e9), nil).pass(context.Background(), k0)
	got := fs.takeInserted()
	require.Len(t, got, 1)
	assert.Equal(t, "synchronized", got[0].State)
	assert.Equal(t, []string{"reference"}, fs.cmpModes, "default mode")
}

func TestEvaluatorSnapshotFreshness(t *testing.T) {
	snap := meinberg.Snapshot{NTP: meinberg.NTP{State: "notSynchronized"}}
	raw, err := json.Marshal(snap)
	require.NoError(t, err)
	now := time.Unix(0, scheduler.Start(k0)+30e9)
	run := func(ageS int64, target bool) store.StatusEvent {
		fs := newFake(srv(1))
		c, s := good(k0 - 1)
		fs.cycles[1], fs.samples[1] = c, s
		if target {
			fs.targets = []store.SNMPTarget{{ServerID: 1, Enabled: true, PollIntervalS: 60}}
		}
		fs.snaps[1] = snapRow{atNs: now.UnixNano() - ageS*1e9, raw: raw}
		newEval(fs, now, nil).pass(context.Background(), k0)
		got := fs.takeInserted()
		require.Len(t, got, 1)
		return got[0]
	}
	assert.Equal(t, "unsynchronized", run(180, true).State, "3 × poll interval is still fresh")
	assert.Equal(t, "synchronized", run(181, true).State, "older than 3 × poll interval is ignored")
	assert.Equal(t, "synchronized", run(10, false).State, "no SNMP target: snapshot ignored")
}

func TestEvaluatorBadSnapshotIgnored(t *testing.T) {
	logs := &logBuf{}
	fs := newFake(srv(1))
	c, s := good(k0 - 1)
	fs.cycles[1], fs.samples[1] = c, s
	now := time.Unix(0, scheduler.Start(k0)+30e9)
	fs.targets = []store.SNMPTarget{{ServerID: 1, PollIntervalS: 60}}
	fs.snaps[1] = snapRow{atNs: now.UnixNano(), raw: []byte("{")}
	newEval(fs, now, logs).pass(context.Background(), k0)
	got := fs.takeInserted()
	require.Len(t, got, 1)
	assert.Equal(t, "synchronized", got[0].State)
	assert.Contains(t, logs.String(), "snapshot")
}

func TestEvaluatorIsolationUnderStoreFailure(t *testing.T) {
	now := time.Unix(0, scheduler.Start(k0)+30e9)
	setup := func() *fakeStore {
		fs := newFake(srv(1), srv(2))
		c, s := good(k0 - 1)
		fs.cycles[1], fs.samples[1] = c, s
		fs.cycles[2], fs.samples[2] = c, s
		return fs
	}

	// A pass-level read fails: nothing written (a partial view could
	// record spurious changes), logged, and the next pass recovers.
	for _, m := range []string{"ListServers", "CurrentStatuses", "ListSNMPTargets", "Setting"} {
		t.Run(m, func(t *testing.T) {
			logs := &logBuf{}
			fs := setup()
			fs.fail[m] = true
			ev := newEval(fs, now, logs)
			ev.pass(context.Background(), k0)
			assert.Empty(t, fs.takeInserted())
			assert.Contains(t, logs.String(), "retried next epoch")
			fs.set(func(f *fakeStore) { f.fail[m] = false })
			ev.pass(context.Background(), k0)
			assert.Len(t, fs.takeInserted(), 2)
		})
	}

	// A per-server read fails: that server is skipped, the others are not.
	t.Run("EpochSample", func(t *testing.T) {
		logs := &logBuf{}
		fs := setup()
		fs.fail["EpochSample"] = true
		fs.cycles[2] = store.CycleInfo{Epoch: k0 - 1, Reason: "timeout"}
		newEval(fs, now, logs).pass(context.Background(), k0)
		got := fs.takeInserted()
		require.Len(t, got, 1)
		assert.Equal(t, int64(2), got[0].ServerID)
		assert.Contains(t, logs.String(), "retried next epoch")
	})

	// A failed insert is retried by the next pass (the stored state is
	// unchanged, so the change is seen again).
	t.Run("InsertStatusEvent", func(t *testing.T) {
		fs := setup()
		fs.fail["InsertStatusEvent"] = true
		ev := newEval(fs, now, &logBuf{})
		ev.pass(context.Background(), k0)
		assert.Empty(t, fs.takeInserted())
		fs.set(func(f *fakeStore) { f.fail["InsertStatusEvent"] = false })
		ev.pass(context.Background(), k0)
		assert.Len(t, fs.takeInserted(), 2)
	})

	// A hanging store is cut off by the per-call deadline; the pass
	// returns instead of blocking.
	t.Run("hang", func(t *testing.T) {
		fs := setup()
		fs.block["LatestCycle"] = true
		ev := New(Deps{Store: fs, Now: func() time.Time { return now }, StoreTimeout: 20 * time.Millisecond,
			Log: slog.New(slog.DiscardHandler)})
		done := make(chan struct{})
		go func() { ev.pass(context.Background(), k0); close(done) }()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Fatal("pass blocked on a hanging store")
		}
		assert.Empty(t, fs.takeInserted())
	})
}

// clock is a fake monitor clock; SleepUntil advances it and cancels the run
// after stopAfter wakes.
type clock struct {
	mu        sync.Mutex
	now       time.Time
	wakes     []time.Time
	stopAfter int
	cancel    context.CancelFunc
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) SleepUntil(ctx context.Context, t time.Time) error {
	c.mu.Lock()
	if t.After(c.now) {
		c.now = t
	}
	c.wakes = append(c.wakes, t)
	n := len(c.wakes)
	c.mu.Unlock()
	if n > c.stopAfter {
		c.cancel()
	}
	return ctx.Err()
}

func TestEvaluatorRunWakesAt30s(t *testing.T) {
	fs := newFake(srv(1))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cl := &clock{now: time.Unix(0, scheduler.Start(k0)+35e9), stopAfter: 2, cancel: cancel}
	New(Deps{Store: fs, Now: cl.Now, SleepUntil: cl.SleepUntil}).Run(ctx)
	require.Len(t, cl.wakes, 3)
	assert.Equal(t, time.Unix(0, scheduler.Start(k0+1)+30e9), cl.wakes[0])
	assert.Equal(t, time.Unix(0, scheduler.Start(k0+2)+30e9), cl.wakes[1])
	// No startup pass (it would race the comparer's startup pass); one pass
	// per wake, each evaluating the completed epoch.
	fs.mu.Lock()
	defer fs.mu.Unlock()
	var eps []int64
	for _, c := range fs.cycleArgs {
		eps = append(eps, c.maxEpoch)
	}
	assert.Equal(t, []int64{k0, k0 + 1}, eps)
}

func TestEvaluatorRunStopsOnCancel(t *testing.T) {
	fs := newFake(srv(1))
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	go func() {
		New(Deps{Store: fs}).Run(ctx)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	assert.Empty(t, fs.takeInserted())
}

// Only the comparison of the sample's own epoch counts; an older
// epoch's Δ (comparer late or failed) is treated like a gap, so θ decides.
func TestEvaluatorComparisonSameEpochOnly(t *testing.T) {
	fs := newFake(srv(1))
	fs.servers[0].Limits.OffsetNs = p64(800_000)
	c, s := good(k0 - 1)
	s.OffsetNs, s.UncertaintyNs = 2_000_000, 100_000 // θ breaches
	fs.cycles[1], fs.samples[1] = c, s
	fs.cmps[1] = store.ComparisonRow{Epoch: k0 - 2, DeltaNs: p64(0), UNs: p64(100_000)} // Δ would keep it
	newEval(fs, time.Unix(0, scheduler.Start(k0)+30e9), nil).pass(context.Background(), k0)
	got := fs.takeInserted()
	require.Len(t, got, 1)
	assert.Equal(t, "outside_limit", got[0].State)
	assert.Equal(t, "|θ| beyond limit including uncertainty", got[0].Reason, "θ basis")

	// The same Δ for the sample's own epoch decides instead.
	fs.set(func(f *fakeStore) { f.cmps[1] = store.ComparisonRow{Epoch: k0 - 1, DeltaNs: p64(0), UNs: p64(100_000)} })
	newEval(fs, time.Unix(0, scheduler.Start(k0)+30e9), nil).pass(context.Background(), k0)
	got = fs.takeInserted()
	require.Len(t, got, 1)
	assert.Equal(t, "synchronized", got[0].State)
}

// A monitor-side gap (no cycle in the window) keeps a stored state, and
// a server without any attempted cycle gets no status at all (the API then
// reports "no status yet"), so a server just added is never shown
// unreachable before its first cycle ran.
func TestEvaluatorMonitorGapKeepsState(t *testing.T) {
	fs := newFake(srv(1), srv(2))
	now := time.Unix(0, scheduler.Start(k0)+30e9)
	fs.events[1] = store.StatusEvent{ServerID: 1, TNs: now.UnixNano() - 3600e9, State: "synchronized"}
	newEval(fs, now, nil).pass(context.Background(), k0)
	assert.Empty(t, fs.takeInserted(), "server 1 keeps its state; server 2 has no cycle yet")
	assert.Empty(t, fs.currents, "no current row either")

	// A refused server is judged without cycles, also with a stored state.
	fs.set(func(f *fakeStore) { f.servers[0].State = "refused" })
	newEval(fs, now, nil).pass(context.Background(), k0)
	got := fs.takeInserted()
	require.Len(t, got, 1)
	assert.Equal(t, "refused", got[0].State)
}

// A brand-new server gets no status until a cycle has been attempted for
// it; the first attempted cycle then decides (here a timeout).
func TestEvaluatorNoStatusBeforeFirstCycle(t *testing.T) {
	fs := newFake(srv(1))
	now := time.Unix(0, scheduler.Start(k0)+30e9)
	ev := newEval(fs, now, nil)
	ev.pass(context.Background(), k0)
	ev.pass(context.Background(), k0)
	assert.Empty(t, fs.takeInserted())
	assert.Empty(t, fs.currents)

	fs.set(func(f *fakeStore) { f.cycles[1] = store.CycleInfo{Epoch: k0 - 1, Reason: "timeout"} })
	ev.pass(context.Background(), k0)
	got := fs.takeInserted()
	require.Len(t, got, 1)
	assert.Equal(t, "unreachable", got[0].State)
	assert.Equal(t, "unreachable", fs.currents[1].State)
}

// A cycle with has_sample whose sample row is missing (retention edge) is
// skipped for the pass, not judged unreachable.
func TestEvaluatorMissingSampleSkipped(t *testing.T) {
	fs := newFake(srv(1))
	fs.cycles[1] = store.CycleInfo{Epoch: k0 - 1, HasSample: true}
	logs := &logBuf{}
	newEval(fs, time.Unix(0, scheduler.Start(k0)+30e9), logs).pass(context.Background(), k0)
	assert.Empty(t, fs.takeInserted())
	assert.NotContains(t, logs.String(), "level=WARN")
}

// After a backward clock step, nothing is written while the evaluation
// time lies before the newest stored event; it resumes once the clock
// passes it. The step is logged once.
func TestEvaluatorBackwardClockStep(t *testing.T) {
	fs := newFake(srv(1))
	c, s := good(k0 - 1)
	fs.cycles[1], fs.samples[1] = c, s
	eventNs := scheduler.Start(k0) + 30e9
	fs.events[1] = store.StatusEvent{ServerID: 1, TNs: eventNs, State: "unreachable", Reason: "no measurement yet"}
	logs := &logBuf{}
	now := time.Unix(0, eventNs-120e9) // stepped back two minutes
	ev := New(Deps{Store: fs, Now: func() time.Time { return now }, Log: slog.New(slog.NewTextHandler(logs, nil))})
	ev.pass(context.Background(), scheduler.Index(now.UnixNano()))
	ev.pass(context.Background(), scheduler.Index(now.UnixNano()))
	assert.Empty(t, fs.takeInserted())
	assert.Equal(t, 1, bytes.Count([]byte(logs.String()), []byte("monitor clock is before the newest status event")))

	now = time.Unix(0, eventNs+64e9)
	ev.pass(context.Background(), scheduler.Index(now.UnixNano()))
	got := fs.takeInserted()
	require.Len(t, got, 1)
	assert.Equal(t, "synchronized", got[0].State)
	assert.Equal(t, now.UnixNano(), got[0].TNs)
}

func TestEvaluatorUpsertsCurrentEveryPass(t *testing.T) {
	ctx := context.Background()
	s1 := srv(1)
	s1.Limits.OffsetNs = p64(1_000_000)
	fs := newFake(s1, srv(2))
	c, smp := good(k0 - 1)
	smp.OffsetNs, smp.UncertaintyNs = 1_200_000, 500_000 // 700k..1.7M straddles the 1 ms limit
	fs.cycles[1], fs.samples[1] = c, smp
	now := time.Unix(0, scheduler.Start(k0)+30e9)
	ev := newEval(fs, now, nil)

	ev.pass(ctx, k0)
	fs.takeInserted()
	cur := fs.currents[1]
	assert.Equal(t, "synchronized", cur.State)
	assert.Equal(t, []string{LimitOffset}, cur.WithinUncertaintyOfLimit)
	assert.Equal(t, BasisTheta, cur.LimitBasis)
	assert.Equal(t, scheduler.Start(k0-1), cur.AsOfNs, "as_of is the evaluated cycle's epoch start")
	assert.Equal(t, now.UnixNano(), cur.EvaluatedNs)
	_, has2 := fs.currents[2]
	assert.False(t, has2, "no attempted cycle: no current row")

	// Unchanged state writes no event, but the row is refreshed.
	later := time.Unix(0, scheduler.Start(k0+1)+30e9)
	fs.set(func(f *fakeStore) { f.cycles[1], f.samples[1] = store.CycleInfo{Epoch: k0, HasSample: true}, smp })
	newEval(fs, later, nil).pass(ctx, k0+1)
	assert.Empty(t, fs.takeInserted())
	assert.Equal(t, later.UnixNano(), fs.currents[1].EvaluatedNs)
	assert.Equal(t, scheduler.Start(k0), fs.currents[1].AsOfNs)

	// Monitor gap (no cycle, prior status): the row is left alone, so as_of ages.
	before := fs.currents[1]
	fs.set(func(f *fakeStore) { delete(f.cycles, 1) })
	newEval(fs, later.Add(10*time.Hour), nil).pass(ctx, k0+1+600)
	assert.Equal(t, before, fs.currents[1])
}

func TestEvaluatorCurrentRowFollowsEventDecision(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(0, scheduler.Start(k0)+30e9)

	// A failed event write skips the upsert; the retry writes both.
	fs := newFake(srv(1))
	c, smp := good(k0 - 1)
	fs.cycles[1], fs.samples[1] = c, smp
	fs.fail["InsertStatusEvent"] = true
	ev := newEval(fs, now, &logBuf{})
	ev.pass(ctx, k0)
	assert.Empty(t, fs.currents, "no current row without its event")
	fs.set(func(f *fakeStore) { f.fail["InsertStatusEvent"] = false })
	ev.pass(ctx, k0)
	assert.Equal(t, "synchronized", fs.currents[1].State)
	assert.Len(t, fs.takeInserted(), 1)

	// A change held because the monitor clock is behind the newest event
	// skips the upsert too.
	fs = newFake(srv(1))
	fs.cycles[1], fs.samples[1] = c, smp
	fs.events[1] = store.StatusEvent{ServerID: 1, TNs: now.UnixNano() + 1e9, State: "unreachable", Reason: "x"}
	newEval(fs, now, &logBuf{}).pass(ctx, k0)
	assert.Empty(t, fs.takeInserted())
	assert.Empty(t, fs.currents)
}
