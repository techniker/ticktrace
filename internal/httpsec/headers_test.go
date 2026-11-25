package httpsec

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/web"
)

const testHash = "sha256-47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU="

func serve(t *testing.T, h *Headers, c Class, r *http.Request) http.Header {
	t.Helper()
	rec := httptest.NewRecorder()
	h.Wrap(c, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})).ServeHTTP(rec, r)
	return rec.Header()
}

func directives(csp string) map[string]string {
	m := map[string]string{}
	for _, d := range strings.Split(csp, ";") {
		d = strings.TrimSpace(d)
		name, val, _ := strings.Cut(d, " ")
		m[name] = val
	}
	return m
}

func everywhere(t *testing.T, h http.Header, class string) {
	t.Helper()
	require.Equal(t, "nosniff", h.Get("X-Content-Type-Options"), class)
	require.Equal(t, "strict-origin-when-cross-origin", h.Get("Referrer-Policy"), class)
	pp := h.Get("Permissions-Policy")
	for _, f := range []string{"camera=()", "microphone=()", "geolocation=()"} {
		require.Contains(t, pp, f, class)
	}
	// The kiosk clock keeps the screen awake: that must stay allowed.
	require.NotContains(t, pp, "screen-wake-lock", class)
	require.Empty(t, h.Get("Strict-Transport-Security"), class)
}

func TestHeadersAdmin(t *testing.T) {
	h, err := NewHeaders(Options{ScriptHashes: []string{testHash}, PublicOrigin: "https://clock.example.org"})
	require.NoError(t, err)
	hd := serve(t, h, Admin, httptest.NewRequest("GET", "/api/admin/me", nil))
	everywhere(t, hd, "admin")
	// Enforced by default: one policy, no report-only copy.
	require.Empty(t, hd.Get("Content-Security-Policy-Report-Only"))
	require.Len(t, hd.Values("Content-Security-Policy"), 1)
	csp := hd.Get("Content-Security-Policy")
	d := directives(csp)
	require.Equal(t, "'none'", d["default-src"])
	require.Equal(t, "'self' '"+testHash+"'", d["script-src"])
	require.Equal(t, "'self'", d["style-src"])
	require.Equal(t, "'self'", d["img-src"])
	require.Equal(t, "'self'", d["font-src"])
	require.Equal(t, "'self' wss://clock.example.org", d["connect-src"])
	require.Equal(t, "'none'", d["base-uri"])
	require.Equal(t, "'self'", d["form-action"])
	require.Equal(t, "'none'", d["object-src"])
	require.Equal(t, "'none'", d["frame-ancestors"])
	require.NotContains(t, csp, "unsafe-inline")
	require.NotContains(t, csp, "unsafe-eval")
	require.NotContains(t, csp, "data:")
	require.Equal(t, "DENY", hd.Get("X-Frame-Options"))
	require.Equal(t, "same-origin", hd.Get("Cross-Origin-Opener-Policy"))
	require.Equal(t, "same-origin", hd.Get("Cross-Origin-Resource-Policy"))
	require.Equal(t, "no-store", hd.Get("Cache-Control"))
}

func TestHeadersPublic(t *testing.T) {
	h, err := NewHeaders(Options{ScriptHashes: []string{testHash}})
	require.NoError(t, err)
	hd := serve(t, h, Public, httptest.NewRequest("GET", "/", nil))
	everywhere(t, hd, "public")
	require.Empty(t, hd.Get("Content-Security-Policy-Report-Only"), "enforced by default")
	d := directives(hd.Get("Content-Security-Policy"))
	require.Equal(t, "'self'", d["frame-ancestors"], "default frame-ancestors")
	require.Equal(t, "'self'", d["connect-src"], "no public origin: 'self' alone")
	require.Equal(t, "'self' '"+testHash+"'", d["script-src"])
	require.Equal(t, "'none'", d["default-src"])
	require.Empty(t, hd.Get("X-Frame-Options"), "public pages may be framed per the setting")
	require.Empty(t, hd.Get("Cache-Control"), "public routes keep their own caching")

	h, err = NewHeaders(Options{FrameAncestors: "'self' https://wall.example.net", PublicOrigin: "http://clock.lan:8080"})
	require.NoError(t, err)
	hd = serve(t, h, Public, httptest.NewRequest("GET", "/", nil))
	d = directives(hd.Get("Content-Security-Policy"))
	require.Equal(t, "'self' https://wall.example.net", d["frame-ancestors"])
	require.Equal(t, "'self' ws://clock.lan:8080", d["connect-src"])
	require.Equal(t, "'self'", d["script-src"], "no inline script, no hash")
}

func TestHeadersImage(t *testing.T) {
	h, err := NewHeaders(Options{ScriptHashes: []string{testHash}})
	require.NoError(t, err)
	hd := serve(t, h, Image, httptest.NewRequest("GET", "/graph/lab-offset.png", nil))
	everywhere(t, hd, "image")
	require.Empty(t, hd.Get("Content-Security-Policy"), "no frame restriction on images")
	require.Empty(t, hd.Get("Content-Security-Policy-Report-Only"))
	require.Empty(t, hd.Get("X-Frame-Options"))
	require.Equal(t, "cross-origin", hd.Get("Cross-Origin-Resource-Policy"))
	require.Empty(t, hd.Get("Cache-Control"), "caching is the image handler's")

	// A restriction set further out does not stay on an image.
	rec := httptest.NewRecorder()
	for k, v := range map[string]string{"X-Frame-Options": "DENY", "Content-Security-Policy": "frame-ancestors 'none'",
		"Content-Security-Policy-Report-Only": "default-src 'none'", "Cross-Origin-Opener-Policy": "same-origin",
		"Cross-Origin-Resource-Policy": "same-origin"} {
		rec.Header().Set(k, v)
	}
	h.Set(rec, httptest.NewRequest("GET", "/graph/lab-offset.png", nil), Image)
	for _, k := range []string{"X-Frame-Options", "Content-Security-Policy", "Content-Security-Policy-Report-Only", "Cross-Origin-Opener-Policy"} {
		require.Empty(t, rec.Header().Values(k), k)
	}
	require.Equal(t, "cross-origin", rec.Header().Get("Cross-Origin-Resource-Policy"))

	// Through the path classifier: the PNG route and the gallery.
	rec = httptest.NewRecorder()
	h.Handler(http.NotFoundHandler()).ServeHTTP(rec, httptest.NewRequest("GET", "/graph/lab-offset.png?w=640", nil))
	require.Equal(t, "cross-origin", rec.Header().Get("Cross-Origin-Resource-Policy"))
	require.Empty(t, rec.Header().Get("Content-Security-Policy"))
	for _, p := range []string{"/graphs", "/api/v1/graphs"} {
		rec = httptest.NewRecorder()
		h.Handler(http.NotFoundHandler()).ServeHTTP(rec, httptest.NewRequest("GET", p, nil))
		require.Equal(t, h.CSP(Public), rec.Header().Get("Content-Security-Policy"), p)
		require.Empty(t, rec.Header().Get("Cross-Origin-Resource-Policy"), p)
	}
}

// The policy is enforced unless the debugging switch asks for Report-Only.
func TestHeadersEnforcedByDefault(t *testing.T) {
	h, err := NewHeaders(Options{})
	require.NoError(t, err)
	for _, c := range []Class{Admin, Public} {
		hd := serve(t, h, c, httptest.NewRequest("GET", "/", nil))
		require.NotEmpty(t, hd.Get("Content-Security-Policy"))
		require.Empty(t, hd.Get("Content-Security-Policy-Report-Only"))
		require.Equal(t, h.CSP(c), hd.Get("Content-Security-Policy"))
		require.Len(t, hd.Values("Content-Security-Policy"), 1, "one policy when enforcing")
	}
}

// Report-Only (the opt-out for debugging) reports the full policy and still
// enforces frame-ancestors on its own: browsers ignore that directive in a
// report-only policy, and framing protection must not depend on the switch.
func TestHeadersReportOnlySwitch(t *testing.T) {
	h, err := NewHeaders(Options{ReportOnlyCSP: true, FrameAncestors: "'self' https://wall.example.net"})
	require.NoError(t, err)
	hd := serve(t, h, Admin, httptest.NewRequest("GET", "/admin", nil))
	require.Equal(t, h.CSP(Admin), hd.Get("Content-Security-Policy-Report-Only"))
	require.Equal(t, []string{"frame-ancestors 'none'"}, hd.Values("Content-Security-Policy"))
	require.Equal(t, "DENY", hd.Get("X-Frame-Options"))
	hd = serve(t, h, Public, httptest.NewRequest("GET", "/", nil))
	require.Equal(t, h.CSP(Public), hd.Get("Content-Security-Policy-Report-Only"))
	require.Equal(t, []string{"frame-ancestors 'self' https://wall.example.net"}, hd.Values("Content-Security-Policy"))
}

// The admin no-store cannot be weakened by an inner handler.
func TestAdminNoStoreNotOverridable(t *testing.T) {
	h, err := NewHeaders(Options{})
	require.NoError(t, err)
	for name, inner := range map[string]http.HandlerFunc{
		"set then WriteHeader": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-cache")
			w.WriteHeader(http.StatusOK)
		},
		"set then Write": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "public, max-age=3600")
			_, _ = w.Write([]byte("x"))
		},
		"delete": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Del("Cache-Control")
			http.Error(w, "nope", http.StatusTeapot)
		},
	} {
		rec := httptest.NewRecorder()
		h.Wrap(Admin, inner).ServeHTTP(rec, httptest.NewRequest("GET", "/api/admin/x", nil))
		require.Equal(t, "no-store", rec.Header().Get("Cache-Control"), name)
		rec = httptest.NewRecorder()
		h.Handler(inner).ServeHTTP(rec, httptest.NewRequest("GET", "/admin/x", nil))
		require.Equal(t, "no-store", rec.Header().Get("Cache-Control"), name)
	}
	// The wrapper unwraps for http.ResponseController (flush, hijack).
	var unwrapped bool
	h.Wrap(Admin, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, ok := w.(interface{ Unwrap() http.ResponseWriter })
		unwrapped = ok && u.Unwrap() != nil
		require.NoError(t, http.NewResponseController(w).Flush())
	})).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/admin", nil))
	require.True(t, unwrapped)
	// Public routes keep their own caching.
	rec := httptest.NewRecorder()
	h.Wrap(Public, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache")
	})).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	require.Equal(t, "no-cache", rec.Header().Get("Cache-Control"))
}

func TestHeadersHSTS(t *testing.T) {
	https := false
	h, err := NewHeaders(Options{HSTS: true, IsHTTPS: func(*http.Request) bool { return https }})
	require.NoError(t, err)
	for _, c := range []Class{Admin, Public, Image} {
		https = false
		require.Empty(t, serve(t, h, c, httptest.NewRequest("GET", "/", nil)).Get("Strict-Transport-Security"))
		https = true
		require.Equal(t, "max-age=31536000", serve(t, h, c, httptest.NewRequest("GET", "/", nil)).Get("Strict-Transport-Security"))
	}
	// Off unless opted in, even over HTTPS.
	h, err = NewHeaders(Options{IsHTTPS: func(*http.Request) bool { return true }})
	require.NoError(t, err)
	require.Empty(t, serve(t, h, Public, httptest.NewRequest("GET", "/", nil)).Get("Strict-Transport-Security"))
	// Opting in without a way to know the scheme is a configuration error.
	_, err = NewHeaders(Options{HSTS: true})
	require.Error(t, err)
}

func TestHeadersRejectBadOptions(t *testing.T) {
	for name, o := range map[string]Options{
		"directive injection":  {FrameAncestors: "'self'; script-src *"},
		"comma":                {FrameAncestors: "'self', https://a.example"},
		"none with others":     {FrameAncestors: "'none' https://a.example"},
		"unquoted keyword":     {FrameAncestors: "self"},
		"control char":         {FrameAncestors: "https://a.example\n"},
		"bad hash":             {ScriptHashes: []string{"sha256-short"}},
		"hash injection":       {ScriptHashes: []string{"sha256-47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU='; x"}},
		"origin with path":     {PublicOrigin: "https://clock.example.org/x"},
		"origin bad scheme":    {PublicOrigin: "ftp://clock.example.org"},
		"origin without host":  {PublicOrigin: "https://"},
		"origin with userinfo": {PublicOrigin: "https://u@clock.example.org"},
	} {
		_, err := NewHeaders(o)
		require.Error(t, err, name)
	}
}

func TestClassOf(t *testing.T) {
	for path, want := range map[string]Class{
		"/":                           Public,
		"/compare":                    Public,
		"/api/v1/servers":             Public,
		"/assets/index-abc.js":        Public,
		"/administrator":              Public,
		"/api/administer":             Public,
		"/admin":                      Admin,
		"/admin/":                     Admin,
		"/admin/users":                Admin,
		"/api/admin":                  Admin,
		"/api/admin/users/1":          Admin,
		"/graph/lab-offset.png":       Image,
		"/graph/x":                    Image, // the route's own 404s are embeddable-class too
		"/graph/":                     Image,
		"/graph":                      Public,
		"/graphs":                     Public,
		"/api/v1/graphs":              Public,
		"/api/v1/servers/1/graph.png": Public,
		"/assets/x.png":               Public,
	} {
		require.Equal(t, want, ClassOf(path), path)
	}
}

func TestHandlerClassifies(t *testing.T) {
	h, err := NewHeaders(Options{})
	require.NoError(t, err)
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	rec := httptest.NewRecorder()
	h.Handler(next).ServeHTTP(rec, httptest.NewRequest("POST", "/api/admin/login", nil))
	require.Equal(t, "DENY", rec.Header().Get("X-Frame-Options"))
	rec = httptest.NewRecorder()
	h.Handler(next).ServeHTTP(rec, httptest.NewRequest("GET", "/server/1", nil))
	require.Empty(t, rec.Header().Get("X-Frame-Options"))
	require.Contains(t, rec.Header().Get("Content-Security-Policy"), "frame-ancestors 'self'")
}

func TestInlineScriptHashes(t *testing.T) {
	html := []byte(`<html><head>
<script>a()</script>
<script src="/x.js"></script>
<SCRIPT type="module" crossorigin>b()</SCRIPT>
<script type="module" crossorigin src="/assets/i.js"></script>
<script data-src="no">c()</script>
</head></html>`)
	got := InlineScriptHashes(html)
	require.Equal(t, []string{sha("a()"), sha("b()"), sha("c()")}, got)
	require.Empty(t, InlineScriptHashes([]byte(`<p>no scripts</p>`)))
	require.Empty(t, InlineScriptHashes([]byte(`<script>unterminated`)))
}

func sha(s string) string {
	sum := sha256.Sum256([]byte(s))
	return "sha256-" + base64.StdEncoding.EncodeToString(sum[:])
}

// themeScriptOpen marks the inline pre-paint theme script in web/index.html.
// The id attribute does not change the hash, which covers the content only.
const themeScriptOpen = `<script id="tt-theme">`

// themeScript extracts the marked inline theme script by plain string
// search, independent of InlineScriptHashes.
func themeScript(t *testing.T, html, what string) string {
	t.Helper()
	i := strings.Index(html, themeScriptOpen)
	require.GreaterOrEqual(t, i, 0, "%s has no %s element", what, themeScriptOpen)
	j := strings.Index(html[i:], "</script>")
	require.Greater(t, j, 0, what)
	return html[i+len(themeScriptOpen) : i+j]
}

// TestThemeScriptHash: the CSP must allow the inline pre-paint theme
// script of web/index.html by hash. The hash is computed at startup from the
// embedded index.html; this test fails if what InlineScriptHashes computes
// is not the SHA-256 of the actual inline script, or if a built index.html
// is embedded and does not carry the same script byte for byte.
func TestThemeScriptHash(t *testing.T) {
	src, err := os.ReadFile("../../web/index.html")
	require.NoError(t, err)
	script := themeScript(t, string(src), "web/index.html")
	require.Contains(t, script, "ticktrace.theme", "this is the theme script")
	want := sha(script)
	require.Equal(t, []string{want}, InlineScriptHashes(src), "exactly one inline script in the source")

	h, err := NewHeaders(Options{ScriptHashes: InlineScriptHashes(src)})
	require.NoError(t, err)
	require.Contains(t, directives(h.CSP(Public))["script-src"], "'"+want+"'")
	require.Contains(t, directives(h.CSP(Admin))["script-src"], "'"+want+"'")

	built, err := fs.ReadFile(web.Dist(), "index.html")
	require.NoError(t, err)
	placeholder, err := os.ReadFile("../web/dist/index.html")
	require.NoError(t, err)
	if bytes.Equal(built, placeholder) {
		// Only the committed placeholder is embedded (no Node build in
		// this tree); it has no scripts at all, which is checked here.
		require.Empty(t, InlineScriptHashes(built))
		t.Log("embedded index.html is the committed placeholder; checked the source only")
		return
	}
	require.Equal(t, script, themeScript(t, string(built), "the built index.html"), "the build must keep the inline script byte for byte")
	require.Equal(t, []string{want}, InlineScriptHashes(built))
}
