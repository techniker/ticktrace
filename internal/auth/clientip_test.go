package auth

import (
	"crypto/tls"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/require"
)

func trust(t *testing.T, cidrs ...string) *ProxyTrust {
	t.Helper()
	var ps []netip.Prefix
	for _, c := range cidrs {
		ps = append(ps, netip.MustParsePrefix(c))
	}
	return NewProxyTrust(ps)
}

func TestClientIP(t *testing.T) {
	tr := trust(t, "10.0.0.0/8", "fd00::/8")
	cases := []struct {
		name string
		peer string
		xff  []string
		want string
	}{
		{"untrusted peer ignores XFF", "203.0.113.9:4000", []string{"198.51.100.1"}, "203.0.113.9"},
		{"trusted peer, no XFF", "10.0.0.2:4000", nil, "10.0.0.2"},
		{"trusted peer, one hop", "10.0.0.2:4000", []string{"198.51.100.1"}, "198.51.100.1"},
		{"spoofed left entries are ignored", "10.0.0.2:4000", []string{"1.2.3.4, 198.51.100.1"}, "198.51.100.1"},
		{"skip trusted entries from the right", "10.0.0.2:4000", []string{"1.2.3.4, 198.51.100.1, 10.1.1.1, 10.2.2.2"}, "198.51.100.1"},
		{"several header lines form one list", "10.0.0.2:4000", []string{"1.2.3.4, 198.51.100.7", "10.1.1.1"}, "198.51.100.7"},
		{"unparsable entry stops the walk at the last trusted hop", "10.0.0.2:4000", []string{"198.51.100.1, garbage, 10.1.1.1"}, "10.1.1.1"},
		{"unparsable rightmost entry falls back to the peer", "10.0.0.2:4000", []string{"198.51.100.1, unknown"}, "10.0.0.2"},
		{"empty entry stops the walk", "10.0.0.2:4000", []string{"198.51.100.1, , 10.1.1.1"}, "10.1.1.1"},
		{"all entries trusted: the leftmost reached", "10.0.0.2:4000", []string{"10.3.3.3, 10.1.1.1"}, "10.3.3.3"},
		{"IPv6 unbracketed", "[fd00::1]:4000", []string{"2001:db8::5"}, "2001:db8::5"},
		{"IPv6 bracketed with port", "[fd00::1]:4000", []string{"[2001:db8::6]:1234"}, "2001:db8::6"},
		{"IPv4 with port", "10.0.0.2:4000", []string{"198.51.100.2:5555"}, "198.51.100.2"},
		{"IPv4-mapped peer is unmapped", "[::ffff:10.0.0.2]:4000", []string{"198.51.100.3"}, "198.51.100.3"},
		{"IPv4-mapped entry is unmapped", "10.0.0.2:4000", []string{"::ffff:198.51.100.4"}, "198.51.100.4"},
		{"zone is dropped", "10.0.0.2:4000", []string{"fe80::1%eth0"}, "fe80::1"},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.peer
		for _, v := range c.xff {
			r.Header.Add("X-Forwarded-For", v)
		}
		require.Equal(t, netip.MustParseAddr(c.want), tr.ClientIP(r), c.name)
	}
}

func TestClientIPNoTrustedProxies(t *testing.T) {
	tr := NewProxyTrust(nil)
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "127.0.0.1:1"
	r.Header.Set("X-Forwarded-For", "198.51.100.1")
	r.Header.Set("X-Forwarded-Proto", "https")
	require.Equal(t, netip.MustParseAddr("127.0.0.1"), tr.ClientIP(r))
	require.False(t, tr.IsHTTPS(r))
	var nilTrust *ProxyTrust
	require.Equal(t, netip.MustParseAddr("127.0.0.1"), nilTrust.ClientIP(r))

	// An unparsable peer address yields the zero Addr.
	r.RemoteAddr = "pipe"
	require.False(t, tr.ClientIP(r).IsValid())
}

func TestClientIPLongChainBounded(t *testing.T) {
	tr := trust(t, "10.0.0.0/8")
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "10.0.0.2:1"
	chain := "198.51.100.1"
	for range 200 {
		chain += ", 10.9.9.9"
	}
	r.Header.Set("X-Forwarded-For", chain)
	// The walk stops after a bounded number of hops at the last trusted one.
	require.Equal(t, netip.MustParseAddr("10.9.9.9"), tr.ClientIP(r))
}

func TestForwardedProtoAndHost(t *testing.T) {
	tr := trust(t, "10.0.0.0/8")
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "10.0.0.2:1"
	require.False(t, tr.IsHTTPS(r))
	require.Equal(t, "example.com", tr.Host(r)) // httptest default Host

	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set("X-Forwarded-Host", "clock.example.org")
	require.True(t, tr.IsHTTPS(r))
	require.Equal(t, "clock.example.org", tr.Host(r))

	// The rightmost value counts: it is the one the trusted peer wrote.
	r.Header.Set("X-Forwarded-Proto", "https, http")
	require.False(t, tr.IsHTTPS(r))
	r.Header.Set("X-Forwarded-Proto", "http, https")
	require.True(t, tr.IsHTTPS(r))
	r.Header.Set("X-Forwarded-Proto", "HTTPS")
	require.True(t, tr.IsHTTPS(r))
	r.Header.Set("X-Forwarded-Proto", "httpsx")
	require.False(t, tr.IsHTTPS(r))

	// Well-formed hosts are honoured, malformed ones ignored.
	for h, ok := range map[string]bool{
		"clock.example.org:8443": true,
		"[2001:db8::1]:443":      true,
		"[2001:db8::1]":          true,
		"192.0.2.1":              true,
		"192.0.2.1:80":           true,
		"evil.example/path":      false,
		"user@evil.example":      false,
		"evil.example:99999":     false,
		"evil.example:":          false,
		"evil.example:x":         false,
		"2001:db8::1":            false, // IPv6 must be bracketed
		"[evil.example]":         false,
		"-bad.example":           false,
		"a..b":                   false,
		"":                       false,
	} {
		r.Header.Set("X-Forwarded-Host", h)
		if ok {
			require.Equal(t, h, tr.Host(r), h)
		} else {
			require.Equal(t, "example.com", tr.Host(r), h)
		}
	}

	// From an untrusted peer both headers are ignored.
	r.RemoteAddr = "203.0.113.1:1"
	r.Header.Set("X-Forwarded-Proto", "https")
	r.Header.Set("X-Forwarded-Host", "clock.example.org")
	require.False(t, tr.IsHTTPS(r))
	require.Equal(t, "example.com", tr.Host(r))

	// Direct TLS is HTTPS whatever the headers say.
	r.TLS = &tls.ConnectionState{}
	require.True(t, tr.IsHTTPS(r))
}
