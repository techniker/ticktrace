package api

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/deviceapi"
	"sixtopia.net/ticktrace/internal/store"
)

func (f *fakeStore) DeviceAPIMetricBuckets(_ context.Context, _ int64, key string, from, to, bucket int64) ([]store.DeviceAPIPoint, error) {
	var out []store.DeviceAPIPoint
	for _, p := range f.apiPoints {
		if p.Idx == "l1" {
			out = append(out, p)
		}
	}
	return out, nil
}
func (f *fakeStore) GNSSFirstObs(context.Context, int64) (int64, bool, error) {
	if len(f.gnssObs) == 0 {
		return 0, false, nil
	}
	return f.gnssObs[0].TNs, true, nil
}
func (f *fakeStore) GetGNSSEnvState(context.Context, int64) (store.GNSSEnvState, error) {
	return f.gnssState, nil
}
func (f *fakeStore) GNSSBaseline(context.Context, int64) ([]store.GNSSBaselineCell, error) {
	return nil, nil
}
func (f *fakeStore) GNSSObsRange(context.Context, int64, int64, int64, int, string) ([]store.GNSSObs, error) {
	return f.gnssObs, nil
}
func (f *fakeStore) GNSSEvents(context.Context, int64, int64, int) ([]store.GNSSEvent, error) {
	return f.gnssEvents, nil
}
func (f *fakeStore) ActiveGNSSEvent(context.Context, int64) (store.GNSSEvent, bool, error) {
	for _, e := range f.gnssEvents {
		if e.EndNs == nil {
			return e, true, nil
		}
	}
	return store.GNSSEvent{}, false, nil
}
func (f *fakeStore) GNSSEnvMap(context.Context, int64, int) (int64, []byte, bool, error) {
	if f.gnssMap == nil {
		return 0, nil, false, nil
	}
	return 1, f.gnssMap, true, nil
}

func withGNSS(t *testing.T, groups deviceapi.Groups) *fakeStore {
	fs := withDeviceAPI(t, fixture(), groups)
	fs.gnssState = store.GNSSEnvState{ServerID: 1, BaselineNs: 1, BaselineDays: 14}
	fs.gnssEvents = []store.GNSSEvent{{ID: 2, ServerID: 1, StartNs: 900_000_000, LastNs: 990_000_000, WorstDB: -8,
		Groups: []string{"L1", "G1", "B1"}, Seen: []string{"L1", "G1", "B1"}, Kind: "wideband", NObs: 3}}
	fs.gnssMap = []byte(`{"computed_ns":"1","cells":[{"el_bin":3,"az_bin":4,"deficit_db":9.5,"n":50,"lock_ratio":0.5,"pr_res_rms":null,"class":"obstruction","systems":["GPS"]}],"worst_cells":[],"worst_sats":[],"coverage":{"observations":10,"poll_share":1,"history_share":0,"gaps":0,"largest_gap_s":0,"gap_s":0,"first_ns":1,"last_ns":2},"repeatability":null}`)
	fs.apiPoints = append(fs.apiPoints, store.DeviceAPIPoint{AtNs: 990_000_000, Idx: "l1", Value: -8})
	return fs
}

func TestGNSSEnvEndpoint(t *testing.T) {
	fs := withGNSS(t, allGroups)
	h := newHandler(fs, "host", "", fixedNow)
	rec := get(t, h, "/api/v1/servers/1/gnss-env?window=7d")
	require.Equal(t, 200, rec.Code, rec.Body.String())
	body := rec.Body.String()
	for _, s := range []string{"10.222.55.50", "apiuser", "serial", "latitude", "longitude"} {
		assert.NotContains(t, body, s)
	}
	var out struct {
		Window   string `json:"window"`
		Learning struct {
			Ready bool `json:"ready"`
		} `json:"learning"`
		Active *struct {
			Summary string `json:"summary"`
			Title   string `json:"title"`
		} `json:"active_event"`
		Events   []json.RawMessage                 `json:"events"`
		Hints    []struct{ Key, Status string }    `json:"hints"`
		Sky      struct{ Cells []json.RawMessage } `json:"sky"`
		Timeline struct {
			BucketS int                    `json:"bucket_s"`
			Series  []struct{ Idx string } `json:"series"`
		} `json:"timeline"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.Equal(t, "7d", out.Window)
	assert.True(t, out.Learning.Ready)
	require.NotNil(t, out.Active)
	assert.Equal(t, "C/N0 fell 8 dB on all signals for 3 observations", out.Active.Summary)
	assert.Equal(t, "Wideband interference suspected", out.Active.Title)
	assert.Len(t, out.Events, 1)
	require.Len(t, out.Hints, 4)
	assert.Equal(t, "cn0_spread", out.Hints[0].Key)
	assert.Len(t, out.Sky.Cells, 1)
	assert.Equal(t, 600, out.Timeline.BucketS)
	require.Len(t, out.Timeline.Series, 1)
	assert.Equal(t, "l1", out.Timeline.Series[0].Idx)

	assert.Equal(t, 400, get(t, h, "/api/v1/servers/1/gnss-env?window=30d").Code)
	assert.Equal(t, 200, get(t, h, "/api/v1/servers/1/gnss-env").Code, "default window")

	// The device API snapshot carries the alert for the card.
	snap := get(t, h, "/api/v1/servers/1/device-api").Body.String()
	assert.Contains(t, snap, `"signal_alert":{"text":"C/N0 −8 dB · all signals"`)
	rec = get(t, h, "/api/v1/servers/1/device-api/metrics?key=gnss_interference_db&from=1970-01-01T00:00:00Z&to=1970-01-01T00:10:00Z")
	assert.Equal(t, 200, rec.Code)
}

func TestGNSSEnvPrivateAnswersLikeUnknown(t *testing.T) {
	g := allGroups
	g.SignalEnv = false
	fs := withGNSS(t, g)
	h := newHandler(fs, "host", "", fixedNow)
	priv := get(t, h, "/api/v1/servers/1/gnss-env")
	unknown := get(t, newHandler(fixture(), "host", "", fixedNow), "/api/v1/servers/1/gnss-env")
	assert.Equal(t, 404, priv.Code)
	assert.Equal(t, unknown.Code, priv.Code)
	assert.Equal(t, unknown.Body.String(), priv.Body.String())
	metric := get(t, h, "/api/v1/servers/1/device-api/metrics?key=gnss_interference_db")
	unknownKey := get(t, h, "/api/v1/servers/1/device-api/metrics?key=nope")
	assert.Equal(t, 404, metric.Code)
	assert.Equal(t, unknownKey.Body.String(), metric.Body.String())
	assert.NotContains(t, get(t, h, "/api/v1/servers/1/device-api").Body.String(), "signal_alert")
	// Position series are never served.
	assert.Equal(t, 404, get(t, newHandler(withGNSS(t, allGroups), "host", "", fixedNow), "/api/v1/servers/1/device-api/metrics?key=pos_lat_deg").Code)
}
