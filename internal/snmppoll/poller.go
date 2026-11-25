// Package snmppoll polls the configured Meinberg SNMP targets and writes the
// results to the store. It runs beside the NTP collector and shares nothing
// with it but the store: a slow or failing SNMP device never delays NTP
// probing. Each target is polled on its own interval by its own goroutine,
// so different targets poll concurrently and a target never overlaps itself.
package snmppoll

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"sixtopia.net/ticktrace/internal/secret"
	"sixtopia.net/ticktrace/internal/snmp"
	"sixtopia.net/ticktrace/internal/snmp/meinberg"
	"sixtopia.net/ticktrace/internal/store"
)

// Field names bind each sealed credential to its column (secret.AAD). The
// CLI seals with the same names.
const (
	FieldCommunity  = "community"
	FieldV3AuthPass = "v3_auth_pass"
	FieldV3PrivPass = "v3_priv_pass"
)

const (
	// storeCallTimeout bounds every store call.
	storeCallTimeout = 5 * time.Second
	// reloadInterval is how often the target list is re-read.
	reloadInterval = 10 * time.Second
	// pollTimeout bounds one whole poll (resolve, detect, collect). The
	// snmp session checks it between requests only.
	pollTimeout = 30 * time.Second
	// defaultMinRateWindow is the shortest window a request rate is
	// computed over. A LANTIME M400 was measured updating its counter at least
	// every 5 s; 10 s is the minimum poll interval.
	defaultMinRateWindow = 10 * time.Second

	defaultSNMPPort  = 161
	defaultIntervalS = 60
	minIntervalS     = 10
	maxIntervalS     = 600
)

// Store is the subset of the repository the poller uses.
type Store interface {
	ListServers(ctx context.Context) ([]store.Server, error)
	ListSNMPTargets(ctx context.Context) ([]store.SNMPTarget, error)
	InsertSNMPPoll(ctx context.Context, r store.SNMPPollRecord) error
	SetSNMPStatus(ctx context.Context, serverID int64, detected string, okNs int64, errText string, errNs int64) error
}

// Deps are the poller's collaborators. Nil fields get production defaults
// in New (Box has none and must be set).
type Deps struct {
	Store   Store
	Box     *secret.Box
	Dial    func(snmp.Target) (snmp.Session, error)
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	// Now stamps poll times. Poll scheduling uses real timers.
	Now func() time.Time
	Log *slog.Logger
	// MinRateWindow is the device counter's update cadence; zero
	// selects 10 s.
	MinRateWindow time.Duration
}

// Poller polls every enabled SNMP target of an enabled server.
type Poller struct {
	d Deps
	// unit scales PollIntervalS; storeTimeout and reloadEvery bound store
	// calls and target reloads. Tests shorten them.
	unit         time.Duration
	storeTimeout time.Duration
	reloadEvery  time.Duration

	mu    sync.Mutex
	state map[int64]*targetState
}

// targetState is the per-process memory of one target. Guarded by
// Poller.mu.
type targetState struct {
	busy       bool
	profile    meinberg.Profile // detected in this process; "" before
	lastFailed bool
	prev       *meinberg.CounterSample
	states     map[rowKey]stateVal
	texts      map[rowKey]string
}

type rowKey struct{ key, idx string }

type stateVal struct {
	value int64
	label string
}

// New returns a poller, filling unset dependencies with defaults.
func New(d Deps) *Poller {
	if d.Dial == nil {
		d.Dial = snmp.Dial
	}
	if d.Resolve == nil {
		d.Resolve = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	if d.MinRateWindow <= 0 {
		d.MinRateWindow = defaultMinRateWindow
	}
	return &Poller{
		d:            d,
		unit:         time.Second,
		storeTimeout: storeCallTimeout,
		reloadEvery:  reloadInterval,
		state:        map[int64]*targetState{},
	}
}

// EffectiveIntervalS returns the poll interval in seconds the poller uses
// for a configured value (see intervalS).
func EffectiveIntervalS(s int) int { return intervalS(s) }

// intervalS clamps a configured poll interval to 10-600 s; zero or less
// selects the 60 s default.
func intervalS(s int) int {
	switch {
	case s <= 0:
		return defaultIntervalS
	case s < minIntervalS:
		return minIntervalS
	case s > maxIntervalS:
		return maxIntervalS
	}
	return s
}

// job is what a runner polls; it is replaced on every reload.
type job struct {
	srv store.Server
	t   store.SNMPTarget
}

type runner struct {
	mu     sync.Mutex
	job    job
	cancel context.CancelFunc
}

func (r *runner) get() job {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.job
}

func (r *runner) set(j job) {
	r.mu.Lock()
	r.job = j
	r.mu.Unlock()
}

// Run polls until ctx ends. It re-reads the targets every 10 s, starting a
// runner for each newly enabled target and stopping runners of removed or
// disabled ones. Each runner polls its target immediately and then every
// PollIntervalS. Run returns once every runner has stopped.
func (p *Poller) Run(ctx context.Context) {
	runners := map[int64]*runner{}
	var wg sync.WaitGroup
	reload := func() {
		jobs, err := p.load(ctx)
		if err != nil {
			if ctx.Err() == nil {
				p.d.Log.Warn("snmp target reload failed", "err", err)
			}
			return // keep the current runners
		}
		for id, r := range runners {
			if _, ok := jobs[id]; !ok {
				r.cancel()
				delete(runners, id) // the runner forgets the target's state on exit
			}
		}
		for id, j := range jobs {
			if r, ok := runners[id]; ok {
				r.set(j)
				continue
			}
			rctx, cancel := context.WithCancel(ctx)
			r := &runner{job: j, cancel: cancel}
			runners[id] = r
			wg.Add(1)
			go func() {
				defer wg.Done()
				p.runTarget(rctx, r)
			}()
		}
	}

	reload()
	tk := time.NewTicker(p.reloadEvery)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			for _, r := range runners {
				r.cancel()
			}
			wg.Wait()
			return
		case <-tk.C:
			reload()
		}
	}
}

// load returns the targets to poll, keyed by server id: the target and its
// server must both be enabled.
func (p *Poller) load(ctx context.Context) (map[int64]job, error) {
	sctx, cancel := context.WithTimeout(ctx, p.storeTimeout)
	defer cancel()
	servers, err := p.d.Store.ListServers(sctx)
	if err != nil {
		return nil, err
	}
	targets, err := p.d.Store.ListSNMPTargets(sctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]store.Server, len(servers))
	for _, s := range servers {
		byID[s.ID] = s
	}
	jobs := map[int64]job{}
	for _, t := range targets {
		s, ok := byID[t.ServerID]
		if ok && s.Enabled && t.Enabled {
			jobs[t.ServerID] = job{srv: s, t: t}
		}
	}
	return jobs, nil
}

// runTarget polls one target until ctx ends. Polls start every interval
// from the previous start; a poll that overruns delays the next one, never
// overlaps it. On exit (target removed or disabled, or shutdown) the
// target's in-memory state is dropped, after any in-flight PollOnce has
// returned, so a re-enabled target starts fresh: everything is written again
// and no rate spans the disabled period.
func (p *Poller) runTarget(ctx context.Context, r *runner) {
	defer p.forget(r.get().t.ServerID)
	tm := time.NewTimer(0)
	defer tm.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tm.C:
		}
		j := r.get()
		start := time.Now()
		p.pollGuarded(ctx, j)
		next := time.Duration(intervalS(j.t.PollIntervalS))*p.unit - time.Since(start)
		tm.Reset(max(next, 0))
	}
}

// pollGuarded runs PollOnce and contains any panic that escapes it, so a
// bug on the SNMP path ends one poll, never the process (NTP probing shares
// it). PollOnce releases its busy flag in a defer, so the next poll runs.
func (p *Poller) pollGuarded(ctx context.Context, j job) {
	defer func() {
		if rv := recover(); rv != nil {
			// A panic in InsertSNMPPoll lands here too and skips that poll's
			// status write; accepted, the next poll writes it again.
			p.d.Log.Error("snmp poll panicked; continuing", "server", j.t.ServerID, "err", p.panicText(rv, j.t))
		}
	}()
	p.PollOnce(ctx, j.srv, j.t)
}

// panicText formats a recovered panic value as stored error text. The value
// is scrubbed against the target's credentials first: a library may echo
// them. If the credentials cannot be opened there is nothing to scrub. It
// runs inside a deferred recover, so it contains its own panics and falls
// back to text without the value.
func (p *Poller) panicText(rv any, t store.SNMPTarget) (text string) {
	defer func() {
		if recover() != nil {
			text = "internal error: panic"
		}
	}()
	creds, _ := p.credentials(t)
	return errText(errors.New(snmp.ScrubSecrets(fmt.Sprintf("internal error: panic: %v", rv), creds)))
}

// maxErrText caps stored error text.
const maxErrText = 512

// errText is the text of err made safe to store and log: gosnmp turns a
// panic into an error that carries the whole goroutine dump after " Stack:",
// which is cut, and the rest is capped at 512 bytes on a rune boundary.
func errText(err error) string {
	return capText(err.Error())
}

func capText(s string) string {
	if i := strings.Index(s, " Stack:"); i >= 0 {
		s = s[:i]
	}
	if len(s) <= maxErrText {
		return s
	}
	n := maxErrText
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// forget drops the memory of a target that is no longer polled; its next
// first poll writes everything again. It deletes unconditionally: a
// PollOnce still in flight keeps its own pointer and commits to the orphaned
// state, which costs at most one extra full write.
func (p *Poller) forget(id int64) {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.state, id)
}

// stateFor returns the state of a target, creating it. Caller holds p.mu.
func (p *Poller) stateFor(id int64) *targetState {
	s, ok := p.state[id]
	if !ok {
		s = &targetState{states: map[rowKey]stateVal{}, texts: map[rowKey]string{}}
		p.state[id] = s
	}
	return s
}

// PollOnce polls one target and writes the result: the snmp_poll row (with
// metrics, states, rate and snapshot on success) and the target status. A
// failed write is logged and dropped. If the target's previous PollOnce is
// still running, it returns at once. Per-process state (detected profile,
// change detection, previous counter sample) is committed here: the
// profile after every successful poll, the rest only after the poll was
// written, so rows not stored are written again by the next poll.
func (p *Poller) PollOnce(ctx context.Context, srv store.Server, t store.SNMPTarget) {
	id := t.ServerID
	// Every locked section is its own function with a deferred unlock, so a
	// panic inside one can never leave p.mu held.
	st, ok := func() (*targetState, bool) {
		p.mu.Lock()
		defer p.mu.Unlock()
		st := p.stateFor(id)
		if st.busy {
			return nil, false
		}
		st.busy = true
		return st, true
	}()
	if !ok {
		p.d.Log.Debug("snmp poll still running; skipped", "server", id)
		return
	}
	defer func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		st.busy = false
	}()

	o, err := p.poll(ctx, srv, t)
	if ctx.Err() != nil {
		return // shutting down or target removed: nothing to record
	}
	rec := o.rec

	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), p.storeTimeout)
	werr := p.d.Store.InsertSNMPPoll(wctx, rec)
	cancel()
	if werr != nil {
		p.d.Log.Warn("snmp poll write failed; dropped", "server", id, "err", werr)
	}

	func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if err != nil {
			st.lastFailed = true
			return
		}
		st.lastFailed = false
		if o.detected != "" {
			st.profile = o.detected
		}
		if werr == nil {
			st.states, st.texts = o.states, o.texts
			if o.sample != nil {
				st.prev = o.sample
			}
		}
	}()

	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), p.storeTimeout)
	defer cancel()
	if err != nil {
		p.d.Log.Warn("snmp poll failed", "server", id, "err", rec.Err)
		err = p.d.Store.SetSNMPStatus(sctx, id, "", 0, rec.Err, rec.AtNs)
	} else {
		err = p.d.Store.SetSNMPStatus(sctx, id, string(o.detected), rec.AtNs, "", 0)
	}
	if err != nil {
		p.d.Log.Warn("snmp status write failed", "server", id, "err", err)
	}
}

// Poll polls one target and returns the record PollOnce would write,
// without writing anything and without changing the poller's per-process
// state: change detection and the rate are computed against the current
// state, so a one-off Poll (as `ticktrace snmp test` does) never disturbs a
// running poller. On a fresh poller every value is included. On failure the
// returned record has OK false and Err set, and the error is returned too.
func (p *Poller) Poll(ctx context.Context, srv store.Server, t store.SNMPTarget) (store.SNMPPollRecord, error) {
	o, err := p.poll(ctx, srv, t)
	return o.rec, err
}

// outcome is a poll's record plus the state PollOnce commits.
type outcome struct {
	rec      store.SNMPPollRecord
	detected meinberg.Profile // set when detection ran and succeeded
	sample   *meinberg.CounterSample
	states   map[rowKey]stateVal
	texts    map[rowKey]string
}

func (p *Poller) poll(ctx context.Context, srv store.Server, t store.SNMPTarget) (outcome, error) {
	start := p.d.Now()
	o, err := p.collectGuarded(ctx, srv, t)
	end := p.d.Now()
	o.rec.ServerID = t.ServerID
	o.rec.DurationNs = end.UnixNano() - start.UnixNano()
	if err != nil {
		o.rec.AtNs = end.UnixNano()
		o.rec.OK = false
		o.rec.Err = errText(err)
		if o.rec.Err != err.Error() {
			err = errors.New(o.rec.Err) // callers print it too
		}
	}
	return o, err
}

// collectGuarded turns a panic in collect (the SNMP session is third-party
// code) into a failed poll that takes the normal failure path.
func (p *Poller) collectGuarded(ctx context.Context, srv store.Server, t store.SNMPTarget) (o outcome, err error) {
	defer func() {
		if rv := recover(); rv != nil {
			o = outcome{}
			o.rec.Profile = string(meinberg.Profile(t.ProfileOverride))
			err = errors.New(p.panicText(rv, t))
		}
	}()
	return p.collect(ctx, srv, t)
}

// collect does the work of poll. Errors carry no secrets: snmp errors are
// scrubbed by that package and credential errors name only the field.
func (p *Poller) collect(ctx context.Context, srv store.Server, t store.SNMPTarget) (outcome, error) {
	var o outcome
	ctx, cancel := context.WithTimeout(ctx, pollTimeout)
	defer cancel()

	// Look the state up without creating it: Poll must not touch the map.
	var cached meinberg.Profile
	var lastFailed bool
	var prev *meinberg.CounterSample
	func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if st, ok := p.state[t.ServerID]; ok {
			cached, lastFailed = st.profile, st.lastFailed
			if st.prev != nil {
				c := *st.prev
				prev = &c
			}
		}
	}()

	// The profile known so far, recorded even if the poll fails.
	profile := meinberg.Profile(t.ProfileOverride)
	if profile == "" {
		profile = cached
	}
	o.rec.Profile = string(profile)

	creds, err := p.credentials(t)
	if err != nil {
		return o, err
	}
	addr, err := p.resolve(ctx, srv.Host)
	if err != nil {
		return o, err
	}
	port := t.Port
	if port <= 0 || port > 65535 {
		port = defaultSNMPPort
	}
	sess, err := p.d.Dial(snmp.Target{Addr: netip.AddrPortFrom(addr, uint16(port)), Creds: creds})
	if err != nil {
		return o, err
	}
	defer sess.Close()

	if t.ProfileOverride == "" && (cached == "" || lastFailed) {
		det, err := meinberg.Detect(ctx, sess)
		if err != nil {
			return o, err
		}
		profile, o.detected = det, det
		o.rec.Profile = string(det)
	}

	poll, err := meinberg.Collect(ctx, sess, profile, p.d.Now)
	if err != nil {
		return o, err
	}
	snap, err := json.Marshal(meinberg.BuildSnapshot(poll))
	if err != nil {
		return o, fmt.Errorf("snmp: encode snapshot: %w", err)
	}

	func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		var prevStates map[rowKey]stateVal
		var prevTexts map[rowKey]string
		if st, ok := p.state[t.ServerID]; ok {
			prevStates, prevTexts = st.states, st.texts
		}
		o.rec.Metrics, o.rec.States, o.states, o.texts = rows(poll.Values, prevStates, prevTexts)
	}()

	if cur, ok := meinberg.SampleFromPoll(poll); ok {
		o.sample = &cur
		if prev != nil {
			r, gap := meinberg.ComputeRate(*prev, cur, p.d.MinRateWindow.Nanoseconds())
			switch gap {
			case meinberg.GapNone:
				o.rec.Rate = &r
			case meinberg.GapTooShort:
				// Keep the older sample so the next window is long enough.
				o.sample = prev
			default:
				p.d.Log.Info("snmp request rate gap", "server", t.ServerID, "gap", string(gap))
			}
		}
	}

	o.rec.AtNs = poll.AtNs
	o.rec.OK = true
	o.rec.Snapshot = snap
	return o, nil
}

// refclockOffsetKey is the metric whose parsed value is written every poll.
const refclockOffsetKey = "mbgLtNgNtpRefclockOffset"

// rowsHook is a test seam: a hook that panics exercises rows under p.mu.
var rowsHook func()

// rows turns decoded values into store rows with change detection against
// the previous states and texts (read only; the caller holds p.mu):
//   - enum values become state rows, written only when value or label changed;
//   - string values become text metrics, written only when changed (the
//     refclock offset additionally as an int row every poll);
//   - numeric values are written every poll;
//   - noSuch values (no value) are skipped.
//
// The key is the object name and idx its index; a value of an OID outside
// the Meinberg tables (Name "") is kept with the raw OID as key and an
// empty idx, so nothing is lost. It returns the full current states and
// texts for PollOnce to commit.
func rows(vals []meinberg.Value, prevStates map[rowKey]stateVal, prevTexts map[rowKey]string) (
	metrics []store.SNMPMetricRow, states []store.SNMPStateRow, curStates map[rowKey]stateVal, curTexts map[rowKey]string) {
	if rowsHook != nil {
		rowsHook()
	}
	curStates, curTexts = map[rowKey]stateVal{}, map[rowKey]string{}
	for _, v := range vals {
		k := rowKey{v.Name, v.Index}
		if v.Name == "" {
			k = rowKey{v.Raw.OID, ""}
		}
		switch {
		case v.Kind == meinberg.KindEnum && v.Int != nil:
			sv := stateVal{*v.Int, v.Label}
			curStates[k] = sv
			if old, ok := prevStates[k]; !ok || old != sv {
				states = append(states, store.SNMPStateRow{Key: k.key, Idx: k.idx, Value: sv.value, Label: sv.label})
			}
		case v.Str != nil:
			curTexts[k] = *v.Str
			if old, ok := prevTexts[k]; !ok || old != *v.Str {
				metrics = append(metrics, store.SNMPMetricRow{Key: k.key, Idx: k.idx, Text: v.Str})
			}
			// The refclock offset is a measurement, so it is also stored
			// as exact integer ns on every successful poll (same key and
			// idx; the statistics series reads these int rows). A value
			// that does not parse exactly writes no int row.
			if v.Name == refclockOffsetKey {
				if ns, err := meinberg.ParseDecimalNs(*v.Str, 1_000_000); err == nil {
					metrics = append(metrics, store.SNMPMetricRow{Key: k.key, Idx: k.idx, Int: &ns})
				}
			}
		case v.Int != nil || v.Uint != nil:
			metrics = append(metrics, store.SNMPMetricRow{Key: k.key, Idx: k.idx, Int: v.Int, Uint: v.Uint})
		}
	}
	return metrics, states, curStates, curTexts
}

// credentials opens the sealed secrets of t.
func (p *Poller) credentials(t store.SNMPTarget) (snmp.Credentials, error) {
	open := func(blob []byte, field string) (string, error) {
		if p.d.Box == nil {
			return "", fmt.Errorf("snmp: %s: no secret key configured", field)
		}
		pt, err := p.d.Box.Open(blob, secret.AAD(t.ServerID, field))
		if err != nil {
			return "", fmt.Errorf("snmp: %s: %w", field, secret.ErrUndecryptable)
		}
		return string(pt), nil
	}
	c := snmp.Credentials{Version: t.Version}
	var err error
	switch t.Version {
	case "2c":
		c.Community, err = open(t.CommunityEnc, FieldCommunity)
	case "3":
		c.User, c.AuthProto, c.PrivProto = t.V3User, t.V3AuthProto, t.V3PrivProto
		if c.AuthPass, err = open(t.V3AuthPassEnc, FieldV3AuthPass); err == nil {
			c.PrivPass, err = open(t.V3PrivPassEnc, FieldV3PrivPass)
		}
	default:
		err = errors.New("snmp: version must be \"2c\" or \"3\"")
	}
	return c, err
}

// resolve returns the first address of host (an IP literal is used as is).
func (p *Poller) resolve(ctx context.Context, host string) (netip.Addr, error) {
	if a, err := netip.ParseAddr(host); err == nil {
		return a.Unmap(), nil
	}
	addrs, err := p.d.Resolve(ctx, host)
	if err != nil {
		return netip.Addr{}, err
	}
	if len(addrs) == 0 {
		return netip.Addr{}, fmt.Errorf("snmp: no addresses for %s", host)
	}
	return addrs[0].Unmap(), nil
}
