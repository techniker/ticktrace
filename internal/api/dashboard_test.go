package api

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/hostclock"
	"sixtopia.net/ticktrace/internal/httpsec"
	"sixtopia.net/ticktrace/internal/scheduler"
	"sixtopia.net/ticktrace/internal/store"
)

func (f *fakeStore) ListLinks(context.Context) ([]store.Link, error) { return f.links, nil }
func (f *fakeStore) ListTexts(context.Context) ([]store.Text, error) { return f.texts, nil }
func (f *fakeStore) CurrentStatuses(context.Context) (map[int64]store.StatusEvent, error) {
	return f.curStatus, nil
}
func (f *fakeStore) StatusEvents(_ context.Context, id, from, to int64) ([]store.StatusEvent, error) {
	f.gotServer, f.gotFrom, f.gotTo = id, from, to
	return f.statusEvs, nil
}
func (f *fakeStore) StatusEventBefore(_ context.Context, _, at int64) (store.StatusEvent, bool, error) {
	if f.prior != nil && f.prior.TNs < at {
		return *f.prior, true, nil
	}
	return store.StatusEvent{}, false, nil
}
func (f *fakeStore) StatusCurrents(context.Context) (map[int64]store.StatusCurrent, error) {
	return f.currents, nil
}

func TestDashboardDefaults(t *testing.T) {
	fs := fixture()
	m := decode(t, get(t, New(fs, "host", ""), "/api/v1/dashboard").Body.Bytes())
	assert.Equal(t, "TickTrace", m["site_title"])
	assert.Equal(t, []any{"digital", "analog", "led"}, m["faces_enabled"])
	assert.Equal(t, "digital", m["default_face"])
	assert.Equal(t, "sweep", m["analog_mode"])
	assert.Equal(t, "red", m["led_color"])
	assert.Equal(t, map[string]any{"short_hz": 1000., "short_ms": 100., "long_hz": 1000., "long_ms": 500.}, m["beep"])
	assert.Nil(t, m["display_tz"])
	assert.Equal(t, map[string]any{"available": false, "synced": false, "maxerror_us": nil, "as_of_ns": nil}, m["host_clock"])
	assert.Equal(t, []any{}, m["links"])
	assert.Equal(t, []any{}, m["texts"])
}

func TestDashboardOverridesAndInvalidIgnored(t *testing.T) {
	fs := fixture()
	fs.settings = map[string]string{
		"site_title": "Lab clock", "faces_enabled": "analog,led", "default_face": "digital", // not enabled
		"led_color": "amber", "beep_short_hz": "880", "beep_long_ms": "bogus", "display_tz": "Europe/Berlin",
	}
	at := time.Now().UnixNano()
	fs.hc, fs.hcOK = hostclock.Reading{AtNs: at, Synced: true, MaxErrorUs: 42}, true
	fs.links = []store.Link{{ID: 1, Title: "Home", URL: "https://example.org"}}
	m := decode(t, get(t, New(fs, "host", ""), "/api/v1/dashboard").Body.Bytes())
	assert.Equal(t, "Lab clock", m["site_title"])
	assert.Equal(t, []any{"analog", "led"}, m["faces_enabled"])
	assert.Equal(t, "analog", m["default_face"], "default not among enabled falls back to the first enabled")
	assert.Equal(t, "amber", m["led_color"])
	assert.EqualValues(t, 880, m["beep"].(map[string]any)["short_hz"])
	assert.EqualValues(t, 500, m["beep"].(map[string]any)["long_ms"], "invalid stored value -> default")
	assert.Equal(t, "Europe/Berlin", m["display_tz"])
	assert.Equal(t, map[string]any{"available": true, "synced": true, "maxerror_us": 42.,
		"as_of_ns": strconv.FormatInt(at, 10)}, m["host_clock"])
	assert.Equal(t, []any{map[string]any{"title": "Home", "url": "https://example.org"}}, m["links"])
}

// A host clock reading older than three epochs (3 × 64 s) is no evidence of
// the host's state now: the API then claims nothing (available false, synced
// false) and only says how old the newest reading is. Exactly three epochs
// old is still fresh.
func TestDashboardHostClockStale(t *testing.T) {
	fs, now := statusFixture()
	hc := func(ageNs int64, synced bool) map[string]any {
		fs.hc, fs.hcOK = hostclock.Reading{AtNs: now - ageNs, Synced: synced, MaxErrorUs: 42}, true
		return statusGet(t, fs, now, "/api/v1/dashboard")["host_clock"].(map[string]any)
	}
	limit := 3 * int64(scheduler.Epoch)
	asOf := func(ageNs int64) string { return strconv.FormatInt(now-ageNs, 10) }
	assert.Equal(t, map[string]any{"available": true, "synced": true, "maxerror_us": 42., "as_of_ns": asOf(limit)},
		hc(limit, true), "boundary is fresh")
	assert.Equal(t, map[string]any{"available": true, "synced": false, "maxerror_us": 42., "as_of_ns": asOf(10e9)},
		hc(10e9, false))
	assert.Equal(t, map[string]any{"available": false, "synced": false, "maxerror_us": nil, "as_of_ns": asOf(limit + 1)},
		hc(limit+1, true), "stale: no synced claim")
	assert.Equal(t, map[string]any{"available": false, "synced": false, "maxerror_us": nil, "as_of_ns": asOf(3600e9)},
		hc(3600e9, false))
}

// Images load from wherever their src points; only same-origin paths are
// kept, so the dashboard makes no external request. A dropped image leaves
// its alt text. The check is made on the destination as goldmark emits it,
// so entity references and backslash escapes cannot hide a host.
func TestRenderMarkdownDropsExternalImages(t *testing.T) {
	kept := []string{"/assets/a.png", "img/b.png", "./c.png", "../d.png", "e.png?x=1#f", "/"}
	for _, d := range kept {
		html := renderMarkdown("![ok](" + d + ")")
		assert.Contains(t, html, "<img ", d)
	}
	dropped := []string{
		"https://x.example/c.png",
		"HtTpS://x.example/c.png",
		"//x.example/d.png",
		"data:image/png;base64,AAAA",
		`/\evil.example/a.png`,
		`\\evil.example\a.png`,
		`\evil.example/a.png`,
		"&#47;&#47;evil.example/a.png",
		"&sol;&sol;evil.example/a.png",
		"&#x2F;/evil.example/x.png",
		"https&#58;//evil.example/a.png",
		"&#104;ttps://evil.example/a.png",
		`\/\/evil.example/a.png`,
		"javascript&colon;alert(1)",
		"<//evil.example/a.png>",
	}
	for _, d := range dropped {
		html := renderMarkdown("![alt-" + d + "](" + d + ")")
		assert.NotContains(t, html, "<img", d)
		assert.Contains(t, html, "alt-", d)
	}
	assert.Contains(t, renderMarkdown("[a link](https://x.example/) stays"), `<a href="https://x.example/">a link</a>`)
}

// End to end through the real pipeline: whatever goldmark emits for a batch
// of hostile sources, no src points off the origin.
func TestRenderMarkdownEmitsNoExternalSrc(t *testing.T) {
	src := strings.Join([]string{
		"![a](&#47;&#47;evil.example/a.png)",
		"![a](&sol;&sol;evil.example/a.png)",
		"![a](&#x2F;/evil.example/x.png)",
		"![a](https&#58;//evil.example/a.png)",
		"![a](&#104;ttps://evil.example/a.png)",
		`![a](/\evil.example/a.png)`,
		`![a](\\evil.example/a.png)`,
		"![a](HTTP://evil.example/a.png)",
		"![a](//evil.example/a.png)",
		"![ok](/assets/ok.png)",
	}, "\n\n")
	html := strings.ToLower(renderMarkdown(src))
	assert.NotContains(t, html, `src="//`)
	assert.NotContains(t, html, `src="http`)
	assert.NotContains(t, html, `src="/\`)
	assert.NotContains(t, html, `src="\`)
	assert.NotContains(t, html, "evil.example/a.png\"")
	assert.Equal(t, 1, strings.Count(html, "<img "))
	assert.Contains(t, html, `src="/assets/ok.png"`)
}

func TestDashboardMarkdownSafe(t *testing.T) {
	fs := fixture()
	fs.texts = []store.Text{
		{ID: 1, Markdown: "# Hi\n\nsome **bold** <script>alert(1)</script>\n\n[x](javascript:alert(1))\n\n<img src=x onerror=alert(1)>"},
	}
	rec := get(t, New(fs, "host", ""), "/api/v1/dashboard")
	body := rec.Body.String()
	require.Equal(t, 200, rec.Code)
	m := decode(t, rec.Body.Bytes())
	html := m["texts"].([]any)[0].(map[string]any)["html"].(string)
	assert.Contains(t, html, "<h1>Hi</h1>")
	assert.Contains(t, html, "<strong>bold</strong>")
	assert.NotContains(t, html, "<script")
	assert.NotContains(t, html, "onerror")
	assert.NotContains(t, html, "javascript:")
	assert.NotContains(t, body, "<script>")
}

func statusFixture() (*fakeStore, int64) {
	fs := fixture()
	fs.servers[0].Enabled = true
	fs.servers[0].IntervalS, fs.servers[0].BackoffMult = 64, 1
	return fs, time.Date(2026, 11, 24, 12, 0, 30, 0, time.UTC).UnixNano()
}

func statusGet(t *testing.T, fs *fakeStore, now int64, path string) map[string]any {
	t.Helper()
	h := newHandler(fs, "host", "", func() time.Time { return time.Unix(0, now) })
	rec := get(t, h, path)
	require.Equal(t, 200, rec.Code, rec.Body.String())
	return decode(t, rec.Body.Bytes())
}

func TestStatusNoStatusYet(t *testing.T) {
	fs, now := statusFixture()
	m := statusGet(t, fs, now, "/api/v1/servers/1/status")
	assert.Nil(t, m["state"])
	assert.Equal(t, "no status yet", m["reason"])
	assert.Nil(t, m["since_ns"])
	assert.Nil(t, m["as_of_ns"])
	assert.Equal(t, false, m["stale"])
	assert.Equal(t, []any{}, m["timeline"])
	assert.Equal(t, []any{}, m["within_uncertainty_of_limit"])
}

func TestStatusFreshAndStale(t *testing.T) {
	fs, now := statusFixture()
	ev := store.StatusEvent{ServerID: 1, TNs: now - 3600e9, State: "synchronized"}
	fs.curStatus = map[int64]store.StatusEvent{1: ev}
	fs.statusEvs = []store.StatusEvent{ev}
	asOf := scheduler.Start(scheduler.Index(now) - 1)
	fs.currents = map[int64]store.StatusCurrent{1: {ServerID: 1, State: "synchronized",
		WithinUncertaintyOfLimit: []string{"offset", "delta"}, LimitBasis: "delta_reference", AsOfNs: asOf, EvaluatedNs: now}}

	m := statusGet(t, fs, now, "/api/v1/servers/1/status")
	assert.Equal(t, "synchronized", m["state"])
	assert.Equal(t, strconv.FormatInt(ev.TNs, 10), m["since_ns"])
	assert.Equal(t, strconv.FormatInt(asOf, 10), m["as_of_ns"])
	assert.Equal(t, false, m["stale"])
	assert.Equal(t, []any{"offset", "delta"}, m["within_uncertainty_of_limit"])
	assert.Equal(t, "delta_reference", m["limit_basis"])
	tl := m["timeline"].([]any)
	require.Len(t, tl, 1)
	assert.Equal(t, strconv.FormatInt(ev.TNs, 10), tl[0].(map[string]any)["t_ns"])

	// Monitor stalled: as_of is older than 2 intervals + 64 s (192 s).
	c := fs.currents[1]
	c.AsOfNs = now - 193e9
	fs.currents[1] = c
	m = statusGet(t, fs, now, "/api/v1/servers/1/status")
	assert.Equal(t, "synchronized", m["state"])
	assert.Equal(t, true, m["stale"], "stalled monitor is never a current state")
	c.AsOfNs = now - 192e9
	fs.currents[1] = c
	assert.Equal(t, false, statusGet(t, fs, now, "/api/v1/servers/1/status")["stale"], "boundary is inclusive")
}

func TestStatusStaleBoundaryUsesServerInterval(t *testing.T) {
	fs, now := statusFixture()
	fs.servers[0].IntervalS = 256 // 256 s -> limit 2*256+64 = 576 s
	fs.currents = map[int64]store.StatusCurrent{1: {ServerID: 1, State: "synchronized", AsOfNs: now - 576e9}}
	assert.Equal(t, false, statusGet(t, fs, now, "/api/v1/servers/1/status")["stale"])
	fs.currents[1] = store.StatusCurrent{ServerID: 1, State: "synchronized", AsOfNs: now - 577e9}
	assert.Equal(t, true, statusGet(t, fs, now, "/api/v1/servers/1/status")["stale"])
}

func TestStatusStaleSubEpochIntervalUsesEpochGrid(t *testing.T) {
	// A 1 s server is evaluated once per epoch like any other: its limit
	// is 2 x 64 + 64 = 192 s, not 2 x 1 + 64 = 66 s (which every as_of,
	// an epoch start one to two epochs back, would exceed).
	fs, now := statusFixture()
	fs.servers[0].IntervalS = 1
	fs.currents = map[int64]store.StatusCurrent{1: {ServerID: 1, State: "synchronized", AsOfNs: now - 120e9}}
	assert.Equal(t, false, statusGet(t, fs, now, "/api/v1/servers/1/status")["stale"])
	fs.currents[1] = store.StatusCurrent{ServerID: 1, State: "synchronized", AsOfNs: now - 193e9}
	assert.Equal(t, true, statusGet(t, fs, now, "/api/v1/servers/1/status")["stale"])
}

func TestStatusDisabledAndRefused(t *testing.T) {
	fs, now := statusFixture()
	fs.curStatus = map[int64]store.StatusEvent{1: {ServerID: 1, TNs: now - 1e9, State: "synchronized"}}
	fs.currents = map[int64]store.StatusCurrent{1: {ServerID: 1, State: "synchronized", AsOfNs: now}}
	fs.servers[0].Enabled = false
	m := statusGet(t, fs, now, "/api/v1/servers/1/status")
	assert.Equal(t, "disabled", m["state"], "disabled wins over the stored row")
	assert.Nil(t, m["since_ns"], "the last event's time is not when disabled began")
	assert.Equal(t, false, m["stale"])

	fs.servers[0].Enabled = true
	fs.curStatus[1] = store.StatusEvent{ServerID: 1, TNs: now - 30*24*3600e9, State: "refused", Reason: "r"}
	fs.prior = &store.StatusEvent{ServerID: 1, TNs: now - 30*24*3600e9, State: "refused", Reason: "r"}
	fs.currents[1] = store.StatusCurrent{ServerID: 1, State: "refused", Reason: "r", AsOfNs: now}
	m = statusGet(t, fs, now, "/api/v1/servers/1/status")
	assert.Equal(t, "refused", m["state"])
	assert.Equal(t, false, m["stale"])
	tl := m["timeline"].([]any)
	require.Len(t, tl, 1, "state older than the window is carried at the window start")
	assert.Equal(t, strconv.FormatInt(now-int64(7*24*time.Hour), 10), tl[0].(map[string]any)["t_ns"])
}

func TestStatusTimelineOpensWithStateInForce(t *testing.T) {
	fs, now := statusFixture()
	day := int64(24 * 3600e9)
	from := now - 7*day
	// unsynchronized since day -10, synchronized since day -3.
	fs.prior = &store.StatusEvent{ServerID: 1, TNs: now - 10*day, State: "unsynchronized", Reason: "stratum 16 (not synchronized)"}
	in := store.StatusEvent{ServerID: 1, TNs: now - 3*day, State: "synchronized"}
	fs.curStatus = map[int64]store.StatusEvent{1: in}
	fs.statusEvs = []store.StatusEvent{in}
	m := statusGet(t, fs, now, "/api/v1/servers/1/status")
	tl := m["timeline"].([]any)
	require.Len(t, tl, 2)
	assert.Equal(t, map[string]any{"t_ns": strconv.FormatInt(from, 10), "state": "unsynchronized", "reason": "stratum 16 (not synchronized)"}, tl[0])
	assert.Equal(t, map[string]any{"t_ns": strconv.FormatInt(in.TNs, 10), "state": "synchronized", "reason": ""}, tl[1])
	assert.Equal(t, strconv.FormatInt(in.TNs, 10), m["since_ns"], "since_ns stays the real event time")

	// No earlier event: the timeline starts at the first in-window event.
	fs.prior = nil
	tl = statusGet(t, fs, now, "/api/v1/servers/1/status")["timeline"].([]any)
	require.Len(t, tl, 1)
	assert.Equal(t, strconv.FormatInt(in.TNs, 10), tl[0].(map[string]any)["t_ns"])
}

func TestStatusNonPublic404(t *testing.T) {
	fs, now := statusFixture()
	h := newHandler(fs, "host", "", func() time.Time { return time.Unix(0, now) })
	assert.Equal(t, 404, get(t, h, "/api/v1/servers/2/status").Code)
}

func TestPearsonHandComputed(t *testing.T) {
	// x = 1..10, y = 2x+1 (r = 1), z = reverse of x (r = -1), w = x with one outlier
	x, y, z := map[int64]float64{}, map[int64]float64{}, map[int64]float64{}
	for i := int64(1); i <= 10; i++ {
		x[i], y[i], z[i] = float64(i), float64(2*i+1), float64(11-i)
	}
	r, n := pearson(x, y)
	require.NotNil(t, r)
	assert.InDelta(t, 1, *r, 1e-12)
	assert.Equal(t, 10, n)
	r, _ = pearson(x, z)
	assert.InDelta(t, -1, *r, 1e-12)
	// hand-computed with v = [1,2,3,4,5,6,7,8,9,20] (pairs with x = 1..10):
	v := map[int64]float64{}
	for i := int64(1); i <= 9; i++ {
		v[i] = float64(i)
	}
	v[10] = 20
	// sums: Σxy=1+4+9+16+25+36+49+64+81+200=485; Σx=55; Σv=65; Σx²=385; Σv²=285+400=685
	// sxy=485-55*65/10=127.5; sxx=385-302.5=82.5; svv=685-422.5=262.5
	r, _ = pearson(x, v)
	assert.InDelta(t, 127.5/math.Sqrt(82.5*262.5), *r, 1e-12)
}

func TestMatrix3x3(t *testing.T) {
	fs := fixture()
	fs.servers = []store.Server{
		{ID: 1, Public: true, Enabled: true}, {ID: 2, Public: true, Enabled: true},
		{ID: 3, Public: true, Enabled: true}, {ID: 4, Public: false, Enabled: true},
	}
	// Server 1: Δ = 1..12 (epochs 100..111). Server 2: 2x+1 over epochs 100..111 (r=1, n=12).
	// Server 3: -x over epochs 104..111 only plus gaps -> 8 pairs with 1 -> null; 4 private.
	mk := func(id int64, f func(e int64) *int64, from, to int64) []store.ComparisonRow {
		var rows []store.ComparisonRow
		for e := from; e <= to; e++ {
			rows = append(rows, store.ComparisonRow{Epoch: e, ServerID: id, DeltaNs: f(e)})
		}
		return rows
	}
	byServer := map[int64][]store.ComparisonRow{
		1: mk(1, func(e int64) *int64 { return i64(e - 99) }, 100, 111),
		2: mk(2, func(e int64) *int64 { return i64(2*(e-99) + 1) }, 100, 111),
		3: mk(3, func(e int64) *int64 { return i64(-(e - 99)) }, 104, 111),
		4: mk(4, func(e int64) *int64 { return i64(e) }, 100, 111),
	}
	// A gap row (Δ nil) in server 2 at epoch 105 removes that epoch from the pairs with 1.
	byServer[2][5].DeltaNs = nil
	h := New(&matrixStore{fakeStore: fs, rows: byServer}, "host", "")
	rec := get(t, h, "/api/v1/comparison/matrix?from=2026-11-24T00:00:00Z&to=2026-11-24T01:00:00Z")
	require.Equal(t, 200, rec.Code, rec.Body.String())
	var out struct {
		Servers []int64      `json:"servers"`
		R       [][]*float64 `json:"r"`
		N       [][]int      `json:"n"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.Equal(t, []int64{1, 2, 3}, out.Servers, "public servers only")
	assert.Equal(t, [][]int{{12, 11, 8}, {11, 11, 7}, {8, 7, 8}}, out.N)
	require.NotNil(t, out.R[0][1])
	assert.InDelta(t, 1, *out.R[0][1], 1e-12)
	assert.Equal(t, out.R[0][1], out.R[1][0], "symmetric")
	assert.InDelta(t, 1, *out.R[0][0], 1e-12)
	assert.Nil(t, out.R[0][2], "8 pairs < 10")
	assert.Nil(t, out.R[1][2], "7 pairs < 10")
	assert.Nil(t, out.R[2][2], "diagonal below 10 values is null too")
}

// matrixStore serves per-server comparison rows.
type matrixStore struct {
	*fakeStore
	rows map[int64][]store.ComparisonRow
}

func (m *matrixStore) Comparisons(_ context.Context, id int64, mode string, _, _ int64) ([]store.ComparisonRow, error) {
	m.gotMode = mode
	return m.rows[id], nil
}

func TestMatrixEnsembleAnticorrelated(t *testing.T) {
	fs := fixture()
	fs.servers = []store.Server{{ID: 1, Public: true}, {ID: 2, Public: true}}
	var a, b []store.ComparisonRow
	for e := int64(0); e < 20; e++ {
		a = append(a, store.ComparisonRow{Epoch: e, DeltaNs: i64(e * e)})
		b = append(b, store.ComparisonRow{Epoch: e, DeltaNs: i64(-e * e)})
	}
	ms := &matrixStore{fakeStore: fs, rows: map[int64][]store.ComparisonRow{1: a, 2: b}}
	rec := get(t, New(ms, "host", ""), "/api/v1/comparison/matrix?mode=ensemble")
	require.Equal(t, 200, rec.Code)
	assert.Equal(t, "ensemble", ms.gotMode)
	m := decode(t, rec.Body.Bytes())
	assert.InDelta(t, -1, m["r"].([]any)[0].([]any)[1], 1e-12)
	assert.Equal(t, 400, get(t, New(ms, "host", ""), "/api/v1/comparison/matrix?mode=x").Code)
	assert.Equal(t, 400, get(t, New(ms, "host", ""), "/api/v1/comparison/matrix?from=2026-01-01T00:00:00Z&to=2026-02-01T00:00:00Z").Code)
}

func TestMatrixNoPublicServers(t *testing.T) {
	rec := get(t, New(&fakeStore{}, "host", ""), "/api/v1/comparison/matrix")
	assert.JSONEq(t, `{"mode":"reference","servers":[],"r":[],"n":[]}`, rec.Body.String())
}

func TestSPA(t *testing.T) {
	dist := fstest.MapFS{
		"index.html":           {Data: []byte("<!doctype html><title>app</title>")},
		"assets/a-B1TQaQTc.js": {Data: []byte("console.log(1)")},
		"secret/x.txt":         {Data: []byte("no")},
	}
	h := New(fixture(), "host", "", WithSPA(dist))
	for _, p := range []string{"/", "/compare", "/server/1", "/clock/led", "/graphs"} {
		rec := get(t, h, p)
		assert.Equal(t, 200, rec.Code, p)
		assert.Contains(t, rec.Body.String(), "<title>app</title>", p)
		assert.Equal(t, "no-cache", rec.Header().Get("Cache-Control"), p)
	}
	rec := get(t, h, "/assets/a-B1TQaQTc.js")
	assert.Equal(t, 200, rec.Code)
	assert.Equal(t, "public, max-age=31536000, immutable", rec.Header().Get("Cache-Control"))
	assert.Equal(t, 404, get(t, h, "/assets/missing.js").Code)
	assert.Equal(t, 404, get(t, h, "/assets/").Code, "no directory listing")
	assert.Equal(t, 404, get(t, h, "/secret/x.txt").Code, "only the app's routes")

	// API keeps working, and unknown API paths are a JSON 404, not the SPA.
	assert.Equal(t, 200, get(t, h, "/api/v1/servers").Code)
	rec = get(t, h, "/api/v1/nope")
	assert.Equal(t, 404, rec.Code)
	assert.JSONEq(t, `{"error":"not found"}`, rec.Body.String())
	assert.Equal(t, 404, get(t, h, "/api/nope/deeper").Code)
	assert.Equal(t, 200, get(t, h, "/healthz").Code)
}

// stubGraphs records which graph route served a request.
type stubGraphs struct{}

func (stubGraphs) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("png " + r.URL.Path)) })
}

func (stubGraphs) ListHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("list")) })
}

func TestGraphRoutes(t *testing.T) {
	h := New(fixture(), "host", "", WithGraphs(stubGraphs{}), WithSPA(fstest.MapFS{"index.html": {Data: []byte("app")}}))
	rec := get(t, h, "/graph/lab.png")
	assert.Equal(t, 200, rec.Code)
	assert.Equal(t, "png /graph/lab.png", rec.Body.String())
	rec = get(t, h, "/api/v1/graphs")
	assert.Equal(t, "list", rec.Body.String())
	assert.Equal(t, "app", get(t, h, "/graphs").Body.String())
	req := httptest.NewRequest("POST", "/graph/lab.png", nil)
	pr := httptest.NewRecorder()
	h.ServeHTTP(pr, req)
	assert.Equal(t, http.StatusMethodNotAllowed, pr.Code)

	// Without WithGraphs the routes do not exist.
	plain := New(fixture(), "host", "")
	assert.Equal(t, 404, get(t, plain, "/graph/lab.png").Code)
	assert.Equal(t, 404, get(t, plain, "/api/v1/graphs").Code)
}

// Every path under /graph/ gets the Image header class (hot-linkable,
// frameable anywhere), so only the PNG handler may answer there: anything
// else is the mux's plain 404, never the app, an asset or an API route.
func TestOnlyThePNGHandlerUnderGraph(t *testing.T) {
	h := New(fixture(), "host", "", WithGraphs(stubGraphs{}), WithStats(&fakeStats{}),
		WithSPA(fstest.MapFS{"index.html": {Data: []byte("app")}, "assets/a.js": {Data: []byte("js")}}))
	require.True(t, strings.HasPrefix("/graph/x", httpsec.GraphPrefix))
	for _, p := range []string{"/graph/lab.png", "/graph/anything", "/graph/index.html", "/graph/", "/graph/a/b.png",
		"/graph/lab.png/", "/graph/assets/a.js", "/graph/api/v1/servers", "/graph/admin", "/graph/graphs", "/graph/healthz"} {
		rec := get(t, h, p)
		if rec.Code == http.StatusOK {
			assert.Equal(t, "png "+p, rec.Body.String(), "%s was answered by something other than the PNG handler", p)
			continue
		}
		assert.Equal(t, http.StatusNotFound, rec.Code, p)
		assert.Equal(t, "404 page not found\n", rec.Body.String(), "%s: the mux's own 404", p)
	}
	// /graph without the slash is not under the prefix (and not a page).
	assert.Equal(t, httpsec.Public, httpsec.ClassOf("/graph"))
	assert.Equal(t, http.StatusNotFound, get(t, h, "/graph").Code)
}

func TestNoSPAByDefault(t *testing.T) {
	assert.Equal(t, 404, get(t, New(fixture(), "host", ""), "/").Code)
}
