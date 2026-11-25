package collector

import (
	"bytes"
	"context"
	"log/slog"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/ntp"
	"sixtopia.net/ticktrace/internal/scheduler"
	"sixtopia.net/ticktrace/internal/store"
)

func srvIv(id int64, host string, intervalS int) store.Server {
	s := srv(id, host)
	s.IntervalS = intervalS
	return s
}

// cyclesOf returns the cycles recorded for server id, in write order.
func cyclesOf(h *harness, id int64) []cycleCall {
	var out []cycleCall
	for _, c := range h.st.snapshot() {
		if c.serverID == id {
			out = append(out, c)
		}
	}
	return out
}

func packetsTo(h *harness, host string) int {
	n := 0
	for _, a := range h.tr.addrs() {
		if a.Addr() == netip.MustParseAddr(host) {
			n++
		}
	}
	return n
}

func TestCollectorSubEpochGrid(t *testing.T) {
	// The harness clock stands at Start(100): no slot of epoch 100 is late
	// and every cycle is written as it completes.
	h := newHarness(t, []store.Server{
		srvIv(1, "192.0.2.1", 1), srvIv(2, "192.0.2.2", 2), srvIv(3, "192.0.2.3", 16),
		srvIv(4, "192.0.2.4", 64), srvIv(5, "192.0.2.5", 8),
	}, nil)
	var mu sync.Mutex
	var sleeps []time.Time
	h.c.d.SleepUntil = func(_ context.Context, t time.Time) error {
		mu.Lock()
		sleeps = append(sleeps, t)
		mu.Unlock()
		return nil
	}
	h.c.RunEpoch(context.Background(), 100)
	start := scheduler.Start(100)

	for _, tc := range []struct {
		id        int64
		host      string
		intervalS int
		requests  int // per cycle
	}{
		{1, "192.0.2.1", 1, 1},
		{2, "192.0.2.2", 2, 1},
		{3, "192.0.2.3", 16, 4},
		{4, "192.0.2.4", 64, 4},
		{5, "192.0.2.5", 8, 3},
	} {
		cs := cyclesOf(h, tc.id)
		require.Len(t, cs, 64/min(tc.intervalS, 64), "server %d", tc.id)
		for i, c := range cs {
			require.EqualValues(t, 100, c.epoch)
			require.Equal(t, start+int64(i*tc.intervalS)*int64(time.Second), c.cr.SlotNs, "server %d cycle %d", tc.id, i)
			require.Equal(t, tc.intervalS, c.intervalS)
			require.Len(t, c.cr.Requests, tc.requests, "server %d", tc.id)
			require.GreaterOrEqual(t, c.cr.Best, 0)
		}
		require.Equal(t, len(cs)*tc.requests, packetsTo(h, tc.host))
	}
	// Every later slot was waited for on the grid.
	mu.Lock()
	defer mu.Unlock()
	want := map[time.Time]bool{}
	for i := 1; i < 64; i++ {
		want[time.Unix(0, start+int64(i)*int64(time.Second))] = true
	}
	for _, s := range sleeps {
		delete(want, s)
	}
	require.Empty(t, want, "a 1 s slot was not waited for")
}

func TestBurstForFitsTheSlot(t *testing.T) {
	base := ntp.DefaultBurstConfig()
	for iv, want := range map[int]struct {
		count   int
		timeout time.Duration
	}{
		1: {1, 1500 * time.Millisecond}, 2: {1, 1500 * time.Millisecond}, 4: {1, 1500 * time.Millisecond},
		8: {3, 1500 * time.Millisecond}, 16: {4, 1500 * time.Millisecond}, 32: {4, 1500 * time.Millisecond},
		64: {4, 1500 * time.Millisecond}, 1024: {4, 1500 * time.Millisecond},
	} {
		cfg := burstFor(base, iv)
		require.Equal(t, want.count, cfg.Count, "interval %d", iv)
		require.Equal(t, want.timeout, cfg.Timeout, "interval %d", iv)
		require.Equal(t, base.Spacing, cfg.Spacing)
		if scheduler.SubEpoch(iv) && iv > 1 {
			// jitter + last request start + its timeout end before the next
			// slot. At 1 s the timeout floor lets a slow reply overrun into
			// the next slot, which is then skipped (TestCollectorSlowRepliesAt1s).
			end := subEpochJitter(iv) + time.Duration(cfg.Count-1)*cfg.Spacing + cfg.Timeout
			require.Less(t, end, time.Duration(iv)*time.Second, "interval %d", iv)
		}
	}
	// The floor holds at 1 s, a longer base timeout is cut to it, a shorter
	// one is kept.
	long, short := base, base
	long.Timeout, short.Timeout = 3*time.Second, 500*time.Millisecond
	require.Equal(t, minReplyTimeout, burstFor(long, 1).Timeout)
	require.Equal(t, 3*time.Second, burstFor(long, 4).Timeout, "3/4 of 4 s")
	require.Equal(t, 500*time.Millisecond, burstFor(short, 1).Timeout)
	require.Equal(t, 125*time.Millisecond, subEpochJitter(1))
	require.Equal(t, maxJitter, subEpochJitter(8))
	require.Equal(t, maxJitter, subEpochJitter(64))
}

func TestCollectorSubEpochJitterScaled(t *testing.T) {
	h := newHarness(t, []store.Server{srvIv(1, "192.0.2.1", 1)}, nil)
	h.c.d.Jitter = func() time.Duration { return maxJitter - 1 }
	var mu sync.Mutex
	var maxJ time.Duration
	now := time.Unix(0, scheduler.Start(100))
	h.c.d.Now = func() time.Time { return now }
	h.c.d.SleepUntil = func(_ context.Context, t time.Time) error {
		mu.Lock()
		defer mu.Unlock()
		// Slot waits land on whole seconds; jitter waits are now + j.
		if d := t.Sub(now); t.UnixNano()%int64(time.Second) != 0 && d > maxJ {
			maxJ = d
		}
		return nil
	}
	h.c.RunEpoch(context.Background(), 100)
	require.Len(t, cyclesOf(h, 1), 64)
	require.Less(t, maxJ, 125*time.Millisecond)
	require.Greater(t, maxJ, 120*time.Millisecond)
}

func TestCollectorSubEpochKissStopsTheEpochAndBacksOff(t *testing.T) {
	h := newHarness(t, []store.Server{srvIv(1, "192.0.2.1", 1)}, nil)
	h.tr.kiss[netip.MustParseAddr("192.0.2.1")] = "RATE"
	h.c.RunEpoch(context.Background(), 100)
	cs := cyclesOf(h, 1)
	require.Len(t, cs, 1, "a kiss ends the server's slots of the epoch")
	require.Equal(t, "RATE", cs[0].cr.Kiss)
	require.Equal(t, []kodCall{{id: 1, s: ntp.KoDState{BackoffMult: 2}}}, h.st.kods)

	// Persisted back-off: 1 s x 2 = 2 s, still sub-epoch.
	delete(h.tr.kiss, netip.MustParseAddr("192.0.2.1"))
	h.st.mu.Lock()
	h.st.servers[0].BackoffMult = 2
	h.st.mu.Unlock()
	h.c.d.Now = func() time.Time { return time.Unix(0, scheduler.Start(101)) }
	h.c.RunEpoch(context.Background(), 101)
	cs = cyclesOf(h, 1)[1:]
	require.Len(t, cs, 32)
	for i, c := range cs {
		require.Equal(t, scheduler.Start(101)+int64(2*i)*int64(time.Second), c.cr.SlotNs)
		require.Equal(t, 2, c.intervalS)
	}

	// A back-off that lifts the server out of sub-epoch rates: 1 s x 128
	// = 128 s, one cycle every other epoch (the first at least two epochs
	// after the last probe in 101).
	h.st.mu.Lock()
	h.st.servers[0].BackoffMult = 128
	h.st.mu.Unlock()
	n := len(h.st.snapshot())
	for k := int64(102); k < 111; k++ {
		h.c.d.Now = func() time.Time { return time.Unix(0, scheduler.Start(k)) }
		h.c.RunEpoch(context.Background(), k)
	}
	later := h.st.snapshot()[n:]
	require.Len(t, later, 4)
	require.GreaterOrEqual(t, later[0].epoch, int64(103))
	for i, c := range later {
		if i > 0 {
			require.EqualValues(t, 2, c.epoch-later[i-1].epoch)
		}
		require.Equal(t, 128, c.intervalS)
		require.Equal(t, scheduler.Start(c.epoch), c.cr.SlotNs)
	}
}

func TestCollectorSubEpochBackoffNotShortenedByGrid(t *testing.T) {
	h := newHarness(t, nil, nil)
	h.c.lastSlot[1] = scheduler.Start(100) + 63*int64(time.Second)
	got := h.c.slots(101, 1, 2)
	require.Len(t, got, 31)
	require.Equal(t, scheduler.Start(101)+2*int64(time.Second), got[0], "slot 0 is only 1 s after the last probe")
	// Epoch multiples are gated per epoch (scheduler), not here.
	require.Equal(t, []int64{scheduler.Start(101)}, h.c.slots(101, 1, 64))
	// A clock stepped back behind the last slot does not block probing.
	h.c.lastSlot[1] = scheduler.Start(105)
	require.Len(t, h.c.slots(101, 1, 2), 32)
}

func TestCollectorSkipsLateSlots(t *testing.T) {
	h := newHarness(t, []store.Server{srvIv(1, "192.0.2.1", 1)}, nil)
	var logBuf bytes.Buffer
	h.c.d.Log = slog.New(slog.NewTextHandler(&logBuf, nil))
	var mu sync.Mutex
	now := time.Unix(0, scheduler.Start(100))
	h.c.d.Now = func() time.Time { mu.Lock(); defer mu.Unlock(); return now }
	h.c.d.SleepUntil = func(_ context.Context, t time.Time) error {
		mu.Lock()
		defer mu.Unlock()
		now = t.Add(3 * time.Second) // every wait overshoots by 3 s
		return nil
	}
	h.c.RunEpoch(context.Background(), 100)
	// Slots 0, 1, 4, 7, ..., 61 run; the others had passed already.
	var slots []int64
	for _, c := range cyclesOf(h, 1) {
		slots = append(slots, (c.cr.SlotNs-scheduler.Start(100))/int64(time.Second))
	}
	require.Contains(t, logBuf.String(), "late slots skipped")
	require.NotEmpty(t, slots)
	require.EqualValues(t, 0, slots[0])
	for i := 1; i < len(slots); i++ {
		require.Greater(t, slots[i], slots[i-1])
	}
	require.Less(t, len(slots), 64)
}

func TestCollectorSubEpochStoreDownBuffersWithoutRetrying(t *testing.T) {
	h := newHarness(t, []store.Server{srvIv(1, "192.0.2.1", 2)}, nil)
	h.st.setDown(true)
	h.c.RunEpoch(context.Background(), 100)
	require.Equal(t, 32, h.c.buf.len(), "every cycle of the epoch is buffered")
	h.st.mu.Lock()
	attempts := h.st.attempts
	h.st.mu.Unlock()
	require.Equal(t, 1, attempts, "after the first failed write the rest are buffered untried")

	h.st.setDown(false)
	h.c.RunEpoch(context.Background(), 100)
	require.Len(t, cyclesOf(h, 1), 64)
	require.Zero(t, h.c.buf.len())
}

func TestCollectorSubEpochReferenceInterval(t *testing.T) {
	mk := func(id int64, iv int, ref bool) store.Server {
		s := srvIv(id, "192.0.2.9", iv)
		s.IsReference = ref
		return s
	}
	for name, tc := range map[string]struct {
		servers []store.Server
		ref     int
	}{
		"both 1 s":           {[]store.Server{mk(1, 1, true), mk(2, 1, false)}, 1},
		"ref 64 s, other 1":  {[]store.Server{mk(1, 64, true), mk(2, 1, false)}, 64},
		"ref 1 s, other 128": {[]store.Server{mk(1, 1, true), mk(2, 128, false)}, 128},
		"ref 2 s, other 64":  {[]store.Server{mk(1, 2, true), mk(2, 64, false)}, 2},
		"ref 1 s alone":      {[]store.Server{mk(1, 1, true)}, 1},
	} {
		by := map[int64]store.Server{}
		for _, s := range tc.servers {
			by[s.ID] = s
		}
		require.Equal(t, tc.ref, intendedIntervals(by)[1], name)
	}
}

func TestRunStartsAnOverrunEpochLate(t *testing.T) {
	h := newHarness(t, []store.Server{srv(1, "192.0.2.1")}, nil)
	wakes := scriptRun(t, h, epochTime(100, 10*time.Second), []time.Time{
		epochTime(102, 500*time.Millisecond), // epoch 101 ended 0.5 s into 102
	})
	require.Equal(t, []time.Time{epochTime(101, 0), epochTime(102, 0)}, wakes)
}

func TestTokenBucketCapsRate(t *testing.T) {
	b := newTokenBucket(100)
	start := time.Now()
	for range 100 {
		require.NoError(t, b.wait(context.Background()))
	}
	require.Less(t, time.Since(start), 50*time.Millisecond, "the burst passes at once")
	for range 50 {
		require.NoError(t, b.wait(context.Background()))
	}
	require.GreaterOrEqual(t, time.Since(start), 450*time.Millisecond, "50 more at 100/s take ~0.5 s")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	b2 := newTokenBucket(1)
	require.NoError(t, b2.wait(context.Background()))
	require.ErrorIs(t, b2.wait(ctx), context.Canceled)
}

func TestCollectorAppliesProbeCap(t *testing.T) {
	h := newHarness(t, nil, nil)
	c := New(Deps{Store: h.st, Transport: h.tr, MaxProbesPerSecond: 7})
	lt, ok := c.d.Transport.(*limitedTransport)
	require.True(t, ok)
	require.EqualValues(t, 7, lt.lim.rate)
	c = New(Deps{Store: h.st, Transport: h.tr})
	_, ok = c.d.Transport.(*limitedTransport)
	require.False(t, ok, "0 means no cap")
}

// slowTransport answers every request after the next of its delays (cycled),
// advancing the shared fake clock, and records when each request was sent
// and with which timeout.
type slowTransport struct {
	mu       sync.Mutex
	now      *time.Time
	delays   []time.Duration
	sent     []time.Time
	timeouts []time.Duration
}

func (s *slowTransport) Exchange(_ context.Context, _ netip.AddrPort, req [ntp.PacketSize]byte, timeout time.Duration) (ntp.Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, *s.now)
	s.timeouts = append(s.timeouts, timeout)
	*s.now = s.now.Add(s.delays[(len(s.sent)-1)%len(s.delays)])
	return reply(req, ""), nil
}

// A 1 s server whose replies sometimes take longer than the interval is
// slow, not unreachable: the reply within the 1.5 s timeout is used, and
// the slot it overran is skipped rather than run late, so no two requests
// are ever closer than the interval and no slot is probed twice.
func TestCollectorSlowRepliesAt1s(t *testing.T) {
	h := newHarness(t, []store.Server{srvIv(1, "192.0.2.1", 1)}, nil)
	var logBuf bytes.Buffer
	h.c.d.Log = slog.New(slog.NewTextHandler(&logBuf, nil))
	start := time.Unix(0, scheduler.Start(100))
	now := start
	// Slow, fast, fast: run late, the slow-then-fast pair would put two
	// requests 0.6 s apart.
	tr := &slowTransport{now: &now, delays: []time.Duration{1400 * time.Millisecond, 10 * time.Millisecond, 10 * time.Millisecond}}
	h.c.d.Transport = tr
	h.c.d.Now = func() time.Time { tr.mu.Lock(); defer tr.mu.Unlock(); return now }
	h.c.d.SleepUntil = func(_ context.Context, t time.Time) error {
		tr.mu.Lock()
		defer tr.mu.Unlock()
		if t.After(now) {
			now = t
		}
		return nil
	}
	h.c.RunEpoch(context.Background(), 100)

	cs := cyclesOf(h, 1)
	require.NotEmpty(t, cs)
	seen := map[int64]bool{}
	for _, c := range cs {
		require.GreaterOrEqual(t, c.cr.Best, 0, "the slow reply is a sample, not a timeout")
		require.False(t, seen[c.cr.SlotNs], "slot probed twice")
		seen[c.cr.SlotNs] = true
	}
	for _, to := range tr.timeouts {
		require.Equal(t, minReplyTimeout, to)
	}
	for i := 1; i < len(tr.sent); i++ {
		require.GreaterOrEqual(t, tr.sent[i].Sub(tr.sent[i-1]), time.Second, "requests %d and %d", i-1, i)
	}
	// Every cycle started on its slot; each slow reply cost exactly the
	// next slot: of every 4 slots 3 run (0, 2, 3, 4, 6, 7, 8, ...).
	for i, c := range cs {
		require.Equal(t, c.cr.SlotNs, tr.sent[i].UnixNano(), "cycle %d started off its slot", i)
	}
	require.Len(t, cs, 48)
	require.Contains(t, logBuf.String(), "late slots skipped")
	// The epoch's last cycle starts before the epoch ends.
	require.Less(t, tr.sent[len(tr.sent)-1].UnixNano(), scheduler.Start(101))
}
