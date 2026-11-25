package collector

import (
	"context"
	"net/netip"
	"sync"
	"time"

	"sixtopia.net/ticktrace/internal/ntp"
)

// tokenBucket admits at most rate events per second on average, with
// bursts of up to rate events. It runs on the real clock: it limits real
// packets.
type tokenBucket struct {
	mu     sync.Mutex
	rate   float64 // tokens per second, also the bucket size
	tokens float64
	last   time.Time
	now    func() time.Time
}

func newTokenBucket(perSecond int) *tokenBucket {
	return &tokenBucket{rate: float64(perSecond), tokens: float64(perSecond), now: time.Now}
}

// wait takes one token, sleeping until one is available or ctx ends.
// Waiters are served in reservation order: a token is reserved at once
// (the balance may go negative) and the caller sleeps until it is earned.
func (b *tokenBucket) wait(ctx context.Context) error {
	b.mu.Lock()
	now := b.now()
	if !b.last.IsZero() {
		b.tokens = min(b.rate, b.tokens+now.Sub(b.last).Seconds()*b.rate)
	}
	b.last = now
	b.tokens--
	var d time.Duration
	if b.tokens < 0 {
		d = time.Duration(-b.tokens / b.rate * float64(time.Second))
	}
	b.mu.Unlock()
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

// limitedTransport applies the global probe cap (Deps.MaxProbesPerSecond)
// to every NTP request.
type limitedTransport struct {
	ntp.Transport
	lim *tokenBucket
}

func (l *limitedTransport) Exchange(ctx context.Context, addr netip.AddrPort, req [ntp.PacketSize]byte, timeout time.Duration) (ntp.Result, error) {
	if err := l.lim.wait(ctx); err != nil {
		return ntp.Result{}, err
	}
	return l.Transport.Exchange(ctx, addr, req, timeout)
}
