package adminsvc

import (
	"context"
	"time"

	"sixtopia.net/ticktrace/internal/hostclock"
	"sixtopia.net/ticktrace/internal/hwts"
	"sixtopia.net/ticktrace/internal/store"
)

// HealthStore is the repository subset the measurement health page uses.
type HealthStore interface {
	LatestHostClock(ctx context.Context) (hostclock.Reading, bool, error)
	LatestTimestampSources(ctx context.Context) (tx, rx string, err error)
	RecentSNMPErrors(ctx context.Context, sinceNs int64, limit int) ([]store.SNMPErrorEvent, error)
	RecentKoDEvents(ctx context.Context, sinceNs int64, limit int) ([]store.KoDEvent, error)
	ListServers(ctx context.Context) ([]store.Server, error)
}

// HealthDeps configures the health service.
type HealthDeps struct {
	Store HealthStore
	// NetworkMode and Interface are the startup detection (netmode).
	NetworkMode string
	Interface   string
	// HWTS queries the interface's hardware timestamping capability; nil
	// uses hwts.Detect.
	HWTS func(ifname string) hwts.Capability
	// Window is how far back SNMP errors and KoD events are listed (0: 7 days).
	Window time.Duration
	// Limit caps each event list (0: 50).
	Limit int
	Now   func() time.Time
}

// Health builds the Measurement health page.
type Health struct{ d HealthDeps }

// NewHealth returns the health service.
func NewHealth(d HealthDeps) *Health {
	if d.HWTS == nil {
		d.HWTS = hwts.Detect
	}
	if d.Window <= 0 {
		d.Window = 7 * 24 * time.Hour
	}
	if d.Limit <= 0 {
		d.Limit = 50
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.NetworkMode == "" {
		d.NetworkMode = "unknown"
	}
	return &Health{d: d}
}

// HWTSLabelForm is how the page labels the hardware timestamping line
// (shown, never used); Status fills the first part, Note the second.
const HWTSLabelForm = "supported / not supported — not used in this version"

// HealthView is the Measurement health page.
type HealthView struct {
	HostClock            HostClockView   `json:"host_clock"`
	Timestamping         TimestampingSrc `json:"timestamping"`
	NetworkMode          string          `json:"network_mode"` // host, isolated or unknown
	Interface            string          `json:"interface"`
	HardwareTimestamping HWTSView        `json:"hardware_timestamping"`
	SNMPErrors           []SNMPErrorView `json:"snmp_errors"`
	KoDEvents            []KoDEventView  `json:"kod_events"`
	// BackedOff lists servers under a RATE back-off or refused (DENY/RSTR):
	// the candidates for RATE reset (Servers.ResetRate) or re-enable.
	BackedOff []BackoffView `json:"backed_off"`
}

// HostClockView is the newest adjtimex reading.
type HostClockView struct {
	Available  bool    `json:"available"`
	At         string  `json:"at"`
	Synced     bool    `json:"synced"`
	Status     int32   `json:"status"` // raw STA_* bits
	MaxErrorUs int64   `json:"maxerror_us"`
	EstErrorUs int64   `json:"esterror_us"`
	OffsetNs   int64   `json:"offset_ns"`
	FreqPPB    float64 `json:"freq_ppb"`
	TAI        int32   `json:"tai"`
}

// TimestampingSrc is where T1 and T4 of the newest sample came from:
// "kernel" or "user" (fallback); "" before the first sample.
type TimestampingSrc struct {
	TX string `json:"tx"`
	RX string `json:"rx"`
}

// HWTSView is the NIC's hardware timestamping capability; hardware
// timestamping is never used in this version.
type HWTSView struct {
	Interface string `json:"interface"`
	// Status is "supported", "not supported", "supported for PTP only —
	// not usable for NTP" (the NIC's receive filters do not cover NTP
	// packets) or "unknown".
	Status string `json:"status"`
	Detail string `json:"detail"`
	Note   string `json:"note"` // "not used in this version"
}

// SNMPErrorView is one failed SNMP poll.
type SNMPErrorView struct {
	ServerID int64  `json:"server_id"`
	Label    string `json:"label"`
	Time     string `json:"time"`
	Error    string `json:"error"`
}

// KoDEventView is one kiss-o'-death received.
type KoDEventView struct {
	ServerID int64  `json:"server_id"`
	Label    string `json:"label"`
	Time     string `json:"time"`
	Epoch    int64  `json:"epoch"`
	Kiss     string `json:"kiss"`
}

// BackoffView is a server's KoD state.
type BackoffView struct {
	ID                 int64  `json:"id"`
	Label              string `json:"label"`
	BackoffMult        int    `json:"backoff_mult"`
	State              string `json:"state"`
	EffectiveIntervalS int    `json:"effective_interval_s"`
}

// Get assembles the page.
func (h *Health) Get(ctx context.Context) (HealthView, error) {
	st := h.d.Store
	v := HealthView{NetworkMode: h.d.NetworkMode, Interface: h.d.Interface,
		SNMPErrors: []SNMPErrorView{}, KoDEvents: []KoDEventView{}, BackedOff: []BackoffView{}}
	hc, ok, err := st.LatestHostClock(ctx)
	if err != nil {
		return HealthView{}, err
	}
	if ok {
		v.HostClock = HostClockView{Available: true, At: timeString(hc.AtNs), Synced: hc.Synced, Status: hc.Status,
			MaxErrorUs: hc.MaxErrorUs, EstErrorUs: hc.EstErrorUs, OffsetNs: hc.OffsetNs, FreqPPB: hc.FreqPPB, TAI: hc.TAI}
	}
	if v.Timestamping.TX, v.Timestamping.RX, err = st.LatestTimestampSources(ctx); err != nil {
		return HealthView{}, err
	}

	c := hwts.Capability{Status: hwts.Unknown, Detail: "no network interface detected", Note: hwts.NotUsedNote}
	if h.d.Interface != "" {
		c = h.d.HWTS(h.d.Interface)
	}
	v.HardwareTimestamping = HWTSView{Interface: h.d.Interface, Status: c.Status.String(), Detail: c.Detail, Note: hwts.NotUsedNote}

	since := h.d.Now().Add(-h.d.Window).UnixNano()
	errs, err := st.RecentSNMPErrors(ctx, since, h.d.Limit)
	if err != nil {
		return HealthView{}, err
	}
	for _, e := range errs {
		v.SNMPErrors = append(v.SNMPErrors, SNMPErrorView{ServerID: e.ServerID, Label: e.Label, Time: timeString(e.TNs), Error: e.Error})
	}
	kods, err := st.RecentKoDEvents(ctx, since, h.d.Limit)
	if err != nil {
		return HealthView{}, err
	}
	for _, k := range kods {
		v.KoDEvents = append(v.KoDEvents, KoDEventView{ServerID: k.ServerID, Label: k.Label,
			Time: k.T.UTC().Format(time.RFC3339Nano), Epoch: k.Epoch, Kiss: k.Kiss})
	}
	servers, err := st.ListServers(ctx)
	if err != nil {
		return HealthView{}, err
	}
	follows := store.FollowsOthers(servers)
	for _, s := range servers {
		if s.BackoffMult > 1 || s.State == "refused" {
			v.BackedOff = append(v.BackedOff, BackoffView{ID: s.ID, Label: s.Label, BackoffMult: s.BackoffMult,
				State: s.State, EffectiveIntervalS: s.EffectiveIntervalS(follows)})
		}
	}
	return v, nil
}
