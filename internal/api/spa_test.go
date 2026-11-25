package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"

	"sixtopia.net/ticktrace/internal/httpsec"
)

// Hashed Vite output is immutable for a year; files without a content hash
// (licence texts) change in place and get a short cache.
func TestSPAAssetCaching(t *testing.T) {
	dist := fstest.MapFS{
		"index.html":                                             {Data: []byte("<!doctype html><title>app</title>")},
		"assets/index-yNiNj662.js":                               {Data: []byte("js")},
		"assets/uPlot.esm-BScb58at.js":                           {Data: []byte("js")},
		"assets/index-B1TQaQTc.css":                              {Data: []byte("css")},
		"assets/jetbrains-mono-latin-wght-normal-B9CIFXIH.woff2": {Data: []byte("font")},
		"assets/OFL-JetBrainsMono.txt":                           {Data: []byte("licence")},
		"assets/licences/index.txt":                              {Data: []byte("licence")},
		"assets/licences/svelte-LICENSE.txt":                     {Data: []byte("licence")},
		"assets/licences/abc-B1TQaQTc.js":                        {Data: []byte("not top level")},
		"assets/plain.js":                                        {Data: []byte("js")},
		"assets/notes-B1TQaQTc.txt":                              {Data: []byte("txt is never hashed output")},
	}
	h := New(fixture(), "host", "", WithSPA(dist))
	const immutable = "public, max-age=31536000, immutable"
	const short = "public, max-age=3600"
	for path, want := range map[string]string{
		"/assets/index-yNiNj662.js":                               immutable,
		"/assets/uPlot.esm-BScb58at.js":                           immutable,
		"/assets/index-B1TQaQTc.css":                              immutable,
		"/assets/jetbrains-mono-latin-wght-normal-B9CIFXIH.woff2": immutable,
		"/assets/OFL-JetBrainsMono.txt":                           short,
		"/assets/licences/index.txt":                              short,
		"/assets/licences/svelte-LICENSE.txt":                     short,
		"/assets/licences/abc-B1TQaQTc.js":                        short,
		"/assets/plain.js":                                        short,
		"/assets/notes-B1TQaQTc.txt":                              short,
	} {
		rec := get(t, h, path)
		assert.Equal(t, 200, rec.Code, path)
		assert.Equal(t, want, rec.Header().Get("Cache-Control"), path)
	}
	// A missing file is never cached as immutable.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/assets/index-AAAAAAAA.js", nil))
	assert.Equal(t, 404, rec.Code)
	assert.NotContains(t, rec.Header().Get("Cache-Control"), "immutable")
}

// The admin area is part of the same single-page app: /admin and everything
// below it return index.html (the admin code itself is a separate chunk the
// page loads on these routes only).
func TestSPAAdminRoutes(t *testing.T) {
	dist := fstest.MapFS{"index.html": {Data: []byte("<!doctype html><title>app</title>")}}
	h := New(fixture(), "host", "", WithSPA(dist))
	for _, path := range []string{"/admin", "/admin/", "/admin/login", "/admin/account", "/admin/servers/12"} {
		rec := get(t, h, path)
		assert.Equal(t, 200, rec.Code, path)
		assert.Equal(t, "text/html; charset=utf-8", rec.Header().Get("Content-Type"), path)
		assert.Contains(t, rec.Body.String(), "<title>app</title>", path)
	}
	// Not a prefix match on the name.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/administrator", nil))
	assert.Equal(t, 404, rec.Code)
	// Only GET.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/admin/login", nil))
	assert.Equal(t, 405, rec.Code)
}

// /analog, /led and /digital are short addresses of the kiosk clock.
func TestSPAShortClockRoutes(t *testing.T) {
	dist := fstest.MapFS{"index.html": {Data: []byte("<!doctype html><title>app</title>")}}
	h := New(fixture(), "host", "", WithSPA(dist))
	for _, path := range []string{"/analog", "/led", "/digital"} {
		rec := get(t, h, path)
		assert.Equal(t, 200, rec.Code, path)
		assert.Contains(t, rec.Body.String(), "<title>app</title>", path)
		assert.Equal(t, httpsec.Public, httpsec.ClassOf(path), path)
	}
	assert.Equal(t, 404, get(t, h, "/analogx").Code)
}
