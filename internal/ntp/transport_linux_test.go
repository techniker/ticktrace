//go:build linux

package ntp_test

import (
	"context"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"sixtopia.net/ticktrace/internal/ntp"
)

func TestKernelTimestamps(t *testing.T) {
	addr := startEchoServer(t)
	tr := ntp.NewTransport()
	res, err := tr.Exchange(context.Background(), addr, ntp.EncodeRequest(7), time.Second)
	require.NoError(t, err)
	require.Equal(t, ntp.TSKernel, res.RxSrc)
	require.Equal(t, ntp.TSKernel, res.TxSrc)
	require.Greater(t, res.T4, res.T1)
	require.Less(t, res.T4-res.T1, int64(500*time.Millisecond))
}

// Kernel timestamps must stay consistent with the monotonic span measured
// around the exchange: the kernel stamps lie inside it, so T4-T1 cannot
// exceed MonoElapsed by more than clock-read jitter.
func TestKernelTimestampsWithinMonoSpan(t *testing.T) {
	addr := startEchoServer(t)
	tr := ntp.NewTransport()
	for i := 0; i < 20; i++ {
		res, err := tr.Exchange(context.Background(), addr, ntp.EncodeRequest(ntp.Time64(i+1)), time.Second)
		require.NoError(t, err)
		require.Equal(t, ntp.TSKernel, res.TxSrc, "exchange %d", i)
		require.Equal(t, ntp.TSKernel, res.RxSrc, "exchange %d", i)
		require.Greater(t, res.T4, res.T1)
		require.LessOrEqual(t, res.T4-res.T1, int64(res.MonoElapsed)+int64(time.Millisecond))
		step := int64(res.WallElapsed - res.MonoElapsed)
		require.Less(t, step, int64(time.Millisecond), "exchange %d: wall %v mono %v", i, res.WallElapsed, res.MonoElapsed)
		require.Greater(t, step, -int64(time.Millisecond), "exchange %d: wall %v mono %v", i, res.WallElapsed, res.MonoElapsed)
	}
}

func TestTimeout(t *testing.T) {
	_, err := ntp.NewTransport().Exchange(context.Background(), blackholeAddr(t), ntp.EncodeRequest(1), 200*time.Millisecond)
	require.ErrorIs(t, err, ntp.ErrTimeout)
}

// TestIgnoresForeignSource sends a packet to the client's port from a
// different socket before the real reply. The transport must not surface the
// foreign packet and must return the real reply.
func TestIgnoresForeignSource(t *testing.T) {
	server, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = server.Close() })
	foreign, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	require.NoError(t, err)
	t.Cleanup(func() { _ = foreign.Close() })

	served := make(chan error, 1)
	go func() {
		buf := make([]byte, 1024)
		n, client, err := server.ReadFromUDPAddrPort(buf)
		if err != nil {
			served <- err
			return
		}
		bogus := buildReply(buf[:n])
		copy(bogus[12:16], "EVIL")
		if _, err := foreign.WriteToUDPAddrPort(bogus, client); err != nil {
			served <- err
			return
		}
		time.Sleep(20 * time.Millisecond) // the foreign packet clearly arrives first
		_, err = server.WriteToUDPAddrPort(buildReply(buf[:n]), client)
		served <- err
	}()

	res, err := ntp.NewTransport().Exchange(context.Background(), server.LocalAddr().(*net.UDPAddr).AddrPort(), ntp.EncodeRequest(9), time.Second)
	require.NoError(t, err)
	require.NoError(t, <-served)
	p, err := ntp.Decode(res.Resp)
	require.NoError(t, err)
	require.Equal(t, [4]byte{'T', 'E', 'S', 'T'}, p.RefID)
	require.Equal(t, ntp.Time64(9), p.OrigTime)
	require.GreaterOrEqual(t, res.MonoElapsed, 20*time.Millisecond)
}

func TestWarmUpSucceeds(t *testing.T) {
	require.False(t, ntp.RxDegraded(ntp.NewTransport()), "warm-up must prove arrival-time RX stamps")
	require.True(t, ntp.WarmUpRxTimestamps())
}

func TestRefuseTimestampingFallsBackToTimestampNS(t *testing.T) {
	tr := ntp.NewFaultyTransport([]int{unix.SO_TIMESTAMPING_NEW}, false, false)
	res, err := tr.Exchange(context.Background(), startEchoServer(t), ntp.EncodeRequest(11), time.Second)
	require.NoError(t, err)
	require.Equal(t, ntp.TSUser, res.TxSrc)
	require.Equal(t, ntp.TSKernel, res.RxSrc)
	require.Less(t, res.T1, res.T4)
}

func TestRefuseAllTimestampingIsUser(t *testing.T) {
	tr := ntp.NewFaultyTransport([]int{unix.SO_TIMESTAMPING_NEW, unix.SO_TIMESTAMPNS_NEW}, false, false)
	res, err := tr.Exchange(context.Background(), startEchoServer(t), ntp.EncodeRequest(12), time.Second)
	require.NoError(t, err)
	require.Equal(t, ntp.TSUser, res.TxSrc)
	require.Equal(t, ntp.TSUser, res.RxSrc)
	require.Less(t, res.T1, res.T4)
	require.LessOrEqual(t, res.T4-res.T1, int64(res.MonoElapsed)+int64(time.Millisecond))
}

func TestMissingTxTimestampIsUserAfterGrace(t *testing.T) {
	tr := ntp.NewFaultyTransport(nil, true, false)
	start := time.Now()
	res, err := tr.Exchange(context.Background(), startEchoServer(t), ntp.EncodeRequest(13), time.Second)
	elapsed := time.Since(start)
	require.NoError(t, err)
	require.Equal(t, ntp.TSUser, res.TxSrc)
	require.Equal(t, ntp.TSKernel, res.RxSrc)
	require.Less(t, res.T1, res.T4)
	require.GreaterOrEqual(t, elapsed, 10*time.Millisecond, "must wait the full TX grace")
	require.Less(t, elapsed, time.Second)
}

func TestDegradedLabelsRxUser(t *testing.T) {
	tr := ntp.NewFaultyTransport(nil, false, true)
	require.True(t, ntp.RxDegraded(tr))
	res, err := tr.Exchange(context.Background(), startEchoServer(t), ntp.EncodeRequest(14), time.Second)
	require.NoError(t, err)
	require.Equal(t, ntp.TSUser, res.RxSrc)
	require.Equal(t, ntp.TSKernel, res.TxSrc)
}

func TestChooseT4RejectsStampTakenInRecvmsg(t *testing.T) {
	before := time.Unix(1000, 500)
	after := time.Unix(1000, 900)

	ts, src := ntp.ChooseT4(before.UnixNano()-1, true, before, after, false)
	require.Equal(t, ntp.TSKernel, src)
	require.Equal(t, before.UnixNano()-1, ts)

	for name, kts := range map[string]int64{"equal": before.UnixNano(), "inside recvmsg": before.UnixNano() + 200} {
		ts, src = ntp.ChooseT4(kts, true, before, after, false)
		require.Equal(t, ntp.TSUser, src, name)
		require.Equal(t, after.UnixNano(), ts, name)
	}

	ts, src = ntp.ChooseT4(before.UnixNano()-1, true, before, after, true)
	require.Equal(t, ntp.TSUser, src, "degraded")
	require.Equal(t, after.UnixNano(), ts)

	ts, src = ntp.ChooseT4(0, false, before, after, false)
	require.Equal(t, ntp.TSUser, src, "absent")
	require.Equal(t, after.UnixNano(), ts)
}
