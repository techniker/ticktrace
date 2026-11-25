//go:build linux

package hostclock

import (
	"fmt"
	"time"

	"golang.org/x/sys/unix"
)

// Read queries the kernel clock state with a read-only adjtimex call.
func Read() (Reading, error) {
	var tx unix.Timex // Modes == 0: read-only, needs no CAP_SYS_TIME
	state, err := unix.Adjtimex(&tx)
	atNs := time.Now().UnixNano()
	if err != nil {
		return Reading{}, fmt.Errorf("hostclock: adjtimex: %w", err)
	}
	r := decode(tx, atNs)
	if state == unix.TIME_ERROR {
		r.Synced = false
	}
	return r, nil
}

func decode(tx unix.Timex, atNs int64) Reading {
	offset := int64(tx.Offset)
	if int64(tx.Status)&unix.STA_NANO == 0 {
		offset *= 1000 // microseconds -> nanoseconds
	}
	return Reading{
		AtNs:       atNs,
		Status:     int32(tx.Status),
		Synced:     int64(tx.Status)&unix.STA_UNSYNC == 0,
		MaxErrorUs: int64(tx.Maxerror),
		EstErrorUs: int64(tx.Esterror),
		OffsetNs:   offset,
		FreqPPB:    float64(tx.Freq) * 1000 / 65536, // ppm with 16-bit binary fraction
		TAI:        int32(tx.Tai),
	}
}
