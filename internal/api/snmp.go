package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"sort"
	"strconv"

	"sixtopia.net/ticktrace/internal/dashcfg"
	"sixtopia.net/ticktrace/internal/snmp/meinberg"
)

// untestedProfile is the profile whose OIDs are not verified against a device.
const untestedProfile = "mbgos"

// hideFlags are the public-redaction switches (per target, and alarms from
// the dashboard setting show_alarms_public), plus the target's poll interval
// (public: it only sets the spacing of the device series).
type hideFlags struct {
	position, identifiers, alarms bool
	pollS                         int
}

// snmpTarget resolves the public server and its SNMP target. A target that is
// merely disabled still serves its stored history. On false the response has
// been written.
func (h *handler) snmpTarget(ctx context.Context, w http.ResponseWriter, r *http.Request) (id int64, hide hideFlags, ok bool) {
	id, ok = h.publicServerID(ctx, w, r)
	if !ok {
		return 0, hideFlags{}, false
	}
	t, found, err := h.st.GetSNMPTarget(ctx, id)
	if err != nil {
		slog.Error("api: get snmp target", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return 0, hideFlags{}, false
	}
	if !found {
		writeErr(w, http.StatusNotFound, "not found")
		return 0, hideFlags{}, false
	}
	show, err := h.showAlarms(ctx)
	if err != nil {
		slog.Error("api: dashboard settings", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return 0, hideFlags{}, false
	}
	return id, hideFlags{position: t.HidePosition, identifiers: t.HideIdentifiers, alarms: !show, pollS: t.PollIntervalS}, true
}

// showAlarms reports whether devices' pending alarms may be shown publicly
// (dashboard setting show_alarms_public; an unset or invalid value reads as
// its default, shown).
func (h *handler) showAlarms(ctx context.Context) (bool, error) {
	v, ok, err := h.st.Setting(ctx, dashcfg.KeyShowAlarms)
	if err != nil {
		return false, err
	}
	if !ok {
		v = dashcfg.Defaults[dashcfg.KeyShowAlarms]
	}
	n, err := dashcfg.Normalize(dashcfg.KeyShowAlarms, v)
	if err != nil {
		n = dashcfg.Defaults[dashcfg.KeyShowAlarms]
	}
	return n == "true", nil
}

type snmpJSON struct {
	TNs      string  `json:"t_ns"`
	AgeS     float64 `json:"age_s"`
	Profile  string  `json:"profile"`
	Untested bool    `json:"untested"`
	// PollIntervalS is the target's SNMP poll interval in seconds.
	PollIntervalS int               `json:"poll_interval_s"`
	Snapshot      meinberg.Snapshot `json:"snapshot"`
	// AlarmList is snapshot.alarms (a LANTIME-NG device's pending alarm
	// numbers) with each number's name and description from
	// MBG-SNMP-LTNG-MIB; null when there is no such text, it is not
	// understood, or the profile is not ltng.
	AlarmList []meinberg.Alarm `json:"alarm_list"`
}

func (h *handler) snmp(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	id, hide, ok := h.snmpTarget(ctx, w, r)
	if !ok {
		return
	}
	atNs, profile, raw, found, err := h.st.LatestSNMPSnapshot(ctx, id)
	if err != nil {
		slog.Error("api: latest snmp snapshot", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	if !found {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	var snap meinberg.Snapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		slog.Error("api: decode snmp snapshot", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	// The stored snapshot is unredacted; position and identifiers are
	// removed here, before anything is marshalled, and only when the target
	// hides them.
	if hide.position {
		snap = snap.RedactPosition()
	}
	if hide.identifiers {
		snap = snap.RedactIdentifiers()
	}
	// Hidden alarms: neither the raw text nor the decoded list is served
	// (alarms is omitted, alarm_list is null), so the card shows none.
	if hide.alarms {
		snap.Alarms = nil
	}
	writeJSON(w, http.StatusOK, snmpJSON{
		TNs:           strconv.FormatInt(atNs, 10),
		AgeS:          float64(h.now().UnixNano()-atNs) / 1e9,
		Profile:       profile,
		Untested:      profile == untestedProfile,
		PollIntervalS: hide.pollS,
		Snapshot:      snap,
		AlarmList:     alarmList(profile, snap.Alarms),
	})
}

// alarmList describes the pending alarms of an ltng snapshot (see snmpJSON).
func alarmList(profile string, alarms *string) []meinberg.Alarm {
	if profile != string(meinberg.ProfileLTNG) || alarms == nil {
		return nil
	}
	return meinberg.PendingAlarms(*alarms)
}

type rateJSON struct {
	TNs      string  `json:"t_ns"`
	Rate     float64 `json:"rate"`
	WindowNs string  `json:"window_ns"`
	WindowS  float64 `json:"window_s"`
}

// reqRate returns {"average_over_s", "rates"}. Each rate is averaged over its
// own window (window_ns / window_s); average_over_s is the median window of
// the returned rows, or null when there are none.
func (h *handler) reqRate(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	id, _, ok := h.snmpTarget(ctx, w, r)
	if !ok {
		return
	}
	from, to, ok := parseRange(w, r.URL.Query())
	if !ok {
		return
	}
	rows, err := h.st.ReqRates(ctx, id, from.UnixNano(), to.UnixNano())
	if err != nil {
		slog.Error("api: req rates", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	out := make([]rateJSON, 0, len(rows))
	wins := make([]int64, 0, len(rows))
	for _, x := range rows {
		out = append(out, rateJSON{
			TNs: strconv.FormatInt(x.AtNs, 10), Rate: x.PerSecond,
			WindowNs: strconv.FormatInt(x.WindowNs, 10), WindowS: float64(x.WindowNs) / 1e9,
		})
		wins = append(wins, x.WindowNs)
	}
	var avg *float64
	if len(wins) > 0 {
		sort.Slice(wins, func(i, j int) bool { return wins[i] < wins[j] })
		n := len(wins)
		m := float64(wins[n/2])
		if n%2 == 0 {
			m = (float64(wins[n/2-1]) + float64(wins[n/2])) / 2
		}
		v := m / 1e9
		avg = &v
	}
	writeJSON(w, http.StatusOK, map[string]any{"average_over_s": avg, "rates": out})
}

// publicMetrics names the MIB objects whose metric series the public API
// serves: those the dashboard and graphs request (the refclock offset) and
// those the public device card already shows from the snapshot (request
// counters, temperature, satellites, pending alarms). Every other object,
// known or not, answers 404.
var publicMetrics = map[string]bool{
	"mbgLtNgNtpRefclockOffset":            true,
	"mbgLtNgNtpCCTotalRequests":           true,
	"mbgLtNgNtpCCTotalRequestsLastMinute": true,
	"mbgLtNgNtpCCTotalRequestsLastHour":   true,
	"mbgLtNgNtpCCTotalRequestsCurrentDay": true,
	"mbgLtNgSysTempCelsius":               true,
	"mbgLtNgRefclockStatusA":              true,
	"mbgLtNgRefclockMaxStatusA":           true,
	"mbgOsReceiverGoodSv":                 true,
	"mbgOsReceiverSv":                     true,
	"mbgLtNgListOfPendingAlarms":          true,
}

type metricPointJSON struct {
	TNs  string  `json:"t_ns"`
	Int  *int64  `json:"int"`
	Uint *string `json:"uint"`
	Text *string `json:"text"`
}

func (h *handler) snmpMetrics(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	id, hide, ok := h.snmpTarget(ctx, w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	key, idx := q.Get("key"), q.Get("idx")
	if key == "" {
		writeErr(w, http.StatusBadRequest, "'key' is required")
		return
	}
	// The database holds every polled object, position and identifier
	// metrics unredacted, and values of OIDs the generated table does not
	// know under their raw OID. Serve only the public allowlist (anything
	// else answers exactly like an unknown key, so the set of polled objects
	// cannot be enumerated), and still refuse position and identifier
	// objects when the target hides them, and alarm objects when the admin
	// hides alarms.
	if _, known := meinberg.ObjectByName(key); !known || !publicMetrics[key] ||
		(hide.position && meinberg.PositionObjects[key]) ||
		(hide.identifiers && meinberg.IdentifierObjects[key]) ||
		(hide.alarms && meinberg.AlarmObjects[key]) {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	from, to, ok := parseRange(w, q)
	if !ok {
		return
	}
	rows, err := h.st.SNMPMetricSeries(ctx, id, key, idx, from.UnixNano(), to.UnixNano())
	if err != nil {
		slog.Error("api: snmp metric series", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	pts := make([]metricPointJSON, 0, len(rows))
	for _, p := range rows {
		pj := metricPointJSON{TNs: strconv.FormatInt(p.AtNs, 10), Int: p.Int, Text: p.Text}
		if p.Uint != nil {
			s := strconv.FormatUint(*p.Uint, 10)
			pj.Uint = &s
		}
		pts = append(pts, pj)
	}
	writeJSON(w, http.StatusOK, map[string]any{"key": key, "idx": idx, "points": pts})
}
