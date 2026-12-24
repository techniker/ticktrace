// Package adminval holds the validation rules for administrator input that
// the CLI and the admin API share, so both accept exactly the same values:
// server fields, operator limits, SNMP settings, dashboard links and texts,
// the comparison mode, retention durations and user names.
//
// Every function returns *Error, which names the offending field. Messages
// never echo secret input.
package adminval

import (
	"errors"
	"fmt"
	"math"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Error is a validation failure of one input field.
type Error struct {
	Field string // the input field, e.g. "port" or "snmp.version"
	Msg   string // what is wrong, for the operator
}

func (e *Error) Error() string { return "invalid " + e.Field + ": " + e.Msg }

// Invalid returns an *Error for field.
func Invalid(field, format string, args ...any) *Error {
	return &Error{Field: field, Msg: fmt.Sprintf(format, args...)}
}

// Errors are several validation failures of one input, one per field at
// most, in the order they were found. errors.As finds the first *Error in
// it, so code that only wants one failure keeps working.
type Errors []*Error

func (e Errors) Error() string {
	parts := make([]string, len(e))
	for i, x := range e {
		parts[i] = x.Error()
	}
	return strings.Join(parts, "; ")
}

// Unwrap exposes the individual failures to errors.Is and errors.As.
func (e Errors) Unwrap() []error {
	out := make([]error, len(e))
	for i, x := range e {
		out[i] = x
	}
	return out
}

// Join collects the validation failures among errs, so that a form can
// report every wrong field at once. It returns nil when all are nil, the
// single *Error when there is one, and Errors otherwise (the first failure
// per field). An error that is not a validation failure is returned as it
// is, alone: it is not the user's to fix.
func Join(errs ...error) error {
	var out Errors
	seen := map[string]bool{}
	add := func(e *Error) {
		if !seen[e.Field] {
			seen[e.Field] = true
			out = append(out, e)
		}
	}
	for _, err := range errs {
		if err == nil {
			continue
		}
		var many Errors
		var one *Error
		switch {
		case errors.As(err, &many):
			for _, e := range many {
				add(e)
			}
		case errors.As(err, &one):
			add(one)
		default:
			return err
		}
	}
	switch len(out) {
	case 0:
		return nil
	case 1:
		return out[0]
	}
	return out
}

// Field length limits.
const (
	MaxHostLen          = 253
	MaxLabelRunes       = 80
	MaxDescriptionRunes = 500
	MaxLinkTitleRunes   = 200
	MaxURLBytes         = 2048
	MaxTextBytes        = 64 << 10
	MaxPosition         = 1_000_000
	MaxUsernameLen      = 64
)

// Host validates and normalises an NTP server host: an IP address literal
// (no zone) or a DNS name (RFC 1123 labels, optional trailing dot).
// Surrounding blanks are trimmed. The result is canonical, so the same
// host cannot be registered twice under different spellings: an address
// in its standard text form (an IPv4-mapped IPv6 address as plain IPv4), a
// name in lower case without the trailing dot. A dotted name whose last
// label is all digits is refused: it is not a host name (no top-level
// domain is numeric) but a mistyped IPv4 address such as "10.0.0" or
// "10.0.0.256".
func Host(raw string) (string, error) {
	h := strings.TrimSpace(raw)
	if h == "" {
		return "", Invalid("host", "must not be empty")
	}
	if len(h) > MaxHostLen {
		return "", Invalid("host", "must be at most %d characters", MaxHostLen)
	}
	if a, err := netip.ParseAddr(h); err == nil {
		if a.Zone() != "" {
			return "", Invalid("host", "an address with a zone is not supported")
		}
		return a.Unmap().String(), nil
	}
	name := strings.ToLower(strings.TrimSuffix(h, "."))
	if name == "" {
		return "", Invalid("host", "want an IP address or a DNS name")
	}
	labels := strings.Split(name, ".")
	for _, label := range labels {
		if !dnsLabel(label) {
			return "", Invalid("host", "want an IP address or a DNS name (letters, digits, hyphens; no scheme or port)")
		}
	}
	if strings.Trim(labels[len(labels)-1], "0123456789") == "" {
		return "", Invalid("host", "is not a valid IPv4 address, and a host name cannot end in a number")
	}
	return name, nil
}

func dnsLabel(l string) bool {
	if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
		return false
	}
	for i := 0; i < len(l); i++ {
		c := l[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

// Port validates a UDP port (1-65535). field names it ("port", "snmp.port").
func portIn(field string, p int) (uint16, error) {
	if p < 1 || p > 65535 {
		return 0, Invalid(field, "must be 1 to 65535")
	}
	return uint16(p), nil
}

// Port validates the NTP server port.
func Port(p int) (uint16, error) { return portIn("port", p) }

// SNMPPort validates the SNMP agent port.
func SNMPPort(p int) (uint16, error) { return portIn("snmp.port", p) }

// hasControl reports whether s holds a control character other than those
// in allowed.
func hasControl(s, allowed string) bool {
	for _, r := range s {
		if unicode.IsControl(r) && !strings.ContainsRune(allowed, r) {
			return true
		}
	}
	return false
}

func text(field, raw string, minRunes, maxRunes int, allowed string) (string, error) {
	v := strings.TrimSpace(raw)
	if !utf8.ValidString(v) || hasControl(v, allowed) {
		return "", Invalid(field, "must be text without control characters")
	}
	n := utf8.RuneCountInString(v)
	if n < minRunes {
		return "", Invalid(field, "must not be empty")
	}
	if n > maxRunes {
		return "", Invalid(field, "must be at most %d characters", maxRunes)
	}
	return v, nil
}

// Label validates a server's display label (1-80 characters, one line).
func Label(raw string) (string, error) { return text("label", raw, 1, MaxLabelRunes, "") }

// Description validates a server's description (up to 500 characters,
// line breaks and tabs allowed).
func Description(raw string) (string, error) {
	return text("description", raw, 0, MaxDescriptionRunes, "\n\r\t")
}

// AllowedIntervals lists the accepted cycle intervals for messages: powers
// of two from 1 to 1024 s. Below 64 s (one epoch) a server is probed
// several times per epoch at grid times that divide the epoch.
const AllowedIntervals = "1, 2, 4, 8, 16, 32, 64, 128, 256, 512, 1024"

// MinPoliteIntervalS is the shortest interval meant for servers one does
// not operate; shorter ones are for one's own servers only. 16 s is
// RFC 5905's MINPOLL (2^4 s), the shortest poll interval the protocol
// defines; the NTP pool asks clients not to "play tricks with burst or
// minpoll" (ntppool.org/use.html), and RFC 8633 section 5.4 asks clients
// to back off on a RATE kiss-o'-death. The API accepts shorter intervals;
// the admin UI and CLI warn.
const MinPoliteIntervalS = 16

// IntervalS validates a cycle interval in seconds (a power of two from 1
// to 1024) and returns it.
func IntervalS(seconds int) (int, error) {
	if seconds < 1 || seconds > 1024 || seconds&(seconds-1) != 0 {
		return 0, Invalid("interval_s", "allowed values are %s seconds", AllowedIntervals)
	}
	return seconds, nil
}

// Operator limit bounds. Generous enough for
// any real policy, tight enough that no arithmetic on them can overflow:
// the offset bound is one hour, root distance and delay 16 s (RFC 5905's
// maximum dispersion; larger values fail the packet sanity checks), and
// the temperature an industrial component range. limit_temp_c is an int
// column, so the bound also keeps it far inside int32.
const (
	MaxOffsetLimitNs   = int64(time.Hour)
	MaxRootDistLimitNs = int64(16 * time.Second)
	MaxDelayLimitNs    = int64(16 * time.Second)
	MinTempLimitC      = -55
	MaxTempLimitC      = 150
)

// Limits validates the optional operator limits; nil means no limit.
func Limits(offsetNs, rootDistNs, delayNs, tempC *int64) error {
	check := func(field string, v *int64, lo, hi int64, unit string) error {
		if v != nil && (*v < lo || *v > hi) {
			return Invalid(field, "must be %d to %d %s", lo, hi, unit)
		}
		return nil
	}
	if err := check("limits.offset_ns", offsetNs, 0, MaxOffsetLimitNs, "ns"); err != nil {
		return err
	}
	if err := check("limits.root_dist_ns", rootDistNs, 0, MaxRootDistLimitNs, "ns"); err != nil {
		return err
	}
	if err := check("limits.delay_ns", delayNs, 0, MaxDelayLimitNs, "ns"); err != nil {
		return err
	}
	return check("limits.temp_c", tempC, MinTempLimitC, MaxTempLimitC, "°C")
}

// SNMP poll interval bounds in seconds (the snmp_target CHECK).
const (
	MinSNMPInterval = 10
	MaxSNMPInterval = 600
)

// SNMPInterval validates the SNMP poll interval.
func SNMPInterval(seconds int) error {
	if seconds < MinSNMPInterval || seconds > MaxSNMPInterval {
		return Invalid("snmp.interval_s", "must be %d to %d seconds", MinSNMPInterval, MaxSNMPInterval)
	}
	return nil
}

// SNMPProfile maps the profile choice to the stored override: "auto" (or
// "") detects the profile and stores "", the others are stored as given.
func SNMPProfile(p string) (string, error) {
	switch p {
	case "", "auto":
		return "", nil
	case "ltng", "mbgos", "lt":
		return p, nil
	}
	return "", Invalid("snmp.profile", "want auto, ltng, mbgos or lt")
}

// LinkURL accepts only absolute http(s) URLs with a host and no user
// information, and returns the URL with its scheme lower-cased (the
// table's CHECK is case-sensitive).
func LinkURL(raw string) (string, error) {
	if len(raw) > MaxURLBytes {
		return "", Invalid("url", "must be at most %d bytes", MaxURLBytes)
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil {
		return "", Invalid("url", "want an absolute http(s) URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", Invalid("url", "want an absolute http(s) URL")
	}
	return scheme + raw[len(u.Scheme):], nil
}

// LinkTitle validates a dashboard link title (1-200 characters, one line).
func LinkTitle(raw string) (string, error) { return text("title", raw, 1, MaxLinkTitleRunes, "") }

// Markdown validates a dashboard text block: trimmed, non-empty, at most
// 64 KiB.
func Markdown(raw string) (string, error) {
	if len(raw) > MaxTextBytes {
		return "", Invalid("markdown", "must be at most %d bytes", MaxTextBytes)
	}
	md := strings.TrimSpace(raw)
	if md == "" {
		return "", Invalid("markdown", "must not be empty")
	}
	if !utf8.ValidString(md) {
		return "", Invalid("markdown", "must be UTF-8 text")
	}
	return md, nil
}

// Position validates a display position.
func Position(p int) error {
	if p < 0 || p > MaxPosition {
		return Invalid("position", "must be 0 to %d", MaxPosition)
	}
	return nil
}

// ComparisonModeKey is the setting holding the comparison mode.
const ComparisonModeKey = "comparison_mode"

// DefaultComparisonMode is in force while the setting is unset.
const DefaultComparisonMode = "reference"

// ComparisonMode validates the comparison mode (see docs/comparison-and-statistics.md).
func ComparisonMode(m string) error {
	if m != "reference" && m != "ensemble" {
		return Invalid(ComparisonModeKey, "want reference or ensemble")
	}
	return nil
}

// maxRetentionDays keeps days * 24 h inside time.Duration.
const maxRetentionDays = math.MaxInt64 / int64(24*time.Hour)

// ParseRetention parses a retention period: a Go duration ("720h"),
// "<n>d" days, or "forever" (returned as 0). Zero and negative periods
// are refused; whether a period is allowed for a series is checked by
// the store (store.ValidateRetentionChange).
func ParseRetention(s string) (time.Duration, error) {
	if s == "forever" {
		return 0, nil
	}
	if n, ok := strings.CutSuffix(s, "d"); ok {
		days, err := strconv.ParseInt(n, 10, 64)
		if err != nil || days <= 0 || days > maxRetentionDays {
			return 0, Invalid("retention", "invalid duration %q", s)
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 {
		return 0, Invalid("retention", "invalid duration %q (use e.g. 720h, 30d or forever)", s)
	}
	return d, nil
}

// Username validates an admin account name: 1-64 characters from ASCII
// letters, digits, '.', '_' and '-'. Uniqueness ignores case (database).
func Username(raw string) (string, error) {
	if raw == "" || len(raw) > MaxUsernameLen {
		return "", Invalid("username", "must be 1 to %d characters", MaxUsernameLen)
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
			return "", Invalid("username", "may contain only letters, digits, '.', '_' and '-'")
		}
	}
	return raw, nil
}

// SNMP credential limits: a community and a v3 user name are at most 255
// and 32 octets (RFC 3411 SnmpAdminString sizes); a v3 passphrase is at
// least 8 octets (RFC 3414 §11.2) and here at most 255. A community is at
// least 4 octets: it is scrubbed from every text an agent or the SNMP
// library returns, and scrubbing a 1- to 3-byte community would blank
// those letters throughout the output.
const (
	MinCommunityLen  = 4
	MaxCommunityLen  = 255
	MaxV3UserLen     = 32
	MinPassphraseLen = 8
	MaxPassphraseLen = 255
)

func credential(field, v string, minLen, maxLen int) error {
	if v == "" {
		return Invalid(field, "must not be empty")
	}
	if len(v) < minLen || len(v) > maxLen {
		return Invalid(field, "must be %d to %d bytes", minLen, maxLen)
	}
	if strings.IndexFunc(v, unicode.IsControl) >= 0 {
		return Invalid(field, "must not contain control characters")
	}
	return nil
}

// SNMPCommunity validates a v2c community. The message never contains it.
func SNMPCommunity(v string) error {
	if v != "" && len(v) < MinCommunityLen {
		return Invalid("snmp.community", "must be at least %d bytes (shorter communities cannot be hidden in test output without garbling it)", MinCommunityLen)
	}
	return credential("snmp.community", v, MinCommunityLen, MaxCommunityLen)
}

// SNMPV3User validates a v3 user name.
func SNMPV3User(v string) error { return credential("snmp.v3_user", v, 1, MaxV3UserLen) }

// SNMPPassphrase validates a v3 passphrase; field is "snmp.v3_auth_pass"
// or "snmp.v3_priv_pass". The message never contains it.
func SNMPPassphrase(field, v string) error {
	return credential(field, v, MinPassphraseLen, MaxPassphraseLen)
}

// GraphTitle trims a graph title and refuses characters that do not show as
// themselves (it is drawn into the image and shown in the gallery and the
// admin area): control characters, line and paragraph separators, and the
// Unicode format characters (category Cf: the bidirectional overrides and
// isolates that reorder the text around them, direction marks, zero-width
// characters, the byte order mark, the soft hyphen). max is the length
// limit in characters.
func GraphTitle(raw string, max int) (string, error) {
	t := strings.TrimSpace(raw)
	if strings.ContainsFunc(t, func(r rune) bool {
		return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
	}) {
		return "", Invalid("title", "must not contain control or invisible formatting characters")
	}
	if utf8.RuneCountInString(t) > max {
		return "", Invalid("title", "must be at most %d characters", max)
	}
	return t, nil
}

// Device API (meinbergOS REST) settings.
const (
	MaxAPIUserLen     = 64
	MinAPIPasswordLen = 4
	MaxAPIPasswordLen = 255
)

// DeviceAPIBaseURL validates the base URL of a device's REST API:
// https:// (or an explicit http://), a host, an optional port, and nothing
// else (no credentials, path, query or fragment). It returns the canonical
// form scheme://host[:port] with the host in lower case.
func DeviceAPIBaseURL(raw string) (string, error) {
	const field = "api.base_url"
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", Invalid(field, "must not be empty")
	}
	if len(s) > MaxURLBytes {
		return "", Invalid(field, "must be at most %d bytes", MaxURLBytes)
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", Invalid(field, "is not a valid URL")
	}
	switch {
	case u.Scheme != "https" && u.Scheme != "http":
		return "", Invalid(field, "must start with https:// (or http://)")
	case u.User != nil:
		return "", Invalid(field, "must not contain credentials")
	case u.Hostname() == "":
		return "", Invalid(field, "has no host")
	case u.Path != "" && u.Path != "/", u.RawQuery != "", u.Fragment != "", u.Opaque != "", u.ForceQuery:
		return "", Invalid(field, "must be scheme://host[:port] only (no path, query or fragment)")
	case hasControl(u.Host, ""):
		return "", Invalid(field, "must not contain control characters")
	}
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != p {
			return "", Invalid(field, "has an invalid port")
		}
	}
	return u.Scheme + "://" + strings.ToLower(u.Host), nil
}

// DeviceAPIUser validates the API user name.
func DeviceAPIUser(v string) error { return credential("api.username", v, 1, MaxAPIUserLen) }

// DeviceAPIPassword validates the API password. It is at least 4 bytes,
// because it is blanked out of every error text and a shorter one would
// garble them. The message never contains it.
func DeviceAPIPassword(v string) error {
	return credential("api.password", v, MinAPIPasswordLen, MaxAPIPasswordLen)
}

// DeviceAPIPin normalises a certificate fingerprint (SHA-256, 64 hex
// digits, optionally separated by colons or spaces, any case) to lower-case
// hex without separators; "" means no pin.
func DeviceAPIPin(raw string) (string, error) {
	r := strings.NewReplacer(":", "", " ", "", "-", "")
	p := strings.ToLower(r.Replace(strings.TrimSpace(raw)))
	if p == "" {
		return "", nil
	}
	if len(p) != 64 || strings.Trim(p, "0123456789abcdef") != "" {
		return "", Invalid("api.tls_pin_sha256", "must be a SHA-256 fingerprint: 64 hex digits")
	}
	return p, nil
}

// DeviceAPIInterval validates the API poll interval (10-600 s).
func DeviceAPIInterval(seconds int) error {
	if seconds < MinSNMPInterval || seconds > MaxSNMPInterval {
		return Invalid("api.interval_s", "must be %d to %d seconds", MinSNMPInterval, MaxSNMPInterval)
	}
	return nil
}
