package config_test

import (
	"net/netip"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/config"
)

var testKey = strings.Repeat("ab", 32)

func TestFromEnvDefaults(t *testing.T) {
	env := map[string]string{"TICKTRACE_DB_URL": "postgres://x", "TICKTRACE_SECRET_KEY": testKey}
	c, err := config.FromEnv(func(k string) string { return env[k] })
	require.NoError(t, err)
	require.Equal(t, "0.0.0.0:8080", c.Listen)
	require.False(t, c.AllowBridge)
	require.Len(t, c.SecretKey, 32)
}

func TestFromEnvRequiresDB(t *testing.T) {
	_, err := config.FromEnv(func(string) string { return "" })
	require.ErrorContains(t, err, "TICKTRACE_DB_URL")
}

func TestFromEnvAllowBridge(t *testing.T) {
	env := map[string]string{"TICKTRACE_DB_URL": "x", "TICKTRACE_SECRET_KEY": testKey, "TICKTRACE_ALLOW_BRIDGE": "1"}
	c, err := config.FromEnv(func(k string) string { return env[k] })
	require.NoError(t, err)
	require.True(t, c.AllowBridge)
}

func TestFromEnvAllowedOrigins(t *testing.T) {
	env := map[string]string{"TICKTRACE_DB_URL": "x", "TICKTRACE_SECRET_KEY": testKey, "TICKTRACE_ALLOWED_ORIGINS": " a.example, ,*.b.example,"}
	c, err := config.FromEnv(func(k string) string { return env[k] })
	require.NoError(t, err)
	require.Equal(t, []string{"a.example", "*.b.example"}, c.AllowedOrigins)
}

func TestFromEnvRequiresSecretKey(t *testing.T) {
	env := map[string]string{"TICKTRACE_DB_URL": "x"}
	_, err := config.FromEnv(func(k string) string { return env[k] })
	require.ErrorContains(t, err, "TICKTRACE_SECRET_KEY")
}

func TestFromEnvRejectsInvalidSecretKey(t *testing.T) {
	env := map[string]string{"TICKTRACE_DB_URL": "x", "TICKTRACE_SECRET_KEY": "supersecretbadvalue"}
	_, err := config.FromEnv(func(k string) string { return env[k] })
	require.ErrorContains(t, err, "TICKTRACE_SECRET_KEY")
	require.NotContains(t, err.Error(), "supersecretbadvalue")
}

func TestFromEnvNoMonitor(t *testing.T) {
	env := map[string]string{"TICKTRACE_DB_URL": "x", "TICKTRACE_SECRET_KEY": testKey}
	c, err := config.FromEnv(func(k string) string { return env[k] })
	require.NoError(t, err)
	require.False(t, c.NoMonitor)
	env["TICKTRACE_NO_MONITOR"] = "1"
	c, err = config.FromEnv(func(k string) string { return env[k] })
	require.NoError(t, err)
	require.True(t, c.NoMonitor)
}

func envWith(kv ...string) func(string) string {
	env := map[string]string{"TICKTRACE_DB_URL": "x", "TICKTRACE_SECRET_KEY": testKey}
	for i := 0; i < len(kv); i += 2 {
		env[kv[i]] = kv[i+1]
	}
	return func(k string) string { return env[k] }
}

func TestFromEnvSecurityDefaults(t *testing.T) {
	c, err := config.FromEnv(envWith())
	require.NoError(t, err)
	require.Empty(t, c.PublicOrigin)
	require.False(t, c.HSTS)
	require.Empty(t, c.TrustedProxies)
	require.False(t, c.CSPReportOnly, "the CSP is enforced unless asked otherwise")
	require.Equal(t, "'self'", c.FrameAncestors)
	require.Equal(t, 0, c.WSPerClientMax, "no proxies, unset: per-client cap off")
	require.False(t, c.WSPerClientExplicit)
	require.Equal(t, int32(16), c.DBMaxConns)
}

func TestFromEnvPublicOrigin(t *testing.T) {
	for in, want := range map[string]string{
		"https://clock.example.org":      "https://clock.example.org",
		"HTTPS://Clock.Example.ORG/":     "https://clock.example.org",
		"https://clock.example.org:443":  "https://clock.example.org",
		"http://clock.lan:80":            "http://clock.lan",
		"https://clock.example.org:8443": "https://clock.example.org:8443",
		"http://[2001:db8::1]:8080":      "http://[2001:db8::1]:8080",
	} {
		c, err := config.FromEnv(envWith("TICKTRACE_PUBLIC_ORIGIN", in))
		require.NoError(t, err, in)
		require.Equal(t, want, c.PublicOrigin, in)
	}
	for _, bad := range []string{"clock.example.org", "ftp://x", "https://", "https://x/path", "https://x?q", "https://u:p@x", "https://x#f"} {
		_, err := config.FromEnv(envWith("TICKTRACE_PUBLIC_ORIGIN", bad))
		require.ErrorContains(t, err, "TICKTRACE_PUBLIC_ORIGIN", bad)
	}
}

func TestFromEnvHSTSAndCSP(t *testing.T) {
	c, err := config.FromEnv(envWith("TICKTRACE_HSTS", "1", "TICKTRACE_CSP_REPORT_ONLY", "1"))
	require.NoError(t, err)
	require.True(t, c.HSTS)
	require.True(t, c.CSPReportOnly)
	for _, k := range []string{"TICKTRACE_HSTS", "TICKTRACE_CSP_REPORT_ONLY"} {
		_, err := config.FromEnv(envWith(k, "yes"))
		require.ErrorContains(t, err, k)
	}
}

func TestFromEnvTrustedProxies(t *testing.T) {
	c, err := config.FromEnv(envWith("TICKTRACE_TRUSTED_PROXIES", " 10.0.0.0/8, 172.18.0.5 ,fd00::/8,::1,192.168.1.77/24"))
	require.NoError(t, err)
	want := []netip.Prefix{
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("172.18.0.5/32"),
		netip.MustParsePrefix("fd00::/8"),
		netip.MustParsePrefix("::1/128"),
		netip.MustParsePrefix("192.168.1.0/24"),
	}
	require.Equal(t, want, c.TrustedProxies)
	// IPv4-mapped prefixes and addresses are unmapped, so they match the
	// unmapped peer addresses ProxyTrust compares.
	c, err = config.FromEnv(envWith("TICKTRACE_TRUSTED_PROXIES", "::ffff:10.0.0.0/104,::ffff:192.0.2.7"))
	require.NoError(t, err)
	require.Equal(t, []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("192.0.2.7/32")}, c.TrustedProxies)
	for _, all := range []string{"0.0.0.0/0", "::/0", "10.0.0.0/8, ::/0", "::ffff:0.0.0.0/96"} {
		_, err := config.FromEnv(envWith("TICKTRACE_TRUSTED_PROXIES", all))
		require.ErrorContains(t, err, "every address", all)
	}
	for _, bad := range []string{"10.0.0.0/33", "not-an-ip", "10.0.0.0/8;", "fe80::1%eth0", "::ffff:10.0.0.0/90"} {
		_, err := config.FromEnv(envWith("TICKTRACE_TRUSTED_PROXIES", bad))
		require.ErrorContains(t, err, "TICKTRACE_TRUSTED_PROXIES", bad)
	}
}

func TestFromEnvFrameAncestors(t *testing.T) {
	c, err := config.FromEnv(envWith("TICKTRACE_FRAME_ANCESTORS", "'self' https://wall.example.net"))
	require.NoError(t, err)
	require.Equal(t, "'self' https://wall.example.net", c.FrameAncestors)
	_, err = config.FromEnv(envWith("TICKTRACE_FRAME_ANCESTORS", "'self'; script-src *"))
	require.ErrorContains(t, err, "TICKTRACE_FRAME_ANCESTORS")
}

func TestFromEnvLimits(t *testing.T) {
	c, err := config.FromEnv(envWith("TICKTRACE_DB_MAX_CONNS", "40"))
	require.NoError(t, err)
	require.Equal(t, int32(40), c.DBMaxConns)
	require.Equal(t, config.DefaultMaxProbesPerSecond, c.MaxProbesPerSecond)
	c, err = config.FromEnv(envWith("TICKTRACE_MAX_PROBES_PER_SECOND", "200"))
	require.NoError(t, err)
	require.Equal(t, 200, c.MaxProbesPerSecond)
	for k, bad := range map[string][]string{
		"TICKTRACE_WS_PER_CLIENT_MAX":     {"-1", "513", "x"},
		"TICKTRACE_DB_MAX_CONNS":          {"0", "1", "1001", "x"},
		"TICKTRACE_MAX_PROBES_PER_SECOND": {"0", "-1", "10001", "x"},
	} {
		for _, v := range bad {
			_, err := config.FromEnv(envWith(k, v))
			require.ErrorContains(t, err, k, v)
		}
	}
}

// The per-client time WebSocket cap is on by default only behind
// trusted proxies (else every proxied client would share the proxy's
// address), or when set explicitly; 0 turns it off.
func TestFromEnvWSPerClientMax(t *testing.T) {
	cases := []struct {
		name     string
		env      []string
		want     int
		explicit bool
	}{
		{"unset, no proxies: off", nil, 0, false},
		{"unset, proxies: default 8", []string{"TICKTRACE_TRUSTED_PROXIES", "10.0.0.0/8"}, 8, false},
		{"explicit N", []string{"TICKTRACE_WS_PER_CLIENT_MAX", "3"}, 3, true},
		{"explicit N with proxies", []string{"TICKTRACE_WS_PER_CLIENT_MAX", "20", "TICKTRACE_TRUSTED_PROXIES", "10.0.0.0/8"}, 20, true},
		{"explicit 0: off", []string{"TICKTRACE_WS_PER_CLIENT_MAX", "0", "TICKTRACE_TRUSTED_PROXIES", "10.0.0.0/8"}, 0, true},
		{"blank counts as unset", []string{"TICKTRACE_WS_PER_CLIENT_MAX", " "}, 0, false},
	}
	for _, c := range cases {
		cfg, err := config.FromEnv(envWith(c.env...))
		require.NoError(t, err, c.name)
		require.Equal(t, c.want, cfg.WSPerClientMax, c.name)
		require.Equal(t, c.explicit, cfg.WSPerClientExplicit, c.name)
	}
	// The unreleased old name is gone.
	cfg, err := config.FromEnv(envWith("TICKTRACE_TIME_WS_PER_CLIENT", "3"))
	require.NoError(t, err)
	require.Equal(t, 0, cfg.WSPerClientMax)
}
