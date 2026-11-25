package admin

import (
	"fmt"
	"math"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/auth"
	"sixtopia.net/ticktrace/internal/store"
)

// timingParams make one argon2id computation take milliseconds, so that it
// dominates the in-memory request handling and the comparison has power,
// while the test stays fast. Every path under test hashes with them.
var timingParams = auth.Params{Memory: 16 * 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}

func median(d []time.Duration) float64 {
	s := slices.Clone(d)
	slices.Sort(s)
	n := len(s)
	if n%2 == 1 {
		return float64(s[n/2])
	}
	return (float64(s[n/2-1]) + float64(s[n/2])) / 2
}

// robustSigma estimates the standard deviation from the median absolute
// deviation (x1.4826 for a normal distribution), insensitive to the
// occasional GC pause or scheduler hiccup.
func robustSigma(d []time.Duration) float64 {
	m := median(d)
	dev := make([]time.Duration, len(d))
	for i, x := range d {
		dev[i] = time.Duration(math.Abs(float64(x) - m))
	}
	return 1.4826 * median(dev)
}

// indistinguishable decides whether two timing samples have the same
// centre. Their medians may differ by at most the larger of
//   - relTol of the larger median (a fixed ratio bound: 0.8 <= ratio <= 1.25
//     for relTol 0.2), and
//   - 4 standard errors of the difference of medians, estimated from the
//     measured spread (SE of a median ~ 1.2533 sigma / sqrt(n)),
//
// so a noisy CI host widens the bound by what it actually measured instead
// of failing at random, while a missing hash (a difference of a whole
// argon2id computation, many standard errors and far beyond the ratio) is
// always caught; the power check in the test proves that on the host.
func indistinguishable(a, b []time.Duration, relTol float64) (bool, string) {
	ma, mb := median(a), median(b)
	se := 1.2533 * math.Sqrt(math.Pow(robustSigma(a), 2)/float64(len(a))+math.Pow(robustSigma(b), 2)/float64(len(b)))
	diff := math.Abs(ma - mb)
	bound := math.Max(relTol*math.Max(ma, mb), 4*se)
	msg := fmt.Sprintf("median %.3fms vs %.3fms, diff %.3fms, ratio %.3f, 4SE %.3fms, bound %.3fms",
		ma/1e6, mb/1e6, diff/1e6, ma/mb, 4*se/1e6, bound/1e6)
	return diff <= bound, msg
}

// TestLoginEnumerationTiming measures the login endpoint, through the full
// handler with the real Hasher, for an unknown user, a wrong password, a
// locked account, a disabled account and a throttled account, interleaved
// in random order per round so drift and GC hit every path alike, and
// requires every known-account path to be indistinguishable from the
// unknown-user path. A power check runs the same statistic against a path
// that skips hashing on purpose (a password over the byte limit, which
// both the real and the dummy path refuse before hashing): it must be
// flagged, or the test would prove nothing on this host.
func TestLoginEnumerationTiming(t *testing.T) {
	if testing.Short() {
		t.Skip("timing test")
	}
	e := newEnv(t, withParams(timingParams))
	hasher := auth.NewHasher(timingParams, 1)
	add := func(name string, mod func(*store.AdminUser)) int64 {
		phc, err := hasher.Hash(t.Context(), goodPW)
		require.NoError(t, err)
		u := store.AdminUser{Username: name, PHC: phc, CreatedNs: 1}
		if mod != nil {
			mod(&u)
		}
		return e.st.addUser(u)
	}
	known := add("known", nil)
	add("locked", func(u *store.AdminUser) { u.Locked = true; u.FailedCount = 50 })
	add("disabled", func(u *store.AdminUser) { u.Disabled = true })
	add("throttled", func(u *store.AdminUser) { u.FailedCount = 5; u.NextAllowedNs = math.MaxInt64 })

	type path struct {
		name, user, pw string
		c              *client
		d              []time.Duration
	}
	long := strings.Repeat("x", auth.MaxPasswordBytes+1)
	paths := []*path{
		{name: "unknown", user: "nobody", pw: otherPW},
		{name: "wrong-password", user: "known", pw: otherPW},
		{name: "locked", user: "locked", pw: goodPW},
		{name: "disabled", user: "disabled", pw: goodPW},
		{name: "throttled", user: "throttled", pw: goodPW},
		{name: "no-hash (power check)", user: "nobody", pw: long},
	}
	for _, p := range paths {
		p.c = e.client()
		p.c.start()
	}
	time1 := func(p *path) time.Duration {
		// The wrong-password account must not be throttled or locked by
		// the previous rounds; resetting is outside the timed section.
		e.st.mutate(known, func(u *store.AdminUser) { u.FailedCount, u.NextAllowedNs = 0, 0 })
		t0 := time.Now()
		r := p.c.login(p.user, p.pw)
		d := time.Since(t0)
		require.Equal(t, http.StatusUnauthorized, r.code, p.name)
		return d
	}
	for _, p := range paths { // warm-up
		time1(p)
	}
	const rounds = 41
	order := slices.Clone(paths)
	for range rounds {
		rand.Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })
		for _, p := range order {
			p.d = append(p.d, time1(p))
		}
	}
	const relTol = 0.20
	base := paths[0]
	for _, p := range paths[1:5] {
		ok, msg := indistinguishable(base.d, p.d, relTol)
		t.Logf("unknown vs %s: %s", p.name, msg)
		require.True(t, ok, "unknown vs %s: %s", p.name, msg)
	}
	ok, msg := indistinguishable(base.d, paths[5].d, relTol)
	t.Logf("power check, unknown vs %s: %s", paths[5].name, msg)
	require.False(t, ok, "the statistic cannot tell a missing hash on this host: %s", msg)
}

func TestIndistinguishable(t *testing.T) {
	ms := func(v ...float64) []time.Duration {
		out := make([]time.Duration, len(v))
		for i, x := range v {
			out[i] = time.Duration(x * 1e6)
		}
		return out
	}
	ok, _ := indistinguishable(ms(10, 10.2, 9.9, 10.1, 10), ms(10.1, 9.8, 10.3, 10, 10.2), 0.2)
	require.True(t, ok)
	ok, _ = indistinguishable(ms(10, 10.2, 9.9, 10.1, 10), ms(0.1, 0.12, 0.09, 0.1, 0.11), 0.2)
	require.False(t, ok)
	ok, _ = indistinguishable(ms(10, 10.2, 9.9, 10.1, 10), ms(13, 13.2, 12.9, 13.1, 13), 0.2)
	require.False(t, ok, "a 30%% difference with tight spread")
}
