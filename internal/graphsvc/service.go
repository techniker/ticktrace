// Package graphsvc serves the embeddable PNG graphs: GET /graph/{slug}.png
// renders a public graph definition (internal/store graph_definition) with
// internal/graph, and GET /api/v1/graphs lists the public definitions for
// the /graphs gallery.
//
// Caching: one entry per (slug, range, w, h, theme),
// fresh for less than 60 s and only while its version is current. The
// version covers the definition and the identity and visibility of every
// server (a server made private, renamed or made reference re-renders at
// once). At most MaxEntries entries and MaxBytes PNG bytes are kept, least
// recently used out first. Identical concurrent requests share one render.
// At most two renders (data loading included) run at once and at most
// MaxQueue more wait for a slot; a request beyond that, or one that gets no
// slot within SlotWait, is answered 503 with Retry-After. A queued render
// whose every requester has gone is dropped before it takes a slot.
//
// HTTP (RFC 9110/9111): the strong ETag is the quoted hex SHA-256 of the
// PNG bytes, computed once per render; http.ServeContent answers
// If-None-Match and If-Modified-Since with 304 and serves HEAD. Responses
// carry Cache-Control: public, max-age=60 and Age (seconds since the
// render), so a downstream cache keeps the image at most 60 s after it was
// rendered. The image may be hot-linked and framed anywhere:
// Cross-Origin-Resource-Policy cross-origin and no frame restriction.
//
// Query parameters: range (1h, 24h, 7d, 30d, 1y; default the definition's),
// w (320-2000, default 2000), h (200-1200, default 1200), theme (dark, light;
// default dark). A malformed query string, or a malformed or out-of-bounds
// value, is a 400 that says what is allowed: the image is never resized
// silently. Unknown parameter names are ignored. An unknown and a
// non-public slug get the same 404.
//
// Preview renders any definition, public or not, for the admin area
// (GET /api/admin/graphs/{slug}/preview.png, behind a full session). It is
// a method, not a route: nothing of this package serves a non-public
// definition over HTTP.
package graphsvc

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"sixtopia.net/ticktrace/internal/graph"
	"sixtopia.net/ticktrace/internal/httpsec"
	"sixtopia.net/ticktrace/internal/statsapi"
	"sixtopia.net/ticktrace/internal/store"
)

// Cache and concurrency defaults.
const (
	DefaultMaxEntries = 512
	// DefaultMaxBytes bounds the cached PNG bytes. A 2000×1200 graph is
	// typically 100-300 KB, so 512 such entries would exceed it: the byte
	// bound, not the entry count, then limits the memory.
	DefaultMaxBytes = 64 << 20
	// Freshness is the age at which a cached image is rendered again.
	Freshness = 60 * time.Second
	// MaxRenders bounds concurrent renders, as the stats API's builds.
	MaxRenders = 2
	// DefaultMaxQueue bounds the renders waiting for a slot (each distinct
	// cache key queues once). A cache-miss flood beyond it is answered 503
	// at once instead of piling up goroutines and timers.
	DefaultMaxQueue = 16
	// DefaultSlotWait is how long a render waits for a slot. A gallery
	// page loads several cold images at once; a short wait lets them queue
	// instead of failing.
	DefaultSlotWait = 5 * time.Second
	// DefaultRenderTimeout bounds one render, data loading included. A
	// started render does not end when its requesters go away: its result
	// is cached.
	DefaultRenderTimeout = 20 * time.Second
	// retryAfter is the Retry-After of a busy response, in seconds.
	retryAfter = "5"
)

// ErrBusy is returned by a render that got no slot in time or found the
// queue full. A Loader may also wrap it (or statsapi.ErrBusy) to report a
// busy dependency.
var ErrBusy = errors.New("graphsvc: renderer busy")

// ParamError is a refused query parameter of an image request; Msg says
// what is allowed.
type ParamError struct{ Msg string }

func (e *ParamError) Error() string { return e.Msg }

// errAbandoned ends a queued render whose requesters have all gone.
var errAbandoned = errors.New("graphsvc: render abandoned")

// GraphStore reads graph definitions and the servers (for the cache
// version); *store.Store implements it.
type GraphStore interface {
	GetGraph(ctx context.Context, slug string) (store.Graph, error)
	ListGraphs(ctx context.Context) ([]store.Graph, error)
	ListServers(ctx context.Context) ([]store.Server, error)
}

// Input is everything one render needs: the definition (type, title,
// servers, range text, notes; size and theme are filled in by the
// service), the time window, the data and the site name for the footer.
type Input struct {
	Def  graph.Definition
	Win  graph.Window
	Data graph.Data
	Site string
}

// Loader queries the data of a definition over the named range, as of now.
type Loader interface {
	Load(ctx context.Context, g store.Graph, rng string, now time.Time) (Input, error)
}

// HeaderFunc sets the route's security headers on a response.
type HeaderFunc func(w http.ResponseWriter, r *http.Request)

// ImageHeaders returns the HeaderFunc of the image route: the Image class of
// the site's security headers (internal/httpsec), the one definition of
// what an embeddable image carries: nosniff, Referrer-Policy
// strict-origin-when-cross-origin, Cross-Origin-Resource-Policy cross-origin
// (hot-linking needs it) and no frame restriction.
func ImageHeaders(h *httpsec.Headers) HeaderFunc {
	return func(w http.ResponseWriter, r *http.Request) { h.Set(w, r, httpsec.Image) }
}

// defaultHeaders is the Image class of headers built without options (no
// HSTS, which needs the deployment's proxy trust).
func defaultHeaders() HeaderFunc {
	h, err := httpsec.NewHeaders(httpsec.Options{})
	if err != nil {
		panic(err) // the zero Options are valid
	}
	return ImageHeaders(h)
}

// RenderFunc draws an Input as PNG bytes; now is the footer's render time.
type RenderFunc func(in Input, now time.Time) ([]byte, error)

// Render is the default RenderFunc (internal/graph).
func Render(in Input, now time.Time) ([]byte, error) {
	r := graph.Renderer{Site: in.Site, Now: func() time.Time { return now }}
	return r.Render(in.Def, in.Win, in.Data)
}

// Config configures a Service. Graphs and Loader are required.
type Config struct {
	Graphs GraphStore
	Loader Loader
	// Now is the clock of the cache, the data window and the footer
	// (time.Now when nil).
	Now func() time.Time
	// Render draws the image (Render when nil).
	Render RenderFunc
	// Headers sets the route's security headers: ImageHeaders of the
	// site's httpsec.Headers (when nil, of headers without options).
	Headers HeaderFunc
	// MaxEntries, MaxBytes, MaxQueue, SlotWait and RenderTimeout default
	// to the Default* constants when not positive.
	MaxEntries    int
	MaxBytes      int64
	MaxQueue      int
	SlotWait      time.Duration
	RenderTimeout time.Duration
	Log           *slog.Logger
}

type key struct {
	slug, rng string
	w, h      int
	theme     graph.Theme
	bands     bool
}

// flightKey identifies one render: identical requests that see the same
// version share it; a request that sees another version renders its own.
type flightKey struct {
	key
	version string
}

type entry struct {
	k       key
	version string // definition and server visibility the image shows
	gen     uint64 // order of the render's start; a later one wins the slot
	png     []byte
	etag    string
	at      time.Time
}

type flight struct {
	done    chan struct{}
	ctx     context.Context
	cancel  context.CancelFunc
	g       store.Graph
	e       *entry
	err     error
	waiting int
	queued  bool // counted in Service.queued (not started, not ended)
}

// Service renders, caches and serves graphs. It is safe for concurrent use.
type Service struct {
	cfg   Config
	slots chan struct{}

	mu      sync.Mutex
	lru     *list.List // of *entry, front = most recent
	index   map[key]*list.Element
	bytes   int64
	flights map[flightKey]*flight
	queued  int
	gen     uint64
}

// New returns a Service.
func New(cfg Config) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Render == nil {
		cfg.Render = Render
	}
	if cfg.Headers == nil {
		cfg.Headers = defaultHeaders()
	}
	if cfg.MaxEntries <= 0 {
		cfg.MaxEntries = DefaultMaxEntries
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = DefaultMaxBytes
	}
	if cfg.MaxQueue <= 0 {
		cfg.MaxQueue = DefaultMaxQueue
	}
	if cfg.SlotWait <= 0 {
		cfg.SlotWait = DefaultSlotWait
	}
	if cfg.RenderTimeout <= 0 {
		cfg.RenderTimeout = DefaultRenderTimeout
	}
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	return &Service{cfg: cfg, slots: make(chan struct{}, MaxRenders),
		lru: list.New(), index: map[key]*list.Element{}, flights: map[flightKey]*flight{}}
}

// requestTimeout bounds a request: longer than a render's own wait and
// timeout, so a failing render reports its error before the request ends.
func (s *Service) requestTimeout() time.Duration {
	return RequestBudget(s.cfg.SlotWait, s.cfg.RenderTimeout)
}

// RequestBudget is the longest a graph request runs. The HTTP server's
// write timeout must exceed it, or a slow render ends as a dropped
// connection instead of a 503.
func RequestBudget(slotWait, renderTimeout time.Duration) time.Duration {
	return slotWait + renderTimeout + time.Second
}

// Handler serves GET and HEAD /graph/{slug}.png.
func (s *Service) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /graph/{file}", s.servePNG)
	return mux
}

// ListHandler serves GET /api/v1/graphs: the public definitions.
func (s *Service) ListHandler() http.Handler { return http.HandlerFunc(s.serveList) }

func (s *Service) plain(w http.ResponseWriter, r *http.Request, code int, msg string) {
	s.cfg.Headers(w, r)
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(code)
	_, _ = fmt.Fprintln(w, msg)
}

func (s *Service) notFound(w http.ResponseWriter, r *http.Request) {
	s.plain(w, r, http.StatusNotFound, "not found")
}

func (s *Service) busy(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Retry-After", retryAfter)
	s.plain(w, r, http.StatusServiceUnavailable, "graph renderer busy, retry later")
}

// params is a parsed, validated query; rng "" means the definition's.
type params struct {
	rng   string
	w, h  int
	theme graph.Theme
	bands bool // graph.Definition.Bands
}

func intParam(q url.Values, name string, lo, hi, def int) (int, error) {
	if !q.Has(name) {
		return def, nil
	}
	v := q.Get(name)
	n, err := strconv.ParseInt(v, 10, 32)
	if err != nil {
		return 0, &ParamError{fmt.Sprintf("invalid '%s': want an integer from %d to %d (px)", name, lo, hi)}
	}
	if n < int64(lo) || n > int64(hi) {
		return 0, &ParamError{fmt.Sprintf("'%s' out of bounds: want %d to %d px (out-of-bounds sizes are rejected, not clamped)", name, lo, hi)}
	}
	return int(n), nil
}

// parseParams parses the raw query. A query url.ParseQuery rejects (a bad
// percent-escape, a ';' separator) is an error, not a silently dropped
// parameter. Every error is a *ParamError.
func parseParams(rawQuery string) (params, error) {
	var p params
	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		return p, &ParamError{"malformed query string: want name=value pairs separated by '&' (range, w, h, theme, bands)"}
	}
	if q.Has("range") {
		p.rng = q.Get("range")
		if !slices.Contains(store.GraphRanges, p.rng) {
			return p, &ParamError{fmt.Sprintf("invalid 'range': want one of %s", strings.Join(store.GraphRanges, ", "))}
		}
	}
	if p.w, err = intParam(q, "w", graph.MinWidth, graph.MaxWidth, graph.DefaultWidth); err != nil {
		return p, err
	}
	if p.h, err = intParam(q, "h", graph.MinHeight, graph.MaxHeight, graph.DefaultHeight); err != nil {
		return p, err
	}
	p.theme = graph.ThemeDark
	if q.Has("theme") {
		switch t := graph.Theme(q.Get("theme")); t {
		case graph.ThemeDark, graph.ThemeLight:
			p.theme = t
		default:
			return p, &ParamError{"invalid 'theme': want dark or light"}
		}
	}
	if q.Has("bands") {
		switch q.Get("bands") {
		case "0":
		case "1":
			p.bands = true
		default:
			return p, &ParamError{"invalid 'bands': want 0 or 1"}
		}
	}
	return p, nil
}

// version fingerprints what an image of g shows besides its data: the
// definition and, for every server, its id, label, visibility and
// reference flag (a comparison names reference servers outside the
// definition).
func version(g store.Graph, servers []store.Server) string {
	h := sha256.New()
	fmt.Fprintf(h, "%d\x00%s\x00%v\x00%s\x00%q\x00%v\x00", g.ID, g.Type, g.ServerIDs, g.DefaultRange, g.Title, g.Public)
	ss := slices.Clone(servers)
	slices.SortFunc(ss, func(a, b store.Server) int { return int(a.ID - b.ID) })
	for _, sv := range ss {
		fmt.Fprintf(h, "%d\x00%q\x00%v\x00%v\x00", sv.ID, sv.Label, sv.Public, sv.IsReference)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func (s *Service) servePNG(w http.ResponseWriter, r *http.Request) {
	slug, ok := strings.CutSuffix(r.PathValue("file"), ".png")
	if !ok || !store.ValidSlug(slug) {
		s.notFound(w, r)
		return
	}
	// The query is checked before the lookup: a 400 says nothing about
	// whether the slug exists.
	p, err := parseParams(r.URL.RawQuery)
	if err != nil {
		s.plain(w, r, http.StatusBadRequest, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.requestTimeout())
	defer cancel()
	g, err := s.cfg.Graphs.GetGraph(ctx, slug)
	if errors.Is(err, store.ErrGraphNotFound) || (err == nil && !g.Public) {
		s.notFound(w, r) // identical for unknown and non-public
		return
	}
	var servers []store.Server
	if err == nil {
		servers, err = s.cfg.Graphs.ListServers(ctx)
	}
	if err != nil {
		if r.Context().Err() != nil {
			return
		}
		s.cfg.Log.Error("graph: get definition", "slug", slug, "err", err)
		s.plain(w, r, http.StatusInternalServerError, "internal error")
		return
	}
	if p.rng == "" {
		p.rng = g.DefaultRange
	}
	k := key{slug: slug, rng: p.rng, w: p.w, h: p.h, theme: p.theme, bands: p.bands}
	e, err := s.get(ctx, flightKey{k, version(g, servers)}, g)
	switch {
	case err == nil:
	case r.Context().Err() != nil:
		return // the client has gone: nobody to answer
	case ctx.Err() != nil:
		// The request's own deadline: the client is still there.
		s.cfg.Log.Warn("graph: request timed out", "slug", slug, "range", p.rng, "timeout", s.requestTimeout())
		s.busy(w, r)
		return
	case errors.Is(err, ErrBusy) || errors.Is(err, statsapi.ErrBusy):
		s.busy(w, r)
		return
	default:
		s.cfg.Log.Error("graph: render", "slug", slug, "range", p.rng, "w", p.w, "h", p.h, "err", err)
		s.plain(w, r, http.StatusInternalServerError, "internal error")
		return
	}
	s.cfg.Headers(w, r)
	h := w.Header()
	h.Set("Content-Type", "image/png")
	h.Set("Cache-Control", "public, max-age=60")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Disposition", `inline; filename="`+slug+`.png"`)
	h.Set("ETag", e.etag)
	// Age (RFC 9111 §5.1) counts against max-age downstream, so a cache
	// that receives an image rendered 50 s ago keeps it 10 s more.
	h.Set("Age", strconv.FormatInt(int64(max(s.cfg.Now().Sub(e.at), 0)/time.Second), 10))
	http.ServeContent(w, r, "", e.at, bytes.NewReader(e.png))
}

// Preview renders the definition with the given slug, public or not, with
// the query parameters of the image route (rawQuery; unknown names are
// ignored). It is for the admin area's preview: the caller must have
// checked that the requester may see non-public definitions. The image
// comes from the same cache and render slots as the public route; a cache
// entry is never served by the public route unless the definition is
// public at that moment, since the public route checks that on every
// request before it looks at the cache.
//
// Errors: store.ErrGraphNotFound, a *ParamError, ErrBusy (no render slot;
// statsapi.ErrBusy from the loader likewise), ctx's error, or an internal
// one.
func (s *Service) Preview(ctx context.Context, slug, rawQuery string) ([]byte, error) {
	if !store.ValidSlug(slug) {
		return nil, store.ErrGraphNotFound
	}
	p, err := parseParams(rawQuery)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.requestTimeout())
	defer cancel()
	g, err := s.cfg.Graphs.GetGraph(ctx, slug)
	if err != nil {
		return nil, err
	}
	servers, err := s.cfg.Graphs.ListServers(ctx)
	if err != nil {
		return nil, err
	}
	if p.rng == "" {
		p.rng = g.DefaultRange
	}
	e, err := s.get(ctx, flightKey{key{slug: slug, rng: p.rng, w: p.w, h: p.h, theme: p.theme, bands: p.bands}, version(g, servers)}, g)
	if err != nil {
		if errors.Is(err, statsapi.ErrBusy) {
			return nil, fmt.Errorf("%w: %w", ErrBusy, err)
		}
		return nil, err
	}
	return e.png, nil
}

// get returns a fresh cached image or renders one, sharing the render with
// identical concurrent requests (same key and version).
func (s *Service) get(ctx context.Context, fk flightKey, g store.Graph) (*entry, error) {
	s.mu.Lock()
	if el, ok := s.index[fk.key]; ok {
		e := el.Value.(*entry)
		if s.cfg.Now().Sub(e.at) < Freshness && e.version == fk.version {
			s.lru.MoveToFront(el)
			s.mu.Unlock()
			return e, nil
		}
	}
	f, ok := s.flights[fk]
	if !ok {
		if s.queued >= s.cfg.MaxQueue {
			s.mu.Unlock()
			return nil, ErrBusy
		}
		s.gen++
		fctx, cancel := context.WithTimeout(context.Background(), s.cfg.RenderTimeout+s.cfg.SlotWait)
		f = &flight{done: make(chan struct{}), ctx: fctx, cancel: cancel, g: g, queued: true,
			e: &entry{k: fk.key, version: fk.version, gen: s.gen}}
		s.flights[fk] = f
		s.queued++
		go s.run(fk, f)
	}
	f.waiting++
	s.mu.Unlock()

	select {
	case <-f.done:
	case <-ctx.Done():
	}
	s.mu.Lock()
	f.waiting--
	if f.waiting == 0 && f.queued {
		// Nobody waits for a render that has not started: drop it before
		// it takes a slot, and let a later request start afresh.
		f.cancel()
		if s.flights[fk] == f {
			delete(s.flights, fk)
		}
	}
	s.mu.Unlock()
	select {
	case <-f.done:
		if f.err != nil {
			return nil, f.err
		}
		return f.e, nil
	default:
		return nil, ctx.Err()
	}
}

// dequeueLocked takes f out of the queue count once.
func (s *Service) dequeueLocked(f *flight) {
	if f.queued {
		f.queued = false
		s.queued--
	}
}

// run renders flight f in its own goroutine (it outlives a requester that
// goes away once started), publishes the outcome and caches a success
// unless a later render of the key is cached already. A panic in the
// renderer is logged with its stack and becomes an error for every waiter,
// never a crash.
func (s *Service) run(fk flightKey, f *flight) {
	defer func() {
		if p := recover(); p != nil {
			s.cfg.Log.Error("graph: render panic", "slug", fk.slug, "range", fk.rng, "w", fk.w, "h", fk.h,
				"theme", fk.theme, "panic", fmt.Sprint(p), "stack", string(debug.Stack()))
			f.err = fmt.Errorf("graphsvc: render panic: %v", p)
		}
		f.cancel()
		s.mu.Lock()
		s.dequeueLocked(f)
		if s.flights[fk] == f {
			delete(s.flights, fk)
		}
		if f.err == nil {
			el, ok := s.index[fk.key]
			if !ok || el.Value.(*entry).gen < f.e.gen {
				if ok {
					s.removeLocked(el)
				}
				s.index[fk.key] = s.lru.PushFront(f.e)
				s.bytes += int64(len(f.e.png))
				for s.lru.Len() > s.cfg.MaxEntries || (s.bytes > s.cfg.MaxBytes && s.lru.Len() > 0) {
					s.removeLocked(s.lru.Back())
				}
			}
		}
		s.mu.Unlock()
		close(f.done)
	}()
	timer := time.NewTimer(s.cfg.SlotWait)
	defer timer.Stop()
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	case <-timer.C:
		f.err = ErrBusy
		return
	case <-f.ctx.Done():
		f.err = errAbandoned
		return
	}
	s.mu.Lock()
	abandoned := f.ctx.Err() != nil
	if !abandoned {
		s.dequeueLocked(f) // started: it now runs to the end and is cached
	}
	s.mu.Unlock()
	if abandoned {
		f.err = errAbandoned
		return
	}
	// The render's own timeout starts with the render.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(f.ctx), s.cfg.RenderTimeout)
	defer cancel()
	now := s.cfg.Now()
	in, err := s.cfg.Loader.Load(ctx, f.g, fk.rng, now)
	if err != nil {
		f.err = err
		return
	}
	in.Def.Range = cmpOr(in.Def.Range, fk.rng)
	in.Def.Width, in.Def.Height, in.Def.Theme, in.Def.Bands = fk.w, fk.h, fk.theme, fk.bands
	b, err := s.cfg.Render(in, now)
	if err != nil {
		f.err = err
		return
	}
	sum := sha256.Sum256(b)
	f.e.png, f.e.etag, f.e.at = b, `"`+hex.EncodeToString(sum[:])+`"`, now
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func (s *Service) removeLocked(el *list.Element) {
	e := el.Value.(*entry)
	s.lru.Remove(el)
	delete(s.index, e.k)
	s.bytes -= int64(len(e.png))
}

// cacheStats returns the number of cached entries and their PNG bytes.
func (s *Service) cacheStats() (int, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lru.Len(), s.bytes
}

// waiters returns the number of requests waiting on renders (tests).
func (s *Service) waiters() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, f := range s.flights {
		n += f.waiting
	}
	return n
}

// pending returns the number of renders in flight and queued (tests).
func (s *Service) pending() (flights, queued int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.flights), s.queued
}

type listJSON struct {
	Slug         string `json:"slug"`
	Title        string `json:"title"`
	Type         string `json:"type"`
	DefaultRange string `json:"default_range"`
	URL          string `json:"url"`
}

// serveList lists the public definitions (no server ids: the gallery needs
// only what the image URL and its caption carry).
func (s *Service) serveList(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	all, err := s.cfg.Graphs.ListGraphs(ctx)
	if err != nil {
		s.cfg.Log.Error("graph: list definitions", "err", err)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"internal error"}` + "\n"))
		return
	}
	out := make([]listJSON, 0, len(all))
	for _, g := range all {
		if g.Public {
			out = append(out, listJSON{Slug: g.Slug, Title: g.Title, Type: g.Type, DefaultRange: g.DefaultRange, URL: "/graph/" + g.Slug + ".png"})
		}
	}
	b, _ := json.Marshal(out)
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(append(b, '\n'))
}
