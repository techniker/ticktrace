// Package hostclock reads the kernel's view of the host clock discipline
// (adjtimex) so measurements can be judged against the clock's own state.
package hostclock

import "errors"

// ErrUnsupported is returned by Read on platforms without adjtimex.
var ErrUnsupported = errors.New("hostclock: unsupported platform")

// Reading is a snapshot of the kernel clock discipline state.
type Reading struct {
	AtNs       int64 // wall-clock time of the reading, Unix ns
	Status     int32 // raw kernel STA_* status bits
	Synced     bool  // kernel considers the clock synchronized
	MaxErrorUs int64 // maximum error estimate, microseconds
	EstErrorUs int64 // estimated error, microseconds
	OffsetNs   int64 // current offset estimate, nanoseconds
	FreqPPB    float64
	TAI        int32 // TAI-UTC offset in seconds
}
