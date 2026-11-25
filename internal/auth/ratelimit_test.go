package auth

import (
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRateLimiterBucket(t *testing.T) {
	l := NewRateLimiter(RateLimit{Burst: 3, Every: 10 * time.Second, MaxClients: 100})
	a := netip.MustParseAddr("192.0.2.1")
	b := netip.MustParseAddr("192.0.2.2")
	t0 := time.Unix(1000, 0)
	for i := range 3 {
		ok, first, _ := l.Allow(a, t0)
		require.True(t, ok, "attempt %d", i)
		require.False(t, first)
	}
	ok, first, retry := l.Allow(a, t0)
	require.False(t, ok)
	require.True(t, first, "the first denial of an episode is reported")
	require.Equal(t, 10*time.Second, retry)
	ok, first, _ = l.Allow(a, t0.Add(time.Second))
	require.False(t, ok)
	require.False(t, first, "later denials of the same episode are not")
	// Another client is unaffected.
	ok, _, _ = l.Allow(b, t0)
	require.True(t, ok)
	// One token refills per interval.
	ok, _, _ = l.Allow(a, t0.Add(10*time.Second))
	require.True(t, ok)
	ok, first, _ = l.Allow(a, t0.Add(10*time.Second))
	require.False(t, ok)
	require.True(t, first, "a new episode after a refill")
	// A long pause refills at most to the burst.
	for i := range 3 {
		ok, _, _ := l.Allow(a, t0.Add(time.Hour))
		require.True(t, ok, "attempt %d", i)
	}
	ok, _, _ = l.Allow(a, t0.Add(time.Hour))
	require.False(t, ok)
}

// IPv6 clients share a bucket per /64, so rotating addresses inside one
// allocation does not multiply the budget. IPv4-mapped addresses count as
// their IPv4 address.
func TestRateLimiterKeys(t *testing.T) {
	l := NewRateLimiter(RateLimit{Burst: 1, Every: time.Minute, MaxClients: 100})
	t0 := time.Unix(0, 0)
	ok, _, _ := l.Allow(netip.MustParseAddr("2001:db8:1:2::1"), t0)
	require.True(t, ok)
	ok, _, _ = l.Allow(netip.MustParseAddr("2001:db8:1:2:ffff::9"), t0)
	require.False(t, ok)
	ok, _, _ = l.Allow(netip.MustParseAddr("2001:db8:1:3::1"), t0)
	require.True(t, ok)
	ok, _, _ = l.Allow(netip.MustParseAddr("198.51.100.7"), t0)
	require.True(t, ok)
	ok, _, _ = l.Allow(netip.MustParseAddr("::ffff:198.51.100.7"), t0)
	require.False(t, ok)
}

// The table is bounded: beyond MaxClients idle entries are dropped first.
func TestRateLimiterBounded(t *testing.T) {
	l := NewRateLimiter(RateLimit{Burst: 2, Every: time.Second, MaxClients: 10})
	t0 := time.Unix(0, 0)
	for i := range 50 {
		a := netip.AddrFrom4([4]byte{10, 0, byte(i >> 8), byte(i)})
		l.Allow(a, t0.Add(time.Duration(i)*time.Second))
	}
	require.LessOrEqual(t, l.Len(), 10)
}

func TestValidateUsername(t *testing.T) {
	for _, ok := range []string{"admin", "Alice.B", "ops-team_1", "a@b.example", "x"} {
		require.NoError(t, ValidateUsername(ok), ok)
	}
	long := make([]byte, 65)
	for i := range long {
		long[i] = 'a'
	}
	for _, bad := range []string{"", "with space", "colon:name", "tab\t", "ümlaut", "semi;colon", string(long), "a/b"} {
		require.Error(t, ValidateUsername(bad), bad)
	}
}

// When the table is full the least recently seen client is evicted, not an
// active one.
func TestRateLimiterEvictsOldest(t *testing.T) {
	l := NewRateLimiter(RateLimit{Burst: 1, Every: time.Hour, MaxClients: 3})
	t0 := time.Unix(0, 0)
	a, b, c, d := netip.MustParseAddr("10.0.0.1"), netip.MustParseAddr("10.0.0.2"), netip.MustParseAddr("10.0.0.3"), netip.MustParseAddr("10.0.0.4")
	l.Allow(a, t0)
	l.Allow(b, t0.Add(time.Second))
	l.Allow(c, t0.Add(2*time.Second))
	l.Allow(a, t0.Add(3*time.Second)) // a is active again (denied, but seen)
	l.Allow(d, t0.Add(4*time.Second)) // evicts b, the least recently seen
	require.Equal(t, 3, l.Len())
	ok, _, _ := l.Allow(a, t0.Add(5*time.Second))
	require.False(t, ok, "a kept its empty bucket")
	ok, _, _ = l.Allow(c, t0.Add(5*time.Second))
	require.False(t, ok, "c kept its empty bucket")
	ok, _, _ = l.Allow(b, t0.Add(5*time.Second))
	require.True(t, ok, "b was evicted and starts afresh")
}
