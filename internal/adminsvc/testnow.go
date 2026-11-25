package adminsvc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"sixtopia.net/ticktrace/internal/ntp"
	"sixtopia.net/ticktrace/internal/secret"
	"sixtopia.net/ticktrace/internal/snmp"
	"sixtopia.net/ticktrace/internal/snmppoll"
	"sixtopia.net/ticktrace/internal/store"
)

// NTPProber runs one NTP burst against a host.
type NTPProber interface {
	Probe(ctx context.Context, host string, port uint16) (ntp.CycleResult, error)
}

// SNMPPoller computes one SNMP poll without storing anything or changing
// a running poller's state (*snmppoll.Poller's Poll).
type SNMPPoller interface {
	Poll(ctx context.Context, srv store.Server, t store.SNMPTarget) (store.SNMPPollRecord, error)
}

// BurstProber is the production NTPProber: it resolves the host (first
// address, as the collector does) and runs ntp.Burst on its own sockets.
// It writes nothing and does not apply a kiss-o'-death, so the scheduler's
// state is untouched.
type BurstProber struct {
	Transport ntp.Transport
	// Resolve looks up a host name; nil uses the default resolver.
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	// Burst configures the burst; a zero value selects ntp.DefaultBurstConfig.
	Burst ntp.BurstConfig
}

// Probe resolves host and runs one burst.
func (b BurstProber) Probe(ctx context.Context, host string, port uint16) (ntp.CycleResult, error) {
	addr, err := netip.ParseAddr(host)
	if err != nil {
		resolve := b.Resolve
		if resolve == nil {
			resolve = func(ctx context.Context, h string) ([]netip.Addr, error) {
				return net.DefaultResolver.LookupNetIP(ctx, "ip", h)
			}
		}
		addrs, err := resolve(ctx, host)
		if err != nil {
			return ntp.CycleResult{Best: -1}, fmt.Errorf("resolve %s: %w", host, err)
		}
		if len(addrs) == 0 {
			return ntp.CycleResult{Best: -1}, fmt.Errorf("resolve %s: no addresses", host)
		}
		addr = addrs[0]
	}
	cfg := b.Burst
	if cfg.Count == 0 {
		cfg = ntp.DefaultBurstConfig()
	}
	return ntp.Burst(ctx, b.Transport, netip.AddrPortFrom(addr.Unmap(), port), cfg), nil
}

// DefaultTestTimeout bounds one "test now": a burst takes about 8 s
// (4 requests 2 s apart, 1.5 s timeout), an SNMP poll at most 30 s.
const DefaultTestTimeout = 40 * time.Second

// Tester runs "test now": one NTP burst and one SNMP poll of a server,
// concurrently, returning the raw results with credentials scrubbed.
// Nothing is stored and no scheduler or poller state changes. One test per
// server runs at a time, and a server is tested again only after
// TestCooldown: every test sends a full burst on top of the regular
// schedule, and a server answers too many requests with a kiss-o'-death.
type Tester struct {
	st       ServerStore
	ntp      NTPProber
	snmp     SNMPPoller // nil: SNMP is never polled
	box      *secret.Box
	timeout  time.Duration
	cooldown time.Duration
	now      func() time.Time

	mu   sync.Mutex
	busy map[int64]bool
	last map[int64]time.Time // when the last test of a server finished
}

// TestCooldown is the pause between two tests of the same server.
const TestCooldown = 10 * time.Second

// NewTester returns the "test now" service.
func NewTester(st ServerStore, prober NTPProber, poller SNMPPoller, box *secret.Box) *Tester {
	return &Tester{st: st, ntp: prober, snmp: poller, box: box, timeout: DefaultTestTimeout, cooldown: TestCooldown,
		now: time.Now, busy: map[int64]bool{}, last: map[int64]time.Time{}}
}

// SetClock replaces the clock the cooldown is measured with (tests).
func (t *Tester) SetClock(now func() time.Time) { t.now = now }

// SNMP part of a test: polled, or why not.
const (
	SNMPPolled        = "polled"
	SNMPNotConfigured = "not configured" // the server has no SNMP block
	SNMPUnavailable   = "unavailable"    // this process has no SNMP poller
)

// Warnings of a test of a server under a kiss-o'-death.
const (
	WarnRefused = "this server refused service with a kiss-o'-death (DENY or RSTR) and is no longer probed; this test sent requests to it all the same"
	WarnBackoff = "this server asked for a lower request rate (RATE kiss-o'-death) and is probed less often; this test sent additional requests"
)

// TestResult is the outcome of "test now".
type TestResult struct {
	ServerID int64 `json:"server_id"`
	// Warning is set when the server is refused or under a RATE back-off
	// (WarnRefused, WarnBackoff); "" otherwise.
	Warning string   `json:"warning"`
	NTP     *NTPTest `json:"ntp"`
	// SNMPStatus is SNMPPolled, SNMPNotConfigured or SNMPUnavailable; SNMP
	// is nil unless polled.
	SNMPStatus string    `json:"snmp_status"`
	SNMP       *SNMPTest `json:"snmp"`
}

// NTPTest is one burst, request by request.
type NTPTest struct {
	Addr     string           `json:"addr"`
	Best     int              `json:"best"` // index of the selected request, -1 none
	Kiss     string           `json:"kiss"` // shown, never applied
	Error    string           `json:"error"`
	Requests []NTPRequestView `json:"requests"`
}

// NTPRequestView is one request of a burst. Times are RFC 3339 with
// nanoseconds ("" when not measured); durations are int64 nanoseconds.
type NTPRequestView struct {
	T1            string `json:"t1"`
	T2            string `json:"t2"`
	T3            string `json:"t3"`
	T4            string `json:"t4"`
	OffsetNs      *int64 `json:"offset_ns"`
	DelayNs       *int64 `json:"delay_ns"`
	UncertaintyNs *int64 `json:"uncertainty_ns"`
	LI            *uint8 `json:"li"`
	Stratum       *uint8 `json:"stratum"`
	Poll          *int8  `json:"poll"`
	Precision     *int8  `json:"precision"`
	RootDelayNs   *int64 `json:"root_delay_ns"`
	RootDispNs    *int64 `json:"root_disp_ns"`
	RefID         string `json:"refid"`
	Kiss          string `json:"kiss"`
	Unsync        bool   `json:"unsync"`
	Reject        string `json:"reject"`
	TxSrc         string `json:"tx_src"`
	RxSrc         string `json:"rx_src"`
}

// SNMPTest is one poll.
type SNMPTest struct {
	OK         bool            `json:"ok"`
	Profile    string          `json:"profile"`
	DurationNs int64           `json:"duration_ns"`
	At         string          `json:"at"`
	Error      string          `json:"error"`
	Metrics    []SNMPValue     `json:"metrics"`
	States     []SNMPValue     `json:"states"`
	Snapshot   json.RawMessage `json:"snapshot"`
	Rate       *SNMPRateView   `json:"rate"`
}

// SNMPValue is one metric or state, rendered as text.
type SNMPValue struct {
	Key   string `json:"key"`
	Idx   string `json:"idx"`
	Value string `json:"value"`
}

// SNMPRateView is the NTP request rate the poll computed.
type SNMPRateView struct {
	PerSecond float64 `json:"per_second"`
	WindowNs  int64   `json:"window_ns"`
}

// acquire reserves server id for a test: ErrBusy while one runs, a
// *CooldownError until the cooldown after the last one is over.
func (t *Tester) acquire(id int64) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.busy[id] {
		return ErrBusy
	}
	if last, ok := t.last[id]; ok {
		if left := t.cooldown - t.now().Sub(last); left > 0 {
			return &CooldownError{RetryAfter: left}
		}
		delete(t.last, id)
	}
	t.busy[id] = true
	return nil
}

func (t *Tester) release(id int64) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.busy, id)
	now := t.now()
	// Forget finished cooldowns, so the map holds only recent tests.
	for k, v := range t.last {
		if now.Sub(v) >= t.cooldown {
			delete(t.last, k)
		}
	}
	t.last[id] = now
}

func (t *Tester) isBusy(id int64) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.busy[id]
}

// TestNow probes server id once (burst and, if configured, SNMP poll) and
// returns the raw results. ErrNotFound for an unknown server, ErrBusy when
// a test of it is running, a *CooldownError (ErrCooldown) when one finished
// less than TestCooldown ago. Probe failures are part of the result, not
// errors. The whole test is bounded by the tester's timeout.
func (t *Tester) TestNow(ctx context.Context, id int64) (TestResult, error) {
	// One snapshot of the server and its SNMP block: the credentials read
	// here are the ones stored for exactly this host and port.
	srv, tp, ok, err := t.st.GetServerWithSNMP(ctx, id)
	if err != nil {
		return TestResult{}, err
	}
	if !ok {
		return TestResult{}, ErrNotFound
	}
	var target store.SNMPTarget
	hasSNMP := tp != nil
	if hasSNMP {
		target = *tp
	}
	if err := t.acquire(id); err != nil {
		return TestResult{}, err
	}
	defer t.release(id)

	ctx, cancel := context.WithTimeout(ctx, t.timeout)
	defer cancel()
	res := TestResult{ServerID: id, SNMPStatus: SNMPPolled}
	switch {
	case srv.State == "refused":
		res.Warning = WarnRefused
	case srv.BackoffMult > 1:
		res.Warning = WarnBackoff
	}
	switch {
	case !hasSNMP:
		res.SNMPStatus = SNMPNotConfigured
	case t.snmp == nil:
		res.SNMPStatus = SNMPUnavailable
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		res.NTP = t.runNTP(ctx, srv)
	}()
	if hasSNMP && t.snmp != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res.SNMP = t.runSNMP(ctx, srv, target)
		}()
	}
	wg.Wait()
	return res, nil
}

func (t *Tester) runNTP(ctx context.Context, srv store.Server) *NTPTest {
	cr, err := t.ntp.Probe(ctx, srv.Host, srv.Port)
	out := &NTPTest{Best: cr.Best, Kiss: cr.Kiss, Requests: []NTPRequestView{}}
	if cr.Addr.IsValid() {
		out.Addr = cr.Addr.String()
	}
	if err != nil {
		out.Error = err.Error()
		out.Best = -1
	} else if ctx.Err() != nil && cr.Best < 0 {
		out.Error = ctx.Err().Error()
	}
	for _, r := range cr.Requests {
		out.Requests = append(out.Requests, requestView(r))
	}
	return out
}

func requestView(r ntp.RequestRecord) NTPRequestView {
	v := NTPRequestView{
		T1: timeString(r.T1), T4: timeString(r.T4), Kiss: r.Kiss, Reject: string(r.Reject),
		TxSrc: r.TxSrc.String(), RxSrc: r.RxSrc.String(),
	}
	if r.HasTimes {
		v.T2, v.T3 = timeString(r.T2), timeString(r.T3)
		off, del, unc := r.OffsetNs, r.DelayNs, r.UncertaintyNs()
		v.OffsetNs, v.DelayNs, v.UncertaintyNs = &off, &del, &unc
	}
	if r.HasHeader {
		li, st, poll, prec, rd, rdisp := r.LI, r.Stratum, r.Poll, r.Precision, r.RootDelayNs, r.RootDispNs
		v.LI, v.Stratum, v.Poll, v.Precision, v.RootDelayNs, v.RootDispNs = &li, &st, &poll, &prec, &rd, &rdisp
		v.RefID = store.RenderRefID(r.Stratum, r.RefID)
		v.Unsync = r.Unsync
	}
	return v
}

// credentials opens the target's credentials for scrubbing. Failure is
// harmless: the poll then fails too and has nothing to echo.
func (t *Tester) credentials(target store.SNMPTarget) snmp.Credentials {
	var c snmp.Credentials
	if t.box == nil {
		return c
	}
	open := func(blob []byte, field string) string {
		if len(blob) == 0 {
			return ""
		}
		pt, err := t.box.Open(blob, secret.AAD(target.ServerID, field))
		if err != nil {
			return ""
		}
		return string(pt)
	}
	c.Community = open(target.CommunityEnc, snmppoll.FieldCommunity)
	c.AuthPass = open(target.V3AuthPassEnc, snmppoll.FieldV3AuthPass)
	c.PrivPass = open(target.V3PrivPassEnc, snmppoll.FieldV3PrivPass)
	return c
}

func (t *Tester) runSNMP(ctx context.Context, srv store.Server, target store.SNMPTarget) *SNMPTest {
	rec, err := t.snmp.Poll(ctx, srv, target)
	c := t.credentials(target)
	scrub := func(s string) string { return snmp.ScrubSecrets(s, c) }
	out := &SNMPTest{OK: rec.OK && err == nil, Profile: rec.Profile, DurationNs: rec.DurationNs, At: timeString(rec.AtNs),
		Error: scrub(rec.Err), Metrics: []SNMPValue{}, States: []SNMPValue{}}
	if err != nil && out.Error == "" {
		out.Error = scrub(err.Error())
	}
	for _, m := range rec.Metrics {
		var v string
		switch {
		case m.Int != nil:
			v = strconv.FormatInt(*m.Int, 10)
		case m.Uint != nil:
			v = strconv.FormatUint(*m.Uint, 10)
		case m.Text != nil:
			v = *m.Text
		}
		out.Metrics = append(out.Metrics, SNMPValue{Key: m.Key, Idx: m.Idx, Value: scrub(v)})
	}
	for _, s := range rec.States {
		v := s.Label
		if v == "" {
			v = strconv.FormatInt(s.Value, 10)
		}
		out.States = append(out.States, SNMPValue{Key: s.Key, Idx: s.Idx, Value: scrub(v)})
	}
	if len(rec.Snapshot) > 0 {
		out.Snapshot = scrubJSON(rec.Snapshot, scrub)
	}
	if rec.Rate != nil {
		out.Rate = &SNMPRateView{PerSecond: rec.Rate.PerSecond, WindowNs: rec.Rate.WindowNs}
	}
	return out
}

// errBadSnapshot replaces a snapshot that is not valid JSON.
var errBadSnapshot = errors.New("snapshot is not valid JSON")

// scrubJSON applies scrub to every string (keys included) of a JSON
// document. Scrubbing the decoded strings, not the encoded text, also
// catches secrets that JSON escaping would disguise.
func scrubJSON(doc []byte, scrub func(string) string) json.RawMessage {
	// UseNumber keeps numbers as their text: a Counter64 near 2^64 would
	// lose its low digits as a float64.
	dec := json.NewDecoder(bytes.NewReader(doc))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		b, _ := json.Marshal(map[string]string{"error": errBadSnapshot.Error()})
		return b
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		b, _ := json.Marshal(map[string]string{"error": errBadSnapshot.Error()})
		return b
	}
	var walk func(any) any
	walk = func(x any) any {
		switch t := x.(type) {
		case string:
			return scrub(t)
		case []any:
			for i := range t {
				t[i] = walk(t[i])
			}
			return t
		case map[string]any:
			out := make(map[string]any, len(t))
			for k, e := range t {
				out[scrub(k)] = walk(e)
			}
			return out
		}
		return x
	}
	b, err := json.Marshal(walk(v))
	if err != nil {
		b, _ = json.Marshal(map[string]string{"error": errBadSnapshot.Error()})
	}
	return b
}
