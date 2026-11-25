package ntp

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net/netip"
	"time"
)

// clockStepTolerance is the largest accepted disagreement between the
// wall-clock and monotonic spans of one bracket of clock reads around an
// exchange (Result.WallElapsed - Result.MonoElapsed).
const clockStepTolerance = int64(time.Millisecond)

// BurstConfig controls a burst of requests to one server.
type BurstConfig struct {
	// Count is the number of requests in the burst.
	Count int
	// Spacing is the start-to-start interval between requests.
	Spacing time.Duration
	// Timeout is the per-request reply timeout.
	Timeout time.Duration
	// Nonce returns a fresh non-zero request nonce.
	Nonce func() Time64
	// Sleep waits for d or until ctx ends, returning ctx's error then.
	Sleep func(ctx context.Context, d time.Duration) error
	// Now returns the wall clock; it stamps requests that fail without a
	// transport timestamp. Nil means time.Now.
	Now func() time.Time
}

// DefaultBurstConfig returns 4 requests, 2 s apart, 1500 ms timeout,
// crypto/rand nonces and a real sleep.
func DefaultBurstConfig() BurstConfig {
	return BurstConfig{
		Count:   4,
		Spacing: 2 * time.Second,
		Timeout: 1500 * time.Millisecond,
		Nonce:   randomNonce,
		Sleep:   realSleep,
		Now:     time.Now,
	}
}

// randomNonce draws 8 bytes from crypto/rand, re-drawing if zero.
func randomNonce() Time64 {
	var b [8]byte
	for {
		if _, err := rand.Read(b[:]); err != nil {
			panic("ntp: crypto/rand failed: " + err.Error())
		}
		if n := binary.BigEndian.Uint64(b[:]); n != 0 {
			return Time64(n)
		}
	}
}

func realSleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// RequestRecord is the outcome of one request. Times are Unix nanoseconds.
// Records with a Reject reason carry only the fields known at that point.
type RequestRecord struct {
	T1, T2, T3, T4    int64
	OffsetNs, DelayNs int64
	LI, Stratum       uint8
	Poll, Precision   int8
	RootDelayNs       int64
	RootDispNs        int64
	RefID             [4]byte
	Kiss              string
	Unsync            bool
	Reject            RejectReason
	TxSrc, RxSrc      TSSource
	// HasHeader is set when a reply was decoded, so LI, Stratum, Poll,
	// Precision, RootDelayNs, RootDispNs, RefID and Unsync are the
	// server's values. HasTimes is set when T2, T3, OffsetNs and DelayNs
	// were computed. Fields not covered are absent, not measured zeros.
	HasHeader, HasTimes bool
}

// UncertaintyNs returns the half-width of the offset uncertainty from path
// asymmetry: ceil(max(δ, tol)/2), where tol is the server's clock precision
// (RFC 5905 floors the delay at precision). DelayNs itself is left raw.
func (r RequestRecord) UncertaintyNs() int64 {
	d := max(r.DelayNs, precisionTolerance(r.Precision))
	if d <= 0 {
		return 0
	}
	return (d + 1) / 2
}

// CycleResult is the outcome of one burst.
type CycleResult struct {
	Addr     netip.AddrPort
	Requests []RequestRecord
	// Best indexes Requests, or is -1 when no sample is usable.
	Best int
	// Kiss is the kiss code that ended the burst, if any.
	Kiss string
	// SlotNs is the scheduled grid time of the cycle (Unix ns; 0 when not
	// set). The store stamps a cycle without requests (a DNS failure) with
	// it, so several such cycles of one epoch stay distinct.
	SlotNs int64
}

// Burst sends cfg.Count requests to addr and selects the minimum-delay
// valid sample. It stops early on a kiss-o'-death or when ctx ends,
// returning what was collected.
func Burst(ctx context.Context, tr Transport, addr netip.AddrPort, cfg BurstConfig) CycleResult {
	out := CycleResult{Addr: addr, Best: -1}
	var prevStart time.Time
	for i := 0; i < cfg.Count; i++ {
		if i > 0 {
			if wait := cfg.Spacing - time.Since(prevStart); wait > 0 {
				if err := cfg.Sleep(ctx, wait); err != nil {
					break
				}
			}
		}
		if ctx.Err() != nil {
			break
		}
		prevStart = time.Now()
		nonce := cfg.Nonce()
		attempt := time.Now().UnixNano()
		if cfg.Now != nil {
			attempt = cfg.Now().UnixNano()
		}
		res, err := tr.Exchange(ctx, addr, EncodeRequest(nonce), cfg.Timeout)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			reason := RejectNetwork
			if errors.Is(err, ErrTimeout) {
				reason = RejectTimeout
			}
			out.Requests = append(out.Requests, RequestRecord{T1: attempt, TxSrc: TSUser, Reject: reason})
			continue
		}
		rec := evaluate(res, nonce, attempt)
		out.Requests = append(out.Requests, rec)
		if rec.Kiss != "" {
			out.Kiss = rec.Kiss
			break
		}
	}
	out.Best = selectBest(out.Requests)
	return out
}

// evaluate turns one transport result into a RequestRecord.
func evaluate(res Result, nonce Time64, attempt int64) RequestRecord {
	rec := RequestRecord{T1: res.T1, T4: res.T4, TxSrc: res.TxSrc, RxSrc: res.RxSrc}
	if rec.T1 == 0 {
		rec.T1, rec.TxSrc = attempt, TSUser
	}
	p, err := Decode(res.Resp)
	if err != nil {
		rec.Reject = RejectMalformed
		return rec
	}
	rec.HasHeader = true
	rec.LI, rec.Stratum = p.LI, p.Stratum
	rec.Poll, rec.Precision = p.Poll, p.Precision
	rec.RootDelayNs = ShortToNano(p.RootDelay)
	rec.RootDispNs = ShortToNano(p.RootDispersion)
	rec.RefID = p.RefID

	v := Check(p, nonce)
	rec.Kiss, rec.Unsync = v.Kiss, v.Unsync
	if v.Reason != RejectNone || v.Kiss != "" {
		rec.Reject = v.Reason
		return rec
	}

	rec.T2 = ToUnixNano(p.RecvTime, res.T1)
	rec.T3 = ToUnixNano(p.XmitTime, res.T1)
	ex := Exchange{T1: res.T1, T2: rec.T2, T3: rec.T3, T4: res.T4}
	rec.OffsetNs, rec.DelayNs = ex.Offset(), ex.Delay()
	rec.HasTimes = true
	// The step is measured over one bracket of clock reads (wall minus
	// monotonic), so scheduling latency between the kernel stamps and the
	// userspace reads cancels out. It is checked before the delay, so a
	// backward step that makes delta negative is labelled clock_step.
	if step := int64(res.WallElapsed - res.MonoElapsed); step > clockStepTolerance || step < -clockStepTolerance {
		rec.Reject = RejectClockStep
		return rec
	}
	if r := CheckDelay(rec.DelayNs, p.Precision); r != RejectNone {
		rec.Reject = r
	}
	return rec
}

// selectBest picks the valid synchronized sample with minimum delay, else
// the valid unsynchronized one, else -1. Ties go to the earliest index.
func selectBest(reqs []RequestRecord) int {
	best, bestUnsync := -1, -1
	for i, r := range reqs {
		if r.Reject != RejectNone || r.Kiss != "" {
			continue
		}
		if r.Unsync {
			if bestUnsync < 0 || r.DelayNs < reqs[bestUnsync].DelayNs {
				bestUnsync = i
			}
		} else if best < 0 || r.DelayNs < reqs[best].DelayNs {
			best = i
		}
	}
	if best >= 0 {
		return best
	}
	return bestUnsync
}
