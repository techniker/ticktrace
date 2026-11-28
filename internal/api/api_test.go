package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/hostclock"
	"sixtopia.net/ticktrace/internal/snmp/meinberg"
	"sixtopia.net/ticktrace/internal/store"
)

type fakeStore struct {
	servers   []store.Server
	rows      []store.SampleRow
	pingErr   error
	hc        hostclock.Reading
	hcOK      bool
	hcErr     error
	gotServer int64
	gotFrom   int64
	gotTo     int64

	settings map[string]string
	cmp      []store.ComparisonRow
	agg      []store.AggRow
	cmpAgg   []store.ComparisonAggRow
	gotMode  string

	targets    []store.SNMPTarget
	snapAt     int64
	snapProf   string
	snapRaw    []byte
	snapOK     bool
	rates      []meinberg.Rate
	metrics    []metricPoint
	gotMetaKey string
	gotMetaIdx string

	links     []store.Link
	texts     []store.Text
	curStatus map[int64]store.StatusEvent
	statusEvs []store.StatusEvent
	currents  map[int64]store.StatusCurrent
	prior     *store.StatusEvent

	apis      []store.DeviceAPITarget
	apiAt     int64
	apiRaw    []byte
	apiPoints []store.DeviceAPIPoint
	gotAPIKey string
	gotAPIIdx string
	gotAPIAll bool

	gnssEvents []store.GNSSEvent
	gnssState  store.GNSSEnvState
	gnssMap    []byte
	gnssObs    []store.GNSSObs
}

type metricPoint = struct {
	AtNs int64
	store.SNMPMetricRow
}

func (f *fakeStore) GetSNMPTarget(_ context.Context, id int64) (store.SNMPTarget, bool, error) {
	for _, t := range f.targets {
		if t.ServerID == id {
			return t, true, nil
		}
	}
	return store.SNMPTarget{}, false, nil
}
func (f *fakeStore) ListSNMPTargets(context.Context) ([]store.SNMPTarget, error) {
	return f.targets, nil
}
func (f *fakeStore) LatestSNMPSnapshot(context.Context, int64) (int64, string, []byte, bool, error) {
	return f.snapAt, f.snapProf, f.snapRaw, f.snapOK, nil
}
func (f *fakeStore) ReqRates(_ context.Context, id, from, to int64) ([]meinberg.Rate, error) {
	f.gotServer, f.gotFrom, f.gotTo = id, from, to
	return f.rates, nil
}
func (f *fakeStore) SNMPMetricSeries(_ context.Context, id int64, key, idx string, from, to int64) ([]metricPoint, error) {
	f.gotServer, f.gotMetaKey, f.gotMetaIdx, f.gotFrom, f.gotTo = id, key, idx, from, to
	return f.metrics, nil
}

func (f *fakeStore) ListServers(context.Context) ([]store.Server, error) { return f.servers, nil }
func (f *fakeStore) Samples(_ context.Context, id, from, to int64) ([]store.SampleRow, error) {
	f.gotServer, f.gotFrom, f.gotTo = id, from, to
	return f.rows, nil
}
func (f *fakeStore) Ping(context.Context) error { return f.pingErr }
func (f *fakeStore) LatestTimestampSources(context.Context) (string, string, error) {
	return "hw", "kernel", nil
}
func (f *fakeStore) LatestHostClock(context.Context) (hostclock.Reading, bool, error) {
	return f.hc, f.hcOK, f.hcErr
}

func get(t *testing.T, h http.Handler, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

func fixture() *fakeStore {
	return &fakeStore{settings: map[string]string{}, servers: []store.Server{
		{ID: 1, Host: "a.example", Port: 123, Label: "A", Public: true, IsReference: true, IntervalS: 128, BackoffMult: 3, State: "active"},
		{ID: 2, Host: "b.example", Port: 123, Label: "B", Public: false, IntervalS: 64, BackoffMult: 1, State: "active"},
	}}
}

func TestServersOnlyPublic(t *testing.T) {
	rec := get(t, New(fixture(), "host", "eth0"), "/api/v1/servers")
	require.Equal(t, 200, rec.Code)
	var out []map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.Len(t, out, 1)
	assert.Equal(t, "A", out[0]["label"])
	assert.EqualValues(t, 64*2*3, out[0]["interval_s"])
	assert.Equal(t, true, out[0]["is_reference"])
	assert.NotContains(t, out[0], "host")
	assert.NotContains(t, out[0], "port")
}

func TestServersEmptyIsArray(t *testing.T) {
	rec := get(t, New(&fakeStore{}, "host", ""), "/api/v1/servers")
	assert.JSONEq(t, `[]`, rec.Body.String())
}

func TestSamplesNonPublic404(t *testing.T) {
	h := New(fixture(), "host", "")
	assert.Equal(t, 404, get(t, h, "/api/v1/servers/2/samples").Code)
	assert.Equal(t, 404, get(t, h, "/api/v1/servers/99/samples").Code)
	assert.Equal(t, 404, get(t, h, "/api/v1/servers/abc/samples").Code)
}

func TestSamplesRangeValidation(t *testing.T) {
	h := New(fixture(), "host", "")
	from := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	q := func(f, to time.Time) string {
		v := url.Values{"from": {f.Format(time.RFC3339Nano)}, "to": {to.Format(time.RFC3339Nano)}}
		return "/api/v1/servers/1/samples?" + v.Encode()
	}
	assert.Equal(t, 400, get(t, h, q(from, from.Add(7*24*time.Hour+time.Nanosecond))).Code)
	assert.Equal(t, 200, get(t, h, q(from, from.Add(7*24*time.Hour))).Code)
	assert.Equal(t, 400, get(t, h, q(from, from)).Code)
	assert.Equal(t, 400, get(t, h, q(from.Add(time.Hour), from)).Code)
	assert.Equal(t, 400, get(t, h, "/api/v1/servers/1/samples?from=garbage").Code)
	assert.Equal(t, 400, get(t, h, "/api/v1/servers/1/samples?to=garbage").Code)
}

func TestSamplesRangeTooLarge400(t *testing.T) {
	h := New(fixture(), "host", "")
	rec := get(t, h, "/api/v1/servers/1/samples?from=2026-01-01T00:00:00Z&to=2026-01-09T00:00:00Z")
	assert.Equal(t, 400, rec.Code)
}

func TestSamplesDefaultLastHour(t *testing.T) {
	fs := fixture()
	h := New(fs, "host", "")
	before := time.Now().UnixNano()
	rec := get(t, h, "/api/v1/servers/1/samples")
	after := time.Now().UnixNano()
	require.Equal(t, 200, rec.Code)
	assert.Equal(t, int64(1), fs.gotServer)
	assert.GreaterOrEqual(t, fs.gotTo, before)
	assert.LessOrEqual(t, fs.gotTo, after)
	assert.Equal(t, int64(time.Hour), fs.gotTo-fs.gotFrom)
	assert.JSONEq(t, `[]`, rec.Body.String(), "empty result must be [] not null")
}

func TestSamplesExplicitRangePassedExactly(t *testing.T) {
	fs := fixture()
	h := New(fs, "host", "")
	get(t, h, "/api/v1/servers/1/samples?from=2026-01-01T00:00:00.000000001Z&to=2026-01-01T00:01:00.123456789Z")
	assert.Equal(t, time.Date(2026, 1, 1, 0, 0, 0, 1, time.UTC).UnixNano(), fs.gotFrom)
	assert.Equal(t, time.Date(2026, 1, 1, 0, 1, 0, 123456789, time.UTC).UnixNano(), fs.gotTo)
}

func TestSamplesTNsIsStringDurationsNumbers(t *testing.T) {
	fs := fixture()
	const tns = int64(1800000000123456789) // not exactly representable as float64
	fs.rows = []store.SampleRow{{TNs: tns, OffsetNs: -1234, DelayNs: 5000, UncertaintyNs: 77,
		RootDelayNs: 10, RootDispNs: 20, Stratum: 2, LI: 0, RefID: "GPS", Unsync: false, TxSrc: "hw", RxSrc: "kernel"}}
	rec := get(t, New(fs, "host", ""), "/api/v1/servers/1/samples")
	require.Equal(t, 200, rec.Code)
	var out []map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.Len(t, out, 1)
	assert.Equal(t, "1800000000123456789", out[0]["t_ns"])
	assert.IsType(t, float64(0), out[0]["offset_ns"])
	assert.EqualValues(t, -1234, out[0]["offset_ns"])
	assert.EqualValues(t, 5000, out[0]["delay_ns"])
	assert.EqualValues(t, 77, out[0]["uncertainty_ns"])
	assert.EqualValues(t, 10, out[0]["root_delay_ns"])
	assert.EqualValues(t, 20, out[0]["root_disp_ns"])
	assert.EqualValues(t, 2, out[0]["stratum"])
	assert.Equal(t, "GPS", out[0]["refid"])
	assert.Equal(t, "hw", out[0]["tx_src"])
	assert.Equal(t, "kernel", out[0]["rx_src"])
	assert.Equal(t, false, out[0]["unsync"])
}

// refid_meaning is the documented meaning of a stratum-1 reference
// identifier (internal/refid), and empty for unknown codes and for other
// strata, where the refid is an address or a hash.
func TestSamplesRefIDMeaning(t *testing.T) {
	fs := fixture()
	fs.rows = []store.SampleRow{
		{TNs: 1, Stratum: 1, RefID: "GPS"},
		{TNs: 2, Stratum: 1, RefID: "XYZ1"},
		{TNs: 3, Stratum: 2, RefID: "GPS"},
		{TNs: 4, Stratum: 1, RefID: "DCFa"},
	}
	rec := get(t, New(fs, "host", ""), "/api/v1/servers/1/samples")
	require.Equal(t, 200, rec.Code)
	var out []map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.Len(t, out, 4)
	assert.Equal(t, "Global Position System", out[0]["refid_meaning"])
	assert.Equal(t, "", out[1]["refid_meaning"])
	assert.Equal(t, "", out[2]["refid_meaning"])
	assert.Equal(t, "DCF77 with amplitude modulation", out[3]["refid_meaning"])
}

func TestHealthz(t *testing.T) {
	rec := get(t, New(fixture(), "host", ""), "/healthz")
	assert.Equal(t, 200, rec.Code)
	assert.JSONEq(t, `{"status":"ok","monitor":"enabled"}`, rec.Body.String())
}

func TestHealthzAndConfigReportMonitorDisabled(t *testing.T) {
	h := New(fixture(), "host", "", WithMonitorDisabled())
	rec := get(t, h, "/healthz")
	assert.Equal(t, 200, rec.Code)
	assert.JSONEq(t, `{"status":"ok","monitor":"disabled"}`, rec.Body.String())
	rec = get(t, h, "/api/v1/config")
	assert.JSONEq(t, `{"comparison_mode":"reference","monitor":"disabled"}`, rec.Body.String())
}

func TestHealthzDBDown503(t *testing.T) {
	fs := fixture()
	fs.pingErr = errors.New("down")
	assert.Equal(t, 503, get(t, New(fs, "host", ""), "/healthz").Code)
}

func TestHealthMeasurement(t *testing.T) {
	fs := fixture()
	fs.hcOK = true
	fs.hc = hostclock.Reading{Synced: true, MaxErrorUs: 500, EstErrorUs: 12, OffsetNs: -42, FreqPPB: 1.5}
	rec := get(t, New(fs, "isolated", "eth0"), "/api/v1/health/measurement")
	require.Equal(t, 200, rec.Code)
	var out map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.Equal(t, "isolated", out["network_mode"])
	assert.Equal(t, "eth0", out["interface"])
	assert.Equal(t, map[string]any{"tx": "hw", "rx": "kernel"}, out["timestamping"])
	assert.Equal(t, map[string]any{"available": true, "synced": true, "maxerror_us": 500.0,
		"esterror_us": 12.0, "offset_ns": -42.0, "freq_ppb": 1.5}, out["host_clock"])
}

func TestHealthMeasurementHostClockUnavailable(t *testing.T) {
	for _, fs := range []*fakeStore{fixture(), func() *fakeStore { f := fixture(); f.hcErr = errors.New("x"); return f }()} {
		rec := get(t, New(fs, "host", ""), "/api/v1/health/measurement")
		require.Equal(t, 200, rec.Code)
		var out map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		assert.Equal(t, map[string]any{"available": false}, out["host_clock"])
	}
}

func TestSamplesUnixNanoBounds(t *testing.T) {
	h := New(fixture(), "host", "")
	assert.Equal(t, 400, get(t, h, "/api/v1/servers/1/samples?from=2262-12-30T23:00:00Z&to=2262-12-31T00:00:00Z").Code)
	maxT := "2262-04-11T23:47:16.854775807Z"
	assert.Equal(t, 200, get(t, h, "/api/v1/servers/1/samples?from=2262-04-11T22:47:16.854775807Z&to="+maxT).Code)
	assert.Equal(t, 400, get(t, h, "/api/v1/servers/1/samples?from=1969-12-31T00:00:00Z&to=1970-01-01T00:00:00Z").Code)
}

func TestServersReportEffectiveInterval(t *testing.T) {
	st := &fakeStore{servers: []store.Server{
		// The reference follows the other probed servers' epochs, thinned
		// only by its own RATE backoff: 64 s x 2, its IntervalS ignored.
		{ID: 1, Host: "r.example", Port: 123, Label: "R", Public: true, Enabled: true, IsReference: true, IntervalS: 256, BackoffMult: 2, State: "active"},
		// IntervalS x BackoffMult, capped at 128 epochs.
		{ID: 2, Host: "b.example", Port: 123, Label: "B", Public: true, Enabled: true, IntervalS: 1024, BackoffMult: 128, State: "active"},
		{ID: 3, Host: "c.example", Port: 123, Label: "C", Public: true, Enabled: true, IntervalS: 128, BackoffMult: 4, State: "active"},
	}}
	rec := get(t, New(st, "host", ""), "/api/v1/servers")
	require.Equal(t, 200, rec.Code)
	var out []map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.Len(t, out, 3)
	assert.EqualValues(t, 128, out[0]["interval_s"])
	assert.EqualValues(t, 8192, out[1]["interval_s"])
	assert.EqualValues(t, 512, out[2]["interval_s"])
}

func TestServersReferenceAloneUsesOwnInterval(t *testing.T) {
	st := &fakeStore{servers: []store.Server{
		{ID: 1, Host: "r.example", Port: 123, Label: "R", Public: true, Enabled: true, IsReference: true, IntervalS: 256, BackoffMult: 2, State: "active"},
		// Disabled and refused servers are not probed, so the reference
		// does not follow them.
		{ID: 2, Host: "b.example", Port: 123, Label: "B", Public: true, Enabled: false, IntervalS: 64, BackoffMult: 1, State: "active"},
		{ID: 3, Host: "c.example", Port: 123, Label: "C", Public: true, Enabled: true, IntervalS: 64, BackoffMult: 1, State: "refused"},
	}}
	rec := get(t, New(st, "host", ""), "/api/v1/servers")
	var out []map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.EqualValues(t, 64*4*2, out[0]["interval_s"])
}
