package auth

import (
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
)

// maxForwardedHops bounds the X-Forwarded-For walk; a longer chain of
// trusted hops is not a real deployment.
const maxForwardedHops = 32

// ProxyTrust derives the client address and the request's scheme and host
// from the TCP peer and, only when the peer is a trusted proxy
// (TICKTRACE_TRUSTED_PROXIES), from its X-Forwarded-* headers.
//
// The trust model (RFC 7239 §8.1, MDN X-Forwarded-For): every entry left of
// the last one a trusted proxy wrote may be forged by the client. So the
// X-Forwarded-For list (all header lines joined) is walked from the right,
// skipping entries inside the trusted ranges; the first untrusted entry is
// the client. An unparsable or empty entry stops the walk: the result is
// the last address reached, i.e. the nearest trusted hop (the peer itself
// when the bad entry is the rightmost). The trusted proxies must overwrite
// or append to these headers, and the application port must not be
// reachable except through them.
//
// A nil *ProxyTrust trusts no proxy.
type ProxyTrust struct {
	nets []netip.Prefix
}

// NewProxyTrust returns a ProxyTrust for the given trusted proxy ranges.
func NewProxyTrust(trusted []netip.Prefix) *ProxyTrust {
	ps := make([]netip.Prefix, 0, len(trusted))
	for _, p := range trusted {
		ps = append(ps, p.Masked())
	}
	return &ProxyTrust{nets: ps}
}

func (t *ProxyTrust) trusted(a netip.Addr) bool {
	if t == nil || !a.IsValid() {
		return false
	}
	for _, p := range t.nets {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// normalize drops a zone and unmaps IPv4-mapped IPv6 addresses.
func normalize(a netip.Addr) netip.Addr { return a.WithZone("").Unmap() }

// peer is the TCP peer of r, or the zero Addr if RemoteAddr is unparsable.
func peer(r *http.Request) netip.Addr {
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		if a, err := netip.ParseAddr(r.RemoteAddr); err == nil {
			return normalize(a)
		}
		return netip.Addr{}
	}
	return normalize(ap.Addr())
}

// parseForwarded parses one X-Forwarded-For entry: an IPv4 or IPv6 address,
// optionally bracketed, optionally with a port (some proxies add one).
func parseForwarded(s string) (netip.Addr, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return netip.Addr{}, false
	}
	if a, err := netip.ParseAddr(s); err == nil {
		return normalize(a), true
	}
	if ap, err := netip.ParseAddrPort(s); err == nil {
		return normalize(ap.Addr()), true
	}
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		if a, err := netip.ParseAddr(s[1 : len(s)-1]); err == nil {
			return normalize(a), true
		}
	}
	return netip.Addr{}, false
}

// FromTrustedProxy reports whether r's TCP peer is a trusted proxy.
func (t *ProxyTrust) FromTrustedProxy(r *http.Request) bool { return t.trusted(peer(r)) }

// ClientIP returns the derived client address of r (see ProxyTrust), or the
// zero Addr when the peer address cannot be parsed.
func (t *ProxyTrust) ClientIP(r *http.Request) netip.Addr {
	cur := peer(r)
	if !t.trusted(cur) {
		return cur
	}
	var entries []string
	for _, line := range r.Header.Values("X-Forwarded-For") {
		entries = append(entries, strings.Split(line, ",")...)
	}
	for i, hops := len(entries)-1, 0; i >= 0 && hops < maxForwardedHops; i, hops = i-1, hops+1 {
		a, ok := parseForwarded(entries[i])
		if !ok {
			return cur
		}
		cur = a
		if !t.trusted(a) {
			return a
		}
	}
	return cur
}

// lastForwarded returns the rightmost element of a forwarded header: the
// value the trusted peer itself wrote.
func lastForwarded(r *http.Request, name string) string {
	vals := r.Header.Values(name)
	if len(vals) == 0 {
		return ""
	}
	v := vals[len(vals)-1]
	if i := strings.LastIndexByte(v, ','); i >= 0 {
		v = v[i+1:]
	}
	return strings.TrimSpace(v)
}

// IsHTTPS reports whether the client reached us over HTTPS: a direct TLS
// connection, or X-Forwarded-Proto "https" from a trusted proxy.
func (t *ProxyTrust) IsHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	if !t.FromTrustedProxy(r) {
		return false
	}
	return strings.EqualFold(lastForwarded(r, "X-Forwarded-Proto"), "https")
}

// Host returns the host the client addressed: X-Forwarded-Host from a
// trusted proxy when it is a well-formed host[:port], else r.Host.
func (t *ProxyTrust) Host(r *http.Request) string {
	if t.FromTrustedProxy(r) {
		if h := lastForwarded(r, "X-Forwarded-Host"); validHost(h) {
			return h
		}
	}
	return r.Host
}

// validHost accepts host[:port] where host is a DNS name, an IPv4 address
// or a bracketed IPv6 address and port is 1-65535; nothing else (no path,
// userinfo, spaces or empty parts).
func validHost(h string) bool {
	if h == "" || len(h) > 255 {
		return false
	}
	host := h
	if strings.HasPrefix(h, "[") || strings.Count(h, ":") == 1 {
		hp, port, err := net.SplitHostPort(h)
		switch {
		case err == nil:
			n, perr := strconv.Atoi(port)
			if perr != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
				return false
			}
			host = hp
			if strings.HasPrefix(h, "[") {
				a, err := netip.ParseAddr(host)
				return err == nil && a.Is6() && a.Zone() == ""
			}
		case strings.HasPrefix(h, "[") && strings.HasSuffix(h, "]"):
			a, err := netip.ParseAddr(h[1 : len(h)-1])
			return err == nil && a.Is6() && a.Zone() == ""
		default:
			return false
		}
	}
	if a, err := netip.ParseAddr(host); err == nil {
		return a.Is4() // a bare IPv6 address must be bracketed
	}
	return validDNSName(host)
}

// validDNSName checks LDH labels of 1-63 characters, not starting or
// ending with a hyphen; a trailing dot is allowed.
func validDNSName(s string) bool {
	s = strings.TrimSuffix(s, ".")
	if s == "" || len(s) > 253 {
		return false
	}
	for _, l := range strings.Split(s, ".") {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for i := 0; i < len(l); i++ {
			c := l[i]
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}
