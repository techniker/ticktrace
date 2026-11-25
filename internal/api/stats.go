package api

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"sixtopia.net/ticktrace/internal/scheduler"
	"sixtopia.net/ticktrace/internal/stats"
	"sixtopia.net/ticktrace/internal/stats/series"
	"sixtopia.net/ticktrace/internal/statsapi"
)

const (
	maxStatsRange     = 3660 * 24 * time.Hour
	defaultStatsRange = 24 * time.Hour
)

// StatsService computes the stability statistic of one server's series over
// [fromNs, toNs). The result is shared and must not be modified.
type StatsService interface {
	Stat(ctx context.Context, serverID int64, kind series.Kind, stat stats.Kind, fromNs, toNs int64) (*statsapi.Result, error)
}

var statSeriesKinds = []series.Kind{
	series.KindOffset, series.KindDeltaReference, series.KindDeltaEnsemble, series.KindSNMPRefclockOffset,
}

var statKinds = map[string]stats.Kind{
	"oadev": stats.OADEV, "mdev": stats.MDEV, "tdev": stats.TDEV, "mtie": stats.MTIE,
}

type statPointJSON struct {
	TauS         float64  `json:"tau_s"`
	Value        float64  `json:"value"`
	Terms        int      `json:"terms"`
	CILo         *float64 `json:"ci_lo"`
	CIHi         *float64 `json:"ci_hi"`
	EDF          *float64 `json:"edf"`
	Alpha        *int     `json:"alpha"`
	AlphaRaw     *int     `json:"alpha_raw"`
	AlphaReused  *bool    `json:"alpha_reused"`
	AlphaClamped *bool    `json:"alpha_clamped"`
}

// finite returns &v, or nil when v is NaN or infinite (not representable in
// JSON).
func finite(v float64) *float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return &v
}

// statsDefaults fills the window defaults: to = the start of the current
// epoch, from = to - 24 h. Epoch alignment gives repeated default requests
// within one epoch the same cache key.
func (h *handler) statsDefaults(r *http.Request) url.Values {
	q := r.URL.Query()
	to := time.Unix(0, scheduler.Start(scheduler.Index(h.now().UnixNano())))
	if s := q.Get("to"); s != "" {
		t, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return q // parseRangeCap reports it
		}
		to = t
	} else {
		q.Set("to", to.Format(time.RFC3339Nano))
	}
	if q.Get("from") == "" {
		q.Set("from", to.Add(-defaultStatsRange).Format(time.RFC3339Nano))
	}
	return q
}

func (h *handler) statsHandler(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	id, ok := h.publicServerID(ctx, w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	kind := series.Kind(q.Get("series"))
	if !slices.Contains(statSeriesKinds, kind) {
		names := make([]string, len(statSeriesKinds))
		for i, k := range statSeriesKinds {
			names[i] = string(k)
		}
		writeErr(w, http.StatusBadRequest, "invalid or missing 'series': want "+strings.Join(names, ", "))
		return
	}
	statName := q.Get("stat")
	stat, ok := statKinds[statName]
	if !ok {
		writeErr(w, http.StatusBadRequest, "invalid or missing 'stat': want oadev, mdev, tdev or mtie")
		return
	}
	from, to, ok := parseRangeCap(w, h.statsDefaults(r), maxStatsRange, "range exceeds 3660 days")
	if !ok {
		return
	}
	// No data exists after the current epoch start: a future 'to' is
	// clamped there, so it neither sizes the series nor splits the cache.
	if limit := time.Unix(0, scheduler.Start(scheduler.Index(h.now().UnixNano()))); to.After(limit) {
		to = limit
	}
	if !from.Before(to) {
		writeErr(w, http.StatusBadRequest, "'from' must be before the current epoch")
		return
	}
	res, err := h.stats.Stat(ctx, id, kind, stat, from.UnixNano(), to.UnixNano())
	if errors.Is(err, series.ErrNoSNMPTarget) {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	if errors.Is(err, statsapi.ErrBusy) {
		w.Header().Set("Retry-After", "5")
		writeErr(w, http.StatusServiceUnavailable, "statistics busy")
		return
	}
	if err != nil {
		slog.Error("api: stats", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	s := res.Series
	var refID *int64
	if s.RefServerID != nil {
		public, ok := h.publicServers(ctx, w)
		if !ok {
			return
		}
		if public[*s.RefServerID] {
			refID = s.RefServerID
		}
	}
	approx := s.Gaps > 0
	pts := make([]statPointJSON, 0, len(res.Points))
	for _, p := range res.Points {
		pj := statPointJSON{TauS: p.TauS, Value: p.Value, Terms: p.Terms}
		if iv := p.CI; iv != nil {
			pj.CILo, pj.CIHi, pj.EDF = finite(iv.Lo), finite(iv.Hi), finite(iv.EDF)
			pj.Alpha, pj.AlphaRaw = &iv.Alpha, &iv.AlphaRaw
			pj.AlphaReused, pj.AlphaClamped = &iv.AlphaReused, &iv.AlphaClamped
			approx = approx || iv.Approximate
		}
		pts = append(pts, pj)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"series":            string(kind),
		"stat":              statName,
		"domain":            s.Domain,
		"source":            s.Source,
		"tau0_s":            s.Tau0S,
		"tau0_original_s":   s.Tau0OrigS,
		"decimated":         s.Tau0S != s.Tau0OrigS,
		"n":                 res.N,
		"gaps":              s.Gaps,
		"ci_level":          stats.CILevel,
		"approximate":       approx,
		"interval_inferred": s.IntervalInferred,
		"history_sparse":    s.HistorySparse,
		"raw_capped":        s.RawCapped,
		"ref_server_id":     refID,
		"points":            pts,
	})
}
