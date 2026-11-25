package ntp_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/ntp"
)

func TestTSSourceString(t *testing.T) {
	require.Equal(t, "user", ntp.TSUser.String())
	require.Equal(t, "kernel", ntp.TSKernel.String())
}

func TestEchoRoundTrip(t *testing.T) {
	addr := startEchoServer(t)
	req := ntp.EncodeRequest(0x1122334455667788)
	res, err := ntp.NewTransport().Exchange(context.Background(), addr, req, time.Second)
	require.NoError(t, err)
	p, err := ntp.Decode(res.Resp)
	require.NoError(t, err)
	require.Equal(t, uint8(4), p.Mode)
	require.Equal(t, ntp.Time64(0x1122334455667788), p.OrigTime)
	require.GreaterOrEqual(t, res.T4, res.T1)
	require.Positive(t, res.MonoElapsed)
	require.Less(t, res.MonoElapsed, 500*time.Millisecond)
	// Wall and monotonic span the same two clock reads; without a clock
	// step they agree to well within the 1 ms step tolerance.
	step := int64(res.WallElapsed - res.MonoElapsed)
	require.Less(t, step, int64(time.Millisecond), "wall %v mono %v", res.WallElapsed, res.MonoElapsed)
	require.Greater(t, step, -int64(time.Millisecond), "wall %v mono %v", res.WallElapsed, res.MonoElapsed)
}

func TestTimeoutHonoured(t *testing.T) {
	start := time.Now()
	_, err := ntp.NewTransport().Exchange(context.Background(), blackholeAddr(t), ntp.EncodeRequest(1), 200*time.Millisecond)
	elapsed := time.Since(start)
	require.ErrorIs(t, err, ntp.ErrTimeout)
	require.GreaterOrEqual(t, elapsed, 200*time.Millisecond)
	require.Less(t, elapsed, 2*time.Second, "bounded by the timeout, not a stall")
}

func TestContextCancelStopsWait(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(50*time.Millisecond, cancel)
	start := time.Now()
	_, err := ntp.NewTransport().Exchange(ctx, blackholeAddr(t), ntp.EncodeRequest(1), 5*time.Second)
	elapsed := time.Since(start)
	require.ErrorIs(t, err, context.Canceled)
	require.NotErrorIs(t, err, ntp.ErrTimeout)
	require.Less(t, elapsed, 500*time.Millisecond)
}

func TestContextAlreadyCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := ntp.NewTransport().Exchange(ctx, startEchoServer(t), ntp.EncodeRequest(1), time.Second)
	require.ErrorIs(t, err, context.Canceled)
}
