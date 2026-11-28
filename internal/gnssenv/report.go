package gnssenv

import (
	"context"
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"sixtopia.net/ticktrace/internal/store"
)

// ReportStore is the subset of the repository a report reads.
type ReportStore interface {
	Setting(ctx context.Context, key string) (string, bool, error)
	GNSSFirstObs(ctx context.Context, serverID int64) (int64, bool, error)
	GetGNSSEnvState(ctx context.Context, serverID int64) (store.GNSSEnvState, error)
	GNSSBaseline(ctx context.Context, serverID int64) ([]store.GNSSBaselineCell, error)
	GNSSObsRange(ctx context.Context, serverID, fromNs, toNs int64, minEl int, system string) ([]store.GNSSObs, error)
	GNSSEvents(ctx context.Context, serverID, sinceNs int64, limit int) ([]store.GNSSEvent, error)
	GNSSEnvMap(ctx context.Context, serverID int64, windowS int) (computedNs int64, payload []byte, ok bool, err error)
	DeviceAPIMetricSeries(ctx context.Context, serverID int64, key, idx string, all bool, fromNs, toNs int64) ([]store.DeviceAPIPoint, error)
	DeviceAPIMetricBuckets(ctx context.Context, serverID int64, key string, fromNs, toNs, bucketNs int64) ([]store.DeviceAPIPoint, error)
	Comparisons(ctx context.Context, serverID int64, mode string, fromNs, toNs int64) ([]store.ComparisonRow, error)
}

// Report is the public signal environment of one server and window. It
// carries no identifier and no coordinate.
type Report struct {
	Window     string             `json:"window"`
	Learning   Learning           `json:"learning"`
	Current    *Current           `json:"current"`
	Active     *EventView         `json:"active_event"`
	Events     []EventView        `json:"events"`
	Hints      []Hint             `json:"hints"`
	Sky        *MapPayload        `json:"sky"`
	Timeline   Timeline           `json:"timeline"`
	Thresholds map[string]float64 `json:"thresholds"`
}

// Learning tells whether the baseline exists and how much data there is.
type Learning struct {
	Ready        bool    `json:"ready"`
	NeedDays     int     `json:"need_days"`
	HaveDays     float64 `json:"have_days"`
	BaselineDays int     `json:"baseline_days"`
	BaselineNs   string  `json:"baseline_ns,omitempty"`
}

// Current is the index of the latest epoch per group.
type Current struct {
	TNs    string     `json:"t_ns"`
	Groups []GroupNow `json:"groups"`
	Locked int        `json:"locked"`
}

// GroupNow is one group's current index (nil: too few satellites).
type GroupNow struct {
	Group   Group    `json:"group"`
	Name    string   `json:"name"`
	IndexDB *float64 `json:"index_db"`
	Sats    int      `json:"sats"`
}

// EventView is an event as the public API shows it.
type EventView struct {
	ID           int64    `json:"id"`
	StartNs      string   `json:"start_ns"`
	EndNs        *string  `json:"end_ns"`
	LastNs       string   `json:"last_ns"`
	Open         bool     `json:"open"`
	Title        string   `json:"title"`
	Summary      string   `json:"summary"`
	Scope        string   `json:"scope"`
	Kind         string   `json:"kind"`
	WorstDB      float64  `json:"worst_db"`
	Groups       []string `json:"groups"`
	LocksDropped bool     `json:"locks_dropped"`
	UsedDropped  bool     `json:"used_dropped"`
	NObs         int      `json:"n_obs"`
}

// Timeline is the index per group over the window: the lowest value per
// bucket.
type Timeline struct {
	BucketS int            `json:"bucket_s"`
	Series  []TimelineLine `json:"series"`
}

// TimelineLine is one group's points.
type TimelineLine struct {
	Idx    string          `json:"idx"`
	Points []TimelinePoint `json:"points"`
}

// TimelinePoint is one bucket.
type TimelinePoint struct {
	TNs string  `json:"t_ns"`
	V   float64 `json:"v"`
}

// eventLimit bounds the events of a report.
const eventLimit = 100

// timelineBucket is the bucket of a window's timeline: 1 min for a day,
// 10 min for a week, 20 min for two.
func timelineBucket(d time.Duration) time.Duration {
	switch {
	case d <= day:
		return time.Minute
	case d <= 7*day:
		return 10 * time.Minute
	}
	return 20 * time.Minute
}

// ViewOf converts a stored event.
func ViewOf(e store.GNSSEvent) EventView {
	ev := Event{StartNs: e.StartNs, LastNs: e.LastNs, WorstDB: e.WorstDB, Kind: e.Kind, NObs: e.NObs}
	for _, g := range e.Groups {
		ev.Groups = append(ev.Groups, Group(g))
	}
	v := EventView{ID: e.ID, StartNs: strconv.FormatInt(e.StartNs, 10), LastNs: strconv.FormatInt(e.LastNs, 10),
		Open: e.EndNs == nil, Title: ev.Title(), Summary: ev.Summary(), Scope: ev.Scope(), Kind: e.Kind,
		WorstDB: e.WorstDB, Groups: e.Groups, LocksDropped: e.LocksDropped, UsedDropped: e.UsedDropped, NObs: e.NObs}
	if v.Groups == nil {
		v.Groups = []string{}
	}
	if e.EndNs != nil {
		s := strconv.FormatInt(*e.EndNs, 10)
		v.EndNs = &s
	}
	return v
}

// BuildReport assembles the report of a window (one of Windows) at now.
// pollIntervalS is the device API source's poll interval.
func BuildReport(ctx context.Context, st ReportStore, serverID int64, window string, now time.Time, pollIntervalS int) (Report, error) {
	dur, _ := WindowDur(window)
	nowNs := now.UnixNano()
	from := now.Add(-dur).UnixNano()
	rep := Report{Window: window, Events: []EventView{}, Hints: []Hint{},
		Timeline: Timeline{BucketS: int(timelineBucket(dur) / time.Second), Series: []TimelineLine{}},
		Thresholds: map[string]float64{
			"open_db": OpenThresholdDB, "open_count": OpenCount, "close_db": CloseThresholdDB, "close_count": CloseCount,
			"min_elevation_deg": MinElevationDeg, "min_group_sats": MinGroupSats,
		}}

	es, err := st.GetGNSSEnvState(ctx, serverID)
	if err != nil {
		return rep, err
	}
	rep.Learning = Learning{Ready: es.BaselineNs > 0, NeedDays: MinBaselineDays, BaselineDays: BaselineDays(ctx, st)}
	if es.BaselineNs > 0 {
		rep.Learning.BaselineNs = strconv.FormatInt(es.BaselineNs, 10)
		rep.Learning.BaselineDays = es.BaselineDays
	}
	if first, ok, err := st.GNSSFirstObs(ctx, serverID); err != nil {
		return rep, err
	} else if ok {
		rep.Learning.HaveDays = round1(float64(nowNs-first) / float64(day))
	}

	// The recent epochs: current index and the C/N0 hints.
	recentFrom := now.Add(-time.Duration(max(6*pollIntervalS, 600)) * time.Second).UnixNano()
	obs, err := st.GNSSObsRange(ctx, serverID, recentFrom, nowNs+1e9, 0, "")
	if err != nil {
		return rep, err
	}
	recent := Epochs(obs)
	if es.BaselineNs > 0 && len(recent) > 0 {
		cells, err := st.GNSSBaseline(ctx, serverID)
		if err != nil {
			return rep, err
		}
		last := recent[len(recent)-1]
		p := Index(last, NewBaseline(cells, MinCellSamples))
		cur := &Current{TNs: strconv.FormatInt(last.TNs, 10), Locked: p.Locked}
		for _, g := range Groups {
			gn := GroupNow{Group: g, Name: GroupName(g), Sats: p.N[g]}
			if v, ok := p.Values[g]; ok {
				gn.IndexDB = &v
			}
			cur.Groups = append(cur.Groups, gn)
		}
		rep.Current = cur
	}

	evs, err := st.GNSSEvents(ctx, serverID, from, eventLimit)
	if err != nil {
		return rep, err
	}
	for _, e := range evs {
		v := ViewOf(e)
		if v.Open && rep.Active == nil {
			a := v
			rep.Active = &a
		}
		rep.Events = append(rep.Events, v)
	}

	rep.Hints = append(rep.Hints, SpreadHint(recent), ElevationHint(recent, es.RhoBase))
	pos, err := positions(ctx, st, serverID, from, nowNs)
	if err != nil {
		return rep, err
	}
	rep.Hints = append(rep.Hints, PositionHint(pos))
	dh, err := deltaHint(ctx, st, serverID, now)
	if err != nil {
		return rep, err
	}
	rep.Hints = append(rep.Hints, dh)

	if _, raw, ok, err := st.GNSSEnvMap(ctx, serverID, int(dur/time.Second)); err != nil {
		return rep, err
	} else if ok {
		var m MapPayload
		if json.Unmarshal(raw, &m) == nil {
			rep.Sky = &m
		}
	}

	pts, err := st.DeviceAPIMetricBuckets(ctx, serverID, MetricInterference, from, nowNs, int64(timelineBucket(dur)))
	if err != nil {
		return rep, err
	}
	at := map[string]int{}
	for _, p := range pts {
		i, ok := at[p.Idx]
		if !ok {
			i = len(rep.Timeline.Series)
			at[p.Idx] = i
			rep.Timeline.Series = append(rep.Timeline.Series, TimelineLine{Idx: p.Idx, Points: []TimelinePoint{}})
		}
		rep.Timeline.Series[i].Points = append(rep.Timeline.Series[i].Points, TimelinePoint{TNs: strconv.FormatInt(p.AtNs, 10), V: p.Value})
	}
	return rep, nil
}

// positions pairs the stored latitude and longitude series of the window.
func positions(ctx context.Context, st ReportStore, serverID, from, to int64) ([]LatLon, error) {
	lat, err := st.DeviceAPIMetricSeries(ctx, serverID, "pos_lat_deg", "", false, from, to)
	if err != nil || len(lat) == 0 {
		return nil, err
	}
	lon, err := st.DeviceAPIMetricSeries(ctx, serverID, "pos_lon_deg", "", false, from, to)
	if err != nil {
		return nil, err
	}
	byT := make(map[int64]float64, len(lon))
	for _, p := range lon {
		byT[p.AtNs] = p.Value
	}
	var out []LatLon
	for _, p := range lat {
		if lo, ok := byT[p.AtNs]; ok {
			out = append(out, LatLon{Lat: p.Value, Lon: lo})
		}
	}
	return out, nil
}

// deltaHint reads the comparison of the configured mode: the last 15
// minutes against the 24 hours before.
func deltaHint(ctx context.Context, st ReportStore, serverID int64, now time.Time) (Hint, error) {
	mode := "reference"
	if v, ok, err := st.Setting(ctx, "comparison_mode"); err != nil {
		return Hint{}, err
	} else if ok && v == "ensemble" {
		mode = v
	}
	against := "reference server"
	if mode == "ensemble" {
		against = "ensemble median"
	}
	split := now.Add(-15 * time.Minute).UnixNano()
	rows, err := st.Comparisons(ctx, serverID, mode, now.Add(-15*time.Minute-day).UnixNano(), now.UnixNano())
	if err != nil {
		return Hint{}, err
	}
	var recent, before []DeltaPt
	for _, r := range rows {
		if r.DeltaNs == nil {
			continue
		}
		p := DeltaPt{DeltaNs: float64(*r.DeltaNs)}
		if r.UNs != nil {
			p.UNs = float64(*r.UNs)
		}
		if r.TNs >= split {
			recent = append(recent, p)
		} else {
			before = append(before, p)
		}
	}
	return DeltaHint(recent, before, against), nil
}

// AlertOf is the short text of an open event for the dashboard card, e.g.
// "C/N0 −8 dB · all signals".
func AlertOf(e store.GNSSEvent) string {
	v := ViewOf(e)
	return "C/N0 −" + strings.TrimPrefix(fmtDB(-e.WorstDB), "-") + " dB · " + v.Scope
}
