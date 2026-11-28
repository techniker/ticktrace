package deviceapi

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"sixtopia.net/ticktrace/internal/secret"
	"sixtopia.net/ticktrace/internal/store"
)

// Secret binding of the sealed password (secret.AADFor).
const (
	SecretTable   = "device_api_target"
	FieldPassword = "password"
)

const (
	storeCallTimeout = 5 * time.Second
	reloadInterval   = 10 * time.Second
	// PollTimeout bounds one whole poll (all requests).
	PollTimeout = 30 * time.Second

	defaultIntervalS = 60
	minIntervalS     = 10
	maxIntervalS     = 600
	maxErrText       = 512
)

// Store is the subset of the repository the poller uses.
type Store interface {
	ListServers(ctx context.Context) ([]store.Server, error)
	ListDeviceAPITargets(ctx context.Context) ([]store.DeviceAPITarget, error)
	InsertDeviceAPIPoll(ctx context.Context, r store.DeviceAPIPollRecord) error
	SetDeviceAPIStatus(ctx context.Context, serverID, okNs int64, errText, errKind string, errNs int64) error
	// The unit's sky history (history.go).
	GNSSHistoryFiles(ctx context.Context, serverID int64) (map[string]bool, error)
	MarkGNSSHistoryFile(ctx context.Context, serverID int64, id string, complete bool, atNs int64) error
	InsertGNSSHistory(ctx context.Context, serverID int64, obs []store.GNSSObs) (int, error)
	EffectiveRetention(ctx context.Context, series store.Series) (time.Duration, error)
}

// Deps are the poller's collaborators.
type Deps struct {
	Store Store
	Box   *secret.Box
	Now   func() time.Time
	Log   *slog.Logger
	// NewClient builds the HTTP client of a target (tests inject root CAs).
	NewClient func(Config) (*Client, error)
}

// Poller polls every enabled API target of an enabled server, each on its
// own interval in its own goroutine. It shares only the store with the
// rest of the service: a slow or failing device delays nothing else, and
// an API error never changes a server's NTP status.
type Poller struct {
	d            Deps
	unit         time.Duration
	storeTimeout time.Duration
	reloadEvery  time.Duration
	historyEvery time.Duration
	historyDelay time.Duration // before the first history read of a target
	historyPause time.Duration // between two history files of one run
}

// New returns a poller with defaults for unset dependencies.
func New(d Deps) *Poller {
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	if d.NewClient == nil {
		d.NewClient = NewClient
	}
	return &Poller{d: d, unit: time.Second, storeTimeout: storeCallTimeout, reloadEvery: reloadInterval,
		historyEvery: HistoryInterval, historyDelay: HistoryStartDelay, historyPause: historyFilePause}
}

// IntervalS clamps a configured interval to 10-600 s (0: 60 s).
func IntervalS(s int) int {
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

type job struct {
	srv store.Server
	t   store.DeviceAPITarget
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

// Run polls until ctx ends, re-reading the targets every 10 s.
func (p *Poller) Run(ctx context.Context) {
	runners := map[int64]*runner{}
	var wg sync.WaitGroup
	reload := func() {
		jobs, err := p.load(ctx)
		if err != nil {
			if ctx.Err() == nil {
				p.d.Log.Warn("device api target reload failed", "err", err)
			}
			return
		}
		for id, r := range runners {
			if _, ok := jobs[id]; !ok {
				r.cancel()
				delete(runners, id)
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

func (p *Poller) load(ctx context.Context) (map[int64]job, error) {
	sctx, cancel := context.WithTimeout(ctx, p.storeTimeout)
	defer cancel()
	servers, err := p.d.Store.ListServers(sctx)
	if err != nil {
		return nil, err
	}
	targets, err := p.d.Store.ListDeviceAPITargets(sctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]store.Server, len(servers))
	for _, s := range servers {
		byID[s.ID] = s
	}
	jobs := map[int64]job{}
	for _, t := range targets {
		if s, ok := byID[t.ServerID]; ok && s.Enabled && t.Enabled {
			jobs[t.ServerID] = job{srv: s, t: t}
		}
	}
	return jobs, nil
}

func (p *Poller) runTarget(ctx context.Context, r *runner) {
	// The sky history is read on its own, slower cadence in a goroutine of
	// its own: a slow history file never delays a poll.
	hdone := make(chan struct{})
	go func() {
		defer close(hdone)
		p.runHistory(ctx, r)
	}()
	defer func() { <-hdone }()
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
		p.pollGuarded(ctx, j.t)
		next := time.Duration(IntervalS(j.t.PollIntervalS))*p.unit - time.Since(start)
		tm.Reset(max(next, 0))
	}
}

// pollGuarded contains a panic of one poll: it ends that poll, never the
// process.
func (p *Poller) pollGuarded(ctx context.Context, t store.DeviceAPITarget) {
	defer func() {
		if rv := recover(); rv != nil {
			p.d.Log.Error("device api poll panicked; continuing", "server", t.ServerID)
		}
	}()
	p.PollOnce(ctx, t)
}

// Result is the outcome of one poll, written or not.
type Result struct {
	AtNs       int64
	DurationNs int64
	Snapshot   Snapshot
	Metrics    []store.DeviceAPIMetricRow
	TLS        TLSInfo
	// Partial lists the parts that failed while others succeeded
	// (e.g. the satellite positions); the poll still counts as ok.
	Partial []string
}

// PollOnce polls one target and writes the result and the target status.
func (p *Poller) PollOnce(ctx context.Context, t store.DeviceAPITarget) {
	res, err := p.Poll(ctx, t)
	if ctx.Err() != nil {
		return
	}
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), p.storeTimeout)
	defer cancel()
	if err != nil {
		text := capText(err.Error())
		p.d.Log.Warn("device api poll failed", "server", t.ServerID, "kind", string(KindOf(err)), "err", text)
		if serr := p.d.Store.SetDeviceAPIStatus(wctx, t.ServerID, 0, text, string(KindOf(err)), res.AtNs); serr != nil {
			p.d.Log.Warn("device api status write failed", "server", t.ServerID, "err", serr)
		}
		return
	}
	snap, jerr := json.Marshal(res.Snapshot)
	if jerr != nil {
		p.d.Log.Warn("device api snapshot encode failed", "server", t.ServerID, "err", jerr)
		return
	}
	if werr := p.d.Store.InsertDeviceAPIPoll(wctx, store.DeviceAPIPollRecord{ServerID: t.ServerID, AtNs: res.AtNs,
		Metrics: res.Metrics, Snapshot: snap, Obs: ObsFromSkyplot(res.Snapshot.Skyplot, res.AtNs)}); werr != nil {
		p.d.Log.Warn("device api poll write failed; dropped", "server", t.ServerID, "err", werr)
		return
	}
	var errText, errKind string
	if len(res.Partial) > 0 {
		errText, errKind = capText("partial: "+strings.Join(res.Partial, "; ")), string(KindError)
	}
	errNs := int64(0)
	if errText != "" {
		errNs = res.AtNs
	}
	if serr := p.d.Store.SetDeviceAPIStatus(wctx, t.ServerID, res.AtNs, errText, errKind, errNs); serr != nil {
		p.d.Log.Warn("device api status write failed", "server", t.ServerID, "err", serr)
	}
}

// Poll reads and decodes one target without writing anything. The state
// paths are required (any failure fails the poll); the satellite position
// query is optional (its failure is listed in Result.Partial).
func (p *Poller) Poll(ctx context.Context, t store.DeviceAPITarget) (Result, error) {
	// One request at a time per device (see acquireDevice); the poll's own
	// timeout starts once it has the device.
	release, err := acquireDevice(ctx, t.ServerID)
	if err != nil {
		return Result{}, err
	}
	defer release()
	start := p.d.Now()
	res, err := p.poll(ctx, t)
	end := p.d.Now()
	res.AtNs, res.DurationNs = end.UnixNano(), end.Sub(start).Nanoseconds()
	return res, err
}

func (p *Poller) poll(ctx context.Context, t store.DeviceAPITarget) (Result, error) {
	var res Result
	c, err := p.client(t)
	if err != nil {
		return res, err
	}
	defer c.CloseIdle()
	ctx, cancel := context.WithTimeout(ctx, PollTimeout)
	defer cancel()

	var raw Raw
	raw.Modules, err = c.Get(ctx, PathModules)
	res.TLS = c.LastTLS()
	if err != nil {
		return res, err
	}
	module, err := ReceiverModule(raw.Modules)
	if err != nil {
		return res, &Error{Kind: KindError, Msg: err.Error()}
	}
	if raw.References, err = c.Get(ctx, PathReferences); err != nil {
		return res, err
	}
	if raw.System, err = c.Get(ctx, PathSystem); err != nil {
		return res, err
	}
	if raw.SatPositions, err = c.SatellitePositions(ctx, module); err != nil {
		if KindOf(err) == KindUnauthorized {
			res.Partial = append(res.Partial, "satellite positions: not permitted for this account")
		} else {
			res.Partial = append(res.Partial, "satellite positions: "+err.Error())
		}
		raw.SatPositions = nil
	}
	res.Snapshot, res.Metrics = Decode(raw, module)
	return res, nil
}

// password opens the sealed password of t.
func (p *Poller) password(t store.DeviceAPITarget) (string, error) {
	if len(t.PasswordEnc) == 0 {
		return "", &Error{Kind: KindUnauthorized, Msg: "no password stored"}
	}
	if p.d.Box == nil {
		return "", &Error{Kind: KindError, Msg: "password: no secret key configured"}
	}
	pt, err := p.d.Box.Open(t.PasswordEnc, secret.AADFor(SecretTable, t.ServerID, FieldPassword))
	if err != nil {
		return "", &Error{Kind: KindError, Msg: fmt.Sprintf("password: %v", secret.ErrUndecryptable)}
	}
	return string(pt), nil
}

func capText(s string) string {
	if len(s) <= maxErrText {
		return s
	}
	n := maxErrText
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
