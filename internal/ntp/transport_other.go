//go:build !linux

package ntp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"time"
)

// NewTransport returns a transport with userspace timestamps. Kernel
// timestamping is only implemented on Linux; this build is for development.
func NewTransport() Transport { return userTransport{} }

type userTransport struct{}

func (userTransport) Exchange(ctx context.Context, addr netip.AddrPort, req [PacketSize]byte, timeout time.Duration) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	conn, err := net.DialUDP("udp", nil, net.UDPAddrFromAddrPort(addr))
	if err != nil {
		return Result{}, fmt.Errorf("ntp: dial: %w", err)
	}
	defer conn.Close()

	stop := context.AfterFunc(ctx, func() { _ = conn.SetReadDeadline(time.Unix(1, 0)) })
	defer stop()

	buf := make([]byte, maxDatagram)
	start := time.Now() // wall (CLOCK_REALTIME) and monotonic readings
	if err := conn.SetReadDeadline(start.Add(timeout)); err != nil {
		return Result{}, fmt.Errorf("ntp: set deadline: %w", err)
	}
	if _, err := conn.Write(req[:]); err != nil {
		return Result{}, fmt.Errorf("ntp: send: %w", err)
	}
	for {
		n, from, err := conn.ReadFromUDPAddrPort(buf)
		end := time.Now()
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return Result{}, ctxErr
			}
			if errors.Is(err, os.ErrDeadlineExceeded) {
				return Result{}, fmt.Errorf("%w after %v", ErrTimeout, timeout)
			}
			return Result{}, fmt.Errorf("ntp: recv: %w", err)
		}
		if from.Addr().Unmap() != addr.Addr().Unmap() || from.Port() != addr.Port() {
			continue
		}
		return Result{
			Resp:        append([]byte(nil), buf[:n]...),
			T1:          start.UnixNano(),
			T4:          end.UnixNano(),
			MonoElapsed: end.Sub(start),
			WallElapsed: time.Duration(end.UnixNano() - start.UnixNano()),
			TxSrc:       TSUser,
			RxSrc:       TSUser,
		}, nil
	}
}
