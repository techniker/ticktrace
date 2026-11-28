package api

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/deviceapi"
	"sixtopia.net/ticktrace/internal/store"
)

func (f *fakeStore) GetDeviceAPITarget(_ context.Context, id int64) (store.DeviceAPITarget, bool, error) {
	for _, t := range f.apis {
		if t.ServerID == id {
			return t, true, nil
		}
	}
	return store.DeviceAPITarget{}, false, nil
}
func (f *fakeStore) ListDeviceAPITargets(context.Context) ([]store.DeviceAPITarget, error) {
	return f.apis, nil
}
func (f *fakeStore) LatestDeviceAPISnapshot(_ context.Context, id int64) (int64, []byte, bool, error) {
	if f.apiRaw == nil {
		return 0, nil, false, nil
	}
	return f.apiAt, f.apiRaw, true, nil
}
func (f *fakeStore) DeviceAPIMetricSeries(_ context.Context, id int64, key, idx string, all bool, from, to int64) ([]store.DeviceAPIPoint, error) {
	f.gotAPIKey, f.gotAPIIdx, f.gotAPIAll = key, idx, all
	var out []store.DeviceAPIPoint
	for _, p := range f.apiPoints {
		if all || p.Idx == idx {
			out = append(out, p)
		}
	}
	return out, nil
}

// apiFixtureRaw reads the redacted microSync captures of internal/deviceapi.
func apiFixtureRaw(t *testing.T) deviceapi.Raw {
	t.Helper()
	read := func(name string) json.RawMessage {
		b, err := os.ReadFile(filepath.Join("..", "deviceapi", "testdata", name))
		require.NoError(t, err)
		var env struct {
			Data json.RawMessage `json:"data"`
		}
		require.NoError(t, json.Unmarshal(b, &env))
		if env.Data != nil {
			return env.Data
		}
		return b
	}
	return deviceapi.Raw{Modules: read("state_modules.json"), References: read("state_references.json"),
		System: read("state_system.json"), SatPositions: read("satellite_positions.json")}
}

// withDeviceAPI adds an API source with the decoded fixture to server 1.
func withDeviceAPI(t *testing.T, fs *fakeStore, groups deviceapi.Groups) *fakeStore {
	t.Helper()
	fs.apis = []store.DeviceAPITarget{{ServerID: 1, Enabled: true, BaseURL: "https://10.222.55.50:54321", Username: "apiuser",
		PasswordEnc: []byte(secretAuth), PollIntervalS: 30, PublicReceiver: groups.Receiver, PublicAntenna: groups.Antenna,
		PublicSystem: groups.System, PublicSkyplot: groups.Skyplot, PublicSignalEnv: groups.SignalEnv}}
	snap, _ := deviceapi.Decode(apiFixtureRaw(t), "clk1")
	raw, err := json.Marshal(snap)
	require.NoError(t, err)
	fs.apiAt, fs.apiRaw = 1_000_000_000, raw
	fs.apiPoints = []store.DeviceAPIPoint{{AtNs: 1_000_000_000, Idx: "", Value: 1.5}, {AtNs: 1_000_000_000, Idx: "gps", Value: 6},
		{AtNs: 1_000_000_000, Idx: "galileo", Value: 7}}
	return fs
}

var allGroups = deviceapi.Groups{Receiver: true, Antenna: true, System: true, Skyplot: true, SignalEnv: true}

func TestDeviceAPIEndpointDefaultsHideIdentifiersAndPosition(t *testing.T) {
	fs := withDeviceAPI(t, fixture(), allGroups) // no SNMP block: position and identifiers hidden
	rec := get(t, newHandler(fs, "host", "", fixedNow), "/api/v1/servers/1/device-api")
	require.Equal(t, 200, rec.Code, rec.Body.String())
	body := rec.Body.String()
	var out struct {
		TNs           string             `json:"t_ns"`
		AgeS          float64            `json:"age_s"`
		PollIntervalS int                `json:"poll_interval_s"`
		Stale         bool               `json:"stale"`
		Snapshot      deviceapi.Snapshot `json:"snapshot"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.Equal(t, "1000000000", out.TNs)
	assert.EqualValues(t, 90, out.AgeS)
	assert.Equal(t, 30, out.PollIntervalS)
	assert.False(t, out.Stale, "90 s is exactly three intervals")
	require.NotNil(t, out.Snapshot.Receiver)
	require.NotNil(t, out.Snapshot.Antenna)
	require.NotNil(t, out.Snapshot.System)
	require.NotNil(t, out.Snapshot.Skyplot)
	assert.Nil(t, out.Snapshot.Position)
	assert.Nil(t, out.Snapshot.Identifiers)
	for _, s := range []string{"SERIAL", "1.36", "latitude", "50 deg", "10.222.55.50", "apiuser", secretAuth} {
		assert.NotContains(t, body, s)
	}
}

func TestDeviceAPIEndpointFollowsSNMPFlags(t *testing.T) {
	fs := withDeviceAPI(t, snmpFixtureIDs(t, false, false), allGroups)
	body := get(t, newHandler(fs, "host", "", fixedNow), "/api/v1/servers/1/device-api").Body.String()
	assert.Contains(t, body, `"latitude_deg":50`)
	assert.Contains(t, body, "ANTSERIAL000")
	assert.Contains(t, body, `"receiver_firmware":"1.36"`)
	fs = withDeviceAPI(t, snmpFixtureIDs(t, true, false), allGroups)
	body = get(t, newHandler(fs, "host", "", fixedNow), "/api/v1/servers/1/device-api").Body.String()
	assert.NotContains(t, body, "latitude")
	assert.Contains(t, body, "ANTSERIAL000")
	fs = withDeviceAPI(t, snmpFixtureIDs(t, false, true), allGroups)
	body = get(t, newHandler(fs, "host", "", fixedNow), "/api/v1/servers/1/device-api").Body.String()
	assert.Contains(t, body, "latitude")
	assert.NotContains(t, body, "SERIAL")
	assert.NotContains(t, body, "1.36")
}

// A private group is left out of the response itself, not merely hidden
// by the page.
func TestDeviceAPIPrivateGroupsAreOmitted(t *testing.T) {
	fs := withDeviceAPI(t, snmpFixtureIDs(t, false, false), deviceapi.Groups{})
	rec := get(t, newHandler(fs, "host", "", fixedNow), "/api/v1/servers/1/device-api")
	require.Equal(t, 200, rec.Code)
	body := rec.Body.String()
	for _, s := range []string{`"receiver"`, `"antenna"`, `"system"`, `"skyplot"`, "NORMAL OPERATION", "OCXO", "Power OK",
		"cn0_dbhz", "GNS183", "microSync"} {
		assert.NotContains(t, body, s)
	}
	assert.Contains(t, body, `"position"`, "position follows its own flag")
	for _, key := range []string{"antenna_temp_c", "sats_used", "cn0_mean"} {
		assert.Equal(t, 404, get(t, newHandler(fs, "host", "", fixedNow), "/api/v1/servers/1/device-api/metrics?key="+key).Code, key)
	}
}

func TestDeviceAPIMetricsAllowlist(t *testing.T) {
	fs := withDeviceAPI(t, fixture(), allGroups)
	h := newHandler(fs, "host", "", fixedNow)
	rec := get(t, h, "/api/v1/servers/1/device-api/metrics?key=sats_used&from=1970-01-01T00:00:00Z&to=1970-01-01T00:10:00Z")
	require.Equal(t, 200, rec.Code, rec.Body.String())
	var out struct {
		Key    string `json:"key"`
		Series []struct {
			Idx    string `json:"idx"`
			Points []struct {
				TNs string  `json:"t_ns"`
				V   float64 `json:"v"`
			} `json:"points"`
		} `json:"series"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.True(t, fs.gotAPIAll)
	require.Len(t, out.Series, 3)
	rec = get(t, h, "/api/v1/servers/1/device-api/metrics?key=sats_used&idx=gps&from=1970-01-01T00:00:00Z&to=1970-01-01T00:10:00Z")
	require.Equal(t, 200, rec.Code)
	assert.False(t, fs.gotAPIAll)
	assert.Equal(t, "gps", fs.gotAPIIdx)
	for _, key := range []string{"cpu_pct", "ram_pct", "antenna_voltage_v", "osc_dac_fine", "sky_locked", "nope", "mbgOsReceiverSv"} {
		assert.Equal(t, 404, get(t, h, "/api/v1/servers/1/device-api/metrics?key="+key).Code, key)
	}
	assert.Equal(t, 400, get(t, h, "/api/v1/servers/1/device-api/metrics").Code)
}

func TestDeviceAPIEndpointNotFoundAndStale(t *testing.T) {
	h := newHandler(fixture(), "host", "", fixedNow)
	assert.Equal(t, 404, get(t, h, "/api/v1/servers/1/device-api").Code, "no source")
	fs := withDeviceAPI(t, fixture(), allGroups)
	fs.apiRaw = nil
	assert.Equal(t, 404, get(t, newHandler(fs, "host", "", fixedNow), "/api/v1/servers/1/device-api").Code, "no snapshot yet")
	fs = withDeviceAPI(t, fixture(), allGroups)
	fs.apis[0].PollIntervalS = 20
	body := get(t, newHandler(fs, "host", "", fixedNow), "/api/v1/servers/1/device-api").Body.String()
	assert.Contains(t, body, `"stale":true`)
	fs = withDeviceAPI(t, fixture(), allGroups)
	fs.servers[0].Public = false
	assert.Equal(t, 404, get(t, newHandler(fs, "host", "", fixedNow), "/api/v1/servers/1/device-api").Code, "private server")

	list := get(t, newHandler(withDeviceAPI(t, fixture(), allGroups), "host", "", fixedNow), "/api/v1/servers").Body.String()
	assert.Contains(t, list, `"device_api":true`)
}
