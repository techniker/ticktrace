package graphsvc

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image/png"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/graph"
	"sixtopia.net/ticktrace/internal/httpsec"
	"sixtopia.net/ticktrace/internal/store"
)

// fakeGraphs is an in-memory GraphStore.
type fakeGraphs struct {
	mu      sync.Mutex
	g       map[string]store.Graph
	servers []store.Server
}

func (f *fakeGraphs) ListServers(context.Context) ([]store.Server, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.servers), nil
}

func (f *fakeGraphs) setServerPublic(id int64, public bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := range f.servers {
		if f.servers[i].ID == id {
			f.servers[i].Public = public
		}
	}
}

func (f *fakeGraphs) GetGraph(_ context.Context, slug string) (store.Graph, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	g, ok := f.g[slug]
	if !ok {
		return store.Graph{}, store.ErrGraphNotFound
	}
	return g, nil
}

func (f *fakeGraphs) ListGraphs(context.Context) ([]store.Graph, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []store.Graph
	for _, s := range []string{"lab-offset", "private-one", "zz-temp"} {
		if g, ok := f.g[s]; ok {
			out = append(out, g)
		}
	}
	return out, nil
}

func (f *fakeGraphs) set(g store.Graph) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.g[g.Slug] = g
}

// fakeLoader returns a small offset series and records the requests.
type fakeLoader struct {
	mu     sync.Mutex
	ranges []string
	err    error
}

func (l *fakeLoader) Load(_ context.Context, g store.Graph, rng string, now time.Time) (Input, error) {
	l.mu.Lock()
	l.ranges = append(l.ranges, rng)
	err := l.err
	l.mu.Unlock()
	if err != nil {
		return Input{}, err
	}
	to := now.UnixNano()
	from := to - int64(time.Hour)
	var pts []graph.ValuePoint
	for i := range 10 {
		pts = append(pts, graph.ValuePoint{TNs: from + int64(i)*64e9, ValueNs: int64(1000 * i), UNs: 500})
	}
	return Input{
		Def:  graph.Definition{Type: graph.Type(g.Type), Title: g.Title, Range: rng},
		Win:  graph.Window{FromNs: from, ToNs: to},
		Data: graph.OffsetData{Series: []graph.TimeSeries{{Label: "a", Raw: pts, IntervalS: 64}}},
		Site: "Test site",
	}, nil
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func newFixture(t *testing.T, opts ...func(*Config)) (*Service, *fakeGraphs, *fakeLoader, *clock) {
	t.Helper()
	gs := &fakeGraphs{g: map[string]store.Graph{
		"lab-offset":  {ID: 1, Slug: "lab-offset", Type: "offset", ServerIDs: []int64{1}, DefaultRange: "24h", Title: "Lab offset", Public: true},
		"private-one": {ID: 2, Slug: "private-one", Type: "offset", ServerIDs: []int64{1}, DefaultRange: "1h", Title: "Hidden", Public: false},
		"zz-temp":     {ID: 3, Slug: "zz-temp", Type: "temperature", ServerIDs: []int64{1}, DefaultRange: "7d", Title: "Temp", Public: true},
	}, servers: []store.Server{{ID: 1, Label: "a", Public: true}, {ID: 2, Label: "b", Public: true}}}
	ld := &fakeLoader{}
	ck := &clock{t: time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)}
	cfg := Config{Graphs: gs, Loader: ld, Now: ck.now}
	for _, o := range opts {
		o(&cfg)
	}
	return New(cfg), gs, ld, ck
}

func get(t *testing.T, h http.Handler, method, target string, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, nil)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestPNGHeaders(t *testing.T) {
	svc, _, _, _ := newFixture(t)
	rec := get(t, svc.Handler(), "GET", "/graph/lab-offset.png?w=640&h=300&theme=light&range=1h", nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	body := rec.Body.Bytes()
	sum := sha256.Sum256(body)
	want := map[string]string{
		"Content-Type":                 "image/png",
		"Cache-Control":                "public, max-age=60",
		"X-Content-Type-Options":       "nosniff",
		"Content-Disposition":          `inline; filename="lab-offset.png"`,
		"Cross-Origin-Resource-Policy": "cross-origin",
		"Referrer-Policy":              "strict-origin-when-cross-origin",
		"Etag":                         `"` + hex.EncodeToString(sum[:]) + `"`,
		"Content-Length":               fmt.Sprint(len(body)),
	}
	for k, v := range want {
		assert.Equal(t, v, rec.Header().Get(k), k)
	}
	// No frame restriction: the image may be embedded anywhere.
	for _, k := range []string{"X-Frame-Options", "Content-Security-Policy", "Content-Security-Policy-Report-Only", "Cross-Origin-Opener-Policy"} {
		assert.Empty(t, rec.Header().Values(k), k)
	}
	img, err := png.Decode(bytes.NewReader(body))
	require.NoError(t, err)
	assert.Equal(t, 640, img.Bounds().Dx())
	assert.Equal(t, 300, img.Bounds().Dy())
}

func TestPNGHeadersOverrideFramePolicy(t *testing.T) {
	// A site-wide middleware that set a frame policy before the handler ran
	// must not leave it on the image.
	svc, _, _, _ := newFixture(t)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'self'")
		w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
		svc.Handler().ServeHTTP(w, r)
	})
	rec := get(t, h, "GET", "/graph/lab-offset.png", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Empty(t, rec.Header().Get("X-Frame-Options"))
	assert.Empty(t, rec.Header().Get("Content-Security-Policy"))
	assert.Equal(t, "cross-origin", rec.Header().Get("Cross-Origin-Resource-Policy"))
}

// The image route behind the site's security headers, CSP enforced and HSTS
// on: the PNG carries the Image class and nothing of the page classes.
func TestPNGHeadersFromSiteSecurityHeaders(t *testing.T) {
	site, err := httpsec.NewHeaders(httpsec.Options{HSTS: true,
		IsHTTPS: func(*http.Request) bool { return true }})
	require.NoError(t, err)
	svc, _, _, _ := newFixture(t, func(c *Config) { c.Headers = ImageHeaders(site) })
	h := site.Handler(svc.Handler())
	for _, target := range []string{"/graph/lab-offset.png", "/graph/nope.png", "/graph/lab-offset.png?w=1"} {
		rec := get(t, h, "GET", target, nil)
		hd := rec.Header()
		assert.Equal(t, "cross-origin", hd.Get("Cross-Origin-Resource-Policy"), target)
		assert.Equal(t, "nosniff", hd.Get("X-Content-Type-Options"), target)
		assert.Equal(t, "strict-origin-when-cross-origin", hd.Get("Referrer-Policy"), target)
		assert.Equal(t, httpsec.HSTSValue, hd.Get("Strict-Transport-Security"), target)
		for _, k := range []string{"X-Frame-Options", "Content-Security-Policy", "Content-Security-Policy-Report-Only", "Cross-Origin-Opener-Policy"} {
			assert.Empty(t, hd.Values(k), "%s %s", target, k)
		}
	}
	rec := get(t, h, "GET", "/graph/lab-offset.png", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "public, max-age=60", rec.Header().Get("Cache-Control"))
	assert.Equal(t, "0", rec.Header().Get("Age"))
	assert.Equal(t, `inline; filename="lab-offset.png"`, rec.Header().Get("Content-Disposition"))
}

func TestPNGHeadersInterface(t *testing.T) {
	// The route headers come from one replaceable function (ImageHeaders
	// of the site's httpsec.Headers in production).
	called := 0
	svc, _, _, _ := newFixture(t, func(c *Config) {
		c.Headers = func(w http.ResponseWriter, r *http.Request) {
			called++
			w.Header().Set("X-Test-Class", "image")
		}
	})
	rec := get(t, svc.Handler(), "GET", "/graph/lab-offset.png", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, 1, called)
	assert.Equal(t, "image", rec.Header().Get("X-Test-Class"))
	rec = get(t, svc.Handler(), "GET", "/graph/nope.png", nil)
	assert.Equal(t, 2, called, "error responses get the route headers too")
}

func TestPNGConditional(t *testing.T) {
	svc, _, _, _ := newFixture(t)
	h := svc.Handler()
	first := get(t, h, "GET", "/graph/lab-offset.png", nil)
	require.Equal(t, http.StatusOK, first.Code)
	etag := first.Header().Get("ETag")
	require.NotEmpty(t, etag)

	second := get(t, h, "GET", "/graph/lab-offset.png", nil)
	assert.Equal(t, etag, second.Header().Get("ETag"), "same cached bytes, same ETag")
	assert.Equal(t, first.Body.Bytes(), second.Body.Bytes())

	nm := get(t, h, "GET", "/graph/lab-offset.png", map[string]string{"If-None-Match": etag})
	assert.Equal(t, http.StatusNotModified, nm.Code)
	assert.Empty(t, nm.Body.Bytes())
	assert.Equal(t, etag, nm.Header().Get("ETag"))
	assert.Equal(t, "public, max-age=60", nm.Header().Get("Cache-Control"))

	other := get(t, h, "GET", "/graph/lab-offset.png", map[string]string{"If-None-Match": `"deadbeef"`})
	assert.Equal(t, http.StatusOK, other.Code)

	// HEAD with If-None-Match also answers 304.
	hn := get(t, h, "HEAD", "/graph/lab-offset.png", map[string]string{"If-None-Match": etag})
	assert.Equal(t, http.StatusNotModified, hn.Code)
}

func TestETagStableForIdenticalBytes(t *testing.T) {
	// A re-render after expiry that produces the same bytes keeps the ETag.
	var calls atomic.Int32
	svc, _, _, ck := newFixture(t, func(c *Config) {
		c.Render = func(Input, time.Time) ([]byte, error) { calls.Add(1); return []byte("\x89PNG fixed"), nil }
	})
	h := svc.Handler()
	a := get(t, h, "GET", "/graph/lab-offset.png", nil)
	ck.add(2 * time.Minute)
	b := get(t, h, "GET", "/graph/lab-offset.png", nil)
	assert.EqualValues(t, 2, calls.Load())
	assert.Equal(t, a.Header().Get("ETag"), b.Header().Get("ETag"))
	sum := sha256.Sum256([]byte("\x89PNG fixed"))
	assert.Equal(t, `"`+hex.EncodeToString(sum[:])+`"`, a.Header().Get("ETag"))
}

func TestPNGHead(t *testing.T) {
	svc, _, _, _ := newFixture(t)
	g := get(t, svc.Handler(), "GET", "/graph/lab-offset.png", nil)
	hd := get(t, svc.Handler(), "HEAD", "/graph/lab-offset.png", nil)
	require.Equal(t, http.StatusOK, hd.Code)
	assert.Empty(t, hd.Body.Bytes())
	assert.Equal(t, "image/png", hd.Header().Get("Content-Type"))
	assert.Equal(t, g.Header().Get("ETag"), hd.Header().Get("ETag"))
	assert.Equal(t, g.Header().Get("Content-Length"), hd.Header().Get("Content-Length"))
}

func TestPNGMethods(t *testing.T) {
	svc, _, _, _ := newFixture(t)
	for _, m := range []string{"POST", "PUT", "DELETE", "PATCH"} {
		rec := get(t, svc.Handler(), m, "/graph/lab-offset.png", nil)
		assert.Equal(t, http.StatusMethodNotAllowed, rec.Code, m)
	}
}

func TestPNGNotFoundIdentical(t *testing.T) {
	svc, _, _, _ := newFixture(t)
	h := svc.Handler()
	unknown := get(t, h, "GET", "/graph/does-not-exist.png", nil)
	private := get(t, h, "GET", "/graph/private-one.png", nil)
	require.Equal(t, http.StatusNotFound, unknown.Code)
	assert.Equal(t, unknown.Code, private.Code)
	assert.Equal(t, unknown.Body.String(), private.Body.String())
	assert.Equal(t, unknown.Header(), private.Header())
	// With parameters as well (valid ones; the slug is not revealed by a 400).
	u2 := get(t, h, "GET", "/graph/does-not-exist.png?range=7d&w=900", nil)
	p2 := get(t, h, "GET", "/graph/private-one.png?range=7d&w=900", nil)
	assert.Equal(t, u2.Code, p2.Code)
	assert.Equal(t, u2.Body.String(), p2.Body.String())
	assert.Equal(t, u2.Header(), p2.Header())
	for _, p := range []string{"/graph/lab-offset", "/graph/lab-offset.PNG", "/graph/Lab-Offset.png", "/graph/.png", "/graph/lab_offset.png", "/graph/lab-offset.png.png"} {
		rec := get(t, h, "GET", p, nil)
		assert.Equal(t, http.StatusNotFound, rec.Code, p)
	}
}

func TestGraphBounds(t *testing.T) {
	svc, _, _, _ := newFixture(t)
	h := svc.Handler()
	cases := []struct {
		q    string
		code int
		msg  string
	}{
		{"w=319", 400, "'w' out of bounds"},
		{"w=320", 200, ""},
		{"w=2000", 200, ""},
		{"w=2001", 400, "'w' out of bounds"},
		{"h=199", 400, "'h' out of bounds"},
		{"h=200", 200, ""},
		{"h=1200", 200, ""},
		{"h=1201", 400, "'h' out of bounds"},
		{"w=abc", 400, "invalid 'w'"},
		{"h=4e2", 400, "invalid 'h'"},
		{"w=", 400, "invalid 'w'"},
		{"w=800.5", 400, "invalid 'w'"},
		{"w=0", 400, "'w' out of bounds"},
		{"w=-800", 400, "'w' out of bounds"},
		{"w=99999999999999999999", 400, "invalid 'w'"},
		{"range=2d", 400, "invalid 'range'"},
		{"range=", 400, "invalid 'range'"},
		{"theme=blue", 400, "invalid 'theme'"},
		{"bands=yes", 400, "invalid 'bands'"},
		{"bands=", 400, "invalid 'bands'"},
		{"bands=0", 200, ""},
		{"bands=1", 200, ""},
		{"range=1y&theme=dark&w=1000&h=500", 200, ""},
	}
	for _, c := range cases {
		rec := get(t, h, "GET", "/graph/lab-offset.png?"+c.q, nil)
		assert.Equal(t, c.code, rec.Code, c.q)
		if c.code == 400 {
			assert.Contains(t, rec.Body.String(), c.msg, c.q)
			assert.Equal(t, "text/plain; charset=utf-8", rec.Header().Get("Content-Type"), c.q)
			assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"), c.q)
		}
		if c.code == 200 {
			img, err := png.Decode(rec.Body)
			require.NoError(t, err, c.q)
			wantW, wantH := 2000, 1200 // no w or h: the highest resolution
			_, _ = fmt.Sscanf(paramOr(c.q, "w", "2000"), "%d", &wantW)
			_, _ = fmt.Sscanf(paramOr(c.q, "h", "1200"), "%d", &wantH)
			assert.Equal(t, wantW, img.Bounds().Dx(), c.q)
			assert.Equal(t, wantH, img.Bounds().Dy(), c.q)
		}
	}
}

func paramOr(q, k, def string) string {
	for _, kv := range strings.Split(q, "&") {
		if v, ok := strings.CutPrefix(kv, k+"="); ok {
			return v
		}
	}
	return def
}

func TestGraphBusy(t *testing.T) {
	base := runtime.NumGoroutine()
	release := make(chan struct{})
	started := make(chan struct{}, 4)
	svc, _, _, _ := newFixture(t, func(c *Config) {
		c.SlotWait = 50 * time.Millisecond
		c.Render = func(in Input, _ time.Time) ([]byte, error) {
			started <- struct{}{}
			<-release
			return []byte("png-" + in.Def.Range), nil
		}
	})
	srv := httptest.NewServer(svc.Handler())
	defer srv.Close()

	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i, r := range []string{"1h", "24h"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := http.Get(srv.URL + "/graph/lab-offset.png?range=" + r)
			if err == nil {
				codes[i] = resp.StatusCode
				_ = resp.Body.Close()
			}
		}()
	}
	<-started
	<-started // both render slots are taken

	resp, err := http.Get(srv.URL + "/graph/lab-offset.png?range=7d")
	require.NoError(t, err)
	body := new(bytes.Buffer)
	_, _ = body.ReadFrom(resp.Body)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	assert.Equal(t, "5", resp.Header.Get("Retry-After"))
	assert.Contains(t, body.String(), "busy")
	assert.Empty(t, resp.Header.Get("ETag"))

	close(release)
	wg.Wait()
	assert.Equal(t, []int{200, 200}, codes)

	// Errors are not cached: once a slot is free the same request renders.
	rec := get(t, svc.Handler(), "GET", "/graph/lab-offset.png?range=7d", nil)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "png-7d", rec.Body.String())

	srv.Close()
	http.DefaultClient.CloseIdleConnections()
	assertNoLeak(t, base)
}

func assertNoLeak(t *testing.T, base int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for runtime.NumGoroutine() > base && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	assert.LessOrEqual(t, runtime.NumGoroutine(), base, "goroutines leaked")
}

func TestGraphBusyClientGone(t *testing.T) {
	// A waiter whose client goes away returns; the render still finishes
	// and is cached, and nothing is left running.
	base := runtime.NumGoroutine()
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	var calls atomic.Int32
	svc, _, _, _ := newFixture(t, func(c *Config) {
		c.Render = func(Input, time.Time) ([]byte, error) {
			calls.Add(1)
			started <- struct{}{}
			<-release
			return []byte("png"), nil
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest("GET", "/graph/lab-offset.png", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { svc.Handler().ServeHTTP(rec, req); close(done) }()
	<-started
	cancel()
	<-done
	// Nothing is written for a client that has gone.
	assert.Empty(t, rec.Body.Bytes())
	assert.Empty(t, rec.Header())
	close(release)
	assertNoLeak(t, base)
	again := get(t, svc.Handler(), "GET", "/graph/lab-offset.png", nil)
	assert.Equal(t, http.StatusOK, again.Code)
	assert.EqualValues(t, 1, calls.Load(), "the finished render was cached")
}

func TestCacheStaleness(t *testing.T) {
	var calls atomic.Int32
	svc, _, _, ck := newFixture(t, func(c *Config) {
		c.Render = func(Input, time.Time) ([]byte, error) {
			n := calls.Add(1)
			return fmt.Appendf(nil, "png %d", n), nil
		}
	})
	h := svc.Handler()
	get(t, h, "GET", "/graph/lab-offset.png", nil)
	assert.EqualValues(t, 1, calls.Load())
	ck.add(59 * time.Second)
	rec := get(t, h, "GET", "/graph/lab-offset.png", nil)
	assert.Equal(t, "png 1", rec.Body.String())
	ck.add(time.Second) // exactly 60 s old: no longer fresh
	rec = get(t, h, "GET", "/graph/lab-offset.png", nil)
	assert.Equal(t, "png 2", rec.Body.String())
	assert.EqualValues(t, 2, calls.Load())
	ck.add(30 * time.Second)
	get(t, h, "GET", "/graph/lab-offset.png", nil)
	assert.EqualValues(t, 2, calls.Load())
}

func TestCacheDefinitionChange(t *testing.T) {
	var calls atomic.Int32
	svc, gs, _, _ := newFixture(t, func(c *Config) {
		c.Render = func(in Input, _ time.Time) ([]byte, error) {
			calls.Add(1)
			return []byte(in.Def.Title), nil
		}
	})
	h := svc.Handler()
	assert.Equal(t, "Lab offset", get(t, h, "GET", "/graph/lab-offset.png", nil).Body.String())
	g, _ := gs.GetGraph(context.Background(), "lab-offset")
	g.Title = "Renamed"
	gs.set(g)
	assert.Equal(t, "Renamed", get(t, h, "GET", "/graph/lab-offset.png", nil).Body.String(), "a changed definition is re-rendered at once")
	g.Public = false
	gs.set(g)
	assert.Equal(t, http.StatusNotFound, get(t, h, "GET", "/graph/lab-offset.png", nil).Code, "unpublishing takes effect at once")
}

func TestCacheKeyAndDefaults(t *testing.T) {
	var calls atomic.Int32
	svc, _, ld, _ := newFixture(t, func(c *Config) {
		c.Render = func(in Input, _ time.Time) ([]byte, error) {
			calls.Add(1)
			return fmt.Appendf(nil, "%s %s %dx%d bands=%v", in.Def.Range, in.Def.Theme, in.Def.Width, in.Def.Height, in.Def.Bands), nil
		}
	})
	h := svc.Handler()
	assert.Equal(t, "24h dark 2000x1200 bands=false", get(t, h, "GET", "/graph/lab-offset.png", nil).Body.String())
	// The explicit defaults share the entry.
	assert.Equal(t, "24h dark 2000x1200 bands=false", get(t, h, "GET", "/graph/lab-offset.png?range=24h&theme=dark&w=2000&h=1200&bands=0", nil).Body.String())
	assert.EqualValues(t, 1, calls.Load())
	assert.Equal(t, []string{"24h"}, ld.ranges, "the definition's default range is used")
	// Every key component splits the cache.
	for _, q := range []string{"range=1h", "theme=light", "w=801", "h=401"} {
		get(t, h, "GET", "/graph/lab-offset.png?"+q, nil)
	}
	assert.EqualValues(t, 5, calls.Load())
	assert.Equal(t, "24h dark 2000x1200 bands=true", get(t, h, "GET", "/graph/lab-offset.png?bands=1", nil).Body.String())
	assert.EqualValues(t, 6, calls.Load())
	assert.Equal(t, "7d dark 2000x1200 bands=false", get(t, h, "GET", "/graph/zz-temp.png", nil).Body.String())
}

func TestCacheLRUBound(t *testing.T) {
	var calls atomic.Int32
	svc, _, _, _ := newFixture(t, func(c *Config) {
		c.Render = func(Input, time.Time) ([]byte, error) { calls.Add(1); return []byte("x"), nil }
	})
	h := svc.Handler()
	n := 0
	for w := 320; n < 600; w++ {
		rec := get(t, h, "GET", fmt.Sprintf("/graph/lab-offset.png?w=%d", w), nil)
		require.Equal(t, http.StatusOK, rec.Code)
		n++
	}
	entries, _ := svc.cacheStats()
	assert.Equal(t, DefaultMaxEntries, entries)
	assert.Equal(t, 512, DefaultMaxEntries)
	// The oldest entries were evicted, the newest kept.
	before := calls.Load()
	get(t, h, "GET", fmt.Sprintf("/graph/lab-offset.png?w=%d", 320+599), nil)
	assert.Equal(t, before, calls.Load(), "most recent entry still cached")
	get(t, h, "GET", "/graph/lab-offset.png?w=320", nil)
	assert.Equal(t, before+1, calls.Load(), "least recent entry was evicted")
}

func TestCacheByteBound(t *testing.T) {
	big := bytes.Repeat([]byte{1}, 1000)
	svc, _, _, _ := newFixture(t, func(c *Config) {
		c.MaxBytes = 10_500
		c.Render = func(Input, time.Time) ([]byte, error) { return big, nil }
	})
	h := svc.Handler()
	for w := 320; w < 420; w++ {
		require.Equal(t, http.StatusOK, get(t, h, "GET", fmt.Sprintf("/graph/lab-offset.png?w=%d", w), nil).Code)
		_, b := svc.cacheStats()
		require.LessOrEqual(t, b, int64(10_500))
	}
	entries, b := svc.cacheStats()
	assert.Equal(t, 10, entries)
	assert.Equal(t, int64(10_000), b)
}

func TestSingleflight(t *testing.T) {
	release := make(chan struct{})
	var calls atomic.Int32
	svc, _, _, _ := newFixture(t, func(c *Config) {
		c.Render = func(Input, time.Time) ([]byte, error) {
			calls.Add(1)
			<-release
			return []byte("shared"), nil
		}
	})
	h := svc.Handler()
	const n = 20
	var wg sync.WaitGroup
	recs := make([]*httptest.ResponseRecorder, n)
	for i := range n {
		wg.Add(1)
		go func() { defer wg.Done(); recs[i] = get(t, h, "GET", "/graph/lab-offset.png", nil) }()
	}
	// Wait until every request has joined the flight.
	deadline := time.Now().Add(3 * time.Second)
	for svc.waiters() < n && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	close(release)
	wg.Wait()
	assert.EqualValues(t, 1, calls.Load(), "identical concurrent requests share one render")
	for _, r := range recs {
		assert.Equal(t, http.StatusOK, r.Code)
		assert.Equal(t, "shared", r.Body.String())
	}
}

func TestRenderFailures(t *testing.T) {
	base := runtime.NumGoroutine()
	mode := "panic"
	var mu sync.Mutex
	svc, _, ld, _ := newFixture(t, func(c *Config) {
		c.Render = func(Input, time.Time) ([]byte, error) {
			mu.Lock()
			defer mu.Unlock()
			switch mode {
			case "panic":
				panic("boom")
			case "err":
				return nil, errors.New("draw failed")
			}
			return []byte("ok"), nil
		}
	})
	h := svc.Handler()
	rec := get(t, h, "GET", "/graph/lab-offset.png", nil)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	mu.Lock()
	mode = "err"
	mu.Unlock()
	assert.Equal(t, http.StatusInternalServerError, get(t, h, "GET", "/graph/lab-offset.png", nil).Code)
	mu.Lock()
	mode = "ok"
	mu.Unlock()
	assert.Equal(t, http.StatusOK, get(t, h, "GET", "/graph/lab-offset.png", nil).Code)

	// A loader that reports busy (the stats service) maps to 503.
	ld.mu.Lock()
	ld.err = fmt.Errorf("load: %w", ErrBusy)
	ld.mu.Unlock()
	rec = get(t, h, "GET", "/graph/zz-temp.png", nil)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Equal(t, "5", rec.Header().Get("Retry-After"))
	assertNoLeak(t, base)
}

func TestListPublic(t *testing.T) {
	svc, _, _, _ := newFixture(t)
	rec := get(t, svc.ListHandler(), "GET", "/api/v1/graphs", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	var got []map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &got))
	require.Len(t, got, 2)
	assert.Equal(t, map[string]any{
		"slug": "lab-offset", "title": "Lab offset", "type": "offset", "default_range": "24h",
		"url": "/graph/lab-offset.png",
	}, got[0])
	assert.Equal(t, "zz-temp", got[1]["slug"])
	assert.NotContains(t, rec.Body.String(), "server")
	assert.NotContains(t, rec.Body.String(), "private-one")
}

func TestListEmptyIsArray(t *testing.T) {
	svc := New(Config{Graphs: &fakeGraphs{g: map[string]store.Graph{}}, Loader: &fakeLoader{}})
	rec := get(t, svc.ListHandler(), "GET", "/api/v1/graphs", nil)
	assert.Equal(t, "[]\n", rec.Body.String())
}

// assertErrorHeaders checks the headers every error response carries.
func assertErrorHeaders(t *testing.T, rec *httptest.ResponseRecorder, what string) {
	t.Helper()
	assert.Equal(t, "text/plain; charset=utf-8", rec.Header().Get("Content-Type"), what)
	assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"), what)
	assert.Equal(t, "nosniff", rec.Header().Get("X-Content-Type-Options"), what)
	assert.Equal(t, "cross-origin", rec.Header().Get("Cross-Origin-Resource-Policy"), what)
	assert.Empty(t, rec.Header().Get("ETag"), what)
	assert.Empty(t, rec.Header().Get("X-Frame-Options"), what)
}

func TestErrorResponseHeaders(t *testing.T) {
	release := make(chan struct{})
	started := make(chan struct{}, 4)
	svc, _, _, _ := newFixture(t, func(c *Config) {
		c.SlotWait = 30 * time.Millisecond
		c.Render = func(in Input, _ time.Time) ([]byte, error) {
			started <- struct{}{}
			<-release
			return []byte("x"), nil
		}
	})
	h := svc.Handler()
	r400 := get(t, h, "GET", "/graph/lab-offset.png?w=1", nil)
	assert.Equal(t, 400, r400.Code)
	assertErrorHeaders(t, r400, "400")
	r404 := get(t, h, "GET", "/graph/private-one.png", nil)
	assert.Equal(t, 404, r404.Code)
	assertErrorHeaders(t, r404, "404")

	var wg sync.WaitGroup
	for _, r := range []string{"1h", "24h"} {
		wg.Add(1)
		go func() { defer wg.Done(); get(t, h, "GET", "/graph/lab-offset.png?range="+r, nil) }()
	}
	<-started
	<-started
	r503 := get(t, h, "GET", "/graph/lab-offset.png?range=7d", nil)
	assert.Equal(t, 503, r503.Code)
	assert.Equal(t, "5", r503.Header().Get("Retry-After"))
	assertErrorHeaders(t, r503, "503")
	close(release)
	wg.Wait()
}

func TestMalformedQuery(t *testing.T) {
	svc, _, _, _ := newFixture(t)
	for _, q := range []string{"w=%zz", "w=400;h=300", "w=5000;h=9999", "range=1h&w=%"} {
		rec := get(t, svc.Handler(), "GET", "/graph/lab-offset.png?"+q, nil)
		assert.Equal(t, http.StatusBadRequest, rec.Code, q)
		assert.Contains(t, rec.Body.String(), "malformed query string", q)
		assertErrorHeaders(t, rec, q)
	}
	// Unknown names are ignored.
	rec := get(t, svc.Handler(), "GET", "/graph/lab-offset.png?width=5000&W=1", nil)
	assert.Equal(t, http.StatusOK, rec.Code)
}

func TestLastModifiedAndAge(t *testing.T) {
	svc, _, _, ck := newFixture(t, func(c *Config) {
		c.Render = func(Input, time.Time) ([]byte, error) { return []byte("img"), nil }
	})
	h := svc.Handler()
	rendered := ck.now()
	first := get(t, h, "GET", "/graph/lab-offset.png", nil)
	assert.Equal(t, rendered.UTC().Format(http.TimeFormat), first.Header().Get("Last-Modified"))
	assert.Equal(t, "0", first.Header().Get("Age"))

	ck.add(42 * time.Second)
	later := get(t, h, "GET", "/graph/lab-offset.png", nil)
	assert.Equal(t, "42", later.Header().Get("Age"), "downstream caches keep it 60 − 42 s more")
	assert.Equal(t, first.Header().Get("Last-Modified"), later.Header().Get("Last-Modified"))

	ims := get(t, h, "GET", "/graph/lab-offset.png", map[string]string{"If-Modified-Since": rendered.UTC().Format(http.TimeFormat)})
	assert.Equal(t, http.StatusNotModified, ims.Code)
	assert.Equal(t, "42", ims.Header().Get("Age"))
	older := get(t, h, "GET", "/graph/lab-offset.png", map[string]string{"If-Modified-Since": rendered.Add(-time.Hour).UTC().Format(http.TimeFormat)})
	assert.Equal(t, http.StatusOK, older.Code)
}

func TestRequestDeadline(t *testing.T) {
	// The render outlives the request's own deadline while the client is
	// still connected: 503 with Retry-After, logged, not an empty 200.
	var logs bytes.Buffer
	release := make(chan struct{})
	svc, _, _, _ := newFixture(t, func(c *Config) {
		c.SlotWait = 20 * time.Millisecond
		c.RenderTimeout = 50 * time.Millisecond // request deadline: 20 + 50 ms + 1 s
		c.Log = slog.New(slog.NewTextHandler(&logs, nil))
		c.Render = func(Input, time.Time) ([]byte, error) { <-release; return []byte("late"), nil }
	})
	defer close(release)
	rec := get(t, svc.Handler(), "GET", "/graph/lab-offset.png", nil)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Equal(t, "5", rec.Header().Get("Retry-After"))
	assertErrorHeaders(t, rec, "deadline")
	assert.Contains(t, logs.String(), "request timed out")
}

// ctxLoader waits for its context: a load that runs into the render timeout.
type ctxLoader struct{}

func (ctxLoader) Load(ctx context.Context, _ store.Graph, _ string, _ time.Time) (Input, error) {
	<-ctx.Done()
	return Input{}, fmt.Errorf("load: %w", ctx.Err())
}

func TestRenderTimeoutIs500(t *testing.T) {
	var logs bytes.Buffer
	svc, _, _, _ := newFixture(t, func(c *Config) {
		c.Loader = ctxLoader{}
		c.RenderTimeout = 50 * time.Millisecond
		c.Log = slog.New(slog.NewTextHandler(&logs, nil))
	})
	rec := get(t, svc.Handler(), "GET", "/graph/lab-offset.png", nil)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assertErrorHeaders(t, rec, "500")
	assert.Contains(t, logs.String(), "graph: render")
	assert.Contains(t, logs.String(), "deadline exceeded")
}

func TestPanicLogsStack(t *testing.T) {
	var logs bytes.Buffer
	svc, _, _, _ := newFixture(t, func(c *Config) {
		c.Log = slog.New(slog.NewTextHandler(&logs, nil))
		c.Render = func(Input, time.Time) ([]byte, error) { panic("log scale") }
	})
	rec := get(t, svc.Handler(), "GET", "/graph/lab-offset.png", nil)
	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	out := logs.String()
	assert.Equal(t, 1, strings.Count(out, `msg="graph: render panic"`), out)
	assert.Contains(t, out, "slug=lab-offset")
	assert.Contains(t, out, "runtime/debug.Stack")
}

func TestServerVisibilityInvalidates(t *testing.T) {
	var calls atomic.Int32
	svc, gs, _, _ := newFixture(t, func(c *Config) {
		c.Render = func(Input, time.Time) ([]byte, error) { return fmt.Appendf(nil, "r%d", calls.Add(1)), nil }
	})
	h := svc.Handler()
	assert.Equal(t, "r1", get(t, h, "GET", "/graph/lab-offset.png", nil).Body.String())
	assert.Equal(t, "r1", get(t, h, "GET", "/graph/lab-offset.png", nil).Body.String())
	gs.setServerPublic(1, false)
	assert.Equal(t, "r2", get(t, h, "GET", "/graph/lab-offset.png", nil).Body.String(), "a server made private re-renders at once")
	// Any server counts: a comparison names reference servers outside the definition.
	gs.setServerPublic(2, false)
	assert.Equal(t, "r3", get(t, h, "GET", "/graph/lab-offset.png", nil).Body.String())
	assert.Equal(t, "r3", get(t, h, "GET", "/graph/lab-offset.png", nil).Body.String())
}

func TestSupersededFlight(t *testing.T) {
	// Flight A (old title) is slower than flight B (new title). B's entry
	// stays cached when A finishes; identical requests of either version
	// still share their flight.
	releaseA := make(chan struct{})
	var calls atomic.Int32
	svc, gs, _, _ := newFixture(t, func(c *Config) {
		c.Render = func(in Input, _ time.Time) ([]byte, error) {
			calls.Add(1)
			if in.Def.Title == "Lab offset" {
				<-releaseA
			}
			return []byte(in.Def.Title), nil
		}
	})
	h := svc.Handler()
	var wg sync.WaitGroup
	aRecs := make([]*httptest.ResponseRecorder, 3)
	for i := range aRecs {
		wg.Add(1)
		go func() { defer wg.Done(); aRecs[i] = get(t, h, "GET", "/graph/lab-offset.png", nil) }()
	}
	deadline := time.Now().Add(3 * time.Second)
	for svc.waiters() < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	g, _ := gs.GetGraph(context.Background(), "lab-offset")
	g.Title = "New title"
	gs.set(g)
	assert.Equal(t, "New title", get(t, h, "GET", "/graph/lab-offset.png", nil).Body.String())
	close(releaseA)
	wg.Wait()
	for _, r := range aRecs {
		assert.Equal(t, "Lab offset", r.Body.String())
	}
	assert.EqualValues(t, 2, calls.Load(), "one render per version")
	assert.Equal(t, "New title", get(t, h, "GET", "/graph/lab-offset.png", nil).Body.String())
	assert.EqualValues(t, 2, calls.Load(), "the newer entry was not overwritten by the older render")
}

func TestAbandonedQueuedRender(t *testing.T) {
	// A queued render whose only requester has gone never takes a slot.
	base := runtime.NumGoroutine()
	release := make(chan struct{})
	started := make(chan string, 8)
	svc, _, _, _ := newFixture(t, func(c *Config) {
		c.Render = func(in Input, _ time.Time) ([]byte, error) {
			started <- in.Def.Range
			<-release
			return []byte("x"), nil
		}
	})
	h := svc.Handler()
	var wg sync.WaitGroup
	for _, r := range []string{"1h", "24h"} {
		wg.Add(1)
		go func() { defer wg.Done(); get(t, h, "GET", "/graph/lab-offset.png?range="+r, nil) }()
	}
	<-started
	<-started
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		req := httptest.NewRequest("GET", "/graph/lab-offset.png?range=7d", nil).WithContext(ctx)
		h.ServeHTTP(httptest.NewRecorder(), req)
		close(done)
	}()
	deadline := time.Now().Add(3 * time.Second)
	for svc.waiters() < 3 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	close(release)
	wg.Wait()
	assertNoLeak(t, base)
	close(started)
	var ranges []string
	for r := range started {
		ranges = append(ranges, r)
	}
	assert.Empty(t, ranges, "the abandoned 7d render never started")
	f, q := svc.pending()
	assert.Equal(t, 0, f)
	assert.Equal(t, 0, q)
}

func TestQueueBound(t *testing.T) {
	base := runtime.NumGoroutine()
	release := make(chan struct{})
	started := make(chan struct{}, 8)
	svc, _, _, _ := newFixture(t, func(c *Config) {
		c.MaxQueue = 2
		c.Render = func(Input, time.Time) ([]byte, error) {
			started <- struct{}{}
			<-release
			return []byte("x"), nil
		}
	})
	h := svc.Handler()
	var wg sync.WaitGroup
	codes := make([]int, 4)
	for i, w := range []int{320, 321, 322, 323} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i] = get(t, h, "GET", fmt.Sprintf("/graph/lab-offset.png?w=%d", w), nil).Code
		}()
		if i < 2 {
			<-started // the first two hold the slots
		}
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, q := svc.pending(); q == 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	// Queue full: a further distinct key is refused at once, without waiting.
	t0 := time.Now()
	rec := get(t, h, "GET", "/graph/lab-offset.png?w=999", nil)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.Less(t, time.Since(t0), time.Second)
	// A request for a key already queued joins it instead.
	joined := make(chan int)
	go func() { joined <- get(t, h, "GET", "/graph/lab-offset.png?w=322", nil).Code }()
	close(release)
	wg.Wait()
	assert.Equal(t, http.StatusOK, <-joined)
	assert.Equal(t, []int{200, 200, 200, 200}, codes)
	assertNoLeak(t, base)
}

// Preview renders a definition whether it is public or not, with the image
// route's parameters and errors; the public route keeps answering 404 for
// a non-public one, also once its image is in the cache.
func TestPreviewRendersPrivateDefinitions(t *testing.T) {
	svc, _, _, _ := newFixture(t)
	ctx := context.Background()

	png, err := svc.Preview(ctx, "private-one", "w=640&h=300&theme=light&v=ignored")
	require.NoError(t, err)
	require.True(t, bytes.HasPrefix(png, []byte("\x89PNG\r\n\x1a\n")))
	entries, _ := svc.cacheStats()
	require.Equal(t, 1, entries, "the preview is cached like any image")
	again, err := svc.Preview(ctx, "private-one", "theme=light&h=300&w=640")
	require.NoError(t, err)
	require.Equal(t, png, again)

	rec := get(t, svc.Handler(), "GET", "/graph/private-one.png?w=640&h=300&theme=light", nil)
	require.Equal(t, http.StatusNotFound, rec.Code, "the public route never serves a private definition, cached or not")

	var pe *ParamError
	_, err = svc.Preview(ctx, "lab-offset", "w=1")
	require.ErrorAs(t, err, &pe)
	assert.Contains(t, pe.Msg, "320")
	_, err = svc.Preview(ctx, "lab-offset", "theme=pink")
	require.ErrorAs(t, err, &pe)
	_, err = svc.Preview(ctx, "nope", "")
	require.ErrorIs(t, err, store.ErrGraphNotFound)
	_, err = svc.Preview(ctx, "Not_A_Slug", "")
	require.ErrorIs(t, err, store.ErrGraphNotFound)
}
