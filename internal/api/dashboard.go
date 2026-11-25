package api

import (
	"bytes"
	"context"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"

	"sixtopia.net/ticktrace/internal/dashcfg"
	"sixtopia.net/ticktrace/internal/scheduler"
	"sixtopia.net/ticktrace/internal/status"
	"sixtopia.net/ticktrace/internal/store"
)

// markdown renders with goldmark's defaults: no raw HTML (it is dropped) and
// dangerous link schemes (javascript:, vbscript:, file:, data:) blanked.
// Images with a source that is not a same-origin relative path are replaced
// by their alt text, so the dashboard never loads anything from elsewhere.
var markdown = goldmark.New(goldmark.WithParserOptions(
	parser.WithASTTransformers(util.Prioritized(localImages{}, 100)),
))

// localImages replaces every image whose source could leave the origin by its
// alt text. The decision is made on the destination as the renderer will
// emit it (goldmark resolves backslash escapes and entity references, then
// percent-encodes), and on the resolved form before the percent-encoding,
// so an entity such as &#47;&#47; cannot smuggle a // past the check.
type localImages struct{}

func (localImages) Transform(doc *ast.Document, _ text.Reader, _ parser.Context) {
	var drop []*ast.Image
	_ = ast.Walk(doc, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if img, ok := n.(*ast.Image); ok && entering && !localImageSrc(img.Destination) {
			drop = append(drop, img)
		}
		return ast.WalkContinue, nil
	})
	// The image's children are its alt text (inline nodes); they take its
	// place.
	for _, img := range drop {
		parent := img.Parent()
		for c := img.FirstChild(); c != nil; c = img.FirstChild() {
			img.RemoveChild(img, c)
			parent.InsertBefore(parent, img, c)
		}
		parent.RemoveChild(parent, img)
	}
}

// localImageSrc reports whether an image destination stays on the page's
// origin, judged on both its resolved and its emitted form.
func localImageSrc(dest []byte) bool {
	resolved := util.ResolveEntityNames(util.ResolveNumericReferences(util.UnescapePunctuations(dest)))
	emitted := util.URLEscape(dest, true)
	return allowedPath(string(resolved)) && allowedPath(string(emitted))
}

// allowedPath is the allowlist: a path starting with a single "/" (not "//"
// or "/\"), or a relative path with no ":" before its first "/", "?" or "#"
// (so no scheme). Empty values, a leading "\", and any control character or
// space (browsers strip or ignore some of them, which could join "/" and "/")
// are refused.
func allowedPath(d string) bool {
	if d == "" || d[0] == '\\' {
		return false
	}
	for i := 0; i < len(d); i++ {
		if d[i] <= 0x20 || d[i] == 0x7f {
			return false
		}
	}
	if d[0] == '/' {
		return len(d) == 1 || (d[1] != '/' && d[1] != '\\')
	}
	end := strings.IndexAny(d, "/?#")
	if end < 0 {
		end = len(d)
	}
	return !strings.Contains(d[:end], ":")
}

// RenderMarkdown renders an admin-written Markdown text to the HTML the
// public dashboard shows (no raw HTML, no unsafe link targets). The admin
// API's preview uses it, so a preview is exactly what the page will show.
func RenderMarkdown(src string) string { return renderMarkdown(src) }

func renderMarkdown(src string) string {
	var b bytes.Buffer
	if err := markdown.Convert([]byte(src), &b); err != nil {
		slog.Error("api: render markdown", "err", err)
		return ""
	}
	return b.String()
}

type beepJSON struct {
	ShortHz int `json:"short_hz"`
	ShortMs int `json:"short_ms"`
	LongHz  int `json:"long_hz"`
	LongMs  int `json:"long_ms"`
}

type linkJSON struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

type textJSON struct {
	HTML string `json:"html"`
}

// hostClockMaxAge is the age beyond which the newest host clock reading is
// no longer reported as the host's state (three epochs; the collector writes
// one per epoch).
const hostClockMaxAge = 3 * scheduler.Epoch

// dashboard serves the public dashboard configuration: dashboard settings
// (defaults in internal/dashcfg), the host clock state, and the admin's
// links and Markdown text (rendered to HTML on the server).
func (h *handler) dashboard(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	cfg, err := dashcfg.Load(func(k string) (string, bool, error) { return h.st.Setting(ctx, k) })
	if err != nil {
		slog.Error("api: dashboard settings", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	links, err := h.st.ListLinks(ctx)
	if err != nil {
		slog.Error("api: list links", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	texts, err := h.st.ListTexts(ctx)
	if err != nil {
		slog.Error("api: list texts", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	// Host clock state. as_of_ns is the time of the newest reading (null
	// when there is none). A reading older than hostClockMaxAge says nothing
	// about the host now, so it is reported like no reading: available and
	// synced false, maxerror_us null.
	hostClock := map[string]any{"available": false, "synced": false, "maxerror_us": nil, "as_of_ns": nil}
	if hc, ok, err := h.st.LatestHostClock(ctx); err != nil {
		slog.Error("api: host clock", "err", err)
	} else if ok {
		hostClock["as_of_ns"] = strconv.FormatInt(hc.AtNs, 10)
		if h.now().UnixNano()-hc.AtNs <= int64(hostClockMaxAge) {
			hostClock["available"], hostClock["synced"], hostClock["maxerror_us"] = true, hc.Synced, hc.MaxErrorUs
		}
	}
	lj := make([]linkJSON, 0, len(links))
	for _, l := range links {
		lj = append(lj, linkJSON{Title: l.Title, URL: l.URL})
	}
	tj := make([]textJSON, 0, len(texts))
	for _, t := range texts {
		tj = append(tj, textJSON{HTML: renderMarkdown(t.Markdown)})
	}
	var tz *string
	if cfg.DisplayTZ != "" {
		tz = &cfg.DisplayTZ
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"site_title":    cfg.SiteTitle,
		"faces_enabled": cfg.FacesEnabled,
		"default_face":  cfg.DefaultFace,
		"analog_mode":   cfg.AnalogMode,
		"led_color":     cfg.LEDColor,
		"beep":          beepJSON{cfg.BeepShortHz, cfg.BeepShortMs, cfg.BeepLongHz, cfg.BeepLongMs},
		"display_tz":    tz,
		"host_clock":    hostClock,
		"links":         lj,
		"texts":         tj,
	})
}

const (
	statusWindow = 7 * 24 * time.Hour
	// stateDisabled is reported for a disabled server, which is not
	// evaluated whatever its last stored event says.
	stateDisabled = "disabled"
)

type timelineJSON struct {
	TNs    string `json:"t_ns"`
	State  string `json:"state"`
	Reason string `json:"reason"`
}

// serverStatus serves a public server's current status and its timeline.
//
// state, reason, within_uncertainty_of_limit, limit_basis and as_of_ns come
// from the evaluator's current row (server_status_current, rewritten on
// every evaluation); since_ns and timeline come from status_event.
//   - state: the status (see internal/status), "disabled" for a disabled server (not
//     evaluated, whatever the stored row says), or null with reason "no
//     status yet" when there is no current row (e.g. right after install, or
//     for a server added whose first cycle has not run yet).
//   - since_ns: when the current state began (newest status event; null if
//     none, and for a disabled server, whose disabling records no event).
//   - as_of_ns: the time of the evaluated cycle the state rests on. A
//     monitor gap leaves it unchanged, so it ages.
//   - stale: true when as_of_ns is older than 2 × the server's interval +
//     one epoch (64 s), so a stalled monitor is never shown as a current
//     state.
//   - within_uncertainty_of_limit: limits the measurement neither proves
//     exceeded nor kept; limit_basis: what the offset limit was checked on
//     ("theta", "delta_reference", "delta_ensemble", "" if not checked).
//   - timeline: the state changes of the last 7 days, oldest first. If the
//     state in force when the window opens (the newest event before it)
//     is carried by an entry at the window start, so the timeline has no
//     unknown stretch at its beginning when the store knows the state.
func (h *handler) serverStatus(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	id, ok := h.publicServerID(ctx, w, r)
	if !ok {
		return
	}
	list, err := h.st.ListServers(ctx)
	if err != nil {
		slog.Error("api: list servers", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	var sv store.Server
	for _, s := range list {
		if s.ID == id {
			sv = s
		}
	}
	nowNs := h.now().UnixNano()
	fromNs := nowNs - int64(statusWindow)
	cur, err := h.st.CurrentStatuses(ctx)
	if err != nil {
		slog.Error("api: current statuses", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	currents, err := h.st.StatusCurrents(ctx)
	if err != nil {
		slog.Error("api: status currents", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	evs, err := h.st.StatusEvents(ctx, id, fromNs, nowNs+1)
	if err != nil {
		slog.Error("api: status events", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	timeline := make([]timelineJSON, 0, len(evs)+1)
	ce, has := cur[id]
	prior, hasPrior, err := h.st.StatusEventBefore(ctx, id, fromNs)
	if err != nil {
		slog.Error("api: status event before window", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	sc, hasCur := currents[id]
	if hasPrior {
		// The state in force when the window opens, whatever its age.
		timeline = append(timeline, timelineJSON{strconv.FormatInt(fromNs, 10), prior.State, prior.Reason})
	}
	for _, e := range evs {
		timeline = append(timeline, timelineJSON{strconv.FormatInt(e.TNs, 10), e.State, e.Reason})
	}

	resp := map[string]any{
		"state": nil, "reason": "no status yet", "since_ns": nil, "as_of_ns": nil, "limit_basis": "",
		"stale": false, "within_uncertainty_of_limit": []string{}, "timeline": timeline,
	}
	// A disabled server's newest event is not when it was disabled, so no
	// since_ns is claimed for it.
	if has && sv.Enabled {
		resp["since_ns"] = strconv.FormatInt(ce.TNs, 10)
	}
	switch {
	case !sv.Enabled:
		resp["state"], resp["reason"] = stateDisabled, "monitoring is disabled"
	case hasCur:
		resp["state"], resp["reason"] = sc.State, sc.Reason
		resp["within_uncertainty_of_limit"], resp["limit_basis"] = sc.WithinUncertaintyOfLimit, sc.LimitBasis
		resp["as_of_ns"] = strconv.FormatInt(sc.AsOfNs, 10)
		limit := status.StaleAfter(time.Duration(sv.EffectiveIntervalS(store.FollowsOthers(list))) * time.Second)
		resp["stale"] = nowNs-sc.AsOfNs > int64(limit)
	}
	writeJSON(w, http.StatusOK, resp)
}

// minPairs is the fewest aligned Δ pairs for which a correlation is reported.
const minPairs = 10

// matrix serves the Pearson correlation of the public servers' Δ series:
// per pair, over the epochs in which both have a Δ. r is null
// below minPairs pairs or when a series is constant over the pairs; n is the
// pair count (the Δ count on the diagonal).
func (h *handler) matrix(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	mode, ok := h.modeParam(ctx, w, r)
	if !ok {
		return
	}
	from, to, ok := parseRange(w, r.URL.Query())
	if !ok {
		return
	}
	list, err := h.st.ListServers(ctx)
	if err != nil {
		slog.Error("api: list servers", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	ids := []int64{}
	series := []map[int64]float64{}
	for _, s := range list {
		if !s.Public {
			continue
		}
		rows, err := h.st.Comparisons(ctx, s.ID, mode, from.UnixNano(), to.UnixNano())
		if err != nil {
			slog.Error("api: comparisons", "err", err)
			writeErr(w, http.StatusInternalServerError, "internal error")
			return
		}
		m := make(map[int64]float64, len(rows))
		for _, c := range rows {
			if c.DeltaNs != nil {
				m[c.Epoch] = float64(*c.DeltaNs)
			}
		}
		ids = append(ids, s.ID)
		series = append(series, m)
	}
	rm := make([][]*float64, len(ids))
	nm := make([][]int, len(ids))
	for i := range ids {
		rm[i], nm[i] = make([]*float64, len(ids)), make([]int, len(ids))
	}
	for i := range ids {
		for j := i; j < len(ids); j++ {
			rv, n := pearson(series[i], series[j])
			rm[i][j], rm[j][i] = rv, rv
			nm[i][j], nm[j][i] = n, n
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"mode": mode, "servers": ids, "r": rm, "n": nm})
}

// pearson is the correlation of a and b over the keys present in both, and
// the number of such keys; nil when there are fewer than minPairs or either
// side has no variance.
func pearson(a, b map[int64]float64) (*float64, int) {
	var xs, ys []float64
	for k, x := range a {
		if y, ok := b[k]; ok {
			xs, ys = append(xs, x), append(ys, y)
		}
	}
	n := len(xs)
	if n < minPairs {
		return nil, n
	}
	var mx, my float64
	for i := range xs {
		mx += xs[i]
		my += ys[i]
	}
	mx /= float64(n)
	my /= float64(n)
	var sxy, sxx, syy float64
	for i := range xs {
		dx, dy := xs[i]-mx, ys[i]-my
		sxy += dx * dy
		sxx += dx * dx
		syy += dy * dy
	}
	if sxx == 0 || syy == 0 {
		return nil, n
	}
	r := math.Max(-1, math.Min(1, sxy/math.Sqrt(sxx*syy)))
	return &r, n
}
