package httpsec

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

// Class is a route class with its own security headers.
type Class int

const (
	// Public: the dashboard pages, their assets and the read-only API. The
	// page may be framed by the origins in FrameAncestors.
	Public Class = iota
	// Admin: the admin pages and API. Never framed, never cached.
	Admin
	// Image: the rendered graph images under /graph/. Embeddable anywhere:
	// no frame restriction and Cross-Origin-Resource-Policy cross-origin.
	// Caching (Cache-Control, Age, ETag) is the image handler's.
	Image
)

// GraphPrefix is the path prefix of the embeddable graph images
// (internal/graphsvc: GET /graph/{slug}.png).
const GraphPrefix = "/graph/"

// ClassOf classifies a request path: /admin and /api/admin (and below) are
// Admin, everything under /graph/ is Image (the PNGs and the route's own
// plain-text errors), everything else is Public, including the gallery page
// /graphs and the list /api/v1/graphs.
func ClassOf(path string) Class {
	for _, p := range []string{"/admin", "/api/admin"} {
		if path == p || strings.HasPrefix(path, p+"/") {
			return Admin
		}
	}
	if strings.HasPrefix(path, GraphPrefix) {
		return Image
	}
	return Public
}

// HSTSValue is sent when HSTS is enabled. No includeSubDomains or preload:
// those would bind the operator's other hosts.
const HSTSValue = "max-age=31536000"

// permissionsPolicy turns off powerful features the app never uses. The
// kiosk clock uses the Screen Wake Lock API, which stays allowed.
const permissionsPolicy = "camera=(), microphone=(), geolocation=(), payment=(), usb=()"

// Options configures the security headers.
type Options struct {
	// ReportOnlyCSP sends the policy as Content-Security-Policy-Report-Only
	// instead of enforcing it: a switch for debugging. The default (false)
	// enforces. The policy was measured Report-Only first; the browser
	// suite found no violation on any page, so it is enforced.
	ReportOnlyCSP bool
	// FrameAncestors is the public pages' frame-ancestors source list;
	// empty means "'self'".
	FrameAncestors string
	// ScriptHashes are the "sha256-<base64>" hashes of the inline scripts
	// of index.html (InlineScriptHashes), allowed in script-src.
	ScriptHashes []string
	// PublicOrigin (TICKTRACE_PUBLIC_ORIGIN, "scheme://host[:port]"), when
	// set, adds the matching ws:// or wss:// origin to connect-src for the
	// time WebSocket. CSP Level 3 lets 'self' match same-host ws/wss, but
	// older Safari versions (before 15.4) do not; without a public origin
	// those browsers would block the time WebSocket once CSP is enforced.
	PublicOrigin string
	// HSTS sends Strict-Transport-Security on requests IsHTTPS reports as
	// HTTPS (never over plain HTTP, RFC 6797 §7.2).
	HSTS bool
	// IsHTTPS reports whether a request reached us over HTTPS (direct TLS
	// or a trusted proxy's X-Forwarded-Proto). Required with HSTS.
	IsHTTPS func(*http.Request) bool
}

// Headers sets the route-specific security headers.
type Headers struct {
	cspHeader string
	adminCSP  string
	publicCSP string
	// Enforced frame-ancestors-only policies, sent alongside a report-only
	// CSP: browsers ignore frame-ancestors in a report-only policy, and
	// framing protection must not wait for the enforcement decision.
	adminFrame  string
	publicFrame string
	hsts        bool
	isHTTPS     func(*http.Request) bool
}

var hashRE = regexp.MustCompile(`^sha256-[A-Za-z0-9+/]{43}=$`)

// hostSourceRE matches a CSP host-source or scheme-source without quotes,
// semicolons or commas: "https:", "https://a.example", "*.example.org:8443".
var hostSourceRE = regexp.MustCompile(`^(?:[a-z][a-z0-9+.-]*:|(?:[a-z][a-z0-9+.-]*://)?(?:\*\.)?[A-Za-z0-9.-]+(?::(?:[0-9]+|\*))?(?:/[A-Za-z0-9._~/-]*)?|\*)$`)

// ValidateFrameAncestors checks a frame-ancestors source list: "'none'"
// alone, or any of "'self'", scheme-sources and host-sources.
func ValidateFrameAncestors(s string) error {
	toks := strings.Fields(s)
	if len(toks) == 0 {
		return errors.New("frame-ancestors: empty source list")
	}
	for _, t := range toks {
		switch {
		case t == "'none'":
			if len(toks) != 1 {
				return errors.New("frame-ancestors: 'none' must stand alone")
			}
		case t == "'self'":
		case bareKeyword(t):
			return fmt.Errorf("frame-ancestors: keyword %q must be quoted", t)
		case hostSourceRE.MatchString(t):
		default:
			return fmt.Errorf("frame-ancestors: invalid source %q", t)
		}
	}
	if strings.ContainsAny(s, ";,\r\n\t\x00") {
		return errors.New("frame-ancestors: invalid characters")
	}
	return nil
}

// bareKeyword reports an unquoted CSP keyword, almost certainly a mistake.
func bareKeyword(t string) bool {
	switch strings.ToLower(t) {
	case "self", "none", "unsafe-inline", "unsafe-eval", "strict-dynamic", "unsafe-hashes":
		return true
	}
	return false
}

// wsOrigin maps an http(s) origin to the matching ws(s) origin.
func wsOrigin(origin string) (string, error) {
	u, err := url.Parse(origin)
	if err != nil {
		return "", fmt.Errorf("public origin: %w", err)
	}
	if u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("public origin %q: want scheme://host[:port]", origin)
	}
	switch u.Scheme {
	case "https":
		return "wss://" + u.Host, nil
	case "http":
		return "ws://" + u.Host, nil
	}
	return "", fmt.Errorf("public origin %q: scheme must be http or https", origin)
}

// NewHeaders validates o and precomputes the policies.
func NewHeaders(o Options) (*Headers, error) {
	fa := o.FrameAncestors
	if fa == "" {
		fa = "'self'"
	}
	if err := ValidateFrameAncestors(fa); err != nil {
		return nil, err
	}
	script := "'self'"
	for _, h := range o.ScriptHashes {
		if !hashRE.MatchString(h) {
			return nil, fmt.Errorf("script hash %q: want sha256-<base64>", h)
		}
		script += " '" + h + "'"
	}
	connect := "'self'"
	if o.PublicOrigin != "" {
		ws, err := wsOrigin(o.PublicOrigin)
		if err != nil {
			return nil, err
		}
		connect += " " + ws
	}
	if o.HSTS && o.IsHTTPS == nil {
		return nil, errors.New("HSTS needs a way to tell HTTPS requests (IsHTTPS)")
	}
	base := "default-src 'none'; script-src " + script + "; style-src 'self'; img-src 'self'; font-src 'self'; connect-src " + connect +
		"; manifest-src 'self'; base-uri 'none'; form-action 'self'; object-src 'none'; frame-ancestors "
	h := &Headers{
		cspHeader: "Content-Security-Policy",
		adminCSP:  base + "'none'",
		publicCSP: base + strings.Join(strings.Fields(fa), " "),
		hsts:      o.HSTS,
		isHTTPS:   o.IsHTTPS,
	}
	if o.ReportOnlyCSP {
		h.cspHeader = "Content-Security-Policy-Report-Only"
		h.adminFrame = "frame-ancestors 'none'"
		h.publicFrame = "frame-ancestors " + strings.Join(strings.Fields(fa), " ")
	}
	return h, nil
}

// CSP returns the policy text of a class ("" for Image).
func (h *Headers) CSP(c Class) string {
	switch c {
	case Admin:
		return h.adminCSP
	case Public:
		return h.publicCSP
	}
	return ""
}

// Set writes the headers of class c for request r.
func (h *Headers) Set(w http.ResponseWriter, r *http.Request, c Class) {
	hd := w.Header()
	hd.Set("X-Content-Type-Options", "nosniff")
	hd.Set("Referrer-Policy", "strict-origin-when-cross-origin")
	hd.Set("Permissions-Policy", permissionsPolicy)
	if h.hsts && h.isHTTPS(r) {
		hd.Set("Strict-Transport-Security", HSTSValue)
	}
	switch c {
	case Admin:
		hd.Set(h.cspHeader, h.adminCSP)
		if h.adminFrame != "" {
			hd.Set("Content-Security-Policy", h.adminFrame)
		}
		hd.Set("X-Frame-Options", "DENY")
		hd.Set("Cross-Origin-Opener-Policy", "same-origin")
		hd.Set("Cross-Origin-Resource-Policy", "same-origin")
		hd.Set("Cache-Control", "no-store")
	case Public:
		hd.Set(h.cspHeader, h.publicCSP)
		if h.publicFrame != "" {
			hd.Set("Content-Security-Policy", h.publicFrame)
		}
	case Image:
		// Hot-linking needs CORP cross-origin; an image may be embedded
		// anywhere, so a frame restriction or opener policy that a handler
		// further out may have set is removed.
		hd.Set("Cross-Origin-Resource-Policy", "cross-origin")
		for _, k := range []string{"X-Frame-Options", "Content-Security-Policy", "Content-Security-Policy-Report-Only", "Cross-Origin-Opener-Policy"} {
			hd.Del(k)
		}
	}
}

// serve sets the headers of class c and runs next; on Admin responses
// Cache-Control: no-store is re-imposed when the header is written, so an
// inner handler cannot weaken it.
func (h *Headers) serve(c Class, next http.Handler, w http.ResponseWriter, r *http.Request) {
	h.Set(w, r, c)
	if c == Admin {
		w = &noStoreWriter{ResponseWriter: w}
	}
	next.ServeHTTP(w, r)
}

// Wrap sets the headers of class c on every response of next.
func (h *Headers) Wrap(c Class, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.serve(c, next, w, r) })
}

// Handler sets the headers of ClassOf(path) on every response of next, so
// a route under /admin or /api/admin gets the strict policy even if it was
// registered without an explicit class.
func (h *Headers) Handler(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.serve(ClassOf(r.URL.Path), next, w, r) })
}

// noStoreWriter forces Cache-Control: no-store when the header is written.
// Unwrap keeps http.ResponseController (flush, hijack, deadlines) working.
type noStoreWriter struct {
	http.ResponseWriter
	wrote bool
}

func (w *noStoreWriter) WriteHeader(code int) {
	w.Header().Set("Cache-Control", "no-store")
	if code >= 200 { // a 1xx informational header is not the final one
		w.wrote = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *noStoreWriter) Write(b []byte) (int, error) {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(b)
}

// Flush implements http.Flusher for callers that type-assert it.
func (w *noStoreWriter) Flush() {
	if !w.wrote {
		w.WriteHeader(http.StatusOK)
	}
	_ = http.NewResponseController(w.ResponseWriter).Flush()
}

func (w *noStoreWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// InlineScriptHashes returns the CSP hash ("sha256-<base64>") of every
// inline <script> element in html, in document order. A script with a src
// attribute is not inline and is skipped. The hash covers the exact bytes
// between the start and end tags, as browsers compute it.
func InlineScriptHashes(html []byte) []string {
	var out []string
	lower := bytes.ToLower(html)
	for i := 0; ; {
		j := bytes.Index(lower[i:], []byte("<script"))
		if j < 0 {
			return out
		}
		start := i + j + len("<script")
		if start >= len(lower) || !isTagBreak(lower[start]) {
			i = start
			continue
		}
		gt := bytes.IndexByte(lower[start:], '>')
		if gt < 0 {
			return out
		}
		attrs := lower[start : start+gt]
		body := start + gt + 1
		end := bytes.Index(lower[body:], []byte("</script"))
		if end < 0 {
			return out
		}
		if !hasAttr(attrs, "src") {
			sum := sha256.Sum256(html[body : body+end])
			out = append(out, "sha256-"+base64.StdEncoding.EncodeToString(sum[:]))
		}
		i = body + end + len("</script")
	}
}

func isTagBreak(c byte) bool {
	return c == '>' || c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '/'
}

// hasAttr reports whether a lower-cased attribute string has attribute
// name (not merely a name containing it, like data-src).
func hasAttr(attrs []byte, name string) bool {
	for _, f := range bytes.FieldsFunc(attrs, func(r rune) bool {
		return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f' || r == '/'
	}) {
		n, _, _ := bytes.Cut(f, []byte("="))
		if string(n) == name {
			return true
		}
	}
	return false
}
