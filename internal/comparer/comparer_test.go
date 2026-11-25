package comparer

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/compare"
	"sixtopia.net/ticktrace/internal/scheduler"
	"sixtopia.net/ticktrace/internal/store"
)

// fakeStore serves servers, per-epoch samples and attempted cycles, and
// records every upsert call. failEpochs makes EpochSamples fail for the
// given epochs. A sample's stored time is its burst centre.
type fakeStore struct {
	mu          sync.Mutex
	servers     []store.Server
	samples     map[int64][]compare.Sample
	cycles      map[int64][]int64
	failEpochs  map[int64]bool
	upserts     [][]store.ComparisonRow
	computed    map[int64]bool // epochs with stored comparison rows
	deadlines   []bool         // whether each store call had a deadline
	missingArgs []missingCall
	calls       []int64 // epochs passed to EpochSamples
}

type missingCall struct {
	fromNs, toNs int64
	limit        int
}

func newFakeStore(servers ...store.Server) *fakeStore {
	return &fakeStore{servers: servers, samples: map[int64][]compare.Sample{}, cycles: map[int64][]int64{},
		failEpochs: map[int64]bool{}, computed: map[int64]bool{}}
}

func (f *fakeStore) noteDeadline(ctx context.Context) {
	_, ok := ctx.Deadline()
	f.deadlines = append(f.deadlines, ok)
}

func (f *fakeStore) ListServers(ctx context.Context) ([]store.Server, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.noteDeadline(ctx)
	return append([]store.Server(nil), f.servers...), nil
}

func (f *fakeStore) EpochSamples(ctx context.Context, epoch int64) ([]compare.Sample, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.noteDeadline(ctx)
	f.calls = append(f.calls, epoch)
	if f.failEpochs[epoch] {
		return nil, errors.New("db down")
	}
	return append([]compare.Sample(nil), f.samples[epoch]...), nil
}

func (f *fakeStore) EpochCycles(ctx context.Context, epoch int64) ([]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.noteDeadline(ctx)
	ids := append([]int64(nil), f.cycles[epoch]...)
	slices.Sort(ids)
	return slices.Compact(ids), nil
}

func (f *fakeStore) EpochsMissingComparisons(ctx context.Context, fromNs, toNs int64, limit int) ([]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.noteDeadline(ctx)
	f.missingArgs = append(f.missingArgs, missingCall{fromNs, toNs, limit})
	var out []int64
	for k, ss := range f.samples {
		if len(ss) == 0 || f.computed[k] {
			continue
		}
		if t := ss[0].CenterNs; t >= fromNs && t < toNs {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (f *fakeStore) UpsertComparisons(ctx context.Context, rows []store.ComparisonRow) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.noteDeadline(ctx)
	f.upserts = append(f.upserts, append([]store.ComparisonRow(nil), rows...))
	for _, r := range rows {
		f.computed[r.Epoch] = true
	}
	return nil
}

// addCycles records attempted probes (cycle rows) without samples.
func (f *fakeStore) addCycles(k int64, ids ...int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cycles[k] = append(f.cycles[k], ids...)
}

// setSamples stores the samples of epoch k; each implies a cycle row.
func (f *fakeStore) setSamples(k int64, s ...compare.Sample) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.samples[k] = s
	for _, x := range s {
		f.cycles[k] = append(f.cycles[k], x.ServerID)
	}
}

func (f *fakeStore) takeUpserts() [][]store.ComparisonRow {
	f.mu.Lock()
	defer f.mu.Unlock()
	u := f.upserts
	f.upserts = nil
	return u
}

// takeCalls returns and clears the epochs computed (EpochSamples calls).
func (f *fakeStore) takeCalls() []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	c := f.calls
	f.calls = nil
	return c
}

func srv(id int64, ref bool) store.Server {
	return store.Server{ID: id, Enabled: true, IsReference: ref, State: "active"}
}

// sample is an in-window healthy sample of epoch k.
func sample(k, id, off, u int64) compare.Sample {
	return compare.Sample{ServerID: id, OffsetNs: off, UncertaintyNs: u, CenterNs: scheduler.Start(k) + 3e9, LI: 0, Stratum: 2}
}

type key struct {
	Epoch, ServerID int64
	Mode            string
}

func byKey(rows []store.ComparisonRow) map[key]store.ComparisonRow {
	m := map[key]store.ComparisonRow{}
	for _, r := range rows {
		m[key{r.Epoch, r.ServerID, r.Mode}] = r
	}
	return m
}

func flat(us [][]store.ComparisonRow) []store.ComparisonRow {
	var out []store.ComparisonRow
	for _, u := range us {
		out = append(out, u...)
	}
	return out
}

func i64(v int64) *int64 { return &v }

func newTest(fs *fakeStore) *Comparer {
	return New(Deps{Store: fs})
}

const k0 = int64(28_000_000) // a realistic epoch index (2024)

func TestComparerComputesBothModes(t *testing.T) {
	fs := newFakeStore(srv(1, true), srv(2, false), srv(3, false), srv(4, false), srv(5, false),
		store.Server{ID: 6, Enabled: false, State: "active"}, // disabled: no rows
		store.Server{ID: 7, Enabled: true, State: "refused"}) // refused: no rows
	fs.setSamples(k0, sample(k0, 1, 100, 10), sample(k0, 2, 300, 20), sample(k0, 3, 600, 30), sample(k0, 4, 200, 40))
	fs.addCycles(k0, 5) // attempted, failed
	c := newTest(fs)
	require.NoError(t, c.ComputeEpoch(context.Background(), k0))

	ups := fs.takeUpserts()
	require.Len(t, ups, 1, "one upsert batch per epoch")
	rows := byKey(ups[0])
	start := scheduler.Start(k0)
	for _, r := range ups[0] {
		assert.Equal(t, k0, r.Epoch)
		assert.Equal(t, start, r.TNs)
		assert.NotContains(t, []int64{6, 7}, r.ServerID)
	}

	// Mode b: Δ = θ_S − θ_ref, u = u_S + u_ref; RefServerID set.
	b2 := rows[key{k0, 2, "reference"}]
	assert.Equal(t, i64(200), b2.DeltaNs)
	assert.Equal(t, i64(30), b2.UNs)
	assert.Equal(t, i64(1), b2.RefServerID)
	assert.Equal(t, "", b2.Reason)
	assert.Equal(t, i64(500), rows[key{k0, 3, "reference"}].DeltaNs)
	assert.Equal(t, i64(100), rows[key{k0, 4, "reference"}].DeltaNs)
	_, refRow := rows[key{k0, 1, "reference"}]
	assert.False(t, refRow, "no mode b row for the reference itself")
	b5 := rows[key{k0, 5, "reference"}]
	assert.Equal(t, string(compare.ReasonNoSample), b5.Reason)
	assert.Nil(t, b5.DeltaNs)
	assert.Equal(t, i64(1), b5.RefServerID)

	// Mode c: median of {100,200,300,600} = 250, u_m = max(20,40)=40.
	c1 := rows[key{k0, 1, "ensemble"}]
	assert.Equal(t, i64(-150), c1.DeltaNs)
	assert.Equal(t, i64(50), c1.UNs)
	assert.Equal(t, 4, c1.Members)
	assert.Nil(t, c1.RefServerID)
	assert.Equal(t, i64(350), rows[key{k0, 3, "ensemble"}].DeltaNs)
	c5 := rows[key{k0, 5, "ensemble"}]
	assert.Equal(t, string(compare.ReasonNoSample), c5.Reason)
	assert.Nil(t, c5.DeltaNs)

	assert.Len(t, ups[0], 4+5, "4 mode b rows + 5 mode c rows")
	for _, d := range fs.deadlines {
		assert.True(t, d, "every store call has a deadline")
	}
}

// When the reference is unavailable in the epoch (not attempted, failed,
// or unhealthy), every mode b row of an attempted server is
// reference_unavailable, including servers without a sample.
func TestComparerReferenceUnavailable(t *testing.T) {
	li3 := sample(k0, 1, 100, 10)
	li3.LI = 3
	cases := []struct {
		name string
		prep func(fs *fakeStore)
	}{
		{"not attempted", func(fs *fakeStore) {}},
		{"failed attempt", func(fs *fakeStore) { fs.addCycles(k0, 1) }},
		{"unhealthy", func(fs *fakeStore) { fs.setSamples(k0, li3) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := newFakeStore(srv(1, true), srv(2, false), srv(3, false), srv(4, false))
			tc.prep(fs)
			fs.samples[k0] = append(fs.samples[k0], sample(k0, 2, 300, 20))
			fs.addCycles(k0, 2, 3) // 3 attempted without a sample; 4 not attempted
			require.NoError(t, newTest(fs).ComputeEpoch(context.Background(), k0))
			rows := byKey(flat(fs.takeUpserts()))
			for _, id := range []int64{2, 3} {
				r := rows[key{k0, id, "reference"}]
				assert.Equal(t, string(compare.ReasonReferenceUnavailable), r.Reason, "server %d", id)
				assert.Nil(t, r.DeltaNs)
				assert.Equal(t, i64(1), r.RefServerID)
			}
			_, has4 := rows[key{k0, 4, "reference"}]
			assert.False(t, has4, "no row for a server not attempted")
			assert.Equal(t, string(compare.ReasonNoSample), rows[key{k0, 3, "ensemble"}].Reason)
		})
	}
}

// Gaps only for attempted probes. Server 3 runs at 4·E; the reference
// is probed only in epochs where another server is due.
func TestComparerGapsOnlyForAttemptedProbes(t *testing.T) {
	slow := srv(3, false)
	slow.IntervalS = 256
	fs := newFakeStore(srv(1, true), srv(2, false), slow)
	notDue, due := k0, k0+1
	fs.setSamples(notDue, sample(notDue, 1, 100, 10), sample(notDue, 2, 300, 20))
	fs.setSamples(due, sample(due, 1, 100, 10), sample(due, 2, 300, 20))
	fs.addCycles(due, 3) // due, cycle failed
	c := newTest(fs)
	require.NoError(t, c.ComputeEpoch(context.Background(), notDue))
	require.NoError(t, c.ComputeEpoch(context.Background(), due))
	rows := byKey(flat(fs.takeUpserts()))
	for _, m := range []string{"reference", "ensemble"} {
		_, ok := rows[key{notDue, 3, m}]
		assert.False(t, ok, "no %s row in a non-due epoch", m)
		r := rows[key{due, 3, m}]
		assert.Equal(t, string(compare.ReasonNoSample), r.Reason, m)
		assert.Nil(t, r.DeltaNs)
	}

	// Only the 4·E server exists besides the reference: in its non-due
	// epochs nothing was probed, so no rows at all, and in particular no
	// mode c no_sample row for the reference.
	fs2 := newFakeStore(srv(1, true), slow)
	fs2.setSamples(due, sample(due, 3, 300, 20))
	fs2.addCycles(due, 1) // reference attempted, failed
	c2 := newTest(fs2)
	require.NoError(t, c2.ComputeEpoch(context.Background(), notDue))
	require.NoError(t, c2.ComputeEpoch(context.Background(), due))
	rows2 := flat(fs2.takeUpserts())
	for _, r := range rows2 {
		assert.Equal(t, due, r.Epoch, "nothing in the non-due epoch: %+v", r)
	}
	b2 := byKey(rows2)
	assert.Equal(t, string(compare.ReasonNoSample), b2[key{due, 1, "ensemble"}].Reason)
	assert.Equal(t, string(compare.ReasonReferenceUnavailable), b2[key{due, 3, "reference"}].Reason)
}

func TestComparerNoReferenceSkipsModeB(t *testing.T) {
	fs := newFakeStore(srv(2, false), srv(3, false), srv(4, false), srv(5, false))
	fs.setSamples(k0, sample(k0, 2, 300, 20), sample(k0, 3, 600, 30), sample(k0, 4, 200, 40))
	fs.addCycles(k0, 5)
	require.NoError(t, newTest(fs).ComputeEpoch(context.Background(), k0))
	rows := flat(fs.takeUpserts())
	require.Len(t, rows, 4)
	for _, r := range rows {
		assert.Equal(t, "ensemble", r.Mode)
	}
	assert.Equal(t, i64(0), byKey(rows)[key{k0, 2, "ensemble"}].DeltaNs)
	assert.Equal(t, string(compare.ReasonNoSample), byKey(rows)[key{k0, 5, "ensemble"}].Reason)
}

// clock is a fake monitor clock. SleepUntil advances it to the target and
// records the wake; after stopAfter wakes it cancels the run.
type clock struct {
	mu        sync.Mutex
	now       time.Time
	wakes     []time.Time
	stopAfter int
	cancel    context.CancelFunc
	onWake    func(n int) // called with the wake count, before returning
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
	if c.onWake != nil {
		c.onWake(n)
	}
	if n > c.stopAfter {
		c.cancel()
	}
	return ctx.Err()
}

// epochsOf lists the epoch of each recorded upsert batch.
func epochsOf(us [][]store.ComparisonRow) []int64 {
	var out []int64
	for _, u := range us {
		if len(u) > 0 {
			out = append(out, u[0].Epoch)
		}
	}
	return out
}

func TestComparerRecomputesLateEpoch(t *testing.T) {
	fs := newFakeStore(srv(1, true), srv(2, false), srv(3, false), srv(4, false))
	late := k0 - 1
	fs.setSamples(late, sample(late, 1, 100, 10)) // only the reference so far
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cl := &clock{now: time.Unix(0, scheduler.Start(k0)+30e9), stopAfter: 1, cancel: cancel}
	// Before the first wake (after the startup pass), the buffered samples
	// of the late epoch arrive.
	var startup [][]store.ComparisonRow
	var startupCalls []int64
	cl.onWake = func(n int) {
		if n == 1 {
			startup, startupCalls = fs.takeUpserts(), fs.takeCalls()
			fs.setSamples(late, sample(late, 1, 100, 10), sample(late, 2, 300, 20), sample(late, 3, 600, 30), sample(late, 4, 200, 40))
		}
	}
	c := New(Deps{Store: fs, Now: cl.Now, SleepUntil: cl.SleepUntil})
	c.Run(ctx)
	second, secondCalls := fs.takeUpserts(), fs.takeCalls()

	// Startup pass: epochs k0−15 … k0−1. The late epoch's other cycles are
	// not stored yet, so it has only the reference's too-few ensemble row.
	assert.Equal(t, seq(k0-15, k0-1), startupCalls)
	assertOncePerKey(t, flat(startup))
	r1 := byKey(flat(startup))
	_, has2 := r1[key{late, 2, "reference"}]
	assert.False(t, has2, "no row for a probe not (yet) stored")
	assert.Equal(t, string(compare.ReasonTooFew), r1[key{late, 1, "ensemble"}].Reason)

	// The wake is at Start(k0+1)+20 s; the second pass covers k0−14 … k0.
	require.Len(t, cl.wakes, 2)
	assert.Equal(t, time.Unix(0, scheduler.Start(k0+1)+20e9), cl.wakes[0])
	assert.Equal(t, seq(k0-14, k0), secondCalls)
	assertOncePerKey(t, flat(second))
	r2 := byKey(flat(second))
	assert.Equal(t, i64(200), r2[key{late, 2, "reference"}].DeltaNs)
	assert.Equal(t, "", r2[key{late, 2, "reference"}].Reason)
	assert.Equal(t, i64(-150), r2[key{late, 1, "ensemble"}].DeltaNs)
	for k := range r2 {
		assert.Less(t, k.Epoch, k0+1, "never computes the current epoch")
	}
}

func seq(a, b int64) []int64 {
	var out []int64
	for k := a; k <= b; k++ {
		out = append(out, k)
	}
	return out
}

func assertOncePerKey(t *testing.T, rows []store.ComparisonRow) {
	t.Helper()
	seen := map[key]int{}
	for _, r := range rows {
		seen[key{r.Epoch, r.ServerID, r.Mode}]++
	}
	for k, n := range seen {
		assert.Equal(t, 1, n, "key %v upserted %d times in one pass", k, n)
	}
}

func TestComparerStoreFailureRetried(t *testing.T) {
	fs := newFakeStore(srv(1, true), srv(2, false))
	bad := k0 - 3
	fs.failEpochs[bad] = true
	for k := k0 - 15; k < k0; k++ {
		fs.setSamples(k, sample(k, 1, 100, 10), sample(k, 2, 300, 20))
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cl := &clock{now: time.Unix(0, scheduler.Start(k0)+30e9), stopAfter: 1, cancel: cancel}
	var first [][]store.ComparisonRow
	cl.onWake = func(n int) {
		if n == 1 {
			first = fs.takeUpserts()
			fs.mu.Lock()
			delete(fs.failEpochs, bad)
			fs.mu.Unlock()
		}
	}
	c := New(Deps{Store: fs, Now: cl.Now, SleepUntil: cl.SleepUntil})
	c.Run(ctx)
	second := fs.takeUpserts()

	e1 := epochsOf(first)
	assert.NotContains(t, e1, bad, "the failed epoch is skipped")
	assert.Len(t, e1, 14, "the other epochs still run")
	assert.Contains(t, epochsOf(second), bad, "the next pass retries it")
	assert.Equal(t, i64(200), byKey(flat(second))[key{bad, 2, "reference"}].DeltaNs)
}

func TestComparerShutdown(t *testing.T) {
	fs := newFakeStore(srv(1, true), srv(2, false))
	ctx, cancel := context.WithCancel(context.Background())
	c := New(Deps{Store: fs, SleepUntil: func(ctx context.Context, _ time.Time) error {
		<-ctx.Done()
		return ctx.Err()
	}})
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Run(ctx)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}

	// A cancelled context stops a pass between epochs.
	fs2 := newFakeStore(srv(1, true), srv(2, false))
	ctx2, cancel2 := context.WithCancel(context.Background())
	cancel2()
	New(Deps{Store: fs2, SleepUntil: func(ctx context.Context, _ time.Time) error { return ctx.Err() }}).Run(ctx2)
	assert.Empty(t, fs2.takeUpserts())
}

func TestComparerClockStepBack(t *testing.T) {
	fs := newFakeStore(srv(1, true), srv(2, false))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cl := &clock{now: time.Unix(0, scheduler.Start(k0)+30e9), stopAfter: 1, cancel: cancel}
	var first []int64
	stepped := k0 - 100
	cl.onWake = func(n int) {
		if n == 1 {
			first = fs.takeCalls()
			cl.mu.Lock()
			cl.now = time.Unix(0, scheduler.Start(stepped)+30e9) // clock stepped back
			cl.mu.Unlock()
		}
	}
	var logs syncBuf
	c := New(Deps{Store: fs, Now: cl.Now, SleepUntil: cl.SleepUntil, Log: logs.logger()})
	c.Run(ctx)
	assert.Equal(t, seq(k0-15, k0-1), first)
	assert.Equal(t, seq(stepped-15, stepped-1), fs.takeCalls())
	assert.Contains(t, logs.String(), "monitor clock stepped back")
}

func TestComparerWakeSchedule(t *testing.T) {
	// Started before the 20 s mark of epoch k0: the first wake is in k0.
	assert.Equal(t, time.Unix(0, scheduler.Start(k0)+20e9), nextWake(time.Unix(0, scheduler.Start(k0)+5e9)))
	assert.Equal(t, time.Unix(0, scheduler.Start(k0+1)+20e9), nextWake(time.Unix(0, scheduler.Start(k0)+20e9)))
}

// syncBuf is a goroutine-safe log sink.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func (s *syncBuf) logger() *slog.Logger { return slog.New(slog.NewTextHandler(s, nil)) }

// An epoch far beyond the lookback (a long outage flushed late) that has
// samples but no comparisons is computed on the next pass.
func TestComparerHealsLongOutage(t *testing.T) {
	fs := newFakeStore(srv(1, true), srv(2, false), srv(3, false), srv(4, false))
	old := k0 - 40
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	now := scheduler.Start(k0) + 30e9
	cl := &clock{now: time.Unix(0, now), stopAfter: 1, cancel: cancel}
	var startupCalls []int64
	cl.onWake = func(n int) {
		if n == 1 {
			startupCalls = fs.takeCalls()
			fs.takeUpserts()
			fs.setSamples(old, sample(old, 1, 100, 10), sample(old, 2, 300, 20), sample(old, 3, 600, 30), sample(old, 4, 200, 40))
		}
	}
	New(Deps{Store: fs, Now: cl.Now, SleepUntil: cl.SleepUntil}).Run(ctx)
	assert.NotContains(t, startupCalls, old)
	second := fs.takeUpserts()
	r := byKey(flat(second))
	assert.Equal(t, i64(200), r[key{old, 2, "reference"}].DeltaNs)
	assert.Equal(t, i64(-150), r[key{old, 1, "ensemble"}].DeltaNs)
	assertOncePerKey(t, flat(second))

	fs.mu.Lock()
	defer fs.mu.Unlock()
	require.NotEmpty(t, fs.missingArgs)
	for _, a := range fs.missingArgs {
		assert.Equal(t, 200, a.limit)
		assert.Equal(t, a.toNs-int64(24*time.Hour), a.fromNs, "the last 24 h")
	}
	last := fs.missingArgs[len(fs.missingArgs)-1]
	assert.Equal(t, scheduler.Start(k0+1), last.toNs, "up to the current epoch")
}

// At most 200 healed epochs per pass, oldest first, none inside the
// lookback (the lookback covers those).
func TestComparerHealCap(t *testing.T) {
	fs := newFakeStore(srv(1, true), srv(2, false))
	k := k0
	for e := k - 15 - 250; e < k-15; e++ {
		fs.setSamples(e, sample(e, 1, 100, 10), sample(e, 2, 300, 20))
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cl := &clock{now: time.Unix(0, scheduler.Start(k)+30e9), stopAfter: 0, cancel: cancel}
	var calls []int64
	cl.onWake = func(n int) { calls = fs.takeCalls() }
	New(Deps{Store: fs, Now: cl.Now, SleepUntil: cl.SleepUntil}).Run(ctx)
	require.Len(t, calls, 15+200)
	assert.Equal(t, seq(k-15, k-1), calls[:15])
	assert.Equal(t, seq(k-15-250, k-15-51), calls[15:], "the 200 oldest, oldest first")
}

// A server probed at a sub-epoch interval has several samples per
// epoch; the comparison uses the minimum-delay one inside the epoch window
// and records the sample count. Mixed rates (a 1 s server, a 64 s
// reference, a 2 s server) stay on the epoch grid.
func TestComparerMinimumDelaySamplePerEpoch(t *testing.T) {
	at := func(k, id, off, delay int64, secs int64) compare.Sample {
		c := scheduler.Start(k) + secs*int64(time.Second)
		return compare.Sample{ServerID: id, TNs: c, OffsetNs: off, DelayNs: delay, UncertaintyNs: delay / 2,
			CenterNs: c, Stratum: 1}
	}
	fs := newFakeStore(srv(1, true), srv(2, false), srv(3, false), srv(4, false))
	// Epoch k0: reference (64 s) one sample; server 2 (1 s) 64 samples
	// whose smallest in-window delay is at 7 s (a smaller one at 40 s is
	// outside the window); server 3 (2 s) 32 samples; server 4 (64 s).
	var smps []compare.Sample
	smps = append(smps, at(k0, 1, 1000, 400, 0))
	for i := int64(0); i < 64; i++ {
		d := int64(800)
		switch i {
		case 7:
			d = 200
		case 40:
			d = 100
		}
		smps = append(smps, at(k0, 2, 5000+i, d, i))
	}
	for i := int64(0); i < 32; i++ {
		smps = append(smps, at(k0, 3, 7000+i, 600-i, 2*i))
	}
	smps = append(smps, at(k0, 4, 3000, 300, 1))
	fs.setSamples(k0, smps...)
	fs.addCycles(k0, 1, 2, 3, 4)
	// Epoch k0+1 has no samples of server 2 although it was attempted
	// (a missing epoch): a no_sample gap, not a value from k0.
	fs.setSamples(k0+1, at(k0+1, 1, 1000, 400, 0), at(k0+1, 4, 3000, 300, 1), at(k0+1, 3, 7000, 500, 0))
	fs.addCycles(k0+1, 1, 2, 3, 4)

	c := newTest(fs)
	require.NoError(t, c.ComputeEpoch(context.Background(), k0))
	require.NoError(t, c.ComputeEpoch(context.Background(), k0+1))
	rows := byKey(flat(fs.takeUpserts()))

	b2 := rows[key{k0, 2, "reference"}]
	require.NotNil(t, b2.DeltaNs)
	assert.Equal(t, int64(5007-1000), *b2.DeltaNs, "the in-window minimum-delay sample (7 s)")
	assert.Equal(t, int64(100+200), *b2.UNs)
	assert.Equal(t, 64, b2.Samples)
	// Server 3: in the window [0, 10 s] its samples are at 0..10 s with
	// delays 600..595; the smallest is at 10 s (i = 5).
	b3 := rows[key{k0, 3, "reference"}]
	require.NotNil(t, b3.DeltaNs)
	assert.Equal(t, int64(7005-1000), *b3.DeltaNs)
	assert.Equal(t, 32, b3.Samples)
	b4 := rows[key{k0, 4, "reference"}]
	assert.Equal(t, int64(2000), *b4.DeltaNs)
	assert.Equal(t, 1, b4.Samples)
	assert.Equal(t, 64, rows[key{k0, 2, "ensemble"}].Samples)
	assert.Equal(t, 4, rows[key{k0, 2, "ensemble"}].Members, "one ensemble member per server, not per sample")

	g := rows[key{k0 + 1, 2, "reference"}]
	assert.Nil(t, g.DeltaNs)
	assert.Equal(t, string(compare.ReasonNoSample), g.Reason)
	assert.Zero(t, g.Samples)
	assert.Equal(t, 1, rows[key{k0 + 1, 3, "reference"}].Samples)
}
