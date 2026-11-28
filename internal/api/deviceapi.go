package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"

	"sixtopia.net/ticktrace/internal/deviceapi"
	"sixtopia.net/ticktrace/internal/gnssenv"
	"sixtopia.net/ticktrace/internal/store"
)

// apiSource resolves the public server and its device API source, and the
// data groups the public may see: the target's group flags, and position
// and identifiers per the server's SNMP flags (hidden without an SNMP
// block). A disabled target still serves its stored data. On false the
// response has been written.
func (h *handler) apiSource(ctx context.Context, w http.ResponseWriter, r *http.Request) (int64, store.DeviceAPITarget, deviceapi.Groups, bool) {
	id, ok := h.publicServerID(ctx, w, r)
	if !ok {
		return 0, store.DeviceAPITarget{}, deviceapi.Groups{}, false
	}
	t, found, err := h.st.GetDeviceAPITarget(ctx, id)
	if err != nil {
		slog.Error("api: get device api target", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return 0, t, deviceapi.Groups{}, false
	}
	if !found {
		writeErr(w, http.StatusNotFound, "not found")
		return 0, t, deviceapi.Groups{}, false
	}
	g := deviceapi.Groups{Receiver: t.PublicReceiver, Antenna: t.PublicAntenna, System: t.PublicSystem, Skyplot: t.PublicSkyplot,
		SignalEnv: t.PublicSignalEnv}
	st, has, err := h.st.GetSNMPTarget(ctx, id)
	if err != nil {
		slog.Error("api: get snmp target", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return 0, t, deviceapi.Groups{}, false
	}
	if has {
		g.Position, g.Identifiers = !st.HidePosition, !st.HideIdentifiers
	}
	return id, t, g, true
}

type deviceAPIJSON struct {
	TNs  string  `json:"t_ns"`
	AgeS float64 `json:"age_s"`
	// PollIntervalS is the source's poll interval; Stale is set when the
	// snapshot is older than three intervals (the card then omits it).
	PollIntervalS int                `json:"poll_interval_s"`
	Stale         bool               `json:"stale"`
	Snapshot      deviceapi.Snapshot `json:"snapshot"`
	// SignalAlert is the open signal environment event in a few words
	// ("C/N0 −8 dB · all signals"), only while the group is public.
	SignalAlert *signalAlertJSON `json:"signal_alert,omitempty"`
}

type signalAlertJSON struct {
	Text    string  `json:"text"`
	Title   string  `json:"title"`
	WorstDB float64 `json:"worst_db"`
	StartNs string  `json:"start_ns"`
}

// deviceAPI serves the latest decoded meinbergOS API snapshot with the
// private groups removed before anything is marshalled. It carries no
// address: the base URL, interface and peer addresses are never collected
// into the snapshot, and the configuration is never read.
func (h *handler) deviceAPI(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	id, t, groups, ok := h.apiSource(ctx, w, r)
	if !ok {
		return
	}
	atNs, raw, found, err := h.st.LatestDeviceAPISnapshot(ctx, id)
	if err != nil {
		slog.Error("api: latest device api snapshot", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	if !found {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	var snap deviceapi.Snapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		slog.Error("api: decode device api snapshot", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	iv := deviceapi.IntervalS(t.PollIntervalS)
	age := float64(h.now().UnixNano()-atNs) / 1e9
	out := deviceAPIJSON{
		TNs: strconv.FormatInt(atNs, 10), AgeS: age, PollIntervalS: iv, Stale: age > float64(3*iv),
		Snapshot: snap.Redact(groups),
	}
	if groups.SignalEnv {
		e, open, err := h.st.ActiveGNSSEvent(ctx, id)
		if err != nil {
			slog.Error("api: active gnss event", "err", err)
			writeErr(w, http.StatusInternalServerError, "internal error")
			return
		}
		if open {
			out.SignalAlert = &signalAlertJSON{Text: gnssenv.AlertOf(e), Title: gnssenv.ViewOf(e).Title, WorstDB: e.WorstDB,
				StartNs: strconv.FormatInt(e.StartNs, 10)}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// publicAPIMetrics are the series the public card and server page chart:
// antenna temperature, satellites used per constellation and the mean
// C/N0 per constellation. Each is served only while its group is public;
// every other key answers like an unknown one.
var publicAPIMetrics = map[string]bool{
	deviceapi.MetricAntennaTempC: true,
	deviceapi.MetricSatsUsed:     true,
	deviceapi.MetricCN0Mean:      true,
	// The signal environment's interference index per frequency group.
	deviceapi.MetricInterferenceDB: true,
}

type apiPointJSON struct {
	TNs string  `json:"t_ns"`
	V   float64 `json:"v"`
}

type apiSeriesJSON struct {
	Idx    string         `json:"idx"`
	Points []apiPointJSON `json:"points"`
}

// deviceAPIMetrics returns {"key", "series": [{"idx", "points"}]}: one
// series per index of the key (the constellation for satellites and C/N0),
// or only idx when it is given.
func (h *handler) deviceAPIMetrics(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	id, _, groups, ok := h.apiSource(ctx, w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	key := q.Get("key")
	if key == "" {
		writeErr(w, http.StatusBadRequest, "'key' is required")
		return
	}
	if !publicAPIMetrics[key] || !groups.Allowed(key) {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	from, to, ok := parseRange(w, q)
	if !ok {
		return
	}
	idx, all := q.Get("idx"), !q.Has("idx")
	rows, err := h.st.DeviceAPIMetricSeries(ctx, id, key, idx, all, from.UnixNano(), to.UnixNano())
	if err != nil {
		slog.Error("api: device api metric series", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	series := []apiSeriesJSON{}
	at := map[string]int{}
	for _, p := range rows {
		i, seen := at[p.Idx]
		if !seen {
			i = len(series)
			at[p.Idx] = i
			series = append(series, apiSeriesJSON{Idx: p.Idx, Points: []apiPointJSON{}})
		}
		series[i].Points = append(series[i].Points, apiPointJSON{TNs: strconv.FormatInt(p.AtNs, 10), V: p.Value})
	}
	writeJSON(w, http.StatusOK, map[string]any{"key": key, "series": series})
}
