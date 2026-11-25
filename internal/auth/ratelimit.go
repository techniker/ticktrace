package auth

import (
	"container/list"
	"errors"
	"net/netip"
	"sync"
	"time"
	"unicode/utf8"
)

// RateLimit configures a per-client token bucket: a client may make Burst
// requests at once and regains one every Every. MaxClients bounds the
// table of tracked clients.
type RateLimit struct {
	Burst      int
	Every      time.Duration
	MaxClients int
}

// Per-client defaults (the secondary control behind the per-account
// throttle; no authority prescribes values):
//
//   - AuthRateLimit covers every request that checks a credential (login,
//     TOTP step, recovery code, password change, TOTP enrol and disable):
//     10 at once, then one every 6 s (10 per minute sustained). One admin
//     mistyping is far below it; a single source guessing is held to about
//     14 400 attempts a day across all accounts, while the per-account
//     throttle holds any one account to about 100 a day.
//   - SessionRateLimit covers the creation of login pre-sessions (GET
//     /api/admin/csrf): 30 at once, then one every 2 s, so a client cannot
//     fill the session table (pre-sessions also expire after 5 minutes and
//     are swept).
//
// Behind a reverse proxy without TICKTRACE_TRUSTED_PROXIES every client
// shares the proxy's address and therefore one bucket.
var (
	AuthRateLimit    = RateLimit{Burst: 10, Every: 6 * time.Second, MaxClients: 10000}
	SessionRateLimit = RateLimit{Burst: 30, Every: 2 * time.Second, MaxClients: 10000}
)

type bucket struct {
	key    netip.Prefix
	tokens float64
	last   time.Time
	denied bool // the current empty episode was already reported
}

// RateLimiter is a set of per-client token buckets. IPv6 clients are keyed
// by their /64 (one customer allocation), IPv4 clients by address; an
// invalid address shares one bucket. The table holds at most MaxClients
// buckets in least-recently-seen order: a new client evicts the client
// seen longest ago, in constant time. It is safe for concurrent use.
type RateLimiter struct {
	cfg RateLimit
	mu  sync.Mutex
	m   map[netip.Prefix]*list.Element // of *bucket
	lru *list.List                     // front: most recently seen
}

// NewRateLimiter returns a limiter; non-positive fields take the
// AuthRateLimit values.
func NewRateLimiter(cfg RateLimit) *RateLimiter {
	if cfg.Burst < 1 {
		cfg.Burst = AuthRateLimit.Burst
	}
	if cfg.Every <= 0 {
		cfg.Every = AuthRateLimit.Every
	}
	if cfg.MaxClients < 1 {
		cfg.MaxClients = AuthRateLimit.MaxClients
	}
	return &RateLimiter{cfg: cfg, m: map[netip.Prefix]*list.Element{}, lru: list.New()}
}

func clientKey(a netip.Addr) netip.Prefix {
	a = a.WithZone("").Unmap()
	switch {
	case a.Is4():
		return netip.PrefixFrom(a, 32)
	case a.Is6():
		p, _ := a.Prefix(64)
		return p
	}
	return netip.Prefix{}
}

func (l *RateLimiter) refill(b *bucket, now time.Time) {
	if now.After(b.last) {
		b.tokens += float64(now.Sub(b.last)) / float64(l.cfg.Every)
		b.last = now
	}
	if burst := float64(l.cfg.Burst); b.tokens > burst {
		b.tokens = burst
	}
}

// Allow takes a token for client a at now. It reports whether the request
// may proceed; when it may not, first is true for the first denial since
// the client last had a token (so callers can audit an episode once), and
// retry is the time until the next token.
func (l *RateLimiter) Allow(a netip.Addr, now time.Time) (ok, first bool, retry time.Duration) {
	k := clientKey(a)
	l.mu.Lock()
	defer l.mu.Unlock()
	var b *bucket
	if e, found := l.m[k]; found {
		l.lru.MoveToFront(e)
		b = e.Value.(*bucket)
	} else {
		for l.lru.Len() >= l.cfg.MaxClients {
			old := l.lru.Back()
			l.lru.Remove(old)
			delete(l.m, old.Value.(*bucket).key)
		}
		b = &bucket{key: k, tokens: float64(l.cfg.Burst), last: now}
		l.m[k] = l.lru.PushFront(b)
	}
	l.refill(b, now)
	if b.tokens >= 1 {
		b.tokens--
		b.denied = false
		return true, false, 0
	}
	first = !b.denied
	b.denied = true
	retry = time.Duration((1 - b.tokens) * float64(l.cfg.Every))
	return false, first, retry
}

// Len returns the number of tracked clients.
func (l *RateLimiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.lru.Len()
}

// MaxUsernameLen bounds account names.
const MaxUsernameLen = 64

// ErrBadUsername rejects an account name; it does not echo the input.
var ErrBadUsername = errors.New("auth: a username is 1 to 64 characters: ASCII letters, digits, '.', '_', '-' and '@'")

// ValidateUsername accepts 1 to 64 ASCII letters, digits, '.', '_', '-'
// and '@'. The narrow set keeps names safe in logs, the audit trail and the
// otpauth URI label (which forbids ':').
func ValidateUsername(s string) error {
	if s == "" || len(s) > MaxUsernameLen || !utf8.ValidString(s) {
		return ErrBadUsername
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == '-', c == '@':
		default:
			return ErrBadUsername
		}
	}
	return nil
}
