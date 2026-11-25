package ntp

import "math"

// RejectReason classifies why a probe sample was discarded.
type RejectReason string

const (
	RejectNone          RejectReason = ""
	RejectBogusOrigin   RejectReason = "bogus_origin"
	RejectMode          RejectReason = "bad_mode"
	RejectStratum       RejectReason = "bad_stratum"
	RejectZeroXmit      RejectReason = "zero_xmit"
	RejectRootDistance  RejectReason = "root_distance"
	RejectNegativeDelay RejectReason = "negative_delay"
	RejectClockStep     RejectReason = "clock_step"
	RejectTimeout       RejectReason = "timeout"
	RejectDNS           RejectReason = "dns"
	RejectNetwork       RejectReason = "network"
	RejectMalformed     RejectReason = "malformed"
)

// Verdict is the outcome of Check. Kiss is set for a kiss-o'-death reply
// (Reason is then RejectNone). Unsync marks a usable packet from a server
// that reports itself unsynchronized.
type Verdict struct {
	Reason RejectReason
	Kiss   string
	Unsync bool
}

const (
	modeServer      = 4
	maxStratum      = 16
	maxRootDistance = int64(16) * nsPerSec
)

// Check applies the RFC 5905 sanity checks that need no timestamp arithmetic.
// Order: origin, mode, kiss, stratum, transmit, root distance.
func Check(p Packet, nonce Time64) Verdict {
	if p.OrigTime != nonce {
		return Verdict{Reason: RejectBogusOrigin}
	}
	if p.Mode != modeServer {
		return Verdict{Reason: RejectMode}
	}
	if p.Stratum == 0 {
		if kiss, ok := kissCode(p.RefID); ok {
			return Verdict{Kiss: kiss}
		}
		return Verdict{Reason: RejectStratum}
	}
	if p.Stratum > maxStratum {
		return Verdict{Reason: RejectStratum}
	}
	if p.XmitTime == 0 {
		return Verdict{Reason: RejectZeroXmit}
	}
	if ShortToNano(p.RootDelay)/2+ShortToNano(p.RootDispersion) >= maxRootDistance {
		return Verdict{Reason: RejectRootDistance}
	}
	return Verdict{Unsync: p.LI == 3 || p.Stratum == maxStratum}
}

// kissCode returns the kiss code in refid if it is printable ASCII, with
// trailing NULs trimmed.
func kissCode(refID [4]byte) (string, bool) {
	n := len(refID)
	for n > 0 && refID[n-1] == 0 {
		n--
	}
	if n == 0 {
		return "", false
	}
	for _, c := range refID[:n] {
		if c < 0x20 || c > 0x7E {
			return "", false
		}
	}
	return string(refID[:n]), true
}

// CheckDelay rejects a negative round-trip delay beyond the server's clock
// precision (2^precision seconds, floored to whole nanoseconds).
func CheckDelay(delayNs int64, precision int8) RejectReason {
	if delayNs < -precisionTolerance(precision) {
		return RejectNegativeDelay
	}
	return RejectNone
}

// precisionTolerance returns 2^precision seconds in ns using integer math,
// saturating at math.MaxInt64.
func precisionTolerance(precision int8) int64 {
	switch {
	case precision < 0:
		if -int(precision) >= 63 {
			return 0
		}
		return nsPerSec >> uint(-int(precision))
	case precision >= 34: // nsPerSec<<34 overflows int64
		return math.MaxInt64
	default:
		return nsPerSec << uint(precision)
	}
}
