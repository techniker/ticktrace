package collector

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/hostclock"
	"sixtopia.net/ticktrace/internal/ntp"
	"sixtopia.net/ticktrace/internal/scheduler"
	"sixtopia.net/ticktrace/internal/store"
)

var _ Store = (*store.Store)(nil)

const baseT1 = int64(1_800_000_000_000_000_000)

// --- fake store -------------------------------------------------------------

type cycleCall struct {
	serverID, epoch int64
	intervalS       int
	cr              ntp.CycleResult
	reason          ntp.RejectReason
}

type kodCall struct {
	id int64
	s  ntp.KoDState
}

type fakeStore struct {
	mu         sync.Mutex
	servers    []store.Server
	insertDown bool
	kodDown    bool           // UpdateKoD fails
	permanent  map[int64]bool // InsertCycle for these servers fails with an FK violation
	block      atomic.Bool    // InsertCycle and UpdateKoD hang until ctx is done
	blockHC    atomic.Bool    // InsertHostClock hangs until ctx is done
	blockList  atomic.Bool    // ListServers hangs until ctx is done
	attempts   int
	cycles     []cycleCall
	hostClocks []hostclock.Reading
	kods       []kodCall
	lastEpoch  map[int64]int64 // LastCycleEpoch results
	lastErr    bool            // LastCycleEpoch fails
	lastCalls  int
}

// hang blocks until ctx is done, like a blackholed database connection.
func hang(ctx context.Context) error {
	<-ctx.Done()
	return ctx.Err()
}

func (f *fakeStore) ListServers(ctx context.Context) ([]store.Server, error) {
	if f.blockList.Load() {
		return nil, hang(ctx)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]store.Server(nil), f.servers...), nil
}

func (f *fakeStore) InsertCycle(ctx context.Context, serverID, epoch int64, intervalS int, cr ntp.CycleResult, reason ntp.RejectReason) error {
	if f.block.Load() {
		f.mu.Lock()
		f.attempts++
		f.mu.Unlock()
		return hang(ctx)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.attempts++
	if f.permanent[serverID] {
		return fmt.Errorf("store: insert cycle: %w", &pgconn.PgError{Code: "23503", Message: "violates foreign key constraint"})
	}
	if f.insertDown {
		return errors.New("store down")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	f.cycles = append(f.cycles, cycleCall{serverID, epoch, intervalS, cr, reason})
	return nil
}

func (f *fakeStore) InsertHostClock(ctx context.Context, r hostclock.Reading) error {
	if f.blockHC.Load() {
		return hang(ctx)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hostClocks = append(f.hostClocks, r)
	return nil
}

func (f *fakeStore) LastCycleEpoch(ctx context.Context, serverID int64) (int64, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastCalls++
	if f.lastErr {
		return 0, false, errors.New("store down")
	}
	k, ok := f.lastEpoch[serverID]
	return k, ok, nil
}

func (f *fakeStore) UpdateKoD(ctx context.Context, id int64, s ntp.KoDState) error {
	if f.block.Load() {
		return hang(ctx)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.kodDown {
		return errors.New("store down")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	f.kods = append(f.kods, kodCall{id, s})
	return nil
}

func (f *fakeStore) setDown(down bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.insertDown = down
}

func (f *fakeStore) snapshot() []cycleCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]cycleCall(nil), f.cycles...)
}

// --- fake transport ---------------------------------------------------------

// fakeTransport answers every request with a valid reply (delay 2 ms), or a
// kiss-o'-death for addresses in kiss. If barrier > 0, the first request of
// each burst waits until barrier requests are in flight at once.
type fakeTransport struct {
	mu       sync.Mutex
	calls    []netip.AddrPort
	kiss     map[netip.Addr]string
	barrier  int
	inFlight int
	maxIn    int
	released chan struct{}
	timedOut atomic.Bool
}

func (f *fakeTransport) Exchange(ctx context.Context, addr netip.AddrPort, req [ntp.PacketSize]byte, _ time.Duration) (ntp.Result, error) {
	f.mu.Lock()
	f.calls = append(f.calls, addr)
	f.inFlight++
	f.maxIn = max(f.maxIn, f.inFlight)
	if f.barrier > 0 && f.released == nil {
		f.released = make(chan struct{})
	}
	if f.barrier > 0 && f.inFlight >= f.barrier {
		select {
		case <-f.released:
		default:
			close(f.released)
		}
	}
	rel := f.released
	kiss := f.kiss[addr.Addr()]
	f.mu.Unlock()

	if rel != nil {
		select {
		case <-rel:
		case <-time.After(5 * time.Second):
			f.timedOut.Store(true)
		case <-ctx.Done():
		}
	}
	f.mu.Lock()
	f.inFlight--
	f.mu.Unlock()
	return reply(req, kiss), nil
}

func (f *fakeTransport) addrs() []netip.AddrPort {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]netip.AddrPort(nil), f.calls...)
}

func reply(req [ntp.PacketSize]byte, kiss string) ntp.Result {
	const delay = 2 * time.Millisecond
	t1, t4 := baseT1, baseT1+int64(delay)
	mid := ntp.FromUnixNano(t1 + int64(delay)/2)
	b := make([]byte, ntp.PacketSize)
	b[0] = 4<<3 | 4
	b[1] = 1
	b[3] = 0xEC // precision -20
	copy(b[12:16], "GPS")
	if kiss != "" {
		b[1] = 0
		copy(b[12:16], kiss)
	}
	copy(b[24:32], req[40:48])
	binary.BigEndian.PutUint64(b[32:], uint64(mid))
	binary.BigEndian.PutUint64(b[40:], uint64(mid))
	return ntp.Result{Resp: b, T1: t1, T4: t4, MonoElapsed: delay, WallElapsed: delay, TxSrc: ntp.TSKernel, RxSrc: ntp.TSKernel}
}

// --- harness ----------------------------------------------------------------

type harness struct {
	st       *fakeStore
	tr       *fakeTransport
	mu       sync.Mutex
	resolved []string
	jitters  atomic.Int32
	c        *Collector
}

func burstCfg(sleep func(context.Context, time.Duration) error) ntp.BurstConfig {
	var n atomic.Uint64
	return ntp.BurstConfig{
		Count:   4,
		Spacing: 2 * time.Second,
		Timeout: 1500 * time.Millisecond,
		Nonce:   func() ntp.Time64 { return ntp.Time64(n.Add(1)<<32 | 0x1234) },
		Sleep:   sleep,
	}
}

func newHarness(t *testing.T, servers []store.Server, resolve Resolver) *harness {
	t.Helper()
	h := &harness{
		st: &fakeStore{servers: servers},
		tr: &fakeTransport{kiss: map[netip.Addr]string{}},
	}
	if resolve == nil {
		resolve = func(context.Context, string) ([]netip.Addr, error) {
			return nil, errors.New("unexpected resolve")
		}
	}
	wrapped := func(ctx context.Context, host string) ([]netip.Addr, error) {
		h.mu.Lock()
		h.resolved = append(h.resolved, host)
		h.mu.Unlock()
		return resolve(ctx, host)
	}
	h.c = New(Deps{
		Store:      h.st,
		Transport:  h.tr,
		Resolve:    wrapped,
		Burst:      burstCfg(func(context.Context, time.Duration) error { return nil }),
		Now:        func() time.Time { return time.Unix(0, scheduler.Start(100)) },
		SleepUntil: func(context.Context, time.Time) error { return nil },
		ReadHostClock: func() (hostclock.Reading, error) {
			return hostclock.Reading{AtNs: 42, Synced: true}, nil
		},
		Jitter: func() time.Duration {
			h.jitters.Add(1)
			return 0
		},
	})
	return h
}

func srv(id int64, host string) store.Server {
	return store.Server{ID: id, Host: host, Port: 123, Enabled: true, IntervalS: 64, BackoffMult: 1, State: "active"}
}

// --- tests ------------------------------------------------------------------

func TestRunEpochProbesDueServersConcurrently(t *testing.T) {
	h := newHarness(t, []store.Server{srv(1, "192.0.2.1"), srv(2, "192.0.2.2"), srv(3, "192.0.2.3")}, nil)
	h.tr.barrier = 3

	// Each burst sleeps 3 x 2 s = 6 s of fake time; record it per burst.
	var mu sync.Mutex
	var perBurst []time.Duration
	h.c.d.Burst = burstCfg(func(_ context.Context, d time.Duration) error {
		mu.Lock()
		perBurst = append(perBurst, d)
		mu.Unlock()
		return nil
	})

	done := make(chan struct{})
	go func() { h.c.RunEpoch(context.Background(), 100); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("RunEpoch did not finish")
	}

	require.False(t, h.tr.timedOut.Load(), "bursts did not overlap: barrier timed out")
	require.Equal(t, 3, h.tr.maxIn, "all three bursts must be in flight at once")
	require.Len(t, h.tr.addrs(), 12)
	require.EqualValues(t, 3, h.jitters.Load(), "one jitter per probed server")

	var total time.Duration
	for _, d := range perBurst {
		total += d
	}
	require.Len(t, perBurst, 9)
	require.LessOrEqual(t, total, 18*time.Second)
	require.Greater(t, total, 17*time.Second)
	// Concurrent: wall time is one burst (~6 s), well within an epoch.
	require.Less(t, total/3, scheduler.Epoch)

	cycles := h.st.snapshot()
	require.Len(t, cycles, 3)
	ids := map[int64]bool{}
	for _, c := range cycles {
		ids[c.serverID] = true
		require.EqualValues(t, 100, c.epoch)
		require.GreaterOrEqual(t, c.cr.Best, 0)
		require.Equal(t, ntp.RejectNone, c.reason)
	}
	require.Equal(t, map[int64]bool{1: true, 2: true, 3: true}, ids)
}

func TestCollectorDNSFailureRecorded(t *testing.T) {
	resolve := func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "bad.example" {
			return nil, errors.New("no such host")
		}
		if host == "empty.example" {
			return nil, nil
		}
		return []netip.Addr{netip.MustParseAddr("192.0.2.9")}, nil
	}
	h := newHarness(t, []store.Server{srv(1, "bad.example"), srv(2, "good.example"), srv(3, "empty.example")}, resolve)
	h.c.RunEpoch(context.Background(), 100)

	byID := map[int64]cycleCall{}
	for _, c := range h.st.snapshot() {
		byID[c.serverID] = c
	}
	require.Len(t, byID, 3)
	for _, id := range []int64{1, 3} {
		require.Equal(t, -1, byID[id].cr.Best)
		require.Empty(t, byID[id].cr.Requests)
		require.Equal(t, ntp.RejectDNS, byID[id].reason)
	}
	require.GreaterOrEqual(t, byID[2].cr.Best, 0)
	require.Equal(t, ntp.RejectNone, byID[2].reason)
	require.Len(t, h.tr.addrs(), 4, "the good server is still probed")
	for _, a := range h.tr.addrs() {
		require.Equal(t, netip.MustParseAddrPort("192.0.2.9:123"), a)
	}
}

func TestCollectorUsesFirstAddressForWholeBurst(t *testing.T) {
	a := netip.MustParseAddr("192.0.2.10")
	b := netip.MustParseAddr("2001:db8::10")
	h := newHarness(t, []store.Server{srv(1, "multi.example")}, func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{a, b}, nil
	})
	h.c.RunEpoch(context.Background(), 100)

	calls := h.tr.addrs()
	require.Len(t, calls, 4)
	for _, c := range calls {
		require.Equal(t, netip.AddrPortFrom(a, 123), c)
	}
	cycles := h.st.snapshot()
	require.Len(t, cycles, 1)
	require.Equal(t, netip.AddrPortFrom(a, 123), cycles[0].cr.Addr)
}

func TestCollectorIPLiteralSkipsResolver(t *testing.T) {
	h := newHarness(t, []store.Server{srv(1, "192.0.2.1"), srv(2, "2001:db8::1")}, nil)
	h.c.RunEpoch(context.Background(), 100)
	require.Empty(t, h.resolved)
	require.Len(t, h.st.snapshot(), 2)
	for _, c := range h.st.snapshot() {
		require.GreaterOrEqual(t, c.cr.Best, 0)
	}
}

func TestCollectorAppliesRateKoD(t *testing.T) {
	h := newHarness(t, []store.Server{srv(1, "192.0.2.1"), srv(2, "192.0.2.2")}, nil)
	h.tr.kiss[netip.MustParseAddr("192.0.2.1")] = "RATE"
	h.c.RunEpoch(context.Background(), 100)

	require.Equal(t, []kodCall{{id: 1, s: ntp.KoDState{BackoffMult: 2, Refused: false}}}, h.st.kods)
	for _, c := range h.st.snapshot() {
		if c.serverID == 1 {
			require.Equal(t, "RATE", c.cr.Kiss)
			require.Equal(t, -1, c.cr.Best)
			require.Equal(t, ntp.RejectNone, c.reason, "a kiss gives cycle reason none")
			require.Len(t, c.cr.Requests, 1, "burst stops on kiss")
		}
	}
}

func TestCollectorAppliesDenyKoD(t *testing.T) {
	s := srv(1, "192.0.2.1")
	s.BackoffMult = 4
	h := newHarness(t, []store.Server{s}, nil)
	h.tr.kiss[netip.MustParseAddr("192.0.2.1")] = "DENY"
	h.c.RunEpoch(context.Background(), 100)
	require.Equal(t, []kodCall{{id: 1, s: ntp.KoDState{BackoffMult: 4, Refused: true}}}, h.st.kods)
}

func TestCollectorUnknownKissNoUpdate(t *testing.T) {
	h := newHarness(t, []store.Server{srv(1, "192.0.2.1")}, nil)
	h.tr.kiss[netip.MustParseAddr("192.0.2.1")] = "XYZZ"
	h.c.RunEpoch(context.Background(), 100)
	require.Empty(t, h.st.kods)
	require.Len(t, h.st.snapshot(), 1)
}

func TestCollectorSkipsRefusedAndDisabled(t *testing.T) {
	disabled := srv(2, "192.0.2.2")
	disabled.Enabled = false
	refused := srv(3, "192.0.2.3")
	refused.State = "refused"
	h := newHarness(t, []store.Server{srv(1, "192.0.2.1"), disabled, refused}, nil)
	h.c.RunEpoch(context.Background(), 100)

	for _, a := range h.tr.addrs() {
		require.Equal(t, netip.MustParseAddrPort("192.0.2.1:123"), a)
	}
	require.Len(t, h.tr.addrs(), 4)
	cycles := h.st.snapshot()
	require.Len(t, cycles, 1)
	require.EqualValues(t, 1, cycles[0].serverID)
	require.EqualValues(t, 1, h.jitters.Load())
}

func TestCollectorHonoursEffectiveMultiplier(t *testing.T) {
	// IntervalS 128 x BackoffMult 4 = 512 s: due in exactly one of 8 epochs.
	s := srv(7, "192.0.2.7")
	s.IntervalS, s.BackoffMult = 128, 4
	h := newHarness(t, []store.Server{s}, nil)
	for k := int64(0); k < 16; k++ {
		h.c.RunEpoch(context.Background(), k)
	}
	cycles := h.st.snapshot()
	require.Len(t, cycles, 2)
	require.EqualValues(t, 8, cycles[1].epoch-cycles[0].epoch)
	require.EqualValues(t, scheduler.Phase(7, 8), cycles[0].epoch)
}

func TestCollectorCycleReasonFromLastRequest(t *testing.T) {
	h := newHarness(t, []store.Server{srv(1, "192.0.2.1")}, nil)
	h.c.d.Transport = timeoutTransport{}
	h.c.RunEpoch(context.Background(), 100)
	cycles := h.st.snapshot()
	require.Len(t, cycles, 1)
	require.Equal(t, -1, cycles[0].cr.Best)
	require.Len(t, cycles[0].cr.Requests, 4)
	require.Equal(t, ntp.RejectTimeout, cycles[0].reason)
}

type timeoutTransport struct{}

func (timeoutTransport) Exchange(context.Context, netip.AddrPort, [ntp.PacketSize]byte, time.Duration) (ntp.Result, error) {
	return ntp.Result{}, ntp.ErrTimeout
}

func TestCollectorBuffersWhenStoreDown(t *testing.T) {
	h := newHarness(t, []store.Server{srv(1, "192.0.2.1")}, nil)
	h.st.setDown(true)
	for k := int64(1); k <= 3; k++ {
		h.c.RunEpoch(context.Background(), k)
		require.Len(t, h.tr.addrs(), int(4*k), "probing never pauses while the store is down")
		require.Equal(t, int(k), h.c.buf.len())
	}
	require.Empty(t, h.st.snapshot())

	h.st.setDown(false)
	h.c.RunEpoch(context.Background(), 4)
	cycles := h.st.snapshot()
	require.Len(t, cycles, 4)
	for i, c := range cycles {
		require.EqualValues(t, i+1, c.epoch, "buffered cycles flushed in order before the new one")
	}
	require.Equal(t, 0, h.c.buf.len())
	require.Zero(t, h.c.buf.dropped)
}

func TestCollectorFlushStopsAtFirstFailure(t *testing.T) {
	h := newHarness(t, []store.Server{srv(1, "192.0.2.1")}, nil)
	h.st.setDown(true)
	h.c.RunEpoch(context.Background(), 1)
	h.c.RunEpoch(context.Background(), 2)
	before := h.st.attempts
	h.c.RunEpoch(context.Background(), 3)
	// One flush attempt (stops at the first failure) plus one new insert.
	require.Equal(t, before+2, h.st.attempts)
	require.Equal(t, 3, h.c.buf.len())
}

func TestCycleBufferDropsOldest(t *testing.T) {
	var b cycleBuffer
	for i := int64(1); i <= bufferCap; i++ {
		require.False(t, b.push(pending{serverID: 1, epoch: i}))
	}
	require.Equal(t, bufferCap, b.len())
	require.Zero(t, b.dropped)

	require.True(t, b.push(pending{serverID: 1, epoch: bufferCap + 1}))
	require.Equal(t, bufferCap, b.len())
	require.EqualValues(t, 1, b.dropped)
	p, ok := b.peek()
	require.True(t, ok)
	require.EqualValues(t, 2, p.epoch, "oldest dropped")

	b.pop()
	p, _ = b.peek()
	require.EqualValues(t, 3, p.epoch)
	require.Equal(t, bufferCap-1, b.len())
}

func TestCollectorBufferOverflowCountsDrops(t *testing.T) {
	h := newHarness(t, []store.Server{srv(1, "192.0.2.1")}, nil)
	for i := int64(1); i <= bufferCap; i++ {
		h.c.buf.push(pending{serverID: 1, epoch: i})
	}
	h.st.setDown(true)
	h.c.RunEpoch(context.Background(), 5000)
	require.Equal(t, bufferCap, h.c.buf.len())
	require.EqualValues(t, 1, h.c.buf.dropped)
	p, _ := h.c.buf.peek()
	require.EqualValues(t, 2, p.epoch)
}

func TestCollectorRecordsHostClockEachEpoch(t *testing.T) {
	h := newHarness(t, []store.Server{srv(1, "192.0.2.1")}, nil)
	for k := int64(1); k <= 3; k++ {
		h.c.RunEpoch(context.Background(), k)
	}
	require.Len(t, h.st.hostClocks, 3)
	require.EqualValues(t, 42, h.st.hostClocks[0].AtNs)
	require.True(t, h.st.hostClocks[0].Synced)
}

func TestCollectorHostClockErrorIsNotFatal(t *testing.T) {
	h := newHarness(t, []store.Server{srv(1, "192.0.2.1")}, nil)
	h.c.d.ReadHostClock = func() (hostclock.Reading, error) { return hostclock.Reading{}, hostclock.ErrUnsupported }
	h.c.RunEpoch(context.Background(), 1)
	require.Empty(t, h.st.hostClocks)
	require.Len(t, h.st.snapshot(), 1, "probing continues without host clock")
}

func TestRunSleepsToNextEpochBoundary(t *testing.T) {
	h := newHarness(t, []store.Server{srv(1, "192.0.2.1")}, nil)
	now := time.Unix(0, scheduler.Start(100)+int64(10*time.Second))
	h.c.d.Now = func() time.Time { return now }
	ctx, cancel := context.WithCancel(context.Background())
	var wakes []time.Time
	h.c.d.SleepUntil = func(ctx context.Context, t time.Time) error {
		// Jitter sleeps are zero and skipped, so every call is an epoch wait.
		wakes = append(wakes, t)
		if len(wakes) == 2 {
			cancel()
			return ctx.Err()
		}
		now = t.Add(15 * time.Second) // epoch work took 15 s
		return nil
	}
	require.NoError(t, h.c.Run(ctx))
	require.Equal(t, []time.Time{
		time.Unix(0, scheduler.Start(101)),
		time.Unix(0, scheduler.Start(102)),
	}, wakes)
	cycles := h.st.snapshot()
	require.Len(t, cycles, 1)
	require.EqualValues(t, 101, cycles[0].epoch)
}

func TestRunFinalFlushOnCancel(t *testing.T) {
	h := newHarness(t, []store.Server{srv(1, "192.0.2.1")}, nil)
	h.st.setDown(true)
	h.c.RunEpoch(context.Background(), 1)
	h.c.RunEpoch(context.Background(), 2)
	require.Equal(t, 2, h.c.buf.len())
	h.st.setDown(false)

	ctx, cancel := context.WithCancel(context.Background())
	h.c.d.SleepUntil = func(ctx context.Context, _ time.Time) error {
		cancel()
		return ctx.Err()
	}
	require.NoError(t, h.c.Run(ctx))

	// The final flush runs on a fresh context (the fake store rejects
	// writes on a cancelled one) and writes the backlog in order.
	cycles := h.st.snapshot()
	require.Len(t, cycles, 2)
	require.EqualValues(t, 1, cycles[0].epoch)
	require.EqualValues(t, 2, cycles[1].epoch)
	require.Equal(t, 0, h.c.buf.len())
}

// timed runs RunEpoch(k) and fails the test if it takes longer than limit.
func timed(t *testing.T, c *Collector, k int64, limit time.Duration) time.Duration {
	t.Helper()
	start := time.Now()
	done := make(chan struct{})
	go func() { c.RunEpoch(context.Background(), k); close(done) }()
	select {
	case <-done:
	case <-time.After(limit):
		t.Fatalf("RunEpoch(%d) still running after %s: blocked on the store", k, limit)
	}
	return time.Since(start)
}

func TestRunEpochHangingInsertIsBounded(t *testing.T) {
	h := newHarness(t, []store.Server{srv(1, "192.0.2.1")}, nil)
	h.c.storeTimeout = 50 * time.Millisecond
	h.c.writeTimeout = 400 * time.Millisecond
	h.st.block.Store(true)
	h.st.blockHC.Store(true)

	took := timed(t, h.c, 1, 2*time.Second)
	require.Less(t, took, time.Second)
	require.Equal(t, 1, h.c.buf.len(), "the timed-out cycle is buffered")
	require.Empty(t, h.st.snapshot())

	// The next epoch still probes; once the store answers, the backlog lands.
	h.st.block.Store(false)
	h.st.blockHC.Store(false)
	timed(t, h.c, 2, 2*time.Second)
	require.Len(t, h.tr.addrs(), 8)
	cycles := h.st.snapshot()
	require.Len(t, cycles, 2)
	require.EqualValues(t, 1, cycles[0].epoch)
	require.EqualValues(t, 2, cycles[1].epoch)
	require.Equal(t, 0, h.c.buf.len())
}

func TestRunEpochWritePhaseDeadlineBuffersRest(t *testing.T) {
	h := newHarness(t, []store.Server{srv(1, "192.0.2.1"), srv(2, "192.0.2.2"), srv(3, "192.0.2.3")}, nil)
	h.c.storeTimeout = 300 * time.Millisecond
	h.c.writeTimeout = 400 * time.Millisecond
	h.st.block.Store(true) // host clock write still succeeds at once

	took := timed(t, h.c, 1, 3*time.Second)
	// Insert 1 times out at ~300 ms, insert 2 at the 400 ms phase deadline,
	// insert 3 is buffered without being tried. Two per-call timeouts
	// (600 ms) always exceed the phase deadline, so however the scheduler
	// stalls, at most 2 inserts are attempted.
	require.Less(t, took, 2*time.Second)
	require.Equal(t, 3, h.c.buf.len(), "all unwritten cycles are buffered")
	h.st.mu.Lock()
	attempts := h.st.attempts
	h.st.mu.Unlock()
	require.GreaterOrEqual(t, attempts, 1)
	require.Less(t, attempts, 3, "no insert is tried after the phase deadline")
	require.Len(t, h.st.hostClocks, 1)
}

func TestRunEpochHangingListServersIsBounded(t *testing.T) {
	h := newHarness(t, []store.Server{srv(1, "192.0.2.1")}, nil)
	h.c.storeTimeout = 50 * time.Millisecond
	h.c.writeTimeout = 400 * time.Millisecond
	h.c.buf.push(pending{serverID: 1, epoch: 1})
	h.st.blockList.Store(true)

	took := timed(t, h.c, 2, 2*time.Second)
	require.Less(t, took, time.Second)
	require.Empty(t, h.tr.addrs(), "no probes without a server list")
	require.Zero(t, h.st.attempts, "flush skipped after a ListServers failure")
	require.Equal(t, 1, h.c.buf.len())
}

// scriptRun runs Run with a fake clock. Each SleepUntil records its target
// and then sets the clock to next[i] (the time Run will see when computing
// the following epoch); the call after the script is exhausted cancels.
func scriptRun(t *testing.T, h *harness, start time.Time, next []time.Time) []time.Time {
	t.Helper()
	now := start
	h.c.d.Now = func() time.Time { return now }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var wakes []time.Time
	h.c.d.SleepUntil = func(ctx context.Context, tt time.Time) error {
		wakes = append(wakes, tt)
		if len(wakes) > len(next) {
			cancel()
			return ctx.Err()
		}
		now = next[len(wakes)-1]
		return nil
	}
	require.NoError(t, h.c.Run(ctx))
	return wakes
}

func epochTime(k int64, off time.Duration) time.Time {
	return time.Unix(0, scheduler.Start(k)).Add(off)
}

func TestRunBackwardClockStepNeverRepeatsEpoch(t *testing.T) {
	h := newHarness(t, []store.Server{srv(1, "192.0.2.1")}, nil)
	wakes := scriptRun(t, h, epochTime(100, 10*time.Second), []time.Time{
		epochTime(101, -30*time.Second), // clock stepped back into epoch 100 after running 101
		epochTime(102, time.Second),
	})
	require.Equal(t, []time.Time{epochTime(101, 0), epochTime(102, 0), epochTime(103, 0)}, wakes)
	cycles := h.st.snapshot()
	require.Len(t, cycles, 2)
	require.EqualValues(t, 101, cycles[0].epoch)
	require.EqualValues(t, 102, cycles[1].epoch, "epoch 101 is not run twice")
}

func TestRunForwardJumpWarnsSkippedEpochs(t *testing.T) {
	h := newHarness(t, []store.Server{srv(1, "192.0.2.1")}, nil)
	var logBuf bytes.Buffer
	h.c.d.Log = slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	wakes := scriptRun(t, h, epochTime(100, 10*time.Second), []time.Time{
		epochTime(104, time.Second), // jumped forward over 102, 103, 104
	})
	require.Equal(t, []time.Time{epochTime(101, 0), epochTime(105, 0)}, wakes)
	out := logBuf.String()
	require.Contains(t, out, "level=WARN")
	require.Contains(t, out, "skipped=3")
	require.Contains(t, out, "last=101")
	require.Contains(t, out, "next=105")
}

func TestRunNoSkipWarningOnNormalProgress(t *testing.T) {
	h := newHarness(t, []store.Server{srv(1, "192.0.2.1")}, nil)
	var logBuf bytes.Buffer
	h.c.d.Log = slog.New(slog.NewTextHandler(&logBuf, nil))
	scriptRun(t, h, epochTime(100, 10*time.Second), []time.Time{epochTime(101, 15*time.Second)})
	require.NotContains(t, logBuf.String(), "skipped=")
}

func TestRunLargeBackwardClockStepResumes(t *testing.T) {
	h := newHarness(t, []store.Server{srv(1, "192.0.2.1")}, nil)
	var logBuf bytes.Buffer
	h.c.d.Log = slog.New(slog.NewTextHandler(&logBuf, nil))
	wakes := scriptRun(t, h, epochTime(100, 10*time.Second), []time.Time{
		epochTime(91, time.Second), // stepped back 10 epochs after running 101
		epochTime(92, time.Second),
	})
	// Resume at Index(now)+1 instead of idling until epoch 102.
	require.Equal(t, []time.Time{epochTime(101, 0), epochTime(92, 0), epochTime(93, 0)}, wakes)
	cycles := h.st.snapshot()
	require.Len(t, cycles, 2)
	require.EqualValues(t, 101, cycles[0].epoch)
	require.EqualValues(t, 92, cycles[1].epoch)
	out := logBuf.String()
	require.Contains(t, out, "level=WARN")
	require.Contains(t, out, "monitor clock stepped back")
	require.Contains(t, out, "epochs=10")
	require.NotContains(t, out, "skipped=")
}

// refEpochs returns the epochs of the cycles recorded for server id.
func refEpochs(h *harness, id int64) []int64 {
	var out []int64
	for _, c := range h.st.snapshot() {
		if c.serverID == id {
			out = append(out, c.epoch)
		}
	}
	return out
}

func TestCollectorReferenceHonoursItsBackoff(t *testing.T) {
	// The reference (BackoffMult 2) must not be probed in every
	// epoch just because the other server (mult 1) is: one probe every
	// 2 epochs, starting at the first epoch (no history in the store).
	ref := srv(100, "192.0.2.100")
	ref.IsReference = true
	ref.BackoffMult = 2
	h := newHarness(t, []store.Server{ref, srv(7, "192.0.2.7")}, nil)
	for k := int64(0); k < 16; k++ {
		h.c.RunEpoch(context.Background(), k)
	}
	require.Len(t, refEpochs(h, 7), 16)
	require.Equal(t, []int64{0, 2, 4, 6, 8, 10, 12, 14}, refEpochs(h, 100))
	require.Equal(t, 1, h.st.lastCalls, "history read once per process")
}

func TestCollectorReferenceNotStarvedUnderBackoff(t *testing.T) {
	// Regression: reference BackoffMult 2, the other server at IntervalS 128
	// (2 epochs) on the opposite phase. The reference must join each of its epochs.
	var other int64
	for id := int64(1); ; id++ {
		if scheduler.Phase(id, 2) != scheduler.Phase(100, 2) {
			other = id
			break
		}
	}
	ref := srv(100, "192.0.2.100")
	ref.IsReference = true
	ref.BackoffMult = 2
	o := srv(other, "192.0.2.7")
	o.IntervalS = 128
	h := newHarness(t, []store.Server{ref, o}, nil)
	for k := int64(0); k < 16; k++ {
		h.c.RunEpoch(context.Background(), k)
	}
	require.Equal(t, refEpochs(h, other), refEpochs(h, 100))
	require.Len(t, refEpochs(h, 100), 8)
}

func TestCollectorReferenceSeedsHistoryFromStore(t *testing.T) {
	// After a restart the last probe (epoch 99) comes from the store, so
	// with BackoffMult 4 the reference waits until epoch 103.
	ref := srv(100, "192.0.2.100")
	ref.IsReference = true
	ref.BackoffMult = 4
	h := newHarness(t, []store.Server{ref, srv(7, "192.0.2.7")}, nil)
	h.st.lastEpoch = map[int64]int64{100: 99}
	for k := int64(100); k < 108; k++ {
		h.c.RunEpoch(context.Background(), k)
	}
	require.Equal(t, []int64{103, 107}, refEpochs(h, 100))
	require.Equal(t, 1, h.st.lastCalls)
}

func TestCollectorReferenceHistoryReadErrorWaitsOneBackoff(t *testing.T) {
	// If the history cannot be read, the collector assumes a probe in the
	// current epoch: never earlier than the back-off, at most one late.
	ref := srv(100, "192.0.2.100")
	ref.IsReference = true
	ref.BackoffMult = 4
	h := newHarness(t, []store.Server{ref, srv(7, "192.0.2.7")}, nil)
	h.st.lastErr = true
	for k := int64(100); k < 109; k++ {
		h.c.RunEpoch(context.Background(), k)
	}
	require.Equal(t, []int64{104, 108}, refEpochs(h, 100))
}

func TestCollectorReferenceHistoryAheadOfClockWaitsOneBackoff(t *testing.T) {
	// The stored last probe (epoch 500) lies ahead of the current epoch
	// after a backward clock step. The reference must not starve until the
	// clock catches up: it waits one back-off period from now.
	ref := srv(100, "192.0.2.100")
	ref.IsReference = true
	ref.BackoffMult = 4
	h := newHarness(t, []store.Server{ref, srv(7, "192.0.2.7")}, nil)
	h.st.lastEpoch = map[int64]int64{100: 500}
	for k := int64(100); k < 109; k++ {
		h.c.RunEpoch(context.Background(), k)
	}
	require.Equal(t, []int64{104, 108}, refEpochs(h, 100))
}

func TestCollectorReferenceKissMidRunUsesKissEpoch(t *testing.T) {
	// The reference is kissed (RATE) in epoch 100 while the other server is
	// due every epoch: no store read is needed, and the next probe comes
	// exactly 2 epochs after the kiss.
	ref := srv(100, "192.0.2.100")
	ref.IsReference = true
	h := newHarness(t, []store.Server{ref, srv(7, "192.0.2.7")}, nil)
	h.tr.kiss[netip.MustParseAddr("192.0.2.100")] = "RATE"
	h.c.RunEpoch(context.Background(), 100)
	delete(h.tr.kiss, netip.MustParseAddr("192.0.2.100"))
	h.st.mu.Lock()
	h.st.servers[0].BackoffMult = 2
	h.st.mu.Unlock()
	for k := int64(101); k < 107; k++ {
		h.c.RunEpoch(context.Background(), k)
	}
	require.Equal(t, []int64{100, 102, 104, 106}, refEpochs(h, 100))
	require.Equal(t, 0, h.st.lastCalls)
}

func TestCollectorForgetsRemovedServers(t *testing.T) {
	s := srv(7, "192.0.2.7")
	s.BackoffMult = 2
	h := newHarness(t, []store.Server{s}, nil)
	h.st.lastEpoch = map[int64]int64{7: 98}
	h.c.RunEpoch(context.Background(), 100)
	require.Contains(t, h.c.lastProbed, int64(7))
	require.Contains(t, h.c.seeded, int64(7))
	h.st.mu.Lock()
	h.st.servers = nil
	h.st.mu.Unlock()
	h.c.RunEpoch(context.Background(), 101)
	require.NotContains(t, h.c.lastProbed, int64(7))
	require.NotContains(t, h.c.seeded, int64(7))
}

func TestCollectorNonReferenceSeedsHistoryFromStore(t *testing.T) {
	// A kissed non-reference server (BackoffMult 2) last probed in epoch 99
	// before a restart must not be probed in epoch 100 even if its phase is.
	s := srv(7, "192.0.2.7")
	s.BackoffMult = 2
	h := newHarness(t, []store.Server{s}, nil)
	h.st.lastEpoch = map[int64]int64{7: 99}
	for k := int64(100); k < 104; k++ {
		h.c.RunEpoch(context.Background(), k)
	}
	got := refEpochs(h, 7)
	require.NotEmpty(t, got)
	require.GreaterOrEqual(t, got[0], int64(101))
	require.Equal(t, 1, h.st.lastCalls)
}

func TestCollectorKoDPersistedAfterWriteDeadline(t *testing.T) {
	// The write phase deadline expires at once (cycle writes are buffered),
	// but the kiss-o'-death state must still reach the store.
	h := newHarness(t, []store.Server{srv(1, "192.0.2.1")}, nil)
	h.c.writeTimeout = time.Nanosecond
	h.tr.kiss[netip.MustParseAddr("192.0.2.1")] = "RATE"
	h.c.RunEpoch(context.Background(), 100)
	require.Equal(t, []kodCall{{id: 1, s: ntp.KoDState{BackoffMult: 2}}}, h.st.kods)
	require.Equal(t, 1, h.c.buf.len(), "the cycle itself is buffered")
}

func TestCollectorKoDOverrideWhileStoreFails(t *testing.T) {
	// UpdateKoD fails: the next epochs must still use the backed-off state,
	// and the update is retried until it lands.
	h := newHarness(t, []store.Server{srv(1, "192.0.2.1")}, nil)
	h.st.kodDown = true
	h.tr.kiss[netip.MustParseAddr("192.0.2.1")] = "RATE"
	h.c.RunEpoch(context.Background(), 0)
	require.Empty(t, h.st.kods)
	delete(h.tr.kiss, netip.MustParseAddr("192.0.2.1"))

	n0 := len(h.tr.addrs())
	var probed []int64
	for k := int64(10); k < 18; k++ {
		before := len(h.tr.addrs())
		h.c.RunEpoch(context.Background(), k)
		if len(h.tr.addrs()) > before {
			probed = append(probed, k)
		}
	}
	require.Equal(t, n0+4*4, len(h.tr.addrs()))
	require.Len(t, probed, 4, "backed-off server probed every other epoch")
	for _, k := range probed {
		require.Equal(t, scheduler.Phase(1, 2), k%2)
	}
	require.Empty(t, h.st.kods)

	h.st.mu.Lock()
	h.st.kodDown = false
	h.st.mu.Unlock()
	h.c.RunEpoch(context.Background(), 18)
	require.Equal(t, []kodCall{{id: 1, s: ntp.KoDState{BackoffMult: 2}}}, h.st.kods, "retried once the store answers")
	require.Zero(t, h.c.pendingKoD(), "override dropped after a successful write")
}

func TestCollectorDenyOverrideStopsProbing(t *testing.T) {
	h := newHarness(t, []store.Server{srv(1, "192.0.2.1"), srv(2, "192.0.2.2")}, nil)
	h.st.kodDown = true
	h.tr.kiss[netip.MustParseAddr("192.0.2.1")] = "DENY"
	h.c.RunEpoch(context.Background(), 100)
	before := len(h.tr.addrs())
	h.c.RunEpoch(context.Background(), 101)
	for _, a := range h.tr.addrs()[before:] {
		require.Equal(t, netip.MustParseAddrPort("192.0.2.2:123"), a, "refused server not probed")
	}
	require.Len(t, h.tr.addrs()[before:], 4)
}

func TestCollectorFlushDropsPermanentFailures(t *testing.T) {
	// A buffered cycle for a server removed meanwhile fails with an FK
	// violation. It must be dropped (counted), not block the cycles behind it.
	h := newHarness(t, []store.Server{srv(1, "192.0.2.1")}, nil)
	h.st.permanent = map[int64]bool{9: true}
	h.c.buf.push(pending{serverID: 9, epoch: 1, cr: ntp.CycleResult{Best: -1}})
	h.c.buf.push(pending{serverID: 1, epoch: 2, cr: ntp.CycleResult{Best: -1}})
	h.c.RunEpoch(context.Background(), 3)

	cycles := h.st.snapshot()
	require.Len(t, cycles, 2)
	require.EqualValues(t, 2, cycles[0].epoch, "item behind the permanent failure flushed")
	require.EqualValues(t, 3, cycles[1].epoch)
	require.Equal(t, 0, h.c.buf.len())
	require.EqualValues(t, 1, h.c.permanentDropped)
}

func TestCollectorPermanentFailureNotBuffered(t *testing.T) {
	h := newHarness(t, []store.Server{srv(1, "192.0.2.1"), srv(2, "192.0.2.2")}, nil)
	h.st.permanent = map[int64]bool{1: true}
	h.c.RunEpoch(context.Background(), 1)
	require.Equal(t, 0, h.c.buf.len(), "a write that can never succeed is not retried")
	require.EqualValues(t, 1, h.c.permanentDropped)
	require.Len(t, h.st.snapshot(), 1)
}

func TestCollectorCapsEffectiveMultiplier(t *testing.T) {
	// IntervalS 1024 x BackoffMult 128, capped at 128 epochs
	// (8192 s, the 2^13 s maximum).
	s := srv(7, "192.0.2.7")
	s.IntervalS, s.BackoffMult = 1024, 128
	h := newHarness(t, []store.Server{s}, nil)
	for k := int64(0); k < 256; k++ {
		h.c.RunEpoch(context.Background(), k)
	}
	cycles := h.st.snapshot()
	require.Len(t, cycles, 2)
	require.EqualValues(t, 128, cycles[1].epoch-cycles[0].epoch)
	require.EqualValues(t, scheduler.Phase(7, 128), cycles[0].epoch)
}

func TestCollectorRecordsIntendedMultiplier(t *testing.T) {
	// Non-reference: EffectiveIntervalS (128 x 4 = 512 s, capped at 8192 s).
	s := srv(7, "192.0.2.7")
	s.IntervalS, s.BackoffMult = 128, 4
	capped := srv(8, "192.0.2.8")
	capped.IntervalS, capped.BackoffMult = 1024, 128
	h := newHarness(t, []store.Server{s, capped}, nil)
	for k := int64(0); k < 256; k++ {
		h.c.RunEpoch(context.Background(), k)
	}
	seen := map[int64]map[int]bool{}
	for _, c := range h.st.snapshot() {
		if seen[c.serverID] == nil {
			seen[c.serverID] = map[int]bool{}
		}
		seen[c.serverID][c.intervalS] = true
	}
	require.Equal(t, map[int]bool{512: true}, seen[7])
	require.Equal(t, map[int]bool{8192: true}, seen[8])
}

func TestCollectorRecordsReferenceMultiplier(t *testing.T) {
	// The reference following another server reports its own RATE backoff
	// (scheduler.Interval), not IntervalS; alone it uses its own interval.
	ref := srv(100, "192.0.2.100")
	ref.IsReference, ref.IntervalS, ref.BackoffMult = true, 256, 2
	h := newHarness(t, []store.Server{ref, srv(7, "192.0.2.7")}, nil)
	for k := int64(0); k < 16; k++ {
		h.c.RunEpoch(context.Background(), k)
	}
	for _, c := range h.st.snapshot() {
		if c.serverID == 100 {
			require.Equal(t, 128, c.intervalS)
		} else {
			require.Equal(t, 64, c.intervalS)
		}
	}

	alone := newHarness(t, []store.Server{ref}, nil)
	for k := int64(0); k < 16; k++ {
		alone.c.RunEpoch(context.Background(), k)
	}
	require.NotEmpty(t, alone.st.snapshot())
	for _, c := range alone.st.snapshot() {
		require.Equal(t, 512, c.intervalS)
	}
}

func TestCollectorBufferedCycleKeepsMultiplier(t *testing.T) {
	s := srv(7, "192.0.2.7")
	s.IntervalS = 256
	h := newHarness(t, []store.Server{s}, nil)
	h.st.insertDown = true
	for k := int64(0); k < 8; k++ {
		h.c.RunEpoch(context.Background(), k)
	}
	require.Empty(t, h.st.snapshot())
	h.st.insertDown = false
	h.c.RunEpoch(context.Background(), 8)
	got := h.st.snapshot()
	require.NotEmpty(t, got)
	for _, c := range got {
		require.Equal(t, 256, c.intervalS)
	}
}

func TestCollectorFollowingReferenceRecordsOthersSpacing(t *testing.T) {
	// All other servers at mult 4: the reference is only probed when one of
	// them is due, so it records 4 (not its own backoff of 1), whether the
	// others share a phase or not.
	sameA, sameB, other := int64(1), int64(0), int64(0)
	for id := int64(2); sameB == 0 && id < 100; id++ {
		if scheduler.Phase(id, 4) == scheduler.Phase(sameA, 4) {
			sameB = id
		}
	}
	for id := int64(2); other == 0 && id < 100; id++ {
		if scheduler.Phase(id, 4) != scheduler.Phase(sameA, 4) {
			other = id
		}
	}
	require.NotZero(t, sameB)
	require.NotZero(t, other)
	mk := func(id int64) store.Server {
		s := srv(id, fmt.Sprintf("192.0.2.%d", id))
		s.IntervalS = 256
		return s
	}
	ref := srv(200, "192.0.2.200")
	ref.IsReference = true
	for name, others := range map[string][]store.Server{
		"shared phase":     {mk(sameA), mk(sameB)},
		"different phases": {mk(sameA), mk(other)},
	} {
		h := newHarness(t, append([]store.Server{ref}, others...), nil)
		for k := int64(0); k < 32; k++ {
			h.c.RunEpoch(context.Background(), k)
		}
		var n int
		for _, c := range h.st.snapshot() {
			require.Equal(t, 256, c.intervalS, "%s: server %d", name, c.serverID)
			if c.serverID == 200 {
				n++
			}
		}
		require.Positive(t, n, name)
	}
}
