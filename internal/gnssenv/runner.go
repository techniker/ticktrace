package gnssenv

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	"sixtopia.net/ticktrace/internal/store"
)

// Runner cadence and work bounds.
const (
	// TickInterval: new observations are indexed once a minute.
	TickInterval = time.Minute
	// RecomputeInterval: the baseline and the sky maps are recomputed
	// hourly (and when the baseline window setting changes).
	RecomputeInterval = time.Hour
	// processLag keeps the newest seconds out of a run, so a poll being
	// written is not skipped by the cursor.
	processLag = 30 * time.Second
	// maxChunk bounds the observations indexed in one run (catching up
	// after the baseline becomes ready or after a pause).
	maxChunk = 6 * time.Hour
	// usedMatch: the satellites-used count of a poll within this distance
	// of an observation is taken as the count at that time.
	usedMatch  = 3 * time.Minute
	runTimeout = 2 * time.Minute

	// BaselineDaysKey is the setting of the baseline window in days
	// (MinBaselineDays to MaxBaselineDays, default DefaultBaselineDays).
	BaselineDaysKey = "gnss_baseline_days"
)

// Windows are the public analysis windows: name and length.
var Windows = []struct {
	Name string
	Dur  time.Duration
}{{"1d", 24 * time.Hour}, {"7d", 7 * 24 * time.Hour}, {"14d", 14 * 24 * time.Hour}}

// WindowDur returns the length of a public window name.
func WindowDur(name string) (time.Duration, bool) {
	for _, w := range Windows {
		if w.Name == name {
			return w.Dur, true
		}
	}
	return 0, false
}

// Store is the subset of the repository the runner uses.
type Store interface {
	ListServers(ctx context.Context) ([]store.Server, error)
	ListDeviceAPITargets(ctx context.Context) ([]store.DeviceAPITarget, error)
	Setting(ctx context.Context, key string) (string, bool, error)
	GNSSFirstObs(ctx context.Context, serverID int64) (int64, bool, error)
	RecomputeGNSSBaseline(ctx context.Context, serverID, fromNs, toNs int64) error
	GNSSBaseline(ctx context.Context, serverID int64) ([]store.GNSSBaselineCell, error)
	GetGNSSEnvState(ctx context.Context, serverID int64) (store.GNSSEnvState, error)
	SaveGNSSEnvState(ctx context.Context, st store.GNSSEnvState) error
	TakeGNSSBackfill(ctx context.Context, serverID int64) (int64, error)
	GNSSObsRange(ctx context.Context, serverID, fromNs, toNs int64, minEl int, system string) ([]store.GNSSObs, error)
	GNSSUnindexedTimes(ctx context.Context, serverID, fromNs, toNs int64, key string) ([]int64, error)
	InsertDeviceAPIMetrics(ctx context.Context, serverID int64, rows []store.DeviceAPIMetricAt) error
	DeviceAPIMetricSeries(ctx context.Context, serverID int64, key, idx string, all bool, fromNs, toNs int64) ([]store.DeviceAPIPoint, error)
	SaveGNSSEvent(ctx context.Context, e store.GNSSEvent) (int64, error)
	GNSSCellStats(ctx context.Context, serverID, fromNs, toNs int64) ([]store.GNSSCellStat, error)
	GNSSElBinP90(ctx context.Context, serverID, fromNs, toNs int64) ([]store.GNSSElBinStat, error)
	GNSSSatResiduals(ctx context.Context, serverID, fromNs, toNs int64, minEl, minN int) ([]store.GNSSSatResidual, error)
	GNSSObsTimes(ctx context.Context, serverID, fromNs, toNs int64) ([]store.GNSSObsTime, error)
	SaveGNSSEnvMap(ctx context.Context, serverID int64, windowS int, computedNs int64, payload []byte) error
}

// The metric keys the runner writes and reads (deviceapi's names).
const (
	MetricInterference = "gnss_interference_db"
	metricSatsUsed     = "sats_used"
)

// Runner indexes new observations, detects events and recomputes the
// baseline and the sky maps of every server with an enabled device API
// source. It shares only the store with the rest of the service.
type Runner struct {
	st  Store
	now func() time.Time
	log *slog.Logger
}

// NewRunner returns a runner (now and log may be nil).
func NewRunner(st Store, now func() time.Time, log *slog.Logger) *Runner {
	if now == nil {
		now = time.Now
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Runner{st: st, now: now, log: log}
}

// Run processes every server once a minute until ctx ends.
func (r *Runner) Run(ctx context.Context) {
	tk := time.NewTicker(TickInterval)
	defer tk.Stop()
	for {
		r.RunOnce(ctx)
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
		}
	}
}

// RunOnce processes every server with an enabled device API source.
func (r *Runner) RunOnce(ctx context.Context) {
	servers, err := r.st.ListServers(ctx)
	if err != nil {
		if ctx.Err() == nil {
			r.log.Warn("signal environment: list servers", "err", err)
		}
		return
	}
	targets, err := r.st.ListDeviceAPITargets(ctx)
	if err != nil {
		if ctx.Err() == nil {
			r.log.Warn("signal environment: list device api targets", "err", err)
		}
		return
	}
	enabled := map[int64]bool{}
	for _, s := range servers {
		enabled[s.ID] = s.Enabled
	}
	for _, t := range targets {
		if !t.Enabled || !enabled[t.ServerID] {
			continue
		}
		if ctx.Err() != nil {
			return
		}
		func() {
			defer func() {
				if rv := recover(); rv != nil {
					r.log.Error("signal environment: run panicked; continuing", "server", t.ServerID)
				}
			}()
			sctx, cancel := context.WithTimeout(ctx, runTimeout)
			defer cancel()
			if err := r.ProcessServer(sctx, t.ServerID, t.PollIntervalS); err != nil && ctx.Err() == nil {
				r.log.Warn("signal environment: run failed", "server", t.ServerID, "err", err)
			}
		}()
	}
}

// BaselineDays reads the baseline window setting (default when unset or
// invalid).
func BaselineDays(ctx context.Context, st interface {
	Setting(ctx context.Context, key string) (string, bool, error)
}) int {
	v, ok, err := st.Setting(ctx, BaselineDaysKey)
	if err != nil || !ok {
		return DefaultBaselineDays
	}
	if d, err := ValidBaselineDays(v); err == nil {
		return d
	}
	return DefaultBaselineDays
}

// ValidBaselineDays parses a baseline window setting.
func ValidBaselineDays(v string) (int, error) {
	d, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || d < MinBaselineDays || d > MaxBaselineDays {
		return 0, fmt.Errorf("baseline window must be a whole number of days from %d to %d", MinBaselineDays, MaxBaselineDays)
	}
	return d, nil
}

const day = 24 * time.Hour

// ProcessServer runs the analysis of one server: the baseline and sky maps
// when due, then the index and the event detector over the observations
// since the last run, then the index of history rows inserted behind the
// cursor.
func (r *Runner) ProcessServer(ctx context.Context, serverID int64, pollIntervalS int) error {
	now := r.now()
	st, err := r.st.GetGNSSEnvState(ctx, serverID)
	if err != nil {
		return err
	}
	first, ok, err := r.st.GNSSFirstObs(ctx, serverID)
	if err != nil || !ok {
		return err
	}
	days := BaselineDays(ctx, r.st)
	span := now.Sub(time.Unix(0, first))
	if span >= MinBaselineDays*day && (now.UnixNano()-st.BaselineNs >= int64(RecomputeInterval) || st.BaselineDays != days) {
		if err := r.recompute(ctx, serverID, pollIntervalS, days, now, &st); err != nil {
			return err
		}
		if err := r.st.SaveGNSSEnvState(ctx, st); err != nil {
			return err
		}
	}
	if st.BaselineNs == 0 {
		return nil
	}
	cells, err := r.st.GNSSBaseline(ctx, serverID)
	if err != nil {
		return err
	}
	b := NewBaseline(cells, MinCellSamples)
	var det Detector
	if len(st.Detector) > 0 {
		if err := json.Unmarshal(st.Detector, &det); err != nil {
			det = Detector{}
		}
	}
	from := st.CursorNs
	if from == 0 {
		from = now.Add(-time.Duration(days) * day).UnixNano()
	}
	to := min(from+int64(maxChunk), now.Add(-processLag).UnixNano())
	if to > from {
		cur, err := r.index(ctx, serverID, b, &det, from, to, now.Add(-historyHold(pollIntervalS)).UnixNano())
		if err != nil {
			return err
		}
		st.CursorNs = cur
	}
	if bf, err := r.st.TakeGNSSBackfill(ctx, serverID); err != nil {
		return err
	} else if bf > 0 && bf < st.CursorNs {
		if err := r.backfill(ctx, serverID, b, bf, st.CursorNs); err != nil {
			return err
		}
	}
	st.Detector, err = json.Marshal(&det)
	if err != nil {
		return err
	}
	return r.st.SaveGNSSEnvState(ctx, st)
}

func indexRows(p IndexPoint) []store.DeviceAPIMetricAt {
	var rows []store.DeviceAPIMetricAt
	for _, g := range Groups {
		if v, ok := p.Values[g]; ok {
			rows = append(rows, store.DeviceAPIMetricAt{AtNs: p.TNs,
				DeviceAPIMetricRow: store.DeviceAPIMetricRow{Key: MetricInterference, Idx: strings.ToLower(string(g)), Value: v}})
		}
	}
	return rows
}

// index computes the index of the epochs with from <= t < to, writes it
// and feeds the detector.
// It returns the new cursor: to, or the time of the first history-only
// epoch at or after histCutoff, which waits (a poll arriving later removes
// history rows within 30 s of it, and the index must not count both).
func (r *Runner) index(ctx context.Context, serverID int64, b *Baseline, det *Detector, from, to, histCutoff int64) (int64, error) {
	obs, err := r.st.GNSSObsRange(ctx, serverID, from, to, 0, "")
	if err != nil || len(obs) == 0 {
		return to, err
	}
	used, err := r.st.DeviceAPIMetricSeries(ctx, serverID, metricSatsUsed, "total", false, from-int64(usedMatch), to)
	if err != nil {
		return from, err
	}
	var rows []store.DeviceAPIMetricAt
	cursor := to
	for _, ep := range Epochs(obs) {
		if ep.TNs >= histCutoff && historyOnly(ep) {
			cursor = ep.TNs
			break
		}
		p := Index(ep, b)
		rows = append(rows, indexRows(p)...)
		for _, e := range det.Step(p, usedAt(used, ep.TNs)) {
			id, err := r.st.SaveGNSSEvent(ctx, toStoreEvent(serverID, e))
			if err != nil {
				return from, err
			}
			if det.Event != nil && det.Event.ID == 0 && det.Event.StartNs == e.StartNs {
				det.Event.ID = id
			}
		}
	}
	return cursor, r.st.InsertDeviceAPIMetrics(ctx, serverID, rows)
}

func historyOnly(ep Epoch) bool {
	for _, o := range ep.Obs {
		if o.Source != store.GNSSSourceHistory {
			return false
		}
	}
	return true
}

// historyHold is how long a recent history-only epoch waits before it is
// indexed: long enough for the next poll (which replaces history rows
// within 30 s of it) to have been written.
func historyHold(pollIntervalS int) time.Duration {
	return time.Duration(max(pollIntervalS, 60))*time.Second + time.Minute
}

// backfill computes the index of history epochs with from <= t < to that
// have none yet; they do not feed the detector (they arrive out of order).
func (r *Runner) backfill(ctx context.Context, serverID int64, b *Baseline, from, to int64) error {
	times, err := r.st.GNSSUnindexedTimes(ctx, serverID, from, to, MetricInterference)
	if err != nil || len(times) == 0 {
		return err
	}
	want := make(map[int64]bool, len(times))
	for _, t := range times {
		want[t] = true
	}
	obs, err := r.st.GNSSObsRange(ctx, serverID, times[0], times[len(times)-1]+1e9, 0, "")
	if err != nil {
		return err
	}
	var rows []store.DeviceAPIMetricAt
	for _, ep := range Epochs(obs) {
		if want[ep.TNs] {
			rows = append(rows, indexRows(Index(ep, b))...)
		}
	}
	return r.st.InsertDeviceAPIMetrics(ctx, serverID, rows)
}

// usedAt returns the satellites used at t: the nearest poll value within
// usedMatch, -1 when there is none.
func usedAt(pts []store.DeviceAPIPoint, t int64) int {
	i := sort.Search(len(pts), func(i int) bool { return pts[i].AtNs >= t })
	best, bestD := -1, int64(usedMatch)+1
	for _, j := range []int{i - 1, i} {
		if j >= 0 && j < len(pts) {
			d := pts[j].AtNs - t
			if d < 0 {
				d = -d
			}
			if d < bestD {
				best, bestD = int(pts[j].Value), d
			}
		}
	}
	return best
}

func toStoreEvent(serverID int64, e Event) store.GNSSEvent {
	se := store.GNSSEvent{ID: e.ID, ServerID: serverID, StartNs: e.StartNs, LastNs: e.LastNs, WorstDB: e.WorstDB,
		Kind: e.Kind, LocksDropped: e.LocksDropped, UsedDropped: e.UsedDropped, NObs: e.NObs}
	if e.EndNs != 0 {
		end := e.EndNs
		se.EndNs = &end
	}
	for _, g := range e.Groups {
		se.Groups = append(se.Groups, string(g))
	}
	for _, g := range e.Seen {
		se.Seen = append(se.Seen, string(g))
	}
	return se
}

// recompute replaces the baseline, the baseline's rank correlation and the
// sky maps of every window.
func (r *Runner) recompute(ctx context.Context, serverID int64, pollIntervalS, days int, now time.Time, st *store.GNSSEnvState) error {
	nowNs := now.UnixNano()
	if err := r.st.RecomputeGNSSBaseline(ctx, serverID, now.Add(-time.Duration(days)*day).UnixNano(), nowNs); err != nil {
		return err
	}
	st.BaselineNs, st.BaselineDays = nowNs, days
	// The baseline's rank correlation from the last day's epochs.
	obs, err := r.st.GNSSObsRange(ctx, serverID, now.Add(-day).UnixNano(), nowNs, MinElevationDeg, "")
	if err != nil {
		return err
	}
	st.RhoBase = nil
	if rho, ok := MedianRho(Epochs(obs)); ok {
		st.RhoBase = &rho
	}
	cells, err := r.st.GNSSBaseline(ctx, serverID)
	if err != nil {
		return err
	}
	b := NewBaseline(cells, MinCellSamples)
	rep, err := r.repeatability(ctx, serverID, b, now)
	if err != nil {
		return err
	}
	for _, w := range Windows {
		p, err := r.mapPayload(ctx, serverID, pollIntervalS, now.Add(-w.Dur).UnixNano(), nowNs)
		if err != nil {
			return err
		}
		p.Repeatability = rep
		p.ComputedNs = strconv.FormatInt(nowNs, 10)
		raw, err := json.Marshal(p)
		if err != nil {
			return err
		}
		if err := r.st.SaveGNSSEnvMap(ctx, serverID, int(w.Dur/time.Second), nowNs, raw); err != nil {
			return err
		}
	}
	return nil
}

// repeatability computes the GPS sidereal repeatability over the last two
// sidereal days.
func (r *Runner) repeatability(ctx context.Context, serverID int64, b *Baseline, now time.Time) (*Repeat, error) {
	from := now.Add(-2*SiderealDayS*time.Second - time.Hour).UnixNano()
	obs, err := r.st.GNSSObsRange(ctx, serverID, from, now.UnixNano(), MinElevationDeg, "GPS")
	if err != nil {
		return nil, err
	}
	series := map[string][]ResPoint{}
	for _, o := range obs {
		if !Qualifies(o) {
			continue
		}
		if ref, ok := b.Lookup(o.System, o.El, o.Az); ok {
			k := strconv.Itoa(o.SV)
			series[k] = append(series[k], ResPoint{TNs: o.TNs, Res: float64(o.CN0) - ref})
		}
	}
	if rep, ok := Repeatability(series); ok {
		return &rep, nil
	}
	return nil, nil
}

// MapPayload is the precomputed analysis of one window.
type MapPayload struct {
	ComputedNs    string        `json:"computed_ns"`
	Cells         []MapCell     `json:"cells"`
	WorstCells    []MapCell     `json:"worst_cells"`
	WorstSats     []SatResidual `json:"worst_sats"`
	Coverage      Coverage      `json:"coverage"`
	Repeatability *Repeat       `json:"repeatability"`
}

// SatResidual is a satellite's median deviation from the baseline over the
// window.
type SatResidual struct {
	System   string  `json:"system"`
	SV       int     `json:"sv"`
	MedianDB float64 `json:"median_db"`
	N        int     `json:"n"`
}

// worstSatsN is how many satellites and cells the "worst" lists keep.
const worstSatsN = 5

func (r *Runner) mapPayload(ctx context.Context, serverID int64, pollIntervalS int, from, to int64) (MapPayload, error) {
	p := MapPayload{Cells: []MapCell{}, WorstSats: []SatResidual{}}
	cells, err := r.st.GNSSCellStats(ctx, serverID, from, to)
	if err != nil {
		return p, err
	}
	refs, err := r.st.GNSSElBinP90(ctx, serverID, from, to)
	if err != nil {
		return p, err
	}
	p.Cells = SkyMap(cells, refs, MinCellSamples)
	p.WorstCells = WorstCells(p.Cells, worstSatsN)
	res, err := r.st.GNSSSatResiduals(ctx, serverID, from, to, MinElevationDeg, MinCellSamples)
	if err != nil {
		return p, err
	}
	p.WorstSats = WorstSats(res, worstSatsN)
	times, err := r.st.GNSSObsTimes(ctx, serverID, from, to)
	if err != nil {
		return p, err
	}
	p.Coverage = CoverageOf(times, GapThresholdS(pollIntervalS))
	return p, nil
}

// GapThresholdS is the spacing of observation times that counts as a gap:
// three poll intervals, at least three minutes (the sky history records
// about once a minute).
func GapThresholdS(pollIntervalS int) float64 {
	return max(3*float64(pollIntervalS), 180)
}

// WorstSats returns up to n satellites with the most negative median
// deviation (at least MinCellSamples observations, deviation below zero).
func WorstSats(res []store.GNSSSatResidual, n int) []SatResidual {
	out := []SatResidual{}
	for _, x := range res {
		if x.N >= MinCellSamples && x.MedianDB < 0 {
			out = append(out, SatResidual{System: x.System, SV: x.SV, MedianDB: round1(x.MedianDB), N: x.N})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].MedianDB < out[j].MedianDB })
	if len(out) > n {
		out = out[:n]
	}
	return out
}
