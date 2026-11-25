package ntp_test

import (
	"context"
	"encoding/binary"
	"errors"
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/ntp"
)

const baseT1 = int64(1_800_000_000_000_000_000)

type step func(req [ntp.PacketSize]byte) (ntp.Result, error)

type fakeTransport struct {
	steps []step
	calls int
	reqs  [][ntp.PacketSize]byte
}

func (f *fakeTransport) Exchange(ctx context.Context, _ netip.AddrPort, req [ntp.PacketSize]byte, _ time.Duration) (ntp.Result, error) {
	f.reqs = append(f.reqs, req)
	if f.calls >= len(f.steps) {
		return ntp.Result{}, errors.New("script exhausted")
	}
	s := f.steps[f.calls]
	f.calls++
	return s(req)
}

type replyOpts struct {
	li         uint8
	stratum    uint8
	refID      string
	delay      time.Duration
	mono       time.Duration // 0 means T4-T1
	wall       time.Duration // wall-clock span of the same bracket; 0 means mono
	t4Shift    time.Duration // added to T4 (simulates a step moving T4)
	origFrom   *[8]byte      // override origin
	precision  int8
	rootDelay  uint32
	skipOrigin bool
}

func reqNonce(req [ntp.PacketSize]byte) [8]byte {
	var n [8]byte
	copy(n[:], req[40:48])
	return n
}

func okReply(o replyOpts) step {
	return func(req [ntp.PacketSize]byte) (ntp.Result, error) {
		t1 := baseT1
		t4 := t1 + int64(o.delay) + int64(o.t4Shift)
		mid := ntp.FromUnixNano(t1 + int64(o.delay)/2)
		b := make([]byte, ntp.PacketSize)
		stratum := o.stratum
		if stratum == 0 && o.refID == "" {
			stratum = 1
		}
		b[0] = o.li<<6 | 4<<3 | 4
		b[1] = stratum
		b[3] = byte(o.precision)
		binary.BigEndian.PutUint32(b[4:], o.rootDelay)
		ref := o.refID
		if ref == "" {
			ref = "GPS"
		}
		copy(b[12:16], ref)
		orig := reqNonce(req)
		if o.origFrom != nil {
			orig = *o.origFrom
		}
		copy(b[24:32], orig[:])
		binary.BigEndian.PutUint64(b[32:], uint64(mid))
		binary.BigEndian.PutUint64(b[40:], uint64(mid))
		mono := o.mono
		if mono == 0 {
			mono = time.Duration(o.delay)
		}
		wall := o.wall
		if wall == 0 {
			wall = mono
		}
		return ntp.Result{Resp: b, T1: t1, T4: t4, MonoElapsed: mono, WallElapsed: wall, TxSrc: ntp.TSKernel, RxSrc: ntp.TSKernel}, nil
	}
}

func errStep(err error) step {
	return func([ntp.PacketSize]byte) (ntp.Result, error) { return ntp.Result{}, err }
}

type sleeps struct{ d []time.Duration }

func (s *sleeps) sleep(_ context.Context, d time.Duration) error {
	s.d = append(s.d, d)
	return nil
}

func testCfg(count int, sl *sleeps) ntp.BurstConfig {
	var n uint64
	return ntp.BurstConfig{
		Count:   count,
		Spacing: 2 * time.Second,
		Timeout: 1500 * time.Millisecond,
		Nonce: func() ntp.Time64 {
			n++
			return ntp.Time64(n<<32 | 0x1234)
		},
		Sleep: sl.sleep,
	}
}

var testAddr = netip.MustParseAddrPort("192.0.2.1:123")

func TestBurstSelectsMinDelay(t *testing.T) {
	sl := &sleeps{}
	tr := &fakeTransport{steps: []step{
		okReply(replyOpts{delay: 900 * time.Microsecond}),
		okReply(replyOpts{delay: 300 * time.Microsecond}),
		okReply(replyOpts{delay: 500 * time.Microsecond}),
		errStep(ntp.ErrTimeout),
	}}
	res := ntp.Burst(context.Background(), tr, testAddr, testCfg(4, sl))
	require.Equal(t, testAddr, res.Addr)
	require.Len(t, res.Requests, 4)
	require.Equal(t, 1, res.Best)
	require.Equal(t, ntp.RejectTimeout, res.Requests[3].Reject)
	require.Equal(t, ntp.RejectNone, res.Requests[1].Reject)
	require.Less(t, res.Requests[1].DelayNs, res.Requests[2].DelayNs)
	require.Less(t, res.Requests[2].DelayNs, res.Requests[0].DelayNs)
	require.Equal(t, ntp.TSKernel, res.Requests[1].TxSrc)
	require.Equal(t, uint8(1), res.Requests[1].Stratum)
	require.Equal(t, baseT1, res.Requests[1].T1)
	// each request used a distinct nonce
	require.NotEqual(t, reqNonce(tr.reqs[0]), reqNonce(tr.reqs[1]))
	// start-to-start spacing: three sleeps, each positive and at most Spacing
	require.Len(t, sl.d, 3)
	for _, d := range sl.d {
		require.Greater(t, d, time.Duration(0))
		require.LessOrEqual(t, d, 2*time.Second)
	}
}

func TestBurstStopsOnKiss(t *testing.T) {
	sl := &sleeps{}
	tr := &fakeTransport{steps: []step{
		okReply(replyOpts{delay: 400 * time.Microsecond}),
		okReply(replyOpts{stratum: 0, refID: "RATE"}),
		okReply(replyOpts{delay: 100 * time.Microsecond}),
		okReply(replyOpts{delay: 100 * time.Microsecond}),
	}}
	res := ntp.Burst(context.Background(), tr, testAddr, testCfg(4, sl))
	require.Len(t, res.Requests, 2)
	require.Equal(t, "RATE", res.Kiss)
	require.Equal(t, "RATE", res.Requests[1].Kiss)
	require.Equal(t, ntp.RejectNone, res.Requests[1].Reject)
	require.Equal(t, 0, res.Best)
	require.Equal(t, 2, tr.calls)
}

func TestBurstKissOnlyHasNoBest(t *testing.T) {
	tr := &fakeTransport{steps: []step{okReply(replyOpts{stratum: 0, refID: "DENY"})}}
	res := ntp.Burst(context.Background(), tr, testAddr, testCfg(4, &sleeps{}))
	require.Equal(t, -1, res.Best)
	require.Equal(t, "DENY", res.Kiss)
}

func TestBurstRejectsStaleReply(t *testing.T) {
	var prev [8]byte
	tr := &fakeTransport{steps: []step{
		func(req [ntp.PacketSize]byte) (ntp.Result, error) {
			prev = reqNonce(req)
			return okReply(replyOpts{delay: 800 * time.Microsecond})(req)
		},
		func(req [ntp.PacketSize]byte) (ntp.Result, error) {
			return okReply(replyOpts{delay: 100 * time.Microsecond, origFrom: &prev})(req)
		},
	}}
	res := ntp.Burst(context.Background(), tr, testAddr, testCfg(2, &sleeps{}))
	require.Len(t, res.Requests, 2)
	require.Equal(t, ntp.RejectBogusOrigin, res.Requests[1].Reject)
	require.Equal(t, 0, res.Best)
}

func TestBurstFlagsClockStep(t *testing.T) {
	// The step is wall minus monotonic over one bracket of clock reads.
	tr := &fakeTransport{steps: []step{
		okReply(replyOpts{delay: 5 * time.Millisecond, mono: 5 * time.Millisecond, wall: 9 * time.Millisecond}),
		// exactly 1 ms apart is tolerated
		okReply(replyOpts{delay: 5 * time.Millisecond, mono: 5 * time.Millisecond, wall: 6 * time.Millisecond}),
		// just over 1 ms is rejected, in either direction
		okReply(replyOpts{delay: 5 * time.Millisecond, mono: 5 * time.Millisecond, wall: 6*time.Millisecond + 1}),
		okReply(replyOpts{delay: 5 * time.Millisecond, mono: 5 * time.Millisecond, wall: 4*time.Millisecond - 1}),
	}}
	res := ntp.Burst(context.Background(), tr, testAddr, testCfg(4, &sleeps{}))
	require.Equal(t, ntp.RejectClockStep, res.Requests[0].Reject)
	require.Equal(t, ntp.RejectNone, res.Requests[1].Reject)
	require.Equal(t, ntp.RejectClockStep, res.Requests[2].Reject)
	require.Equal(t, ntp.RejectClockStep, res.Requests[3].Reject)
	require.Equal(t, 1, res.Best)
}

func TestBurstSchedulingLatencyIsNotClockStep(t *testing.T) {
	// Kernel stamps give T4-T1 = 2 ms, but the userspace bracket spans
	// 50 ms (the process was descheduled). Wall and monotonic agree, so no
	// clock step happened and the sample is valid.
	tr := &fakeTransport{steps: []step{
		okReply(replyOpts{delay: 2 * time.Millisecond, mono: 50 * time.Millisecond, wall: 50 * time.Millisecond}),
	}}
	res := ntp.Burst(context.Background(), tr, testAddr, testCfg(1, &sleeps{}))
	require.Equal(t, ntp.RejectNone, res.Requests[0].Reject)
	require.Equal(t, 0, res.Best)
}

func TestBurstBackwardStepLabelledClockStep(t *testing.T) {
	// The wall clock is stepped back 1 s during the exchange: T4 lands
	// before T1, so delta is negative. The cause is the step, not the server.
	tr := &fakeTransport{steps: []step{
		okReply(replyOpts{precision: -20, delay: 5 * time.Millisecond, t4Shift: -time.Second, mono: 5 * time.Millisecond, wall: 5*time.Millisecond - time.Second}),
	}}
	res := ntp.Burst(context.Background(), tr, testAddr, testCfg(1, &sleeps{}))
	require.Negative(t, res.Requests[0].DelayNs)
	require.Equal(t, ntp.RejectClockStep, res.Requests[0].Reject)
	require.Equal(t, -1, res.Best)
}

func TestBurstUnsyncNotSelectedWhenSyncedExists(t *testing.T) {
	tr := &fakeTransport{steps: []step{
		okReply(replyOpts{li: 3, delay: 100 * time.Microsecond}),
		okReply(replyOpts{li: 0, delay: 700 * time.Microsecond}),
	}}
	res := ntp.Burst(context.Background(), tr, testAddr, testCfg(2, &sleeps{}))
	require.True(t, res.Requests[0].Unsync)
	require.Equal(t, 1, res.Best)
}

func TestBurstUnsyncFallback(t *testing.T) {
	tr := &fakeTransport{steps: []step{
		okReply(replyOpts{li: 3, delay: 900 * time.Microsecond}),
		okReply(replyOpts{li: 3, delay: 200 * time.Microsecond}),
		errStep(ntp.ErrTimeout),
	}}
	res := ntp.Burst(context.Background(), tr, testAddr, testCfg(3, &sleeps{}))
	require.Equal(t, 1, res.Best)
}

func TestBurstTieSelectsEarliest(t *testing.T) {
	tr := &fakeTransport{steps: []step{
		okReply(replyOpts{delay: 300 * time.Microsecond}),
		okReply(replyOpts{delay: 300 * time.Microsecond}),
	}}
	res := ntp.Burst(context.Background(), tr, testAddr, testCfg(2, &sleeps{}))
	require.Equal(t, res.Requests[0].DelayNs, res.Requests[1].DelayNs)
	require.Equal(t, 0, res.Best)
}

func TestBurstNoValidSample(t *testing.T) {
	tr := &fakeTransport{steps: []step{errStep(ntp.ErrTimeout), errStep(ntp.ErrTimeout)}}
	res := ntp.Burst(context.Background(), tr, testAddr, testCfg(2, &sleeps{}))
	require.Equal(t, -1, res.Best)
	require.Len(t, res.Requests, 2)
}

func TestBurstErrorClassification(t *testing.T) {
	tr := &fakeTransport{steps: []step{
		errStep(errors.New("read udp: connection refused")),
		errStep(errors.Join(errors.New("wrapped"), ntp.ErrTimeout)),
		func([ntp.PacketSize]byte) (ntp.Result, error) {
			return ntp.Result{Resp: make([]byte, 10)}, nil
		},
	}}
	res := ntp.Burst(context.Background(), tr, testAddr, testCfg(3, &sleeps{}))
	require.Equal(t, ntp.RejectNetwork, res.Requests[0].Reject)
	require.Equal(t, ntp.RejectTimeout, res.Requests[1].Reject)
	require.Equal(t, ntp.RejectMalformed, res.Requests[2].Reject)
	require.Equal(t, -1, res.Best)
}

func TestBurstContextCancelStops(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	tr := &fakeTransport{steps: []step{
		okReply(replyOpts{delay: 300 * time.Microsecond}),
		func([ntp.PacketSize]byte) (ntp.Result, error) {
			cancel()
			return ntp.Result{}, ctx.Err()
		},
		okReply(replyOpts{delay: 100 * time.Microsecond}),
	}}
	res := ntp.Burst(ctx, tr, testAddr, testCfg(3, &sleeps{}))
	require.Len(t, res.Requests, 1)
	require.Equal(t, 0, res.Best)
	require.Equal(t, 2, tr.calls)
}

func TestBurstNegativeDelayRejected(t *testing.T) {
	// server holds the packet "longer" than the round trip: T3-T2 > T4-T1.
	step1 := func(req [ntp.PacketSize]byte) (ntp.Result, error) {
		r, _ := okReply(replyOpts{delay: 100 * time.Microsecond, precision: -20})(req)
		b := r.Resp
		t3 := ntp.FromUnixNano(baseT1 + int64(50*time.Millisecond))
		binary.BigEndian.PutUint64(b[40:], uint64(t3))
		return r, nil
	}
	tr := &fakeTransport{steps: []step{step1}}
	res := ntp.Burst(context.Background(), tr, testAddr, testCfg(1, &sleeps{}))
	require.Equal(t, ntp.RejectNegativeDelay, res.Requests[0].Reject)
	require.Equal(t, -1, res.Best)
}

func TestBurstRecordsRootFields(t *testing.T) {
	tr := &fakeTransport{steps: []step{okReply(replyOpts{delay: 300 * time.Microsecond, rootDelay: 0x00010000})}}
	res := ntp.Burst(context.Background(), tr, testAddr, testCfg(1, &sleeps{}))
	require.Equal(t, ntp.ShortToNano(0x00010000), res.Requests[0].RootDelayNs)
	require.Equal(t, [4]byte{'G', 'P', 'S', 0}, res.Requests[0].RefID)
}

func TestDefaultBurstConfig(t *testing.T) {
	c := ntp.DefaultBurstConfig()
	require.Equal(t, 4, c.Count)
	require.Equal(t, 2*time.Second, c.Spacing)
	require.Equal(t, 1500*time.Millisecond, c.Timeout)
	require.NotNil(t, c.Sleep)
	for i := 0; i < 100; i++ {
		require.NotZero(t, c.Nonce())
	}
	require.NotEqual(t, c.Nonce(), c.Nonce())
}

func TestUncertainty(t *testing.T) {
	require.Equal(t, int64(10), ntp.RequestRecord{DelayNs: 19, Precision: -30}.UncertaintyNs())
	require.Equal(t, int64(10), ntp.RequestRecord{DelayNs: 20, Precision: -30}.UncertaintyNs())
	require.Equal(t, int64(0), ntp.RequestRecord{DelayNs: 0, Precision: -30}.UncertaintyNs())
	require.Equal(t, int64(477), ntp.RequestRecord{DelayNs: -500, Precision: -20}.UncertaintyNs())
	require.Equal(t, int64(477), ntp.RequestRecord{DelayNs: 100, Precision: -20}.UncertaintyNs())
	require.Equal(t, int64(1000), ntp.RequestRecord{DelayNs: 2000, Precision: -20}.UncertaintyNs())
}

func TestBurstFailedRecordsCarryAttemptTime(t *testing.T) {
	attempt := time.Unix(0, baseT1+12345)
	cfg := testCfg(3, &sleeps{})
	cfg.Now = func() time.Time { return attempt }
	tr := &fakeTransport{steps: []step{
		errStep(ntp.ErrTimeout),
		errStep(errors.New("connection refused")),
		func([ntp.PacketSize]byte) (ntp.Result, error) {
			return ntp.Result{Resp: make([]byte, 10), T1: baseT1 + 7, TxSrc: ntp.TSKernel}, nil
		},
	}}
	res := ntp.Burst(context.Background(), tr, testAddr, cfg)
	require.Equal(t, baseT1+12345, res.Requests[0].T1)
	require.Equal(t, ntp.TSUser, res.Requests[0].TxSrc)
	require.Equal(t, baseT1+12345, res.Requests[1].T1)
	require.Equal(t, ntp.RejectMalformed, res.Requests[2].Reject)
	require.Equal(t, baseT1+7, res.Requests[2].T1)
	require.Equal(t, ntp.TSKernel, res.Requests[2].TxSrc)
}

func TestEvaluateSetsPresenceFlags(t *testing.T) {
	wrong := [8]byte{9, 9, 9, 9, 9, 9, 9, 9}
	tr := &fakeTransport{steps: []step{
		errStep(ntp.ErrTimeout), // 0: no reply
		func([ntp.PacketSize]byte) (ntp.Result, error) { // 1: malformed
			return ntp.Result{Resp: make([]byte, 10), T1: baseT1, T4: baseT1 + 1000}, nil
		},
		okReply(replyOpts{origFrom: &wrong, delay: time.Millisecond}),                                   // 2: bogus origin
		okReply(replyOpts{delay: time.Millisecond, mono: time.Millisecond, wall: 3 * time.Millisecond}), // 3: clock step
		okReply(replyOpts{delay: time.Millisecond}),                                                     // 4: valid
		okReply(replyOpts{refID: "RATE", delay: time.Millisecond}),                                      // 5: kiss
	}}
	res := ntp.Burst(context.Background(), tr, testAddr, testCfg(6, &sleeps{}))
	require.Len(t, res.Requests, 6)
	type flags struct{ header, times bool }
	got := make([]flags, len(res.Requests))
	for i, r := range res.Requests {
		got[i] = flags{r.HasHeader, r.HasTimes}
	}
	require.Equal(t, []flags{
		{false, false}, // timeout
		{false, false}, // malformed
		{true, false},  // bogus_origin: header decoded, T2/T3 never computed
		{true, true},   // clock_step: times computed, then rejected
		{true, true},   // valid
		{true, false},  // kiss
	}, got)
	require.Equal(t, ntp.RejectBogusOrigin, res.Requests[2].Reject)
	require.Equal(t, ntp.RejectClockStep, res.Requests[3].Reject)
	require.Equal(t, "RATE", res.Requests[5].Kiss)
}
