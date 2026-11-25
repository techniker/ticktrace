package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"sixtopia.net/ticktrace/internal/auth"
	"sixtopia.net/ticktrace/internal/config"
	"sixtopia.net/ticktrace/internal/graphsvc"
	"sixtopia.net/ticktrace/internal/httpsec"
)

func TestSecurityHeadersHashServedIndex(t *testing.T) {
	script := "\n  document.documentElement.dataset.x = 1;\n"
	dist := fstest.MapFS{"index.html": {Data: []byte("<head><script>" + script + "</script><script type=\"module\" src=\"/assets/i-AAAAAAAA.js\"></script></head>")}}
	sum := sha256.Sum256([]byte(script))
	want := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"

	cfg := config.Config{FrameAncestors: "'self'", PublicOrigin: "https://clock.example.org"}
	h, err := securityHeaders(cfg, auth.NewProxyTrust(nil), dist)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []httpsec.Class{httpsec.Public, httpsec.Admin} {
		csp := h.CSP(c)
		if !strings.Contains(csp, "script-src 'self' "+want+";") {
			t.Errorf("class %d: CSP %q lacks the inline script hash %s", c, csp, want)
		}
		if !strings.Contains(csp, "connect-src 'self' wss://clock.example.org;") {
			t.Errorf("class %d: CSP %q lacks the time WebSocket origin", c, csp)
		}
	}
	rec := httptest.NewRecorder()
	h.Handler(http.NotFoundHandler()).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if got := rec.Header().Get("Content-Security-Policy"); got != h.CSP(httpsec.Public) {
		t.Errorf("public route: enforced CSP = %q, want the full policy", got)
	}
	if rec.Header().Get("Content-Security-Policy-Report-Only") != "" {
		t.Error("public route: Report-Only header without the debugging switch")
	}
	cfg.CSPReportOnly = true
	if h, err = securityHeaders(cfg, auth.NewProxyTrust(nil), dist); err != nil {
		t.Fatal(err)
	}
	rec = httptest.NewRecorder()
	h.Handler(http.NotFoundHandler()).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Header().Get("Content-Security-Policy-Report-Only") != h.CSP(httpsec.Public) {
		t.Error("TICKTRACE_CSP_REPORT_ONLY: the policy is not sent Report-Only")
	}
}

func TestLogWSPerClient(t *testing.T) {
	for _, c := range []struct {
		cfg  config.Config
		want string
	}{
		{config.Config{}, "TICKTRACE_TRUSTED_PROXIES is not set"},
		{config.Config{WSPerClientExplicit: true}, "TICKTRACE_WS_PER_CLIENT_MAX=0"},
		{config.Config{WSPerClientMax: 8}, "cap active"},
	} {
		var buf bytes.Buffer
		logWSPerClient(slog.New(slog.NewTextHandler(&buf, nil)), c.cfg)
		if !strings.Contains(buf.String(), c.want) {
			t.Errorf("log %q lacks %q", buf.String(), c.want)
		}
	}
}

// A Report-Only policy protects nothing: the start says so every time.
func TestWarnCSPReportOnly(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	warnCSPReportOnly(log, config.Config{})
	if buf.Len() != 0 {
		t.Errorf("enforced policy: unexpected log %q", buf.String())
	}
	for range 2 { // not once per process: at every call
		buf.Reset()
		warnCSPReportOnly(log, config.Config{CSPReportOnly: true})
		got := buf.String()
		for _, want := range []string{"level=WARN", "TICKTRACE_CSP_REPORT_ONLY=1", "not enforced", "never"} {
			if !strings.Contains(got, want) {
				t.Errorf("log %q lacks %q", got, want)
			}
		}
	}
}

func TestRoutesSplitAdmin(t *testing.T) {
	tag := func(name string) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Header().Set("X-Route", name) })
	}
	h := routes(tag("admin"), tag("public"))
	for path, want := range map[string]string{
		"/api/admin/csrf":  "admin",
		"/api/admin/login": "admin",
		"/api/admin":       "", // redirected to /api/admin/ (the admin API)
		"/api/v1/servers":  "public",
		"/admin":           "public", // the admin SPA page
		"/":                "public",
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if got := rec.Header().Get("X-Route"); got != want {
			t.Errorf("%s: routed to %q, want %q", path, got, want)
		}
	}
}

// The composed handler gives every path the security headers of its class,
// whichever inner handler answers and whatever that handler sets itself.
func TestSiteHeaderClasses(t *testing.T) {
	headers, err := httpsec.NewHeaders(httpsec.Options{})
	if err != nil {
		t.Fatal(err)
	}
	// Inner handlers that set nothing, and try to weaken what they can.
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=60")
		w.WriteHeader(http.StatusOK)
	})
	h := site(headers, inner, inner)
	for _, tc := range []struct {
		path  string
		class httpsec.Class
	}{
		{"/api/admin/graphs", httpsec.Admin},
		{"/api/admin/graphs/lab/preview.png", httpsec.Admin}, // an image, but an admin response
		{"/admin/graphs", httpsec.Admin},
		{"/", httpsec.Public},
		{"/graphs", httpsec.Public},
		{"/api/v1/graphs", httpsec.Public},
		{"/graph/lab.png", httpsec.Image},
		{"/graph/unknown.png", httpsec.Image},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", tc.path, nil))
		hd := rec.Header()
		if got := hd.Get("X-Content-Type-Options"); got != "nosniff" {
			t.Errorf("%s: X-Content-Type-Options %q", tc.path, got)
		}
		csp, corp, cache := hd.Get("Content-Security-Policy"), hd.Get("Cross-Origin-Resource-Policy"), hd.Get("Cache-Control")
		switch tc.class {
		case httpsec.Admin:
			if csp != headers.CSP(httpsec.Admin) || !strings.Contains(csp, "frame-ancestors 'none'") {
				t.Errorf("%s: not the admin policy: %q", tc.path, csp)
			}
			if cache != "no-store" {
				t.Errorf("%s: Cache-Control %q, want no-store", tc.path, cache)
			}
			if corp == "cross-origin" {
				t.Errorf("%s: an admin response is hot-linkable", tc.path)
			}
		case httpsec.Public:
			if csp != headers.CSP(httpsec.Public) || csp == headers.CSP(httpsec.Admin) {
				t.Errorf("%s: not the public policy: %q", tc.path, csp)
			}
			if corp == "cross-origin" {
				t.Errorf("%s: a page is hot-linkable", tc.path)
			}
			if cache != "public, max-age=60" {
				t.Errorf("%s: Cache-Control %q: the handler's own is kept", tc.path, cache)
			}
		case httpsec.Image:
			if csp != "" || hd.Get("X-Frame-Options") != "" {
				t.Errorf("%s: an image carries a frame restriction: %q", tc.path, csp)
			}
			if corp != "cross-origin" {
				t.Errorf("%s: Cross-Origin-Resource-Policy %q, want cross-origin", tc.path, corp)
			}
			if cache != "public, max-age=60" {
				t.Errorf("%s: Cache-Control %q: the image handler's own is kept", tc.path, cache)
			}
		}
	}
}

// A graph request must end (with a 503 at worst) before the server's write
// timeout cuts the connection.
func TestGraphBudgetBelowWriteTimeout(t *testing.T) {
	budget := graphsvc.RequestBudget(graphsvc.DefaultSlotWait, graphsvc.DefaultRenderTimeout)
	if budget >= serverWriteTimeout {
		t.Fatalf("graph request budget %v must be below the write timeout %v", budget, serverWriteTimeout)
	}
}
