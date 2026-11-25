package ntp

import (
	"context"
	"errors"
	"net/netip"
	"time"
)

// TSSource says where a client timestamp came from.
type TSSource uint8

const (
	// TSUser is a userspace clock read taken next to the send/receive call.
	TSUser TSSource = iota
	// TSKernel is a kernel software timestamp taken in the network stack.
	TSKernel
)

func (s TSSource) String() string {
	switch s {
	case TSUser:
		return "user"
	case TSKernel:
		return "kernel"
	}
	return "unknown"
}

// Result is the outcome of one request/response exchange.
type Result struct {
	// Resp is the raw response datagram.
	Resp []byte
	// T1 is the client transmit time and T4 the client receive time, both
	// CLOCK_REALTIME in Unix nanoseconds.
	T1, T4 int64
	// MonoElapsed is the CLOCK_MONOTONIC time between just before send and
	// just after receive. It is immune to wall-clock steps.
	MonoElapsed time.Duration
	// WallElapsed is the CLOCK_REALTIME difference over the same two clock
	// reads as MonoElapsed. WallElapsed - MonoElapsed is the wall-clock
	// step during the exchange; scheduling latency cancels out.
	WallElapsed time.Duration
	// TxSrc and RxSrc say where T1 and T4 came from.
	TxSrc, RxSrc TSSource
}

// Transport sends one NTP request and waits for the reply.
type Transport interface {
	// Exchange sends req to addr and returns the first reply from addr. It
	// returns an error wrapping ErrTimeout if none arrives within timeout,
	// or ctx.Err() if ctx ends first.
	Exchange(ctx context.Context, addr netip.AddrPort, req [PacketSize]byte, timeout time.Duration) (Result, error)
}

// ErrTimeout is returned (wrapped) when no reply arrives in time.
var ErrTimeout = errors.New("ntp: timeout")

// maxDatagram is the receive buffer size; it covers the header plus
// extension fields and MACs.
const maxDatagram = 2048
