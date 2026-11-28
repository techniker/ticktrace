package adminval

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHost(t *testing.T) {
	for _, ok := range []string{"h", "ntp.example.org", "192.0.2.1", "2001:db8::1", "a-b.c"} {
		got, err := Host(ok)
		require.NoError(t, err, ok)
		assert.Equal(t, ok, got)
	}
	got, err := Host("  ntp.example.org ")
	require.NoError(t, err)
	assert.Equal(t, "ntp.example.org", got, "trimmed")
	for _, bad := range []string{"", " ", "ntp example", "http://ntp.example", "ntp.example:123", "-a.example",
		"a..b", "[2001:db8::1]", strings.Repeat("a", 64) + ".example", strings.Repeat("a.", 127) + "aa", "a\x00b", "fe80::1%eth0"} {
		_, err := Host(bad)
		assert.Error(t, err, "%q", bad)
	}
}

func TestPort(t *testing.T) {
	for _, ok := range []int{1, 123, 65535} {
		p, err := Port(ok)
		require.NoError(t, err)
		assert.Equal(t, uint16(ok), p)
	}
	for _, bad := range []int{0, -1, 65536, math.MaxInt} {
		_, err := Port(bad)
		assert.Error(t, err, bad)
	}
}

func TestLabelAndDescription(t *testing.T) {
	l, err := Label("  Main  ")
	require.NoError(t, err)
	assert.Equal(t, "Main", l)
	for _, bad := range []string{"", "  ", strings.Repeat("x", MaxLabelRunes+1), "a\nb", "a\x1bb"} {
		_, err := Label(bad)
		assert.Error(t, err, "%q", bad)
	}
	_, err = Label(strings.Repeat("ä", MaxLabelRunes))
	require.NoError(t, err, "runes, not bytes")

	d, err := Description(" multi\nline ")
	require.NoError(t, err)
	assert.Equal(t, "multi\nline", d)
	d, err = Description("")
	require.NoError(t, err)
	assert.Empty(t, d)
	_, err = Description(strings.Repeat("x", MaxDescriptionRunes+1))
	assert.Error(t, err)
	_, err = Description("a\x00b")
	assert.Error(t, err)
}

func TestInterval(t *testing.T) {
	for _, s := range []int{1, 2, 4, 8, 16, 32, 64, 128, 256, 512, 1024} {
		got, err := IntervalS(s)
		require.NoError(t, err)
		assert.Equal(t, s, got)
	}
	for _, bad := range []int{0, 3, 6, 48, 63, 100, 2048, -64, -1} {
		_, err := IntervalS(bad)
		require.Error(t, err)
		assert.Contains(t, err.Error(), AllowedIntervals)
	}
}

func i64(v int64) *int64 { return &v }

func TestLimits(t *testing.T) {
	require.NoError(t, Limits(nil, nil, nil, nil))
	require.NoError(t, Limits(i64(0), i64(0), i64(0), i64(-40)))
	require.NoError(t, Limits(i64(MaxOffsetLimitNs), i64(MaxRootDistLimitNs), i64(MaxDelayLimitNs), i64(MaxTempLimitC)))
	require.NoError(t, Limits(nil, nil, nil, i64(MinTempLimitC)))

	cases := []struct {
		name               string
		off, rd, dl, tempC *int64
	}{
		{"negative offset", i64(-1), nil, nil, nil},
		{"negative root distance", nil, i64(-1), nil, nil},
		{"negative delay", nil, nil, i64(-1), nil},
		{"huge offset", i64(MaxOffsetLimitNs + 1), nil, nil, nil},
		{"huge root distance", nil, i64(MaxRootDistLimitNs + 1), nil, nil},
		{"huge delay", nil, nil, i64(MaxDelayLimitNs + 1), nil},
		{"hot", nil, nil, nil, i64(MaxTempLimitC + 1)},
		{"cold", nil, nil, nil, i64(MinTempLimitC - 1)},
		// limit_temp_c is an int column: a value beyond int32 must be
		// refused here, not overflow or fail in the database.
		{"int32 overflow", nil, nil, nil, i64(math.MaxInt32 + 1)},
		{"int64 min", nil, nil, nil, i64(math.MinInt64)},
	}
	for _, c := range cases {
		err := Limits(c.off, c.rd, c.dl, c.tempC)
		var ve *Error
		require.ErrorAs(t, err, &ve, c.name)
		assert.NotEmpty(t, ve.Field, c.name)
	}
}

func TestSNMPFields(t *testing.T) {
	for _, s := range []int{10, 60, 600} {
		require.NoError(t, SNMPInterval(s))
	}
	for _, s := range []int{0, 9, 601} {
		require.Error(t, SNMPInterval(s))
	}
	for in, want := range map[string]string{"auto": "", "": "", "ltng": "ltng", "mbgos": "mbgos", "lt": "lt"} {
		got, err := SNMPProfile(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got)
	}
	_, err := SNMPProfile("cisco")
	require.Error(t, err)
	_, err = SNMPProfile("LTNG")
	require.Error(t, err)
}

func TestLinkURL(t *testing.T) {
	got, err := LinkURL("HTTPS://Example.org/A")
	require.NoError(t, err)
	assert.Equal(t, "https://Example.org/A", got)
	for _, bad := range []string{"", "javascript:alert(1)", "ftp://x", "https://", "//example.org", "https://u:p@example.org/", "data:text/html,x"} {
		_, err := LinkURL(bad)
		assert.Error(t, err, bad)
	}
	_, err = LinkURL("https://example.org/" + strings.Repeat("a", MaxURLBytes))
	assert.Error(t, err)
}

func TestLinkTitleAndMarkdown(t *testing.T) {
	tt, err := LinkTitle("  Pool  ")
	require.NoError(t, err)
	assert.Equal(t, "Pool", tt)
	_, err = LinkTitle(" ")
	assert.Error(t, err)
	_, err = LinkTitle(strings.Repeat("x", MaxLinkTitleRunes+1))
	assert.Error(t, err)

	md, err := Markdown("  # hi \n")
	require.NoError(t, err)
	assert.Equal(t, "# hi", md)
	_, err = Markdown(" \n ")
	assert.Error(t, err)
	_, err = Markdown(strings.Repeat("x", MaxTextBytes+1))
	assert.Error(t, err)
}

func TestPosition(t *testing.T) {
	for _, ok := range []int{0, 1, MaxPosition} {
		require.NoError(t, Position(ok))
	}
	for _, bad := range []int{-1, MaxPosition + 1} {
		require.Error(t, Position(bad))
	}
}

func TestComparisonMode(t *testing.T) {
	require.NoError(t, ComparisonMode("reference"))
	require.NoError(t, ComparisonMode("ensemble"))
	require.Error(t, ComparisonMode("median"))
	require.Error(t, ComparisonMode(""))
}

func TestParseRetention(t *testing.T) {
	cases := map[string]time.Duration{"forever": 0, "30d": 30 * 24 * time.Hour, "720h": 720 * time.Hour, "2h30m": 150 * time.Minute}
	for in, want := range cases {
		got, err := ParseRetention(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got)
	}
	for _, bad := range []string{"", "0", "0d", "-1d", "-5h", "x", "1e400d", "99999999999999999d"} {
		_, err := ParseRetention(bad)
		assert.Error(t, err, bad)
	}
}

func TestUsername(t *testing.T) {
	for _, ok := range []string{"admin", "a.b-c_d", "Admin2"} {
		got, err := Username(ok)
		require.NoError(t, err)
		assert.Equal(t, ok, got)
	}
	for _, bad := range []string{"", " ", "a b", "ädmin", strings.Repeat("a", MaxUsernameLen+1), "a/b"} {
		_, err := Username(bad)
		assert.Error(t, err, "%q", bad)
	}
}

func TestErrorMessageNamesField(t *testing.T) {
	_, err := Port(0)
	var ve *Error
	require.ErrorAs(t, err, &ve)
	assert.Equal(t, "port", ve.Field)
	assert.Contains(t, err.Error(), "port")
}

func TestSNMPCredentials(t *testing.T) {
	require.NoError(t, SNMPCommunity("public"))
	require.Error(t, SNMPCommunity(""))
	require.Error(t, SNMPCommunity(strings.Repeat("c", MaxCommunityLen+1)))
	require.Error(t, SNMPCommunity("a\tb"))
	require.NoError(t, SNMPV3User("monitor"))
	require.Error(t, SNMPV3User(strings.Repeat("u", MaxV3UserLen+1)))
	require.NoError(t, SNMPPassphrase("snmp.v3_auth_pass", "12345678"))
	err := SNMPPassphrase("snmp.v3_auth_pass", "1234567")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "1234567")
	require.Error(t, SNMPPassphrase("snmp.v3_priv_pass", strings.Repeat("p", MaxPassphraseLen+1)))
}

func TestHostNormalised(t *testing.T) {
	for in, want := range map[string]string{
		"NTP.Example.ORG":       "ntp.example.org",
		"ntp.example.org.":      "ntp.example.org",
		" Time1.Lab ":           "time1.lab",
		"::ffff:192.0.2.7":      "192.0.2.7",
		"2001:DB8::0:1":         "2001:db8::1",
		"192.0.2.7":             "192.0.2.7",
		"1.pool.ntp.org":        "1.pool.ntp.org",
		"host-1":                "host-1",
		"0001:0db8::":           "1:db8::",
		"3com.example":          "3com.example",
		"ntp1.example.co2":      "ntp1.example.co2",
		"xn--bcher-kva.example": "xn--bcher-kva.example",
	} {
		got, err := Host(in)
		require.NoError(t, err, in)
		require.Equal(t, want, got, in)
	}
	// All-digit last label: a mistyped IPv4 address, not a name.
	for _, in := range []string{"10.0.0", "10.0.0.256", "1234", "192.168.1.1.1", "999.999.999.999", "ntp.123", "10.0.0.1."} {
		_, err := Host(in)
		require.Error(t, err, in)
		var ve *Error
		require.ErrorAs(t, err, &ve)
		require.Equal(t, "host", ve.Field)
	}
}

func TestSNMPCommunityMinimum(t *testing.T) {
	require.NoError(t, SNMPCommunity("abcd"))
	for _, short := range []string{"a", "ab", "abc"} {
		err := SNMPCommunity(short)
		require.Error(t, err)
		require.Contains(t, err.Error(), "at least 4 bytes")
		require.NotContains(t, err.Error(), `"`+short+`"`)
	}
}

func TestJoin(t *testing.T) {
	require.NoError(t, Join(nil, nil))
	one := Invalid("host", "bad")
	require.Same(t, one, Join(nil, one))
	err := Join(one, nil, Invalid("port", "bad"), Invalid("host", "again"), Join(Invalid("label", "x"), Invalid("port", "y")))
	var many Errors
	require.ErrorAs(t, err, &many)
	var fields []string
	for _, e := range many {
		fields = append(fields, e.Field)
	}
	require.Equal(t, []string{"host", "port", "label"}, fields, "every field once, first failure kept")
	var first *Error
	require.ErrorAs(t, err, &first)
	require.Same(t, one, first)
	boom := errors.New("database down")
	require.Same(t, boom, Join(one, boom), "an internal error is not hidden among validation failures")
}

func TestDeviceAPIBaseURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://Device.Example":     "https://device.example",
		" https://192.0.2.7/ ":       "https://192.0.2.7",
		"http://device.example:8080": "http://device.example:8080",
		"https://[2001:db8::1]:8443": "https://[2001:db8::1]:8443",
	} {
		got, err := DeviceAPIBaseURL(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	for _, in := range []string{"", "device.example", "ftp://x", "https://u:p@x", "https://x/api/v5", "https://x?q",
		"https://x#f", "https://x:0", "https://x:99999", "https://x:08", "https://", "file:///etc/passwd"} {
		_, err := DeviceAPIBaseURL(in)
		var e *Error
		require.ErrorAs(t, err, &e, in)
		assert.Equal(t, "api.base_url", e.Field)
	}
	_, err := DeviceAPIBaseURL("https://u:hunter22@x")
	require.NotContains(t, err.Error(), "hunter22")
}

func TestDeviceAPICredentials(t *testing.T) {
	require.NoError(t, DeviceAPIUser("monitor"))
	require.Error(t, DeviceAPIUser(""))
	require.Error(t, DeviceAPIUser(strings.Repeat("u", 65)))
	require.Error(t, DeviceAPIUser("a\nb"))
	require.NoError(t, DeviceAPIPassword("abcd"))
	for _, bad := range []string{"", "abc", strings.Repeat("p", 256), "pass\x00word"} {
		err := DeviceAPIPassword(bad)
		require.Error(t, err)
		if bad != "" {
			require.NotContains(t, err.Error(), bad)
		}
	}
}

func TestDeviceAPIPin(t *testing.T) {
	hex := strings.Repeat("0123456789abcdef", 4)
	for in, want := range map[string]string{
		"":                           "",
		hex:                          hex,
		strings.ToUpper(hex):         hex,
		" " + hex + " ":              hex,
		colons(strings.ToUpper(hex)): hex,
	} {
		got, err := DeviceAPIPin(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got)
	}
	for _, bad := range []string{"abc", hex + "00", strings.Repeat("g", 64)} {
		_, err := DeviceAPIPin(bad)
		require.Error(t, err, bad)
	}
}

func colons(h string) string {
	var b strings.Builder
	for i := 0; i < len(h); i += 2 {
		if i > 0 {
			b.WriteByte(':')
		}
		b.WriteString(h[i : i+2])
	}
	return b.String()
}

func TestDeviceAPIInterval(t *testing.T) {
	require.NoError(t, DeviceAPIInterval(10))
	require.NoError(t, DeviceAPIInterval(600))
	require.Error(t, DeviceAPIInterval(9))
	require.Error(t, DeviceAPIInterval(601))
}
