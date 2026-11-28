// Package api serves the read-only JSON API.
//
// Absolute timestamps (t_ns) are encoded as JSON strings holding the decimal
// int64: browsers parse JSON numbers as float64, which cannot represent
// nanosecond Unix times exactly. Durations stay JSON numbers.
package api

import (
	"context"
	"encoding/json"
	"io/fs"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"sync/atomic"
	"time"

	"sixtopia.net/ticktrace/internal/hostclock"
	"sixtopia.net/ticktrace/internal/refid"
	"sixtopia.net/ticktrace/internal/snmp/meinberg"
	"sixtopia.net/ticktrace/internal/store"
)

const (
	maxRange     = 7 * 24 * time.Hour
	defaultRange = time.Hour
	dbTimeout    = 5 * time.Second
)

// Store is the subset of the repository the API reads.
type Store interface {
	ListServers(ctx context.Context) ([]store.Server, error)
	Samples(ctx context.Context, serverID, fromNs, toNs int64) ([]store.SampleRow, error)
	Ping(ctx context.Context) error
	LatestTimestampSources(ctx context.Context) (tx, rx string, err error)
	LatestHostClock(ctx context.Context) (hostclock.Reading, bool, error)
	GetSNMPTarget(ctx context.Context, serverID int64) (store.SNMPTarget, bool, error)
	ListSNMPTargets(ctx context.Context) ([]store.SNMPTarget, error)
	LatestSNMPSnapshot(ctx context.Context, serverID int64) (atNs int64, profile string, snapshot []byte, ok bool, err error)
	Comparisons(ctx context.Context, serverID int64, mode string, fromNs, toNs int64) ([]store.ComparisonRow, error)
	SampleAgg(ctx context.Context, serverID int64, bucket string, fromNs, toNs int64) ([]store.AggRow, error)
	ComparisonAgg(ctx context.Context, serverID int64, mode, bucket string, fromNs, toNs int64) ([]store.ComparisonAggRow, error)
	Setting(ctx context.Context, key string) (string, bool, error)
	ListLinks(ctx context.Context) ([]store.Link, error)
	ListTexts(ctx context.Context) ([]store.Text, error)
	CurrentStatuses(ctx context.Context) (map[int64]store.StatusEvent, error)
	StatusEvents(ctx context.Context, serverID, fromNs, toNs int64) ([]store.StatusEvent, error)
	StatusEventBefore(ctx context.Context, serverID, atNs int64) (store.StatusEvent, bool, error)
	StatusCurrents(ctx context.Context) (map[int64]store.StatusCurrent, error)
	ReqRates(ctx context.Context, serverID, fromNs, toNs int64) ([]meinberg.Rate, error)
	SNMPMetricSeries(ctx context.Context, serverID int64, key, idx string, fromNs, toNs int64) ([]struct {
		AtNs int64
		store.SNMPMetricRow
	}, error)
	GetDeviceAPITarget(ctx context.Context, serverID int64) (store.DeviceAPITarget, bool, error)
	ListDeviceAPITargets(ctx context.Context) ([]store.DeviceAPITarget, error)
	LatestDeviceAPISnapshot(ctx context.Context, serverID int64) (atNs int64, snapshot []byte, ok bool, err error)
	DeviceAPIMetricSeries(ctx context.Context, serverID int64, key, idx string, all bool, fromNs, toNs int64) ([]store.DeviceAPIPoint, error)
	// The signal environment (internal/gnssenv).
	DeviceAPIMetricBuckets(ctx context.Context, serverID int64, key string, fromNs, toNs, bucketNs int64) ([]store.DeviceAPIPoint, error)
	GNSSFirstObs(ctx context.Context, serverID int64) (int64, bool, error)
	GetGNSSEnvState(ctx context.Context, serverID int64) (store.GNSSEnvState, error)
	GNSSBaseline(ctx context.Context, serverID int64) ([]store.GNSSBaselineCell, error)
	GNSSObsRange(ctx context.Context, serverID, fromNs, toNs int64, minEl int, system string) ([]store.GNSSObs, error)
	GNSSEvents(ctx context.Context, serverID, sinceNs int64, limit int) ([]store.GNSSEvent, error)
	ActiveGNSSEvent(ctx context.Context, serverID int64) (store.GNSSEvent, bool, error)
	GNSSEnvMap(ctx context.Context, serverID int64, windowS int) (computedNs int64, payload []byte, ok bool, err error)
}

type handler struct {
	st    Store
	mode  string
	iface string
	now   func() time.Time
	stats StatsService

	origins   []string // extra origins allowed to open the time WebSocket
	timeConns atomic.Int32
	// Per-client cap of time connections.
	clientIP       func(*http.Request) netip.Addr
	timePerClientN int
	perClient      clientConns
	spa            fs.FS

	monitorOff bool // TICKTRACE_NO_MONITOR: stored data only

	graphs GraphRoutes
}

// GraphRoutes serves the embeddable PNG graphs (internal/graphsvc): Handler
// answers GET/HEAD /graph/{slug}.png, ListHandler GET /api/v1/graphs.
type GraphRoutes interface {
	Handler() http.Handler
	ListHandler() http.Handler
}

// WithGraphs enables the PNG graph routes and the graph list.
func WithGraphs(g GraphRoutes) Option { return func(h *handler) { h.graphs = g } }

// Option configures the handler.
type Option func(*handler)

// WithMonitorDisabled reports in /healthz and /api/v1/config that this
// instance serves stored data only (no probing, polling or evaluation).
func WithMonitorDisabled() Option { return func(h *handler) { h.monitorOff = true } }

// monitorState is "disabled" with WithMonitorDisabled, else "enabled".
func (h *handler) monitorState() string {
	if h.monitorOff {
		return "disabled"
	}
	return "enabled"
}

// WithStats enables the stability statistics endpoint.
func WithStats(s StatsService) Option { return func(h *handler) { h.stats = s } }

// New returns the API handler. mode is the detected network mode and iface
// the default-route interface, both reported by the measurement health route.
func New(st Store, mode, iface string, opts ...Option) http.Handler {
	return newHandler(st, mode, iface, time.Now, opts...)
}

func newHandler(st Store, mode, iface string, now func() time.Time, opts ...Option) http.Handler {
	h := &handler{st: st, mode: mode, iface: iface, now: now}
	for _, o := range opts {
		o(h)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", h.healthz)
	mux.HandleFunc("GET /api/v1/servers", h.servers)
	mux.HandleFunc("GET /api/v1/servers/{id}/samples", h.samples)
	mux.HandleFunc("GET /api/v1/servers/{id}/snmp", h.snmp)
	mux.HandleFunc("GET /api/v1/servers/{id}/reqrate", h.reqRate)
	mux.HandleFunc("GET /api/v1/servers/{id}/snmp/metrics", h.snmpMetrics)
	mux.HandleFunc("GET /api/v1/servers/{id}/device-api", h.deviceAPI)
	mux.HandleFunc("GET /api/v1/servers/{id}/device-api/metrics", h.deviceAPIMetrics)
	mux.HandleFunc("GET /api/v1/servers/{id}/gnss-env", h.gnssEnv)
	mux.HandleFunc("GET /api/v1/servers/{id}/comparison", h.comparison)
	mux.HandleFunc("GET /api/v1/servers/{id}/comparison/agg", h.comparisonAgg)
	mux.HandleFunc("GET /api/v1/servers/{id}/samples/agg", h.samplesAgg)
	if h.stats != nil {
		mux.HandleFunc("GET /api/v1/servers/{id}/stats", h.statsHandler)
	}
	mux.HandleFunc("GET /api/v1/servers/{id}/status", h.serverStatus)
	mux.HandleFunc("GET /api/v1/comparison/matrix", h.matrix)
	mux.HandleFunc("GET /api/v1/dashboard", h.dashboard)
	mux.HandleFunc("GET /api/v1/time/ws", h.timeWS)
	mux.HandleFunc("GET /api/v1/config", h.config)
	mux.HandleFunc("GET /api/v1/health/measurement", h.measurement)
	if h.graphs != nil {
		// Nothing but the PNG handler may live under /graph/: every path
		// there gets the Image header class (httpsec.ClassOf), which allows
		// hot-linking and framing from anywhere. A page, an asset or an API
		// route registered below /graph/ would lose its frame restriction
		// and its policy (TestOnlyThePNGHandlerUnderGraph).
		mux.Handle("GET /graph/{file}", h.graphs.Handler())
		mux.Handle("GET /api/v1/graphs", h.graphs.ListHandler())
	}
	// Unknown API paths stay a JSON 404, never the SPA.
	mux.HandleFunc("GET /api/", func(w http.ResponseWriter, r *http.Request) {
		writeErr(w, http.StatusNotFound, "not found")
	})
	if h.spa != nil {
		h.registerSPA(mux)
	}
	return mux
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		slog.Error("api: encode response", "err", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_, _ = w.Write(append(b, '\n'))
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func (h *handler) healthz(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	if err := h.st.Ping(ctx); err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unavailable", "monitor": h.monitorState()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "monitor": h.monitorState()})
}

// serverJSON is a server as the public API shows it. The NTP host and port
// are deliberately absent: a server's address is private and only the admin
// API serves it.
type serverJSON struct {
	ID          int64  `json:"id"`
	Label       string `json:"label"`
	IsReference bool   `json:"is_reference"`
	IntervalS   int    `json:"interval_s"`
	State       string `json:"state"`
	SNMP        bool   `json:"snmp"`
	// DeviceAPI is set when the server has a meinbergOS API source.
	DeviceAPI bool `json:"device_api"`
}

func (h *handler) servers(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	list, err := h.st.ListServers(ctx)
	if err != nil {
		slog.Error("api: list servers", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	targets, err := h.st.ListSNMPTargets(ctx)
	if err != nil {
		slog.Error("api: list snmp targets", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	hasSNMP := make(map[int64]bool, len(targets))
	for _, t := range targets {
		hasSNMP[t.ServerID] = true
	}
	apis, err := h.st.ListDeviceAPITargets(ctx)
	if err != nil {
		slog.Error("api: list device api targets", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	hasAPI := make(map[int64]bool, len(apis))
	for _, t := range apis {
		hasAPI[t.ServerID] = true
	}
	out := make([]serverJSON, 0, len(list))
	follows := store.FollowsOthers(list)
	for _, s := range list {
		if !s.Public {
			continue
		}
		out = append(out, serverJSON{
			ID: s.ID, Label: s.Label,
			IsReference: s.IsReference,
			IntervalS:   s.EffectiveIntervalS(follows),
			State:       s.State,
			SNMP:        hasSNMP[s.ID],
			DeviceAPI:   hasAPI[s.ID],
		})
	}
	writeJSON(w, http.StatusOK, out)
}

type sampleJSON struct {
	TNs           string `json:"t_ns"`
	OffsetNs      int64  `json:"offset_ns"`
	DelayNs       int64  `json:"delay_ns"`
	UncertaintyNs int64  `json:"uncertainty_ns"`
	RootDelayNs   int64  `json:"root_delay_ns"`
	RootDispNs    int64  `json:"root_disp_ns"`
	Stratum       uint8  `json:"stratum"`
	LI            uint8  `json:"li"`
	RefID         string `json:"refid"`
	// RefIDMeaning is the documented meaning of a stratum-1 refid (IANA
	// registry or Meinberg's list); empty for unknown codes and other strata.
	RefIDMeaning string `json:"refid_meaning"`
	Unsync       bool   `json:"unsync"`
	TxSrc        string `json:"tx_src"`
	RxSrc        string `json:"rx_src"`
}

// validNs reports whether t is representable as Unix nanoseconds in int64.
func validNs(t time.Time) bool {
	return !t.Before(time.Unix(0, 0)) && !t.After(time.Unix(0, math.MaxInt64))
}

// publicServerID parses the {id} path value and reports whether it names a
// public server. On false the 404 or 500 response has been written.
func (h *handler) publicServerID(ctx context.Context, w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusNotFound, "not found")
		return 0, false
	}
	list, err := h.st.ListServers(ctx)
	if err != nil {
		slog.Error("api: list servers", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return 0, false
	}
	for _, s := range list {
		if s.ID == id && s.Public {
			return id, true
		}
	}
	writeErr(w, http.StatusNotFound, "not found")
	return 0, false
}

// parseRange reads the from/to query parameters (default: the last hour) and
// enforces the 7-day cap. On false the 400 response has been written.
func parseRange(w http.ResponseWriter, q url.Values) (from, to time.Time, ok bool) {
	return parseRangeCap(w, q, maxRange, "range exceeds 7 days")
}

// parseRangeCap is parseRange with a caller-chosen cap and its error text.
func parseRangeCap(w http.ResponseWriter, q url.Values, limit time.Duration, capMsg string) (from, to time.Time, ok bool) {
	var err error
	toStr, fromStr := q.Get("to"), q.Get("from")
	if toStr != "" {
		if to, err = time.Parse(time.RFC3339Nano, toStr); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid 'to': want RFC3339Nano")
			return from, to, false
		}
	} else {
		to = time.Now()
	}
	if fromStr != "" {
		if from, err = time.Parse(time.RFC3339Nano, fromStr); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid 'from': want RFC3339Nano")
			return from, to, false
		}
	} else {
		from = to.Add(-defaultRange)
	}
	if !validNs(from) || !validNs(to) {
		writeErr(w, http.StatusBadRequest, "time out of range")
		return from, to, false
	}
	if !from.Before(to) {
		writeErr(w, http.StatusBadRequest, "'from' must be before 'to'")
		return from, to, false
	}
	if to.Sub(from) > limit {
		writeErr(w, http.StatusBadRequest, capMsg)
		return from, to, false
	}
	return from, to, true
}

func (h *handler) samples(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	id, ok := h.publicServerID(ctx, w, r)
	if !ok {
		return
	}
	from, to, ok := parseRange(w, r.URL.Query())
	if !ok {
		return
	}

	rows, err := h.st.Samples(ctx, id, from.UnixNano(), to.UnixNano())
	if err != nil {
		slog.Error("api: samples", "err", err)
		writeErr(w, http.StatusInternalServerError, "internal error")
		return
	}
	out := make([]sampleJSON, 0, len(rows))
	for _, s := range rows {
		meaning, _ := refid.Meaning(s.Stratum, s.RefID)
		out = append(out, sampleJSON{
			TNs: strconv.FormatInt(s.TNs, 10), OffsetNs: s.OffsetNs, DelayNs: s.DelayNs,
			UncertaintyNs: s.UncertaintyNs, RootDelayNs: s.RootDelayNs, RootDispNs: s.RootDispNs,
			Stratum: s.Stratum, LI: s.LI, RefID: s.RefID, RefIDMeaning: meaning, Unsync: s.Unsync, TxSrc: s.TxSrc, RxSrc: s.RxSrc,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

func (h *handler) measurement(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), dbTimeout)
	defer cancel()
	tx, rx, err := h.st.LatestTimestampSources(ctx)
	if err != nil {
		slog.Error("api: timestamp sources", "err", err)
		tx, rx = "", ""
	}
	hostClock := map[string]any{"available": false}
	if hc, ok, err := h.st.LatestHostClock(ctx); err != nil {
		slog.Error("api: host clock", "err", err)
	} else if ok {
		hostClock = map[string]any{
			"available":   true,
			"synced":      hc.Synced,
			"maxerror_us": hc.MaxErrorUs,
			"esterror_us": hc.EstErrorUs,
			"offset_ns":   hc.OffsetNs,
			"freq_ppb":    hc.FreqPPB,
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"network_mode": h.mode,
		"interface":    h.iface,
		"timestamping": map[string]string{"tx": tx, "rx": rx},
		"host_clock":   hostClock,
	})
}
