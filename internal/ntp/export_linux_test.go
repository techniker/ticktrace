//go:build linux

package ntp

import (
	"time"

	"golang.org/x/sys/unix"
)

// Test-only seams for the Linux transport.

// RxDegraded reports whether tr labels every T4 as TSUser.
func RxDegraded(tr Transport) bool { return tr.(*kernelTransport).rxDegraded }

// WarmUpRxTimestamps runs the RX timestamping warm-up again.
func WarmUpRxTimestamps() bool { return warmUpRxTimestamps() }

// NewFaultyTransport returns a kernel transport with injected faults:
// refuse lists socket options whose setsockopt fails with ENOPROTOOPT,
// dropTx discards TX timestamps, degraded forces the degraded RX state.
func NewFaultyTransport(refuse []int, dropTx, degraded bool) Transport {
	kt := NewTransport().(*kernelTransport)
	kt.rxDegraded = kt.rxDegraded || degraded
	kt.dropTxTimestamps = dropTx
	kt.setsockopt = func(fd, level, opt, value int) error {
		for _, r := range refuse {
			if level == unix.SOL_SOCKET && opt == r {
				return unix.ENOPROTOOPT
			}
		}
		return unix.SetsockoptInt(fd, level, opt, value)
	}
	return kt
}

// ChooseT4 exposes chooseT4.
func ChooseT4(kernelTS int64, haveKernel bool, beforeRecv, afterRecv time.Time, degraded bool) (int64, TSSource) {
	return chooseT4(kernelTS, haveKernel, beforeRecv, afterRecv, degraded)
}
