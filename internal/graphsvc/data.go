package graphsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"sixtopia.net/ticktrace/internal/dashcfg"
	"sixtopia.net/ticktrace/internal/deviceapi"
	"sixtopia.net/ticktrace/internal/graph"
	"sixtopia.net/ticktrace/internal/scheduler"
	"sixtopia.net/ticktrace/internal/snmp/meinberg"
	"sixtopia.net/ticktrace/internal/stats"
	"sixtopia.net/ticktrace/internal/stats/series"
	"sixtopia.net/ticktrace/internal/statsapi"
	"sixtopia.net/ticktrace/internal/store"
)

// DataStore is the data the loader reads: the same store queries the JSON
// API serves (internal/api), so a graph shows what the web charts show.
// *store.Store implements it.
type DataStore interface {
	ListServers(ctx context.Context) ([]store.Server, error)
	Setting(ctx context.Context, key string) (string, bool, error)
	Samples(ctx context.Context, serverID, fromNs, toNs int64) ([]store.SampleRow, error)
	SampleAgg(ctx context.Context, serverID int64, bucket string, fromNs, toNs int64) ([]store.AggRow, error)
	Comparisons(ctx context.Context, serverID int64, mode string, fromNs, toNs int64) ([]store.ComparisonRow, error)
	ComparisonAgg(ctx context.Context, serverID int64, mode, bucket string, fromNs, toNs int64) ([]store.ComparisonAggRow, error)
	ReqRates(ctx context.Context, serverID, fromNs, toNs int64) ([]meinberg.Rate, error)
	SNMPMetricSeries(ctx context.Context, serverID int64, key, idx string, fromNs, toNs int64) ([]struct {
		AtNs int64
		store.SNMPMetricRow
	}, error)
	GetSNMPTarget(ctx context.Context, serverID int64) (store.SNMPTarget, bool, error)
	LatestSNMPSnapshot(ctx context.Context, serverID int64) (atNs int64, profile string, snapshot []byte, ok bool, err error)
	GetDeviceAPITarget(ctx context.Context, serverID int64) (store.DeviceAPITarget, bool, error)
	DeviceAPIMetricSeries(ctx context.Context, serverID int64, key, idx string, all bool, fromNs, toNs int64) ([]store.DeviceAPIPoint, error)
}

// Stats computes stability statistics; *statsapi.Service implements it
// (share the API's instance: one cache, one build limit).
type Stats interface {
	Stat(ctx context.Context, serverID int64, kind series.Kind, stat stats.Kind, fromNs, toNs int64) (*statsapi.Result, error)
}

// Range spans and the read source per range, as the web charts
// (web/src/lib/charts/ranges.ts): raw rows up to 24 h, 1 min aggregates up
// to 30 d, 1 h aggregates beyond. Device series exist only raw and are cut
// to the last rawCap (the raw API cap; the footer says so).
var rangeSpan = map[string]time.Duration{
	"1h": time.Hour, "24h": 24 * time.Hour, "7d": 7 * 24 * time.Hour,
	"30d": 30 * 24 * time.Hour, "1y": 365 * 24 * time.Hour,
}

const rawCap = 7 * 24 * time.Hour

// source returns "" for raw rows, else the aggregate bucket and its length.
func source(span time.Duration) (bucket string, bucketS int64) {
	switch {
	case span <= 24*time.Hour:
		return "", 0
	case span <= 30*24*time.Hour:
		return "1m", 60
	}
	return "1h", 3600
}

// The SNMP objects the device graphs read.
const (
	keyRefclockOffset = series.SNMPRefclockKey // int rows, ns (written every poll)
	idxRefclockOffset = series.SNMPRefclockIdx
	keyLTNGTemp       = "mbgLtNgSysTempCelsius"
	keyLTNGSatsGood   = "mbgLtNgRefclockStatusA"    // GPS/GNSS refclocks: good satellites
	keyLTNGSatsInView = "mbgLtNgRefclockMaxStatusA" // GPS/GNSS refclocks: satellites in view
	keyOSSatsGood     = "mbgOsReceiverGoodSv"
	keyOSSatsInView   = "mbgOsReceiverSv"
)

// The stability graph shows TDEV of the offset series, the web chart's
// default (StabilityChart.svelte); a definition carries no statistic.
const (
	stabilitySeries = series.KindOffset
	stabilityStat   = stats.TDEV
)

// loader implements Loader over the store and the stats service.
type loader struct {
	st    DataStore
	stats Stats
}

// NewLoader returns the Loader that maps each graph type to the existing
// store and statistics queries.
func NewLoader(st DataStore, stats Stats) Loader { return &loader{st: st, stats: stats} }

// metricAllowed reports whether an SNMP object may be shown publicly for
// target t: a known MIB object (never a raw OID) that is not a position or
// identifier object the target hides. The same rule as the JSON API.
func metricAllowed(t store.SNMPTarget, key string) bool {
	if _, known := meinberg.ObjectByName(key); !known {
		return false
	}
	return !(t.HidePosition && meinberg.PositionObjects[key]) && !(t.HideIdentifiers && meinberg.IdentifierObjects[key])
}

// shown is one public server of a definition.
type shown struct {
	store.Server
	intervalS float64
}

func (l *loader) Load(ctx context.Context, g store.Graph, rng string, now time.Time) (Input, error) {
	span, ok := rangeSpan[rng]
	if !ok {
		return Input{}, fmt.Errorf("%w: range %q", graph.ErrInvalid, rng)
	}
	cfg, err := dashcfg.Load(func(k string) (string, bool, error) { return l.st.Setting(ctx, k) })
	if err != nil {
		return Input{}, fmt.Errorf("graph data: settings: %w", err)
	}
	all, err := l.st.ListServers(ctx)
	if err != nil {
		return Input{}, fmt.Errorf("graph data: servers: %w", err)
	}
	follows := store.FollowsOthers(all)
	byID := make(map[int64]store.Server, len(all))
	for _, s := range all {
		byID[s.ID] = s
	}
	// Only public servers are shown, in the definition's order; a server
	// made private (or deleted) after the definition was saved drops out.
	var servers []shown
	for _, id := range g.ServerIDs {
		if s, ok := byID[id]; ok && s.Public {
			servers = append(servers, shown{s, float64(s.EffectiveIntervalS(follows))})
		}
	}

	in := Input{
		Def:  graph.Definition{Type: graph.Type(g.Type), Title: g.Title, Range: rng},
		Site: cfg.SiteTitle,
		Win:  graph.Window{FromNs: now.Add(-span).UnixNano(), ToNs: now.UnixNano()},
	}
	var labels, notes []string
	switch in.Def.Type {
	case graph.TypeOffset:
		in.Data, labels, err = l.offset(ctx, servers, span, in.Win)
	case graph.TypeComparison:
		in.Data, labels, err = l.comparison(ctx, servers, byID, span, in.Win, &notes)
	case graph.TypeStability:
		to := scheduler.Start(scheduler.Index(now.UnixNano())) // as the web: one epoch, one cache entry
		in.Win = graph.Window{FromNs: to - int64(span), ToNs: to}
		in.Data, labels, err = l.stability(ctx, servers, in.Win, &notes)
	case graph.TypeReqRate, graph.TypeRefclockOffset, graph.TypeTemperature, graph.TypeSatellites:
		if span > rawCap {
			in.Win.FromNs = now.Add(-rawCap).UnixNano()
			in.Def.Range = rng + " requested; device series are kept raw only: last 7 days shown"
		}
		in.Data, labels, err = l.device(ctx, in.Def.Type, servers, in.Win, &notes)
	default:
		return Input{}, fmt.Errorf("%w: type %q", graph.ErrInvalid, g.Type)
	}
	if err != nil {
		return Input{}, err
	}
	in.Def.Servers, in.Def.Notes = labels, notes
	return in, nil
}

func (l *loader) offset(ctx context.Context, servers []shown, span time.Duration, w graph.Window) (graph.Data, []string, error) {
	bucket, bucketS := source(span)
	d := graph.OffsetData{}
	var labels []string
	for _, s := range servers {
		var ts graph.TimeSeries
		if bucket == "" {
			rows, err := l.st.Samples(ctx, s.ID, w.FromNs, w.ToNs)
			if err != nil {
				return nil, nil, fmt.Errorf("graph data: samples: %w", err)
			}
			ts = graph.RawOffsetSeries(s.Label, rows, s.intervalS)
		} else {
			rows, err := l.st.SampleAgg(ctx, s.ID, bucket, w.FromNs, w.ToNs)
			if err != nil {
				return nil, nil, fmt.Errorf("graph data: sample aggregate: %w", err)
			}
			ts = graph.AggOffsetSeries(s.Label, rows, bucketS, s.intervalS)
		}
		d.Series = append(d.Series, ts)
		labels = append(labels, s.Label)
	}
	return d, labels, nil
}

// comparisonMode is the comparison_mode setting, as the JSON API reads it.
func (l *loader) comparisonMode(ctx context.Context) (string, error) {
	v, ok, err := l.st.Setting(ctx, "comparison_mode")
	if err != nil {
		return "", fmt.Errorf("graph data: comparison_mode: %w", err)
	}
	if ok && v == graph.ModeEnsemble {
		return graph.ModeEnsemble, nil
	}
	return graph.ModeReference, nil
}

// refID is a comparison row's reference server (0 for none: ensemble mode,
// or a row without a reference).
func refID(id *int64) int64 {
	if id == nil {
		return 0
	}
	return *id
}

// comparison loads Δ per server. In reference mode the base is taken from
// the rows' own reference server, not from the server that is the
// reference now: rows measured against an earlier reference keep that
// reference. A server whose rows name several references gets one series
// per reference, labelled "(vs <reference>)" as on the web
// (web/src/lib/charts/delta.ts); a non-public reference is never named.
func (l *loader) comparison(ctx context.Context, servers []shown, byID map[int64]store.Server, span time.Duration, w graph.Window, notes *[]string) (graph.Data, []string, error) {
	mode, err := l.comparisonMode(ctx)
	if err != nil {
		return nil, nil, err
	}
	d := graph.ComparisonData{Mode: mode}
	if mode == graph.ModeEnsemble {
		d.BaseLabel = graph.EnsembleLabel
	}
	refName := func(id int64) string {
		if s, ok := byID[id]; ok && s.Public {
			return s.Label
		}
		return "a non-public reference"
	}
	bucket, bucketS := source(span)
	var labels []string
	var allRefs []int64
	for _, s := range servers {
		var raw []store.ComparisonRow
		var agg []store.ComparisonAggRow
		var refs []int64
		addRef := func(id *int64) {
			if r := refID(id); r != 0 && !slices.Contains(refs, r) {
				refs = append(refs, r)
			}
		}
		if bucket == "" {
			if raw, err = l.st.Comparisons(ctx, s.ID, mode, w.FromNs, w.ToNs); err != nil {
				return nil, nil, fmt.Errorf("graph data: comparisons: %w", err)
			}
			for _, r := range raw {
				addRef(r.RefServerID)
			}
		} else {
			if agg, err = l.st.ComparisonAgg(ctx, s.ID, mode, bucket, w.FromNs, w.ToNs); err != nil {
				return nil, nil, fmt.Errorf("graph data: comparison aggregate: %w", err)
			}
			for _, r := range agg {
				addRef(r.RefServerID)
			}
		}
		if mode == graph.ModeReference && s.IsReference && len(raw) == 0 && len(agg) == 0 {
			continue // the reference now, and no Δ from before it was
		}
		for _, r := range refs {
			if !slices.Contains(allRefs, r) {
				allRefs = append(allRefs, r)
			}
		}
		labels = append(labels, s.Label)
		if mode != graph.ModeReference || len(refs) <= 1 {
			if bucket == "" {
				d.Series = append(d.Series, graph.RawComparisonSeries(s.Label, raw, s.intervalS))
			} else {
				d.Series = append(d.Series, graph.AggComparisonSeries(s.Label, agg, bucketS, s.intervalS))
			}
			continue
		}
		for _, ref := range refs {
			label := fmt.Sprintf("%s (vs %s)", s.Label, refName(ref))
			if bucket == "" {
				part := slices.DeleteFunc(slices.Clone(raw), func(r store.ComparisonRow) bool { return refID(r.RefServerID) != ref })
				d.Series = append(d.Series, graph.RawComparisonSeries(label, part, s.intervalS))
			} else {
				part := slices.DeleteFunc(slices.Clone(agg), func(r store.ComparisonAggRow) bool { return refID(r.RefServerID) != ref })
				d.Series = append(d.Series, graph.AggComparisonSeries(label, part, bucketS, s.intervalS))
			}
		}
	}
	if mode == graph.ModeReference {
		switch len(allRefs) {
		case 0:
			// No row names a reference: name the current one, if public
			// and the only one.
			var cur []string
			for _, s := range byID {
				if s.IsReference && s.Public {
					cur = append(cur, s.Label)
				}
			}
			if len(cur) == 1 {
				d.BaseLabel = cur[0]
			}
		case 1:
			if s, ok := byID[allRefs[0]]; ok && s.Public {
				d.BaseLabel = s.Label
			}
		default:
			names := make([]string, len(allRefs))
			for i, r := range allRefs {
				names[i] = refName(r)
			}
			slices.Sort(names)
			names = slices.Compact(names)
			*notes = append(*notes, "The reference server changed in this window ("+strings.Join(names, ", ")+
				"): Δ is against the reference of each row; series are named \"(vs <reference>)\" where a server's Δ spans more than one.")
		}
	}
	return d, labels, nil
}

// stability loads the statistic per server. The caveats the JSON API and
// the web chart print besides N, τ0, gaps and source (interval inferred,
// raw capped, history sparse) become footer notes.
func (l *loader) stability(ctx context.Context, servers []shown, w graph.Window, notes *[]string) (graph.Data, []string, error) {
	d := graph.StabilityData{Stat: stabilityStat, CILevel: stats.CILevel}
	var labels []string
	for _, s := range servers {
		res, err := l.stats.Stat(ctx, s.ID, stabilitySeries, stabilityStat, w.FromNs, w.ToNs)
		if err != nil {
			return nil, nil, fmt.Errorf("graph data: stability: %w", err)
		}
		d.Series = append(d.Series, graph.StabilityFromResult(s.Label, res))
		labels = append(labels, s.Label)
		var c []string
		if res.Series.IntervalInferred {
			c = append(c, "interval inferred from the data")
		}
		if res.Series.HistorySparse {
			c = append(c, "history sparse at window start")
		}
		if res.Series.RawCapped {
			c = append(c, "raw capped: window too long for raw values")
		}
		if len(c) > 0 {
			*notes = append(*notes, s.Label+": "+strings.Join(c, "; ")+".")
		}
	}
	return d, labels, nil
}

// metric reads one SNMP object of a target, or nothing when the object may
// not be shown.
func (l *loader) metric(ctx context.Context, t store.SNMPTarget, key, idx string, w graph.Window) ([]store.SNMPMetricPoint, error) {
	if !metricAllowed(t, key) {
		return nil, nil
	}
	rows, err := l.st.SNMPMetricSeries(ctx, t.ServerID, key, idx, w.FromNs, w.ToNs)
	if err != nil {
		return nil, fmt.Errorf("graph data: snmp metric %s: %w", key, err)
	}
	return rows, nil
}

// refclockMetric names the refclock offset metric of a device from its
// latest snapshot: the LTNG string parsed to ns, or the MEINBERG-OS integer
// (already ns) of the refclock row the snapshot names. Without a snapshot
// that names one, the LTNG object is read, as before profiles differed.
func (l *loader) refclockMetric(ctx context.Context, id int64) (key, idx string, err error) {
	snap, ok, err := l.snapshot(ctx, id)
	if err != nil {
		return "", "", err
	}
	if ok {
		if k, i, has := snap.RefclockOffsetMetric(); has {
			return k, i, nil
		}
	}
	return keyRefclockOffset, idxRefclockOffset, nil
}

// snapshot returns the latest decoded SNMP snapshot (profile and refclocks).
func (l *loader) snapshot(ctx context.Context, id int64) (meinberg.Snapshot, bool, error) {
	_, _, raw, ok, err := l.st.LatestSNMPSnapshot(ctx, id)
	if err != nil || !ok {
		return meinberg.Snapshot{}, false, err
	}
	var snap meinberg.Snapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		return meinberg.Snapshot{}, false, fmt.Errorf("graph data: decode snmp snapshot: %w", err)
	}
	return snap, true, nil
}

// nonNegative drops the MIB's "no data" values (DEFVAL -1).
func nonNegative(p []graph.MetricPoint) []graph.MetricPoint {
	return slices.DeleteFunc(p, func(m graph.MetricPoint) bool { return m.V < 0 })
}

// device loads the SNMP-backed types. A server without an SNMP target, or
// whose profile lacks the object, contributes no series.
//
// A device on a profile never verified against hardware (MEINBERG-OS) gets
// the web's caveat in the footer (ServerCard.svelte).
func (l *loader) device(ctx context.Context, ty graph.Type, servers []shown, w graph.Window, notes *[]string) (graph.Data, []string, error) {
	var (
		labels []string
		rates  []graph.RateSeries
		ms     []graph.MetricSeries
		sats   []graph.SatSeries
	)
	apiUsed, snmpUsed := false, false
	for _, s := range servers {
		t, ok, err := l.st.GetSNMPTarget(ctx, s.ID)
		if err != nil {
			return nil, nil, fmt.Errorf("graph data: snmp target: %w", err)
		}
		if !ok {
			// Temperature and satellites can come from the device API
			// instead (a microSync has no SNMP temperature).
			if ty == graph.TypeTemperature || ty == graph.TypeSatellites {
				used, err := l.apiDevice(ctx, ty, s, w, &labels, &ms, &sats)
				if err != nil {
					return nil, nil, err
				}
				apiUsed = apiUsed || used
			}
			continue
		}
		iv := float64(t.PollIntervalS)
		before := len(labels)
		switch ty {
		case graph.TypeReqRate:
			rows, err := l.st.ReqRates(ctx, s.ID, w.FromNs, w.ToNs)
			if err != nil {
				return nil, nil, fmt.Errorf("graph data: request rates: %w", err)
			}
			rates = append(rates, graph.RateSeriesFrom(s.Label, rows, iv))
			labels = append(labels, s.Label)
		case graph.TypeRefclockOffset:
			key, idx, err := l.refclockMetric(ctx, s.ID)
			if err != nil {
				return nil, nil, err
			}
			rows, err := l.metric(ctx, t, key, idx, w)
			if err != nil {
				return nil, nil, err
			}
			// Only the parsed int rows (ns); the text rows are the raw
			// change-only strings, as in the statistics series builder.
			rows = slices.DeleteFunc(rows, func(p store.SNMPMetricPoint) bool { return p.Int == nil })
			ms = append(ms, graph.MetricSeriesFrom(s.Label, rows, iv))
			labels = append(labels, s.Label)
		case graph.TypeTemperature:
			snap, ok, err := l.snapshot(ctx, s.ID)
			if err != nil {
				return nil, nil, err
			}
			if !ok || snap.Profile != meinberg.ProfileLTNG {
				// Only the LANTIME NG MIB has a temperature object; the
				// device API may have the antenna's.
				used, err := l.apiDevice(ctx, ty, s, w, &labels, &ms, &sats)
				if err != nil {
					return nil, nil, err
				}
				apiUsed = apiUsed || used
				continue
			}
			rows, err := l.metric(ctx, t, keyLTNGTemp, "0", w)
			if err != nil {
				return nil, nil, err
			}
			ms = append(ms, graph.MetricSeriesFrom(s.Label, rows, iv))
			labels = append(labels, s.Label)
			snmpUsed = true
		case graph.TypeSatellites:
			ss, err := l.satellites(ctx, s, t, w)
			if err != nil {
				return nil, nil, err
			}
			sats = append(sats, ss...)
			if len(ss) > 0 {
				labels = append(labels, s.Label)
				snmpUsed = true
			} else {
				used, err := l.apiDevice(ctx, ty, s, w, &labels, &ms, &sats)
				if err != nil {
					return nil, nil, err
				}
				apiUsed = apiUsed || used
			}
		}
		if len(labels) > before {
			snap, ok, err := l.snapshot(ctx, s.ID)
			if err != nil {
				return nil, nil, err
			}
			if ok && snap.Untested {
				*notes = append(*notes, s.Label+": this device profile ("+string(snap.Profile)+") has not been verified against hardware.")
			}
		}
	}
	switch ty {
	case graph.TypeReqRate:
		return graph.ReqRateData{Series: rates}, labels, nil
	case graph.TypeRefclockOffset:
		return graph.RefclockData{Series: ms}, labels, nil
	case graph.TypeTemperature:
		return graph.TemperatureData{Series: ms, Source: deviceSource(snmpUsed, apiUsed)}, labels, nil
	}
	return graph.SatellitesData{Series: sats, Source: deviceSource(snmpUsed, apiUsed)}, labels, nil
}

// deviceSource names where the device series of a graph came from.
func deviceSource(snmp, api bool) string {
	switch {
	case api && snmp:
		return graph.SourceMixed
	case api:
		return graph.SourceAPI
	}
	return ""
}

// apiDevice adds the device API series of server s for a temperature or
// satellites graph: the antenna board temperature (when the antenna group
// is public), or the satellites used and in view over all constellations
// (when the receiver group is public). It reports whether it added one.
func (l *loader) apiDevice(ctx context.Context, ty graph.Type, s shown, w graph.Window, labels *[]string,
	ms *[]graph.MetricSeries, sats *[]graph.SatSeries) (bool, error) {
	t, ok, err := l.st.GetDeviceAPITarget(ctx, s.ID)
	if err != nil {
		return false, fmt.Errorf("graph data: device api target: %w", err)
	}
	if !ok {
		return false, nil
	}
	iv := float64(deviceapi.IntervalS(t.PollIntervalS))
	read := func(key, idx string) ([]graph.MetricPoint, error) {
		rows, err := l.st.DeviceAPIMetricSeries(ctx, s.ID, key, idx, false, w.FromNs, w.ToNs)
		if err != nil {
			return nil, fmt.Errorf("graph data: device api metric %s: %w", key, err)
		}
		pts := make([]graph.MetricPoint, len(rows))
		for i, r := range rows {
			pts[i] = graph.MetricPoint{TNs: r.AtNs, V: r.Value}
		}
		return pts, nil
	}
	switch ty {
	case graph.TypeTemperature:
		if !t.PublicAntenna {
			return false, nil
		}
		pts, err := read(deviceapi.MetricAntennaTempC, "")
		if err != nil {
			return false, err
		}
		label := s.Label + " antenna"
		*ms = append(*ms, graph.MetricSeries{Label: label, Points: pts, IntervalS: iv})
		*labels = append(*labels, label)
		return true, nil
	case graph.TypeSatellites:
		if !t.PublicReceiver {
			return false, nil
		}
		used, err := read(deviceapi.MetricSatsUsed, "total")
		if err != nil {
			return false, err
		}
		view, err := read(deviceapi.MetricSatsInView, "total")
		if err != nil {
			return false, err
		}
		*sats = append(*sats, graph.SatSeries{Label: s.Label, Good: used, InView: view, IntervalS: iv})
		*labels = append(*labels, s.Label)
		return true, nil
	}
	return false, nil
}

// satellites reads the good / in-view counts of each satellite receiver of
// a device. The receivers come from the latest snapshot: LTNG refclocks of
// the GPS or GNSS family (the MIB defines status A only for those), and
// MEINBERG-OS receivers that report satellites or are GPS/GNSS cards.
func (l *loader) satellites(ctx context.Context, s shown, t store.SNMPTarget, w graph.Window) ([]graph.SatSeries, error) {
	snap, ok, err := l.snapshot(ctx, s.ID)
	if err != nil || !ok {
		return nil, err
	}
	var goodKey, viewKey string
	switch snap.Profile {
	case meinberg.ProfileLTNG:
		goodKey, viewKey = keyLTNGSatsGood, keyLTNGSatsInView
	case meinberg.ProfileMbgOS:
		goodKey, viewKey = keyOSSatsGood, keyOSSatsInView
	default:
		return nil, nil
	}
	var rcs []meinberg.Refclock
	for _, rc := range snap.Refclocks {
		gnss := rc.Family == meinberg.FamilyGPS || rc.Family == meinberg.FamilyGNSS
		if gnss || (snap.Profile == meinberg.ProfileMbgOS && (rc.SatsGood != nil || rc.SatsInView != nil)) {
			rcs = append(rcs, rc)
		}
	}
	var out []graph.SatSeries
	for _, rc := range rcs {
		idx := fmt.Sprint(rc.Index)
		good, err := l.metric(ctx, t, goodKey, idx, w)
		if err != nil {
			return nil, err
		}
		view, err := l.metric(ctx, t, viewKey, idx, w)
		if err != nil {
			return nil, err
		}
		label := s.Label
		if len(rcs) > 1 {
			label = fmt.Sprintf("%s refclock %d", s.Label, rc.Index)
		}
		iv := float64(t.PollIntervalS)
		out = append(out, graph.SatSeries{
			Label:     label,
			Good:      nonNegative(graph.MetricSeriesFrom(label, good, iv).Points),
			InView:    nonNegative(graph.MetricSeriesFrom(label, view, iv).Points),
			IntervalS: iv,
		})
	}
	return out, nil
}
