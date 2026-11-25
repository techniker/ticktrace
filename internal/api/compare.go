package api

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"sixtopia.net/ticktrace/internal/store"
)

const (
	modeReference = "reference"
	modeEnsemble  = "ensemble"

	labelReference = "reference server"
	labelEnsemble  = "ensemble median"
	noteReference  = "Common-view cancellation is weaker when servers are on different networks (asymmetry differences remain)."

	maxAgg1m = 31 * 24 * time.Hour
	maxAgg1h = 3660 * 24 * time.Hour
)

// modeParam resolves the mode query parameter, defaulting to the
// comparison_mode setting. On false the response has been written.
func (h *handler) modeParam(ctx context.Context, w http.ResponseWriter, r *http.Request) (string, bool) {
	m := r.URL.Query().Get("mode")
	if m == "" {
		v, ok, err := h.st.Setting(ctx, "comparison_mode")
		if err != nil {
			slog.Error("api: comparison_mode setting", "err", err)
			writeErr(w, http.StatusInternalServerError, "internal error")
			return "", false
		}
		if ok && (v == modeReference || v == modeEnsemble) {
			return v, true
		}
		return modeReference, true
	}
	if m != modeReference && m != modeEnsemble {
		writeErr(w, http.StatusBadRequest, "invalid 'mode': want reference or ensemble")
		return "", false
	}
	return m, true
}

type comparePointJSON struct {
	TNs         string `json:"t_ns"`
	DeltaNs     *int64 `json:"delta_ns"`
	UNs         *int64 `json:"u_ns"`
	Reason      string `json:"reason"`
	Members     int    `json:"members"`
	RefServerID *int64 `json:"ref_server_id"`
	// Samples is how many samples the server had in the epoch (the
	// minimum-delay one is compared); omitted when unknown.
	Samples int `json:"samples,omitempty"`
}

func (h *handler) comparison(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	id, ok := h.publicServerID(ctx, w, r)
	if !ok {
		return
	}
	mode, ok := h.modeParam(ctx, w, r)
	if !ok {
		return
	}
	from, to, ok := parseRange(w, r.URL.Query())
	if !ok {
		return
	}
	rows, err := h.st.Comparisons(ctx, id, mode, from.UnixNano(), to.UnixNano())
	if err != nil {
		slog.Error("api: comparisons", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	public := map[int64]bool{}
	if mode == modeReference {
		if public, ok = h.publicServers(ctx, w); !ok {
			return
		}
	}
	pts := make([]comparePointJSON, 0, len(rows))
	for _, c := range rows {
		p := comparePointJSON{
			TNs: strconv.FormatInt(c.TNs, 10), DeltaNs: c.DeltaNs, UNs: c.UNs,
			Reason: c.Reason, Members: c.Members, Samples: c.Samples,
		}
		if c.RefServerID != nil && public[*c.RefServerID] {
			p.RefServerID = c.RefServerID
		}
		pts = append(pts, p)
	}
	writeJSON(w, http.StatusOK, modeResponse(mode, pts))
}

type aggPointJSON struct {
	BucketNs         string `json:"bucket_ns"`
	N                int64  `json:"n"`
	MinNs            int64  `json:"min_ns"`
	MaxNs            int64  `json:"max_ns"`
	MeanNs           string `json:"mean_ns"`
	MinDelayOffsetNs int64  `json:"min_delay_offset_ns"`
	MinDelayNs       int64  `json:"min_delay_ns"`
}

// aggRange validates the bucket parameter and the bucket-specific range cap.
func aggRange(w http.ResponseWriter, r *http.Request) (bucket string, from, to time.Time, ok bool) {
	q := r.URL.Query()
	bucket = q.Get("bucket")
	switch bucket {
	case "1m":
		from, to, ok = parseRangeCap(w, q, maxAgg1m, "range exceeds 31 days for bucket 1m")
	case "1h":
		from, to, ok = parseRangeCap(w, q, maxAgg1h, "range exceeds 3660 days for bucket 1h")
	default:
		writeErr(w, http.StatusBadRequest, "invalid 'bucket': want 1m or 1h")
	}
	return bucket, from, to, ok
}

func aggPoint(a store.AggRow) aggPointJSON {
	return aggPointJSON{
		BucketNs: strconv.FormatInt(a.BucketNs, 10), N: a.N, MinNs: a.MinNs, MaxNs: a.MaxNs,
		MeanNs: a.MeanNs, MinDelayOffsetNs: a.MinDelayOffsetNs, MinDelayNs: a.MinDelayNs,
	}
}

func writeAgg(w http.ResponseWriter, rows []store.AggRow, err error) {
	if err != nil {
		slog.Error("api: aggregate", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	out := make([]aggPointJSON, 0, len(rows))
	for _, a := range rows {
		out = append(out, aggPoint(a))
	}
	writeJSON(w, http.StatusOK, out)
}

// compareAggPointJSON is one comparison bucket. Buckets are split per
// reference server; ref_server_id is null for mode ensemble and for a
// reference server that is not public.
type compareAggPointJSON struct {
	aggPointJSON
	RefServerID *int64 `json:"ref_server_id"`
}

// publicServers maps every server ID to whether it is public. On false the
// response has been written.
func (h *handler) publicServers(ctx context.Context, w http.ResponseWriter) (map[int64]bool, bool) {
	list, err := h.st.ListServers(ctx)
	if err != nil {
		slog.Error("api: list servers", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return nil, false
	}
	public := make(map[int64]bool, len(list))
	for _, s := range list {
		public[s.ID] = s.Public
	}
	return public, true
}

// modeResponse is the envelope of both comparison endpoints.
func modeResponse(mode string, points any) map[string]any {
	resp := map[string]any{"mode": mode, "label": labelEnsemble, "points": points}
	if mode == modeReference {
		resp["label"] = labelReference
		resp["note"] = noteReference
	}
	return resp
}

func (h *handler) samplesAgg(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	id, ok := h.publicServerID(ctx, w, r)
	if !ok {
		return
	}
	bucket, from, to, ok := aggRange(w, r)
	if !ok {
		return
	}
	rows, err := h.st.SampleAgg(ctx, id, bucket, from.UnixNano(), to.UnixNano())
	writeAgg(w, rows, err)
}

func (h *handler) comparisonAgg(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	id, ok := h.publicServerID(ctx, w, r)
	if !ok {
		return
	}
	mode, ok := h.modeParam(ctx, w, r)
	if !ok {
		return
	}
	bucket, from, to, ok := aggRange(w, r)
	if !ok {
		return
	}
	rows, err := h.st.ComparisonAgg(ctx, id, mode, bucket, from.UnixNano(), to.UnixNano())
	if err != nil {
		slog.Error("api: comparison aggregate", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	public := map[int64]bool{}
	if mode == modeReference {
		if public, ok = h.publicServers(ctx, w); !ok {
			return
		}
	}
	pts := make([]compareAggPointJSON, 0, len(rows))
	for _, a := range rows {
		p := compareAggPointJSON{aggPointJSON: aggPoint(a.AggRow)}
		if a.RefServerID != nil && public[*a.RefServerID] {
			p.RefServerID = a.RefServerID
		}
		pts = append(pts, p)
	}
	writeJSON(w, http.StatusOK, modeResponse(mode, pts))
}

func (h *handler) config(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	v, ok, err := h.st.Setting(ctx, "comparison_mode")
	if err != nil {
		slog.Error("api: comparison_mode setting", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	if !ok || (v != modeReference && v != modeEnsemble) {
		v = modeReference
	}
	writeJSON(w, http.StatusOK, map[string]string{"comparison_mode": v, "monitor": h.monitorState()})
}
