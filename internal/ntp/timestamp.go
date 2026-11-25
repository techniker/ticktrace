// Package ntp implements the NTP wire format and on-wire calculations.
package ntp

import "math/bits"

// ntpUnixOffset is the number of seconds between the NTP epoch (1900-01-01)
// and the Unix epoch (1970-01-01).
const ntpUnixOffset = 2208988800

const (
	nsPerSec = 1_000_000_000
	eraSecs  = int64(1) << 32 // one NTP era in seconds (RFC 5905 §6)
)

// Time64 is the NTP 64-bit timestamp format: 32 bits of seconds since
// 1900-01-01 and 32 bits of binary fraction (RFC 5905 §6).
type Time64 uint64

// FromUnixNano converts Unix nanoseconds to a Time64, rounding the fraction
// to the nearest 2^-32 s. The era is implicit: seconds wrap modulo 2^32.
func FromUnixNano(ns int64) Time64 {
	secs := floorDiv(ns, nsPerSec)
	rem := uint64(ns - secs*nsPerSec) // [0, 1e9)
	// rem < 2^30, so rem<<32 cannot overflow uint64.
	frac := ((rem << 32) + nsPerSec/2) / nsPerSec
	// frac may equal 2^32 after rounding; the addition carries into seconds.
	return Time64(uint64(secs+ntpUnixOffset)<<32 + frac)
}

// ToUnixNano converts t to Unix nanoseconds, rounding the fraction to the
// nearest nanosecond. Since a Time64 carries no era, the era is chosen so
// that the result lies closest to pivotNs.
func ToUnixNano(t Time64, pivotNs int64) int64 {
	secs32 := int64(t >> 32)
	frac := uint64(t & 0xffffffff)
	fracNs := int64(mulRoundShift32(frac, nsPerSec))

	base := secs32 - ntpUnixOffset // Unix seconds in era 0
	k0 := floorDiv(floorDiv(pivotNs, nsPerSec)-base, eraSecs)

	var best int64
	bestDist := int64(-1)
	for k := k0 - 1; k <= k0+1; k++ {
		cand := (base+k*eraSecs)*nsPerSec + fracNs
		d := cand - pivotNs
		if d < 0 {
			d = -d
		}
		if bestDist < 0 || d < bestDist {
			best, bestDist = cand, d
		}
	}
	return best
}

// ShortToNano converts the NTP short format (16.16 fixed point seconds, used
// for root delay and root dispersion) to nanoseconds, rounding to nearest.
func ShortToNano(s uint32) int64 {
	return int64((uint64(s)*nsPerSec + 1<<15) >> 16)
}

// mulRoundShift32 returns round(a*b / 2^32) using a 128-bit product.
func mulRoundShift32(a, b uint64) uint64 {
	hi, lo := bits.Mul64(a, b)
	lo, carry := bits.Add64(lo, 1<<31, 0)
	hi += carry
	return hi<<32 | lo>>32
}

// floorDiv divides rounding toward negative infinity (b > 0).
func floorDiv(a, b int64) int64 {
	q := a / b
	if a%b < 0 {
		q--
	}
	return q
}
