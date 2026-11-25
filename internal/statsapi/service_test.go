package statsapi

import (
	"context"
	"math"
	"math/rand"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/stats"
	"sixtopia.net/ticktrace/internal/stats/series"
)

type fakeStore struct {
	series.Store // nil: only the latest-row queries are used
	mu           sync.Mutex
	sample, cmp  int64
	hasSample    bool
	hasCmp       bool
	snmp         int64
	hasSNMP      bool
}

func (f *fakeStore) LatestSampleNs(context.Context, int64, int64) (int64, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sample, f.hasSample, nil
}
func (f *fakeStore) LatestComparisonNs(context.Context, int64, int64) (int64, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cmp, f.hasCmp, nil
}
func (f *fakeStore) LatestSNMPIntNs(_ context.Context, _ int64, key, idx string, _ int64) (int64, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if key != series.SNMPRefclockKey || idx != series.SNMPRefclockIdx {
		return 0, false, nil
	}
	return f.snmp, f.hasSNMP, nil
}
func (f *fakeStore) setSNMP(ns int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snmp, f.hasSNMP = ns, true
}
func (f *fakeStore) set(sample, cmp int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sample, f.cmp, f.hasSample, f.hasCmp = sample, cmp, true, true
}

var _ Store = (*fakeStore)(nil)

func walk(n int, seed int64) []float64 {
	r := rand.New(rand.NewSource(seed))
	x := make([]float64, n)
	for i := 1; i < n; i++ {
		x[i] = x[i-1] + r.NormFloat64()*1e-6
	}
	return x
}

func newTestService(f *fakeStore, builds *atomic.Int32, max int) *Service {
	s := New(f, max)
	s.now = func() time.Time { return time.Unix(0, 100) } // test windows end at ~20 ns: recent, not final
	s.build = func(_ context.Context, _ int64, _ series.Kind, from, _ int64) (series.Series, error) {
		builds.Add(1)
		return series.Series{X: walk(500, from), Tau0S: 64, Tau0OrigS: 64, Source: series.SourceRaw, Domain: series.DomainMon}, nil
	}
	return s
}

func TestStatsCacheInvalidatesOnNewData(t *testing.T) {
	f := &fakeStore{}
	f.set(100, 200)
	var builds atomic.Int32
	s := newTestService(f, &builds, 8)
	ctx := context.Background()

	a, err := s.Stat(ctx, 1, series.KindOffset, stats.OADEV, 10, 20)
	require.NoError(t, err)
	b, err := s.Stat(ctx, 1, series.KindOffset, stats.OADEV, 10, 20)
	require.NoError(t, err)
	assert.Same(t, a, b)
	assert.EqualValues(t, 1, builds.Load())

	// a different key is its own entry
	_, err = s.Stat(ctx, 1, series.KindOffset, stats.MDEV, 10, 20)
	require.NoError(t, err)
	assert.EqualValues(t, 2, builds.Load())

	f.set(101, 200) // new sample
	c, err := s.Stat(ctx, 1, series.KindOffset, stats.OADEV, 10, 20)
	require.NoError(t, err)
	assert.NotSame(t, a, c)
	assert.EqualValues(t, 3, builds.Load())

	_, err = s.Stat(ctx, 1, series.KindOffset, stats.OADEV, 10, 20)
	require.NoError(t, err)
	assert.EqualValues(t, 3, builds.Load())

	f.set(101, 201) // new comparison
	_, err = s.Stat(ctx, 1, series.KindOffset, stats.OADEV, 10, 20)
	require.NoError(t, err)
	assert.EqualValues(t, 4, builds.Load())
}

func TestStatsCacheBounded(t *testing.T) {
	f := &fakeStore{}
	f.set(1, 1)
	var builds atomic.Int32
	s := newTestService(f, &builds, 3)
	ctx := context.Background()
	for i := int64(0); i < 10; i++ {
		_, err := s.Stat(ctx, 1, series.KindOffset, stats.OADEV, i, i+10)
		require.NoError(t, err)
	}
	assert.Equal(t, 3, s.lru.Len())
	assert.Len(t, s.index, 3)
	// the most recent three are still cached, the oldest is not
	before := builds.Load()
	_, _ = s.Stat(ctx, 1, series.KindOffset, stats.OADEV, 9, 19)
	assert.Equal(t, before, builds.Load())
	_, _ = s.Stat(ctx, 1, series.KindOffset, stats.OADEV, 0, 10)
	assert.Equal(t, before+1, builds.Load())
}

func TestStatsCacheConcurrent(t *testing.T) {
	f := &fakeStore{}
	f.set(1, 1)
	var builds atomic.Int32
	s := newTestService(f, &builds, 4)
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := int64(0); i < 50; i++ {
				if i%10 == 0 {
					f.set(i, 1)
				}
				res, err := s.Stat(context.Background(), 1, series.KindOffset, stats.TDEV, i%7, i%7+10)
				assert.NoError(t, err)
				assert.NotEmpty(t, res.Points)
			}
		}()
	}
	wg.Wait()
}

func TestAnalyzeDropsXAndKeepsLabels(t *testing.T) {
	x := walk(300, 1)
	x[100], x[101] = math.NaN(), math.NaN()
	ref := int64(7)
	res := Analyze(series.Series{X: x, Tau0S: 64, Tau0OrigS: 64, Gaps: 2, Source: series.SourceRaw, Domain: series.DomainMon, RefServerID: &ref}, stats.OADEV)
	assert.Nil(t, res.Series.X)
	assert.Equal(t, 298, res.N)
	assert.Equal(t, 2, res.Series.Gaps)
	require.NotEmpty(t, res.Points)
	require.NotNil(t, res.Points[0].CI)
	assert.True(t, res.Points[0].CI.Approximate)
}

func TestAnalyzeEmptySeries(t *testing.T) {
	res := Analyze(series.Series{}, stats.OADEV)
	assert.NotNil(t, res.Points)
	assert.Empty(t, res.Points)
}

func TestLargeWindowPerformance(t *testing.T) {
	if testing.Short() {
		t.Skip("large window")
	}
	const n = 121_000 // 90 days at 64 s
	x := walk(n, 42)
	for i := 5000; i < n; i += 9973 {
		x[i] = math.NaN()
	}
	start := time.Now()
	for _, k := range []stats.Kind{stats.OADEV, stats.MDEV, stats.TDEV, stats.MTIE} {
		res := Analyze(series.Series{X: x, Tau0S: 64, Tau0OrigS: 64}, k)
		require.NotEmpty(t, res.Points)
		if k == stats.MTIE {
			for _, p := range res.Points {
				require.Nil(t, p.CI)
			}
		}
	}
	el := time.Since(start)
	t.Logf("121k points, four statistics: %v", el)
	assert.Less(t, el, 5*time.Second)
}

func TestStatsCacheInvalidatesOnNewSNMPRow(t *testing.T) {
	f := &fakeStore{}
	f.set(1, 1)
	f.setSNMP(10)
	var builds atomic.Int32
	s := newTestService(f, &builds, 8)
	ctx := context.Background()
	stat := func(kind series.Kind) {
		_, err := s.Stat(ctx, 1, kind, stats.OADEV, 10, 20)
		require.NoError(t, err)
	}
	stat(series.KindSNMPRefclockOffset)
	stat(series.KindSNMPRefclockOffset)
	stat(series.KindOffset)
	require.EqualValues(t, 2, builds.Load())
	f.setSNMP(11)
	stat(series.KindSNMPRefclockOffset)
	require.EqualValues(t, 3, builds.Load())
	stat(series.KindOffset) // NTP series ignore SNMP rows
	require.EqualValues(t, 3, builds.Load())
}

// gatedService builds only when released, counting started builds.
func gatedService(f *fakeStore, max int) (*Service, *atomic.Int32, chan struct{}) {
	var started atomic.Int32
	gate := make(chan struct{})
	s := New(f, max)
	s.now = func() time.Time { return time.Unix(0, 100) }
	s.build = func(ctx context.Context, _ int64, _ series.Kind, from, _ int64) (series.Series, error) {
		started.Add(1)
		select {
		case <-gate:
		case <-ctx.Done():
			return series.Series{}, ctx.Err()
		}
		return series.Series{X: walk(300, from), Tau0S: 64, Tau0OrigS: 64}, nil
	}
	return s, &started, gate
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	require.Eventually(t, cond, 5*time.Second, time.Millisecond)
}

func TestStatsCoalescesIdenticalRequests(t *testing.T) {
	f := &fakeStore{}
	f.set(1, 1)
	s, started, gate := gatedService(f, 8)
	var wg sync.WaitGroup
	results := make([]*Result, 8)
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := s.Stat(context.Background(), 1, series.KindOffset, stats.OADEV, 10, 20)
			assert.NoError(t, err)
			results[i] = r
		}()
	}
	waitFor(t, func() bool { return started.Load() >= 1 })
	time.Sleep(50 * time.Millisecond) // let the followers join
	close(gate)
	wg.Wait()
	assert.EqualValues(t, 1, started.Load())
	for _, r := range results {
		assert.Same(t, results[0], r)
	}
}

func TestStatsBoundsConcurrentBuilds(t *testing.T) {
	f := &fakeStore{}
	f.set(1, 1)
	s, started, gate := gatedService(f, 8)
	s.slotWait = 100 * time.Millisecond
	var wg sync.WaitGroup
	for i := int64(0); i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.Stat(context.Background(), 1, series.KindOffset, stats.OADEV, i, 20)
			assert.NoError(t, err)
		}()
	}
	waitFor(t, func() bool { return started.Load() == 2 })
	_, err := s.Stat(context.Background(), 1, series.KindOffset, stats.OADEV, 5, 20)
	assert.ErrorIs(t, err, ErrBusy)
	assert.EqualValues(t, 2, started.Load(), "the third build never started")
	close(gate)
	wg.Wait()
	// slots are free again
	_, err = s.Stat(context.Background(), 1, series.KindOffset, stats.OADEV, 5, 20)
	assert.NoError(t, err)
}

func TestStatsCancelledLeaderIsNotBusyAndFollowerRetries(t *testing.T) {
	f := &fakeStore{}
	f.set(1, 1)
	s, started, gate := gatedService(f, 8)
	for i := int64(0); i < 2; i++ { // occupy both slots
		go func() { _, _ = s.Stat(context.Background(), 1, series.KindOffset, stats.OADEV, i, 20) }()
	}
	waitFor(t, func() bool { return started.Load() == 2 })

	leaderCtx, cancel := context.WithCancel(context.Background())
	leaderErr := make(chan error, 1)
	go func() {
		_, err := s.Stat(leaderCtx, 1, series.KindOffset, stats.OADEV, 5, 20)
		leaderErr <- err
	}()
	waitFor(t, func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return len(s.flights) == 3
	})
	followerRes := make(chan error, 1)
	go func() {
		_, err := s.Stat(context.Background(), 1, series.KindOffset, stats.OADEV, 5, 20)
		followerRes <- err
	}()
	time.Sleep(50 * time.Millisecond) // the follower joins the leader's flight
	cancel()
	err := <-leaderErr
	assert.ErrorIs(t, err, context.Canceled)
	assert.NotErrorIs(t, err, ErrBusy)
	close(gate) // free the slots: the retrying follower becomes leader and succeeds
	assert.NoError(t, <-followerRes)
}

func TestStatsPanickingLeaderDoesNotBlock(t *testing.T) {
	f := &fakeStore{}
	f.set(1, 1)
	var calls atomic.Int32
	s := New(f, 8)
	s.now = func() time.Time { return time.Unix(0, 100) }
	s.build = func(context.Context, int64, series.Kind, int64, int64) (series.Series, error) {
		if calls.Add(1) == 1 {
			panic("boom")
		}
		return series.Series{X: walk(300, 1), Tau0S: 64, Tau0OrigS: 64}, nil
	}
	assert.PanicsWithValue(t, "boom", func() {
		_, _ = s.Stat(context.Background(), 1, series.KindOffset, stats.OADEV, 10, 20)
	})
	done := make(chan error, 1)
	go func() {
		_, err := s.Stat(context.Background(), 1, series.KindOffset, stats.OADEV, 10, 20)
		done <- err
	}()
	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("same-key request blocked after a panicking leader")
	}
	assert.Empty(t, s.slots, "slot released")
}

func TestStatsFinalWindowIgnoresMarker(t *testing.T) {
	f := &fakeStore{}
	f.set(1, 1)
	var builds atomic.Int32
	s := newTestService(f, &builds, 8)
	now := time.Unix(0, 1_795_000_000_000_000_000)
	s.now = func() time.Time { return now }
	ctx := context.Background()
	old := now.Add(-48 * time.Hour).UnixNano()
	recent := now.Add(-time.Hour).UnixNano()
	_, _ = s.Stat(ctx, 1, series.KindOffset, stats.OADEV, old-1000, old)
	_, _ = s.Stat(ctx, 1, series.KindOffset, stats.OADEV, recent-1000, recent)
	require.EqualValues(t, 2, builds.Load())
	f.set(2, 2)
	_, _ = s.Stat(ctx, 1, series.KindOffset, stats.OADEV, old-1000, old)
	assert.EqualValues(t, 2, builds.Load(), "final window stays cached")
	_, _ = s.Stat(ctx, 1, series.KindOffset, stats.OADEV, recent-1000, recent)
	assert.EqualValues(t, 3, builds.Load(), "recent window is invalidated")
}
