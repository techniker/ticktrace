package api

import (
	"io/fs"
	"net/http"
	"regexp"
	"strings"
)

const (
	cacheImmutable = "public, max-age=31536000, immutable"
	// cacheShort is for files under /assets/ without a content hash in the
	// name (licence texts): they change in place on upgrades.
	cacheShort = "public, max-age=3600"
)

// hashedAsset matches the build's content-hashed output directly under
// assets/: "<name>-<8-character hash>.<ext>" for the file types Vite emits
// with a hash. Everything else (sub-directories, .txt) is not hashed.
var hashedAsset = regexp.MustCompile(`^/assets/[^/]+-[A-Za-z0-9_-]{8}\.(?:js|mjs|css|woff2?|ttf|otf|png|jpe?g|gif|svg|webp|avif|ico|wasm|map)$`)

// assetCache returns the Cache-Control value for an /assets/ path.
func assetCache(path string) string {
	if hashedAsset.MatchString(path) {
		return cacheImmutable
	}
	return cacheShort
}

// WithSPA serves the built single-page app from fsys (index.html at its
// root, hashed files under assets/). The app's routes (/, /compare,
// /server/{id}, /clock/{face}, the short kiosk addresses /analog, /led and /digital, /graphs, and the admin area /admin and below)
// all return index.html, which routes in the browser; /assets/* is served
// with long cache headers. The admin paths get the Admin security headers
// (httpsec.ClassOf), including Cache-Control: no-store.
func WithSPA(fsys fs.FS) Option { return func(h *handler) { h.spa = fsys } }

func (h *handler) registerSPA(mux *http.ServeMux) {
	index := func(w http.ResponseWriter, r *http.Request) {
		b, err := fs.ReadFile(h.spa, "index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(b)
	}
	for _, p := range []string{"GET /{$}", "GET /compare", "GET /server/{id}", "GET /clock/{face}", "GET /analog", "GET /led", "GET /digital", "GET /graphs", "GET /admin", "GET /admin/{rest...}"} {
		mux.HandleFunc(p, index)
	}
	files := http.FileServerFS(h.spa)
	mux.HandleFunc("GET /assets/", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/") { // no directory listings
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Cache-Control", assetCache(r.URL.Path))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		files.ServeHTTP(w, r)
	})
}
