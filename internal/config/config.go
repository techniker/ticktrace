// Package config loads TickTrace runtime configuration from the environment.
package config

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"sixtopia.net/ticktrace/internal/httpsec"
	"sixtopia.net/ticktrace/internal/secret"
)

const (
	// DefaultListen is the listen address when TICKTRACE_LISTEN is unset.
	DefaultListen = "0.0.0.0:8080"
	// DefaultWSPerClientMax is the per-client cap of concurrent time
	// WebSocket connections used behind trusted proxies when
	// TICKTRACE_WS_PER_CLIENT_MAX is unset.
	DefaultWSPerClientMax = 8
	// DefaultDBMaxConns is the default database pool size.
	DefaultDBMaxConns = 16
	// DefaultMaxProbesPerSecond is the default global cap on NTP requests
	// per second across all servers.
	DefaultMaxProbesPerSecond = 50
)

// Config holds the runtime settings shared by all subcommands.
type Config struct {
	DBURL       string
	Listen      string
	AllowBridge bool
	// AllowedOrigins are extra host patterns allowed to open the time
	// WebSocket (TICKTRACE_ALLOWED_ORIGINS, comma-separated); the page's own
	// origin is always allowed.
	AllowedOrigins []string
	// SecretKey is the parsed 32-byte key protecting stored SNMP credentials.
	SecretKey []byte
	// NoMonitor (TICKTRACE_NO_MONITOR=1) serves the API and the dashboard
	// from the stored data only: no NTP probing, SNMP polling, comparison
	// or status evaluation runs. Used by the end-to-end tests, whose stack
	// holds seeded data and must send no packets to any target.
	NoMonitor bool

	// PublicOrigin (TICKTRACE_PUBLIC_ORIGIN) is the origin users reach the
	// app at, "scheme://host[:port]", normalised (lower case, no default
	// port). It is trusted by the admin CSRF check and names the time
	// WebSocket in the CSP connect-src. Empty when unset.
	PublicOrigin string
	// HSTS (TICKTRACE_HSTS=1) sends Strict-Transport-Security on requests
	// that arrived over HTTPS (a trusted proxy's X-Forwarded-Proto). Off by
	// default: HSTS normally belongs to the TLS-terminating proxy.
	HSTS bool
	// TrustedProxies (TICKTRACE_TRUSTED_PROXIES, comma-separated CIDRs or
	// addresses) are the reverse proxies whose X-Forwarded-For/-Proto/-Host
	// are believed. Empty: the TCP peer is the client.
	TrustedProxies []netip.Prefix
	// CSPReportOnly (TICKTRACE_CSP_REPORT_ONLY=1) sends the Content
	// Security Policy as Report-Only, for debugging. By default it is
	// enforced.
	CSPReportOnly bool
	// FrameAncestors (TICKTRACE_FRAME_ANCESTORS) is the CSP frame-ancestors
	// source list of the public pages; default "'self'". The admin area is
	// never framed.
	FrameAncestors string
	// WSPerClientMax caps concurrent time WebSocket connections per client
	// address; 0 means no per-client cap (the global cap still applies).
	// From TICKTRACE_WS_PER_CLIENT_MAX (0-512) when set; when unset it is
	// DefaultWSPerClientMax behind trusted proxies and 0 otherwise, because
	// without TICKTRACE_TRUSTED_PROXIES every client of a reverse proxy
	// would share the proxy's address.
	WSPerClientMax int
	// WSPerClientExplicit reports that TICKTRACE_WS_PER_CLIENT_MAX was set.
	WSPerClientExplicit bool
	// DBMaxConns (TICKTRACE_DB_MAX_CONNS, 2-1000, default 16) is the
	// database connection pool size.
	DBMaxConns int32
	// MaxProbesPerSecond (TICKTRACE_MAX_PROBES_PER_SECOND, 1-10000, default
	// 50) caps the NTP requests the collector sends per second across all
	// servers, so a misconfigured interval cannot flood the network.
	MaxProbesPerSecond int
}

// flag parses an on/off variable: "" or "0" is off, "1" is on.
func flag(getenv func(string) string, name string) (bool, error) {
	switch v := getenv(name); v {
	case "", "0":
		return false, nil
	case "1":
		return true, nil
	default:
		return false, fmt.Errorf("%s must be 0 or 1, got %q", name, v)
	}
}

// intIn parses an integer variable in [lo, hi], def when unset.
func intIn(getenv func(string) string, name string, def, lo, hi int) (int, error) {
	v := strings.TrimSpace(getenv(name))
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < lo || n > hi {
		return 0, fmt.Errorf("%s must be an integer from %d to %d, got %q", name, lo, hi, v)
	}
	return n, nil
}

// ParseOrigin validates and normalises a web origin "scheme://host[:port]"
// (http or https): lower case, default port dropped, as browsers send it
// in the Origin header.
func ParseOrigin(s string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil {
		return "", err
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("%q: scheme must be http or https", s)
	}
	if u.Host == "" || u.Hostname() == "" || u.User != nil || u.Opaque != "" {
		return "", fmt.Errorf("%q: want scheme://host[:port]", s)
	}
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(s, "#") {
		return "", fmt.Errorf("%q: no path, query or fragment allowed", s)
	}
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	port := u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("%q: invalid port", s)
		}
		host += ":" + port
	}
	return scheme + "://" + host, nil
}

// ParseTrustedProxies parses a comma-separated list of CIDR prefixes or
// single addresses (taken as /32 or /128). Zones are refused, IPv4-mapped
// IPv6 prefixes are unmapped (peers are compared unmapped), and a prefix
// covering every address (0.0.0.0/0, ::/0) is refused: it would let any
// client forge its address.
func ParseTrustedProxies(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, f := range strings.Split(s, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		if strings.Contains(f, "/") {
			p, err := netip.ParsePrefix(f)
			if err != nil {
				return nil, fmt.Errorf("%q: %w", f, err)
			}
			if a := p.Addr(); a.Is4In6() {
				if p.Bits() < 96 {
					return nil, fmt.Errorf("%q: an IPv4-mapped prefix needs at least /96", f)
				}
				p = netip.PrefixFrom(a.Unmap(), p.Bits()-96)
			}
			if p.Bits() == 0 {
				return nil, fmt.Errorf("%q covers every address: any client could forge its address; list the proxies' own addresses", f)
			}
			out = append(out, p.Masked())
			continue
		}
		a, err := netip.ParseAddr(f)
		if err != nil || a.Zone() != "" {
			return nil, fmt.Errorf("%q: not an address or CIDR prefix", f)
		}
		a = a.Unmap()
		out = append(out, netip.PrefixFrom(a, a.BitLen()))
	}
	return out, nil
}

// FromEnv builds a Config using getenv to look up variables.
func FromEnv(getenv func(string) string) (Config, error) {
	c := Config{
		DBURL:       getenv("TICKTRACE_DB_URL"),
		Listen:      getenv("TICKTRACE_LISTEN"),
		AllowBridge: getenv("TICKTRACE_ALLOW_BRIDGE") == "1",
		NoMonitor:   getenv("TICKTRACE_NO_MONITOR") == "1",
	}
	for _, o := range strings.Split(getenv("TICKTRACE_ALLOWED_ORIGINS"), ",") {
		if o = strings.TrimSpace(o); o != "" {
			c.AllowedOrigins = append(c.AllowedOrigins, o)
		}
	}
	if c.DBURL == "" {
		return Config{}, errors.New("TICKTRACE_DB_URL is required")
	}
	if c.Listen == "" {
		c.Listen = DefaultListen
	}
	raw := getenv("TICKTRACE_SECRET_KEY")
	if raw == "" {
		return Config{}, errors.New("TICKTRACE_SECRET_KEY is required (generate one with: openssl rand -base64 32)")
	}
	key, err := secret.ParseKey(raw)
	if err != nil {
		return Config{}, fmt.Errorf("TICKTRACE_SECRET_KEY is invalid: %w", err)
	}
	c.SecretKey = key
	if err := c.security(getenv); err != nil {
		return Config{}, err
	}
	return c, nil
}

// security reads the admin-area and HTTP security settings.
func (c *Config) security(getenv func(string) string) error {
	var err error
	if v := getenv("TICKTRACE_PUBLIC_ORIGIN"); v != "" {
		if c.PublicOrigin, err = ParseOrigin(v); err != nil {
			return fmt.Errorf("TICKTRACE_PUBLIC_ORIGIN is invalid: %w", err)
		}
	}
	if c.HSTS, err = flag(getenv, "TICKTRACE_HSTS"); err != nil {
		return err
	}
	if c.CSPReportOnly, err = flag(getenv, "TICKTRACE_CSP_REPORT_ONLY"); err != nil {
		return err
	}
	if c.TrustedProxies, err = ParseTrustedProxies(getenv("TICKTRACE_TRUSTED_PROXIES")); err != nil {
		return fmt.Errorf("TICKTRACE_TRUSTED_PROXIES is invalid: %w", err)
	}
	c.FrameAncestors = strings.Join(strings.Fields(getenv("TICKTRACE_FRAME_ANCESTORS")), " ")
	if c.FrameAncestors == "" {
		c.FrameAncestors = "'self'"
	}
	if err := httpsec.ValidateFrameAncestors(getenvOr(getenv, "TICKTRACE_FRAME_ANCESTORS", c.FrameAncestors)); err != nil {
		return fmt.Errorf("TICKTRACE_FRAME_ANCESTORS is invalid: %w", err)
	}
	c.WSPerClientExplicit = strings.TrimSpace(getenv("TICKTRACE_WS_PER_CLIENT_MAX")) != ""
	def := 0
	if len(c.TrustedProxies) > 0 {
		def = DefaultWSPerClientMax
	}
	if c.WSPerClientMax, err = intIn(getenv, "TICKTRACE_WS_PER_CLIENT_MAX", def, 0, 512); err != nil {
		return err
	}
	n, err := intIn(getenv, "TICKTRACE_DB_MAX_CONNS", DefaultDBMaxConns, 2, 1000)
	if err != nil {
		return err
	}
	c.DBMaxConns = int32(n)
	if c.MaxProbesPerSecond, err = intIn(getenv, "TICKTRACE_MAX_PROBES_PER_SECOND", DefaultMaxProbesPerSecond, 1, 10000); err != nil {
		return err
	}
	return nil
}

// getenvOr returns the raw variable (so validation sees control characters
// that Fields would strip), or def when unset.
func getenvOr(getenv func(string) string, name, def string) string {
	if v := getenv(name); strings.TrimSpace(v) != "" {
		return v
	}
	return def
}
