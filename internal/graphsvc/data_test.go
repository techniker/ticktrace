package graphsvc

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/graph"
	"sixtopia.net/ticktrace/internal/scheduler"
	"sixtopia.net/ticktrace/internal/snmp/meinberg"
	"sixtopia.net/ticktrace/internal/stats"
	"sixtopia.net/ticktrace/internal/stats/series"
	"sixtopia.net/ticktrace/internal/statsapi"
	"sixtopia.net/ticktrace/internal/store"
)

// fakeData is an in-memory DataStore that records the queries it answers.
type fakeData struct {
	servers  []store.Server
	settings map[string]string
	targets  map[int64]store.SNMPTarget
	snaps    map[int64]meinberg.Snapshot
	metrics  map[string][]store.SNMPMetricPoint // "server/key/idx"
	cmpRows  map[int64][]store.ComparisonRow    // nil: one canned row per server
	cmpAgg   map[int64][]store.ComparisonAggRow // nil: one canned bucket per server
	apis     map[int64]store.DeviceAPITarget
	apiPts   map[string][]store.DeviceAPIPoint // "server/key/idx"
	calls    []string
}

func (f *fakeData) log(format string, a ...any) { f.calls = append(f.calls, fmt.Sprintf(format, a...)) }

func (f *fakeData) ListServers(context.Context) ([]store.Server, error) { return f.servers, nil }
func (f *fakeData) Setting(_ context.Context, k string) (string, bool, error) {
	v, ok := f.settings[k]
	return v, ok, nil
}
func (f *fakeData) Samples(_ context.Context, id, from, to int64) ([]store.SampleRow, error) {
	f.log("samples %d %d", id, to-from)
	return []store.SampleRow{{TNs: to - 64e9, OffsetNs: 100, UncertaintyNs: 10}, {TNs: to - 128e9, OffsetNs: 90, UncertaintyNs: 10}}, nil
}
func (f *fakeData) SampleAgg(_ context.Context, id int64, bucket string, from, to int64) ([]store.AggRow, error) {
	f.log("sampleagg %d %s %d", id, bucket, to-from)
	return []store.AggRow{{BucketNs: from, MinNs: 1, MaxNs: 5, MinDelayOffsetNs: 3, MinDelayNs: 8}}, nil
}
func (f *fakeData) Comparisons(_ context.Context, id int64, mode string, from, to int64) ([]store.ComparisonRow, error) {
	f.log("comparisons %d %s %d", id, mode, to-from)
	if f.cmpRows != nil {
		return f.cmpRows[id], nil
	}
	d, u := int64(7), int64(2)
	return []store.ComparisonRow{{TNs: to - 64e9, DeltaNs: &d, UNs: &u}}, nil
}
func (f *fakeData) ComparisonAgg(_ context.Context, id int64, mode, bucket string, from, to int64) ([]store.ComparisonAggRow, error) {
	f.log("comparisonagg %d %s %s %d", id, mode, bucket, to-from)
	if f.cmpAgg != nil {
		return f.cmpAgg[id], nil
	}
	return []store.ComparisonAggRow{{AggRow: store.AggRow{BucketNs: from, MinNs: 1, MaxNs: 2}}}, nil
}
func (f *fakeData) ReqRates(_ context.Context, id, from, to int64) ([]meinberg.Rate, error) {
	f.log("reqrates %d %d", id, to-from)
	return []meinberg.Rate{{AtNs: to - 1e9, PerSecond: 12.5, WindowNs: 60e9}}, nil
}
func (f *fakeData) SNMPMetricSeries(_ context.Context, id int64, key, idx string, from, to int64) ([]struct {
	AtNs int64
	store.SNMPMetricRow
}, error) {
	f.log("metric %d %s %s %d", id, key, idx, to-from)
	return f.metrics[fmt.Sprintf("%d/%s/%s", id, key, idx)], nil
}
func (f *fakeData) GetSNMPTarget(_ context.Context, id int64) (store.SNMPTarget, bool, error) {
	t, ok := f.targets[id]
	return t, ok, nil
}
func (f *fakeData) GetDeviceAPITarget(_ context.Context, id int64) (store.DeviceAPITarget, bool, error) {
	t, ok := f.apis[id]
	return t, ok, nil
}
func (f *fakeData) DeviceAPIMetricSeries(_ context.Context, id int64, key, idx string, all bool, from, to int64) ([]store.DeviceAPIPoint, error) {
	f.log("api %d %s %s %d", id, key, idx, to-from)
	return f.apiPts[fmt.Sprintf("%d/%s/%s", id, key, idx)], nil
}
func (f *fakeData) LatestSNMPSnapshot(_ context.Context, id int64) (int64, string, []byte, bool, error) {
	s, ok := f.snaps[id]
	if !ok {
		return 0, "", nil, false, nil
	}
	b, _ := json.Marshal(s)
	return s.AtNs, string(s.Profile), b, true, nil
}

type fakeStats struct {
	calls                    []string
	err                      error
	inferred, capped, sparse bool
}

func (s *fakeStats) Stat(_ context.Context, id int64, kind series.Kind, stat stats.Kind, from, to int64) (*statsapi.Result, error) {
	s.calls = append(s.calls, fmt.Sprintf("%d %s %s %d %d", id, kind, graph.StatName(stat), from, to))
	if s.err != nil {
		return nil, s.err
	}
	return &statsapi.Result{Series: series.Series{Tau0S: 64, Tau0OrigS: 64, Source: "raw", Domain: "monitor",
		IntervalInferred: s.inferred, RawCapped: s.capped, HistorySparse: s.sparse}, Stat: stat, N: 100,
		Points: []statsapi.Point{{TauS: 64, Value: 1e-6}, {TauS: 128, Value: 5e-7}}}, nil
}

var loadNow = time.Date(2026, 11, 24, 12, 0, 30, 0, time.UTC)

func newData() *fakeData {
	return &fakeData{
		servers: []store.Server{
			{ID: 1, Label: "LANTIME", Public: true, Enabled: true, IntervalS: 64, State: "active"},
			{ID: 2, Label: "Ref", Public: true, Enabled: true, IsReference: true, IntervalS: 64, State: "active"},
			{ID: 3, Label: "Secret", Public: false, Enabled: true, IntervalS: 64, State: "active"},
			{ID: 4, Label: "Mbgos box", Public: true, Enabled: true, IntervalS: 64, State: "active"},
		},
		settings: map[string]string{"site_title": "Lab clock"},
		targets: map[int64]store.SNMPTarget{
			1: {ServerID: 1, PollIntervalS: 60, HidePosition: true, HideIdentifiers: true},
			3: {ServerID: 3, PollIntervalS: 60},
			4: {ServerID: 4, PollIntervalS: 90},
		},
		snaps:   map[int64]meinberg.Snapshot{},
		metrics: map[string][]store.SNMPMetricPoint{},
	}
}

func i64(v int64) *int64 { return &v }

func u64(v uint64) *uint64 { return &v }

func pt(at int64, row store.SNMPMetricRow) store.SNMPMetricPoint {
	return store.SNMPMetricPoint{AtNs: at, SNMPMetricRow: row}
}

func load(t *testing.T, d *fakeData, st *fakeStats, g store.Graph, rng string) Input {
	t.Helper()
	if st == nil {
		st = &fakeStats{}
	}
	in, err := NewLoader(d, st).Load(context.Background(), g, rng, loadNow)
	require.NoError(t, err)
	return in
}

func TestLoadOffsetSources(t *testing.T) {
	g := store.Graph{Slug: "o", Type: "offset", ServerIDs: []int64{1, 3, 2}, Title: "Offsets"}
	cases := []struct {
		rng, call string
		bucketS   int64
		span      time.Duration
	}{
		{"1h", "samples 1 3600000000000", 0, time.Hour},
		{"24h", "samples 1 86400000000000", 0, 24 * time.Hour},
		{"7d", "sampleagg 1 1m 604800000000000", 60, 7 * 24 * time.Hour},
		{"30d", "sampleagg 1 1m 2592000000000000", 60, 30 * 24 * time.Hour},
		{"1y", "sampleagg 1 1h 31536000000000000", 3600, 365 * 24 * time.Hour},
	}
	for _, c := range cases {
		d := newData()
		in := load(t, d, nil, g, c.rng)
		assert.Equal(t, c.call, d.calls[0], c.rng)
		assert.Len(t, d.calls, 2, "the non-public server is not queried")
		assert.Equal(t, graph.Window{FromNs: loadNow.Add(-c.span).UnixNano(), ToNs: loadNow.UnixNano()}, in.Win, c.rng)
		od := in.Data.(graph.OffsetData)
		require.Len(t, od.Series, 2, c.rng)
		assert.Equal(t, "LANTIME", od.Series[0].Label)
		assert.Equal(t, "Ref", od.Series[1].Label)
		assert.Equal(t, c.bucketS, od.Series[0].BucketS, c.rng)
		assert.Equal(t, c.bucketS > 0, od.Series[0].Agg != nil, c.rng)
		assert.Equal(t, float64(64), od.Series[0].IntervalS)
		assert.Equal(t, []string{"LANTIME", "Ref"}, in.Def.Servers)
		assert.Equal(t, graph.TypeOffset, in.Def.Type)
		assert.Equal(t, "Offsets", in.Def.Title)
		assert.Equal(t, c.rng, in.Def.Range)
		assert.Equal(t, "Lab clock", in.Site)
		assert.NotContains(t, strings.Join(in.Def.Servers, ","), "Secret")
	}
}

func TestLoadSiteDefault(t *testing.T) {
	d := newData()
	delete(d.settings, "site_title")
	in := load(t, d, nil, store.Graph{Type: "offset", ServerIDs: []int64{1}}, "1h")
	assert.Equal(t, "TickTrace", in.Site)
}

func cmpRow(t int64, ref int64, delta int64) store.ComparisonRow {
	u := int64(2)
	r := store.ComparisonRow{TNs: t, DeltaNs: &delta, UNs: &u}
	if ref != 0 {
		r.RefServerID = &ref
	}
	return r
}

func TestLoadComparison(t *testing.T) {
	g := store.Graph{Type: "comparison", ServerIDs: []int64{1, 2, 3}}
	now := loadNow.UnixNano()

	// One reference in the rows: it is the base. The current reference
	// (server 2) has no Δ and is skipped; the non-public server is never read.
	d := newData()
	d.cmpRows = map[int64][]store.ComparisonRow{1: {cmpRow(now-64e9, 2, 7)}}
	in := load(t, d, nil, g, "24h")
	assert.Equal(t, []string{"comparisons 1 reference 86400000000000", "comparisons 2 reference 86400000000000"}, d.calls)
	cd := in.Data.(graph.ComparisonData)
	assert.Equal(t, graph.ModeReference, cd.Mode)
	assert.Equal(t, "Ref", cd.BaseLabel)
	require.Len(t, cd.Series, 1)
	assert.Equal(t, "LANTIME", cd.Series[0].Label)
	assert.Empty(t, in.Def.Notes)

	d = newData()
	d.settings["comparison_mode"] = "ensemble"
	in = load(t, d, nil, g, "7d")
	assert.Equal(t, []string{"comparisonagg 1 ensemble 1m 604800000000000", "comparisonagg 2 ensemble 1m 604800000000000"}, d.calls)
	cd = in.Data.(graph.ComparisonData)
	assert.Equal(t, graph.ModeEnsemble, cd.Mode)
	assert.Len(t, cd.Series, 2)
	assert.Equal(t, int64(60), cd.Series[0].BucketS)

	// The rows' reference is not public: never named.
	d = newData()
	d.cmpRows = map[int64][]store.ComparisonRow{1: {cmpRow(now-64e9, 3, 7)}}
	in = load(t, d, nil, g, "1h")
	assert.Equal(t, "", in.Data.(graph.ComparisonData).BaseLabel)
}

func TestLoadComparisonReferenceChange(t *testing.T) {
	g := store.Graph{Type: "comparison", ServerIDs: []int64{1, 2}}
	now := loadNow.UnixNano()

	// Server 1 was compared against server 4 first, then against server 3
	// (not public); server 2 is the reference now but has Δ from before,
	// against server 4.
	d := newData()
	d.cmpRows = map[int64][]store.ComparisonRow{
		1: {cmpRow(now-300e9, 4, 5), cmpRow(now-236e9, 4, 6), cmpRow(now-128e9, 3, 9), cmpRow(now-64e9, 3, 10)},
		2: {cmpRow(now-300e9, 4, 1)},
	}
	in := load(t, d, nil, g, "1h")
	cd := in.Data.(graph.ComparisonData)
	assert.Equal(t, "", cd.BaseLabel, "no single base")
	require.Len(t, cd.Series, 3)
	assert.Equal(t, "LANTIME (vs Mbgos box)", cd.Series[0].Label)
	assert.Len(t, cd.Series[0].Raw, 2)
	assert.Equal(t, "LANTIME (vs a non-public reference)", cd.Series[1].Label)
	assert.Len(t, cd.Series[1].Raw, 2)
	assert.Equal(t, "Ref", cd.Series[2].Label, "the reference now keeps its earlier Δ")
	assert.Equal(t, []string{"LANTIME", "Ref"}, in.Def.Servers)
	require.Len(t, in.Def.Notes, 1)
	assert.Contains(t, in.Def.Notes[0], "reference server changed")
	assert.Contains(t, in.Def.Notes[0], "Mbgos box")
	assert.Contains(t, in.Def.Notes[0], "a non-public reference")
	assert.NotContains(t, in.Def.Notes[0], "Secret")

	// The footer carries the note; the base sentence names no server.
	foot, err := (&graph.Renderer{Site: "s"}).Footer(in.Def, in.Win, in.Data)
	require.NoError(t, err)
	all := strings.Join(foot, "\n")
	assert.Contains(t, all, "reference server changed")
	assert.Contains(t, all, "Δ = θ − θ of the reference server.")

	// Only server 2's earlier rows: their reference (4) is the base, not
	// the current reference.
	d = newData()
	d.cmpRows = map[int64][]store.ComparisonRow{2: {cmpRow(now-300e9, 4, 1)}}
	in = load(t, d, nil, g, "1h")
	assert.Equal(t, "Mbgos box", in.Data.(graph.ComparisonData).BaseLabel)

	// Aggregates split the same way.
	r4, r2 := int64(4), int64(2)
	d = newData()
	d.cmpAgg = map[int64][]store.ComparisonAggRow{1: {
		{AggRow: store.AggRow{BucketNs: now - 3*86400e9}, RefServerID: &r4},
		{AggRow: store.AggRow{BucketNs: now - 86400e9}, RefServerID: &r2},
	}}
	in = load(t, d, nil, g, "7d")
	cd = in.Data.(graph.ComparisonData)
	require.Len(t, cd.Series, 2)
	assert.Equal(t, "LANTIME (vs Mbgos box)", cd.Series[0].Label)
	assert.Equal(t, "LANTIME (vs Ref)", cd.Series[1].Label)
	assert.Len(t, cd.Series[1].Agg, 1)
}

func TestLoadRawOnlyDeviceSeries(t *testing.T) {
	g := store.Graph{Type: "req_rate", ServerIDs: []int64{1, 3}}
	d := newData()
	in := load(t, d, nil, g, "30d")
	assert.Equal(t, []string{"reqrates 1 604800000000000"}, d.calls, "cut to the last 7 days; non-public skipped")
	assert.Equal(t, loadNow.Add(-7*24*time.Hour).UnixNano(), in.Win.FromNs)
	assert.Contains(t, in.Def.Range, "30d")
	assert.Contains(t, in.Def.Range, "last 7 days")
	rd := in.Data.(graph.ReqRateData)
	require.Len(t, rd.Series, 1)
	assert.Equal(t, float64(60), rd.Series[0].IntervalS)
	assert.Equal(t, 12.5, rd.Series[0].Points[0].PerSecond)

	d = newData()
	in = load(t, d, nil, g, "24h")
	assert.Equal(t, "24h", in.Def.Range, "no note when nothing is cut")
}

func TestLoadRefclock(t *testing.T) {
	d := newData()
	d.metrics["1/mbgLtNgNtpRefclockOffset/0"] = []store.SNMPMetricPoint{
		pt(loadNow.UnixNano()-2e9, store.SNMPMetricRow{Int: i64(-1500)}),
		pt(loadNow.UnixNano()-1e9, store.SNMPMetricRow{Text: strp("-0.0015")}),
	}
	in := load(t, d, nil, store.Graph{Type: "refclock_offset", ServerIDs: []int64{1, 2}}, "1h")
	assert.Equal(t, []string{"metric 1 mbgLtNgNtpRefclockOffset 0 3600000000000"}, d.calls, "server 2 has no target")
	rd := in.Data.(graph.RefclockData)
	require.Len(t, rd.Series, 1)
	assert.Equal(t, []graph.MetricPoint{{TNs: loadNow.UnixNano() - 2e9, V: -1500}}, rd.Series[0].Points)
}

func TestLoadRefclockMbgOS(t *testing.T) {
	d := newData()
	ri := int64(1)
	d.snaps[1] = meinberg.Snapshot{Profile: meinberg.ProfileLTNG}
	d.snaps[4] = meinberg.Snapshot{Profile: meinberg.ProfileMbgOS, NTP: meinberg.NTP{RefclockIndex: &ri}}
	d.metrics["1/mbgLtNgNtpRefclockOffset/0"] = []store.SNMPMetricPoint{pt(loadNow.UnixNano()-2e9, store.SNMPMetricRow{Int: i64(-1500)})}
	// MEINBERG-OS stores the integer (MIB UNITS "ns") every poll, unscaled.
	d.metrics["4/mbgOsNtpRefclkOffset/1"] = []store.SNMPMetricPoint{pt(loadNow.UnixNano()-1e9, store.SNMPMetricRow{Int: i64(-3000)})}
	in := load(t, d, nil, store.Graph{Type: "refclock_offset", ServerIDs: []int64{1, 4}}, "1h")
	assert.Equal(t, []string{
		"metric 1 mbgLtNgNtpRefclockOffset 0 3600000000000",
		"metric 4 mbgOsNtpRefclkOffset 1 3600000000000",
	}, d.calls)
	rd := in.Data.(graph.RefclockData)
	require.Len(t, rd.Series, 2)
	assert.Equal(t, []graph.MetricPoint{{TNs: loadNow.UnixNano() - 1e9, V: -3000}}, rd.Series[1].Points)
}

func strp(s string) *string { return &s }

func TestLoadTemperature(t *testing.T) {
	d := newData()
	d.snaps[1] = meinberg.Snapshot{Profile: meinberg.ProfileLTNG}
	d.snaps[4] = meinberg.Snapshot{Profile: meinberg.ProfileMbgOS}
	d.metrics["1/mbgLtNgSysTempCelsius/0"] = []store.SNMPMetricPoint{pt(loadNow.UnixNano()-1e9, store.SNMPMetricRow{Uint: u64(41)})}
	in := load(t, d, nil, store.Graph{Type: "temperature", ServerIDs: []int64{1, 4}}, "24h")
	assert.Equal(t, []string{"metric 1 mbgLtNgSysTempCelsius 0 86400000000000"}, d.calls, "MEINBERG-OS has no temperature object")
	td := in.Data.(graph.TemperatureData)
	require.Len(t, td.Series, 1)
	assert.Equal(t, 41.0, td.Series[0].Points[0].V)
}

func TestLoadSatellites(t *testing.T) {
	d := newData()
	d.snaps[1] = meinberg.Snapshot{Profile: meinberg.ProfileLTNG, Refclocks: []meinberg.Refclock{
		{Index: 1, Family: meinberg.FamilyGNSS, SatsGood: i64(9)},
		{Index: 2, Family: meinberg.FamilyPZF},
	}}
	d.snaps[4] = meinberg.Snapshot{Profile: meinberg.ProfileMbgOS, Refclocks: []meinberg.Refclock{{Index: 3, SatsGood: i64(5), SatsInView: i64(8)}}}
	now := loadNow.UnixNano()
	d.metrics["1/mbgLtNgRefclockStatusA/1"] = []store.SNMPMetricPoint{pt(now-2e9, store.SNMPMetricRow{Uint: u64(9)})}
	d.metrics["1/mbgLtNgRefclockMaxStatusA/1"] = []store.SNMPMetricPoint{pt(now-2e9, store.SNMPMetricRow{Uint: u64(12)})}
	d.metrics["4/mbgOsReceiverGoodSv/3"] = []store.SNMPMetricPoint{pt(now-3e9, store.SNMPMetricRow{Int: i64(-1)}), pt(now-2e9, store.SNMPMetricRow{Int: i64(5)})}
	d.metrics["4/mbgOsReceiverSv/3"] = []store.SNMPMetricPoint{pt(now-2e9, store.SNMPMetricRow{Int: i64(8)})}
	in := load(t, d, nil, store.Graph{Type: "satellites", ServerIDs: []int64{1, 4}}, "1h")
	assert.Equal(t, []string{
		"metric 1 mbgLtNgRefclockStatusA 1 3600000000000", "metric 1 mbgLtNgRefclockMaxStatusA 1 3600000000000",
		"metric 4 mbgOsReceiverGoodSv 3 3600000000000", "metric 4 mbgOsReceiverSv 3 3600000000000",
	}, d.calls, "only GNSS refclocks; the PZF refclock is not a satellite receiver")
	sd := in.Data.(graph.SatellitesData)
	require.Len(t, sd.Series, 2)
	assert.Equal(t, "LANTIME", sd.Series[0].Label)
	assert.Equal(t, 9.0, sd.Series[0].Good[0].V)
	assert.Equal(t, 12.0, sd.Series[0].InView[0].V)
	assert.Equal(t, []graph.MetricPoint{{TNs: now - 2e9, V: 5}}, sd.Series[1].Good, "-1 (no data) is dropped")
	assert.Equal(t, float64(90), sd.Series[1].IntervalS)

	// Several receivers of one device are told apart by their index.
	d.snaps[1] = meinberg.Snapshot{Profile: meinberg.ProfileLTNG, Refclocks: []meinberg.Refclock{
		{Index: 1, Family: meinberg.FamilyGPS}, {Index: 2, Family: meinberg.FamilyGNSS},
	}}
	in = load(t, d, nil, store.Graph{Type: "satellites", ServerIDs: []int64{1}}, "1h")
	sd = in.Data.(graph.SatellitesData)
	require.Len(t, sd.Series, 2)
	assert.Equal(t, "LANTIME refclock 1", sd.Series[0].Label)
	assert.Equal(t, "LANTIME refclock 2", sd.Series[1].Label)
}

// A server without an SNMP temperature (a microSync, or no SNMP block at
// all) contributes its antenna temperature from the device API, while the
// antenna group is public.
func TestLoadTemperatureFromDeviceAPI(t *testing.T) {
	d := newData()
	d.snaps[1] = meinberg.Snapshot{Profile: meinberg.ProfileLTNG}
	d.snaps[4] = meinberg.Snapshot{Profile: meinberg.ProfileMbgOS}
	d.servers = append(d.servers, store.Server{ID: 5, Label: "API only", Public: true, Enabled: true, IntervalS: 64, State: "active"})
	now := loadNow.UnixNano()
	d.metrics["1/mbgLtNgSysTempCelsius/0"] = []store.SNMPMetricPoint{pt(now-1e9, store.SNMPMetricRow{Uint: u64(41)})}
	d.apis = map[int64]store.DeviceAPITarget{4: {ServerID: 4, PollIntervalS: 30, PublicAntenna: true},
		5: {ServerID: 5, PollIntervalS: 60, PublicAntenna: false}}
	d.apiPts = map[string][]store.DeviceAPIPoint{"4/antenna_temp_c/": {{AtNs: now - 1e9, Value: 1.5}},
		"5/antenna_temp_c/": {{AtNs: now - 1e9, Value: 9}}}
	in := load(t, d, nil, store.Graph{Type: "temperature", ServerIDs: []int64{1, 4, 5}}, "24h")
	td := in.Data.(graph.TemperatureData)
	require.Len(t, td.Series, 2, "server 5 keeps its antenna group private")
	assert.Equal(t, "Mbgos box antenna", td.Series[1].Label)
	assert.Equal(t, 1.5, td.Series[1].Points[0].V)
	assert.Equal(t, 30.0, td.Series[1].IntervalS)
	assert.Equal(t, graph.SourceMixed, td.Source)
	assert.NotContains(t, strings.Join(d.calls, "\n"), "api 5", "a private group is not even read")

	in = load(t, d, nil, store.Graph{Type: "temperature", ServerIDs: []int64{4}}, "24h")
	assert.Equal(t, graph.SourceAPI, in.Data.(graph.TemperatureData).Source)
	in = load(t, d, nil, store.Graph{Type: "temperature", ServerIDs: []int64{1}}, "24h")
	assert.Empty(t, in.Data.(graph.TemperatureData).Source)
}

func TestLoadSatellitesFromDeviceAPI(t *testing.T) {
	d := newData()
	d.servers = append(d.servers, store.Server{ID: 5, Label: "API only", Public: true, Enabled: true, IntervalS: 64, State: "active"})
	now := loadNow.UnixNano()
	d.apis = map[int64]store.DeviceAPITarget{5: {ServerID: 5, PollIntervalS: 60, PublicReceiver: true}}
	d.apiPts = map[string][]store.DeviceAPIPoint{"5/sats_used/total": {{AtNs: now - 1e9, Value: 21}},
		"5/sats_in_view/total": {{AtNs: now - 1e9, Value: 32}}}
	in := load(t, d, nil, store.Graph{Type: "satellites", ServerIDs: []int64{5}}, "1h")
	sd := in.Data.(graph.SatellitesData)
	require.Len(t, sd.Series, 1)
	assert.Equal(t, "API only", sd.Series[0].Label)
	assert.Equal(t, 21.0, sd.Series[0].Good[0].V)
	assert.Equal(t, 32.0, sd.Series[0].InView[0].V)
	assert.Equal(t, graph.SourceAPI, sd.Source)
	d.apis[5] = store.DeviceAPITarget{ServerID: 5, PublicReceiver: false}
	in = load(t, d, nil, store.Graph{Type: "satellites", ServerIDs: []int64{5}}, "1h")
	assert.Empty(t, in.Data.(graph.SatellitesData).Series)
}

func TestMetricAllowedHonoursHideFlags(t *testing.T) {
	hidden := store.SNMPTarget{HidePosition: true, HideIdentifiers: true}
	open := store.SNMPTarget{}
	assert.False(t, metricAllowed(hidden, "mbgLtNgRefclockGpsLatitude"))
	assert.False(t, metricAllowed(hidden, "mbgLtNgSerialNumber"))
	assert.True(t, metricAllowed(open, "mbgLtNgRefclockGpsLatitude"))
	assert.True(t, metricAllowed(open, "mbgLtNgSerialNumber"))
	assert.False(t, metricAllowed(open, "1.3.6.1.4.1.5597.99"), "unknown objects are never served")
	for _, k := range []string{"mbgLtNgNtpRefclockOffset", "mbgLtNgSysTempCelsius", "mbgLtNgRefclockStatusA", "mbgLtNgRefclockMaxStatusA", "mbgOsReceiverGoodSv", "mbgOsReceiverSv"} {
		assert.True(t, metricAllowed(hidden, k), k)
	}
}

func TestLoadStability(t *testing.T) {
	st := &fakeStats{}
	d := newData()
	in := load(t, d, st, store.Graph{Type: "stability", ServerIDs: []int64{1}}, "7d")
	to := scheduler.Start(scheduler.Index(loadNow.UnixNano()))
	from := to - int64(7*24*time.Hour)
	assert.Equal(t, []string{fmt.Sprintf("1 offset tdev %d %d", from, to)}, st.calls)
	sd := in.Data.(graph.StabilityData)
	assert.Equal(t, stats.TDEV, sd.Stat)
	assert.Equal(t, stats.CILevel, sd.CILevel)
	require.Len(t, sd.Series, 1)
	assert.Equal(t, "LANTIME", sd.Series[0].Label)
	assert.Equal(t, 100, sd.Series[0].N)
	assert.Equal(t, graph.Window{FromNs: from, ToNs: to}, in.Win)

	// Busy statistics propagate (503 at the handler).
	st = &fakeStats{err: statsapi.ErrBusy}
	_, err := NewLoader(d, st).Load(context.Background(), store.Graph{Type: "stability", ServerIDs: []int64{1}}, "1h", loadNow)
	assert.ErrorIs(t, err, statsapi.ErrBusy)

	// A non-public server is not computed.
	st = &fakeStats{}
	in = load(t, d, st, store.Graph{Type: "stability", ServerIDs: []int64{3}}, "1h")
	assert.Empty(t, st.calls)
	assert.Empty(t, in.Data.(graph.StabilityData).Series)
}

func TestLoadRendersEveryType(t *testing.T) {
	// Every type's data is accepted by the renderer.
	for _, ty := range store.GraphTypes {
		d := newData()
		d.snaps[1] = meinberg.Snapshot{Profile: meinberg.ProfileLTNG}
		in := load(t, d, nil, store.Graph{Type: ty, ServerIDs: []int64{1}, Title: ty}, "24h")
		in.Def.Width, in.Def.Height = 400, 240
		_, err := Render(in, loadNow)
		assert.NoError(t, err, ty)
	}
}

func TestLoadStabilityCaveats(t *testing.T) {
	d := newData()
	in := load(t, d, &fakeStats{}, store.Graph{Type: "stability", ServerIDs: []int64{1}}, "7d")
	assert.Empty(t, in.Def.Notes)
	in = load(t, d, &fakeStats{inferred: true, capped: true}, store.Graph{Type: "stability", ServerIDs: []int64{1}}, "1y")
	assert.Equal(t, []string{"LANTIME: interval inferred from the data; raw capped: window too long for raw values."}, in.Def.Notes)
	foot, err := (&graph.Renderer{}).Footer(in.Def, in.Win, in.Data)
	require.NoError(t, err)
	assert.Contains(t, strings.Join(foot, "\n"), "interval inferred from the data")
}

func TestLoadUntestedProfileNote(t *testing.T) {
	d := newData()
	d.snaps[1] = meinberg.Snapshot{Profile: meinberg.ProfileLTNG}
	d.snaps[4] = meinberg.Snapshot{Profile: meinberg.ProfileMbgOS, Untested: true, Refclocks: []meinberg.Refclock{{Index: 3, SatsGood: i64(5)}}}
	in := load(t, d, nil, store.Graph{Type: "satellites", ServerIDs: []int64{1, 4}}, "1h")
	assert.Equal(t, []string{"Mbgos box: this device profile (mbgos) has not been verified against hardware."}, in.Def.Notes)
	in = load(t, d, nil, store.Graph{Type: "req_rate", ServerIDs: []int64{1, 4}}, "1h")
	assert.Len(t, in.Def.Notes, 1)
	// Only LTNG devices: no note.
	in = load(t, d, nil, store.Graph{Type: "req_rate", ServerIDs: []int64{1}}, "1h")
	assert.Empty(t, in.Def.Notes)
	// A device that contributes no series (no temperature on MEINBERG-OS) gets no note.
	in = load(t, d, nil, store.Graph{Type: "temperature", ServerIDs: []int64{4}}, "1h")
	assert.Empty(t, in.Def.Notes)
	// A verified MEINBERG-OS snapshot (no Untested flag) gets no note.
	d.snaps[4] = meinberg.Snapshot{Profile: meinberg.ProfileMbgOS, Refclocks: []meinberg.Refclock{{Index: 3, SatsGood: i64(5)}}}
	in = load(t, d, nil, store.Graph{Type: "satellites", ServerIDs: []int64{1, 4}}, "1h")
	assert.Empty(t, in.Def.Notes)
}

// A server's NTP address is private: nothing a graph prints (title, legend,
// footer, notes) may come from its host or port.
func TestLoadNeverCarriesTheServerAddress(t *testing.T) {
	for _, ty := range store.GraphTypes {
		d := newData()
		for i := range d.servers {
			d.servers[i].Host, d.servers[i].Port = fmt.Sprintf("addr-canary-%d.ntp.invalid", i), 54321
		}
		d.snaps[1] = meinberg.Snapshot{Profile: meinberg.ProfileLTNG}
		d.snaps[4] = meinberg.Snapshot{Profile: meinberg.ProfileMbgOS, Untested: true}
		in := load(t, d, &fakeStats{inferred: true}, store.Graph{Type: ty, ServerIDs: []int64{1, 2, 4}, Title: ty}, "24h")
		foot, err := (&graph.Renderer{}).Footer(in.Def, in.Win, in.Data)
		require.NoError(t, err, ty)
		all := fmt.Sprintf("%+v\n%s", in, strings.Join(foot, "\n"))
		assert.NotContains(t, all, "addr-canary", ty)
		assert.NotContains(t, all, "54321", ty)
	}
}
