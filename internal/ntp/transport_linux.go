//go:build linux

package ntp

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// SOF_TIMESTAMPING_* flags and SCM_TSTAMP_SND from linux/net_tstamp.h and
// linux/errqueue.h; golang.org/x/sys/unix does not export them.
const (
	sofTimestampingTxSoftware = 1 << 1
	sofTimestampingRxSoftware = 1 << 3
	sofTimestampingSoftware   = 1 << 4
	sofTimestampingOptTSOnly  = 1 << 11

	scmTstampSnd = 0

	// txTimestampWait bounds how long after send we wait for the TX
	// timestamp on the error queue before falling back to the user clock.
	txTimestampWait = 10 * time.Millisecond

	// SCM_TIMESTAMPING_NEW / SCM_TIMESTAMPNS_NEW share the option numbers.
	scmTimestampingNew = unix.SO_TIMESTAMPING_NEW
	scmTimestampNSNew  = unix.SO_TIMESTAMPNS_NEW

	kernelTimespecSize = 16 // struct __kernel_timespec: two int64
)

// NewTransport returns the Linux transport, which takes T1 and T4 from
// kernel software timestamps (SO_TIMESTAMPING) where available. The first
// call warms up kernel RX timestamping (see warmUpRxTimestamps); if that
// fails, every T4 of this transport is labelled TSUser.
func NewTransport() Transport {
	warmUpOnce.Do(func() { rxWarm = warmUpRxTimestamps() })
	return &kernelTransport{rxDegraded: !rxWarm, setsockopt: unix.SetsockoptInt}
}

var (
	warmUpOnce sync.Once
	rxWarm     bool
)

const (
	warmUpBound  = time.Second
	warmUpRetry  = 10 * time.Millisecond
	warmUpSettle = 20 * time.Millisecond
)

// warmUpRxTimestamps opens one process-lifetime loopback socket with RX
// software timestamping and proves that the kernel stamps datagrams on
// arrival. The kernel turns RX timestamping on globally through a deferred
// static-key flip when the first socket asks for it, and off again when the
// last such socket closes. Until the flip completes, a datagram is stamped
// inside recvmsg instead of on arrival, yet it still carries a timestamp
// cmsg. So the mere presence of a cmsg proves nothing. The proof is a stamp
// earlier than a clock read taken after the datagram was queued and before
// recvmsg. The socket is never closed, which keeps the flip in place for
// every later per-exchange socket. Returns false if no such stamp is seen
// within warmUpBound.
func warmUpRxTimestamps() bool {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return false
	}
	ok := false
	defer func() {
		if !ok {
			_ = unix.Close(fd)
		} // else intentionally never closed
	}()
	if unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_TIMESTAMPING_NEW, sofTimestampingRxSoftware|sofTimestampingSoftware) != nil &&
		unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_TIMESTAMPNS_NEW, 1) != nil {
		return false
	}
	if unix.Bind(fd, &unix.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}) != nil {
		return false
	}
	self, err := unix.Getsockname(fd)
	if err != nil || unix.Connect(fd, self) != nil {
		return false
	}
	buf, oob := make([]byte, 64), make([]byte, 512)
	payload := []byte("ticktrace warm-up")
	for end := time.Now().Add(warmUpBound); time.Now().Before(end); {
		if unix.Send(fd, payload, 0) != nil {
			return false
		}
		fds := []unix.PollFd{{Fd: int32(fd), Events: unix.POLLIN}}
		ts := unix.NsecToTimespec(int64(warmUpRetry))
		if n, err := unix.Ppoll(fds, &ts, nil); err != nil && err != unix.EINTR {
			return false
		} else if n == 0 {
			continue
		}
		for {
			before := time.Now() // the datagram is already queued
			_, oobn, _, _, err := unix.Recvmsg(fd, buf, oob, 0)
			if err != nil {
				break // EAGAIN: queue drained
			}
			if t, has := rxTimestamp(oob[:oobn]); has && t < before.UnixNano() {
				ok = true
			}
		}
		if ok {
			time.Sleep(warmUpSettle)
			return true
		}
		time.Sleep(warmUpRetry)
	}
	return false
}

// kernelTransport is the Linux Transport.
type kernelTransport struct {
	// rxDegraded is set when the warm-up could not prove arrival-time RX
	// stamps. Every T4 is then labelled TSUser.
	rxDegraded bool
	// setsockopt is unix.SetsockoptInt; tests replace it to simulate a
	// kernel that refuses timestamping options.
	setsockopt func(fd, level, opt, value int) error
	// dropTxTimestamps makes the transport discard error-queue TX stamps
	// (test only), simulating a TX stamp that never arrives.
	dropTxTimestamps bool
}

// Exchange implements Transport. A context cancellation returns ctx.Err()
// even if the reply has already been received. This happens when ctx ends
// while the transport is still waiting (up to 10 ms after send) for the TX
// timestamp. Cancellation means shutdown, so the sample is dropped.
func (kt *kernelTransport) Exchange(ctx context.Context, addr netip.AddrPort, req [PacketSize]byte, timeout time.Duration) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	ex, err := newExchanger(ctx, kt, addr)
	if err != nil {
		return Result{}, err
	}
	defer ex.close()
	return ex.run(req, timeout)
}

// exchanger owns the per-exchange socket and the cancellation eventfd.
type exchanger struct {
	ctx    context.Context
	kt     *kernelTransport
	fd     int
	evfd   int
	stop   func() bool
	done   chan struct{}
	family int
	peer   netip.AddrPort
	txTS   bool // SO_TIMESTAMPING (TX+RX) active; otherwise RX-only or none

	buf []byte
	oob []byte
}

func newExchanger(ctx context.Context, kt *kernelTransport, addr netip.AddrPort) (*exchanger, error) {
	peer := netip.AddrPortFrom(addr.Addr().Unmap(), addr.Port())
	var sa unix.Sockaddr
	family := unix.AF_INET
	if peer.Addr().Is4() {
		sa = &unix.SockaddrInet4{Port: int(peer.Port()), Addr: peer.Addr().As4()}
	} else {
		family = unix.AF_INET6
		sa6 := &unix.SockaddrInet6{Port: int(peer.Port()), Addr: peer.Addr().As16()}
		if z := peer.Addr().Zone(); z != "" {
			ifi, err := zoneIndex(z)
			if err != nil {
				return nil, err
			}
			sa6.ZoneId = ifi
		}
		sa = sa6
	}

	fd, err := unix.Socket(family, unix.SOCK_DGRAM|unix.SOCK_NONBLOCK|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("ntp: socket: %w", err)
	}
	ex := &exchanger{ctx: ctx, kt: kt, fd: fd, evfd: -1, family: family, peer: peer,
		buf: make([]byte, maxDatagram), oob: make([]byte, 512)}

	flags := sofTimestampingTxSoftware | sofTimestampingRxSoftware | sofTimestampingSoftware | sofTimestampingOptTSOnly
	if kt.setsockopt(fd, unix.SOL_SOCKET, unix.SO_TIMESTAMPING_NEW, flags) == nil {
		ex.txTS = true
	} else {
		// RX-only nanosecond timestamps; T1 falls back to the user clock.
		_ = kt.setsockopt(fd, unix.SOL_SOCKET, unix.SO_TIMESTAMPNS_NEW, 1)
	}

	// Connected socket: the kernel drops datagrams from any other source.
	if err := unix.Connect(fd, sa); err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("ntp: connect %v: %w", addr, err)
	}

	ex.evfd, err = unix.Eventfd(0, unix.EFD_NONBLOCK|unix.EFD_CLOEXEC)
	if err != nil {
		_ = unix.Close(fd)
		return nil, fmt.Errorf("ntp: eventfd: %w", err)
	}
	ex.done = make(chan struct{})
	ex.stop = context.AfterFunc(ctx, func() {
		defer close(ex.done)
		var one [8]byte
		binary.NativeEndian.PutUint64(one[:], 1)
		_, _ = unix.Write(ex.evfd, one[:])
	})
	return ex, nil
}

func (ex *exchanger) close() {
	if !ex.stop() {
		<-ex.done // the wake-up func ran or is running; let it finish first
	}
	_ = unix.Close(ex.evfd)
	_ = unix.Close(ex.fd)
}

var errWaitExpired = errors.New("wait expired")

// wait blocks until the socket has one of events (POLLERR is always
// reported), deadline passes (errWaitExpired), or ctx ends (ctx.Err()).
// ppoll gives nanosecond timeout resolution.
func (ex *exchanger) wait(deadline time.Time, events int16) (int16, error) {
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return 0, errWaitExpired
		}
		ts := unix.NsecToTimespec(int64(remaining))
		fds := []unix.PollFd{{Fd: int32(ex.fd), Events: events}, {Fd: int32(ex.evfd), Events: unix.POLLIN}}
		n, err := unix.Ppoll(fds, &ts, nil)
		if err == unix.EINTR {
			continue
		}
		if err != nil {
			return 0, fmt.Errorf("ntp: ppoll: %w", err)
		}
		if fds[1].Revents != 0 {
			if err := ex.ctx.Err(); err != nil {
				return 0, err
			}
		}
		if n > 0 && fds[0].Revents != 0 {
			return fds[0].Revents, nil
		}
	}
}

func (ex *exchanger) run(req [PacketSize]byte, timeout time.Duration) (Result, error) {
	var res Result

	// One time.Now() gives both the CLOCK_REALTIME fallback for T1 and the
	// start of the wall/monotonic bracket (MonoElapsed, WallElapsed), read
	// as close to send as possible.
	start := time.Now()
	if err := unix.Send(ex.fd, req[:], 0); err != nil {
		return Result{}, fmt.Errorf("ntp: send: %w", err)
	}
	res.T1, res.TxSrc = start.UnixNano(), TSUser
	deadline := start.Add(timeout)

	haveTx := false
	takeTx := func() error {
		if !ex.txTS || haveTx {
			return nil
		}
		t, ok, err := ex.readTxTimestamp()
		if err != nil {
			return err
		}
		if ok {
			res.T1, res.TxSrc, haveTx = t, TSKernel, true
		}
		return nil
	}

	// Wait for the reply. The TX timestamp can show up on the error queue
	// before or after the reply, so both queues are drained on every wake.
	for {
		rev, err := ex.wait(deadline, unix.POLLIN)
		if errors.Is(err, errWaitExpired) {
			return Result{}, fmt.Errorf("%w after %v", ErrTimeout, timeout)
		}
		if err != nil {
			return Result{}, err
		}
		if rev&unix.POLLERR != 0 {
			if err := takeTx(); err != nil {
				return Result{}, err
			}
		}
		got, err := ex.readReply(&res, start)
		if err != nil {
			return Result{}, err
		}
		if got {
			break
		}
	}

	// Reply in hand; give the TX timestamp up to txTimestampWait after send.
	if err := takeTx(); err != nil {
		return Result{}, err
	}
	txDeadline := start.Add(txTimestampWait)
	for ex.txTS && !haveTx {
		_, err := ex.wait(txDeadline, 0)
		if errors.Is(err, errWaitExpired) {
			break // keep the user-clock T1
		}
		if err != nil {
			return Result{}, err
		}
		if err := takeTx(); err != nil {
			return Result{}, err
		}
	}
	return res, nil
}

// readReply does one non-blocking recvmsg on the data queue. It reports
// whether a reply from the peer was stored in res.
func (ex *exchanger) readReply(res *Result, start time.Time) (bool, error) {
	for {
		// readReply runs only after ppoll reported POLLIN, so any datagram
		// returned arrived before this clock read.
		before := time.Now()
		n, oobn, _, from, err := unix.Recvmsg(ex.fd, ex.buf, ex.oob, 0)
		end := time.Now()
		if err == unix.EINTR {
			continue
		}
		if err == unix.EAGAIN || err == unix.EWOULDBLOCK {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("ntp: recv: %w", err)
		}
		if !ex.fromPeer(from) {
			continue // the connected socket should never deliver this
		}
		res.Resp = append([]byte(nil), ex.buf[:n]...)
		res.MonoElapsed = end.Sub(start)
		res.WallElapsed = time.Duration(end.UnixNano() - start.UnixNano())
		kts, has := rxTimestamp(ex.oob[:oobn])
		res.T4, res.RxSrc = chooseT4(kts, has, before, end, ex.kt.rxDegraded)
		return true, nil
	}
}

// chooseT4 picks the receive timestamp. A kernel stamp counts as TSKernel
// only if the transport is not degraded and the stamp is earlier than
// beforeRecv, a clock read taken after the datagram was already queued. A
// stamp at or after beforeRecv was taken inside recvmsg, which happens when
// global RX timestamping was not yet enabled. It does not mark the arrival
// time, so the user clock read after recvmsg is used and labelled TSUser.
func chooseT4(kernelTS int64, haveKernel bool, beforeRecv, afterRecv time.Time, degraded bool) (int64, TSSource) {
	if haveKernel && !degraded && kernelTS < beforeRecv.UnixNano() {
		return kernelTS, TSKernel
	}
	return afterRecv.UnixNano(), TSUser
}

func (ex *exchanger) fromPeer(from unix.Sockaddr) bool {
	switch sa := from.(type) {
	case *unix.SockaddrInet4:
		return netip.AddrPortFrom(netip.AddrFrom4(sa.Addr), uint16(sa.Port)) == ex.peer
	case *unix.SockaddrInet6:
		a := netip.AddrFrom16(sa.Addr).Unmap()
		return a == ex.peer.Addr().WithZone("") && uint16(sa.Port) == ex.peer.Port()
	}
	return false
}

// readTxTimestamp drains the socket error queue looking for the software
// SCM_TSTAMP_SND timestamp of our datagram.
func (ex *exchanger) readTxTimestamp() (int64, bool, error) {
	var found int64
	ok := false
	for {
		_, oobn, _, _, err := unix.Recvmsg(ex.fd, ex.buf, ex.oob, unix.MSG_ERRQUEUE)
		if err == unix.EINTR {
			continue
		}
		if err == unix.EAGAIN || err == unix.EWOULDBLOCK {
			return found, ok, nil
		}
		if err != nil {
			return 0, false, fmt.Errorf("ntp: read error queue: %w", err)
		}
		if ex.kt.dropTxTimestamps {
			continue
		}
		if t, good := txTimestamp(ex.oob[:oobn]); good && !ok {
			found, ok = t, true
		}
	}
}

// txTimestamp extracts ts[0] of SCM_TIMESTAMPING from an error-queue
// message, accepting it only if the accompanying sock_extended_err marks it
// as a timestamping-origin SCM_TSTAMP_SND report.
func txTimestamp(oob []byte) (int64, bool) {
	msgs, err := unix.ParseSocketControlMessage(oob)
	if err != nil {
		return 0, false
	}
	var ts int64
	haveTS, isSnd := false, false
	for _, m := range msgs {
		switch {
		case m.Header.Level == unix.SOL_SOCKET && m.Header.Type == scmTimestampingNew:
			ts, haveTS = timestampingSoftware(m.Data)
		case (m.Header.Level == unix.SOL_IP && m.Header.Type == unix.IP_RECVERR) ||
			(m.Header.Level == unix.SOL_IPV6 && m.Header.Type == unix.IPV6_RECVERR):
			if len(m.Data) < int(unsafe.Sizeof(unix.SockExtendedErr{})) {
				continue
			}
			ee := (*unix.SockExtendedErr)(unsafe.Pointer(&m.Data[0]))
			isSnd = ee.Errno == uint32(unix.ENOMSG) &&
				ee.Origin == unix.SO_EE_ORIGIN_TIMESTAMPING &&
				ee.Info == scmTstampSnd
		}
	}
	return ts, haveTS && isSnd
}

// rxTimestamp extracts the receive timestamp from a data message: ts[0] of
// SCM_TIMESTAMPING, or SCM_TIMESTAMPNS when only that is enabled.
func rxTimestamp(oob []byte) (int64, bool) {
	msgs, err := unix.ParseSocketControlMessage(oob)
	if err != nil {
		return 0, false
	}
	for _, m := range msgs {
		if m.Header.Level != unix.SOL_SOCKET {
			continue
		}
		switch m.Header.Type {
		case scmTimestampingNew:
			if t, ok := timestampingSoftware(m.Data); ok {
				return t, true
			}
		case scmTimestampNSNew:
			if t, ok := kernelTimespec(m.Data); ok {
				return t, true
			}
		}
	}
	return 0, false
}

// timestampingSoftware reads ts[0] (the software stamp) of a
// struct scm_timestamping64 (three __kernel_timespec).
func timestampingSoftware(b []byte) (int64, bool) {
	if len(b) < 3*kernelTimespecSize {
		return 0, false
	}
	return kernelTimespec(b[:kernelTimespecSize])
}

// kernelTimespec decodes a struct __kernel_timespec to Unix nanoseconds.
// An all-zero value means "no timestamp".
func kernelTimespec(b []byte) (int64, bool) {
	if len(b) < kernelTimespecSize {
		return 0, false
	}
	sec := int64(binary.NativeEndian.Uint64(b[0:]))
	nsec := int64(binary.NativeEndian.Uint64(b[8:]))
	if sec == 0 && nsec == 0 {
		return 0, false
	}
	return sec*1e9 + nsec, true
}

// zoneIndex resolves an IPv6 zone (interface name or number) to an index.
func zoneIndex(zone string) (uint32, error) {
	if ifi, err := net.InterfaceByName(zone); err == nil {
		return uint32(ifi.Index), nil
	}
	if n, err := strconv.ParseUint(zone, 10, 32); err == nil {
		return uint32(n), nil
	}
	return 0, fmt.Errorf("ntp: unknown IPv6 zone %q", zone)
}
