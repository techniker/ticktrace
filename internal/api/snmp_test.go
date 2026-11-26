package api

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/dashcfg"
	"sixtopia.net/ticktrace/internal/snmp/meinberg"
	"sixtopia.net/ticktrace/internal/store"
)

const (
	secretCommunity = "s3cr3t-community-bytes"
	secretAuth      = "s3cr3t-auth-pass"
)

func str(s string) *string { return &s }

func snmpFixture(t *testing.T, hide bool) *fakeStore {
	t.Helper()
	return snmpFixtureIDs(t, hide, hide)
}

// snmpFixtureIDs builds a fixture with independent position and identifier
// hiding.
func snmpFixtureIDs(t *testing.T, hidePos, hideIDs bool) *fakeStore {
	t.Helper()
	hide := hidePos
	fs := fixture()
	fs.targets = []store.SNMPTarget{{
		ServerID: 1, Enabled: true, HidePosition: hide, HideIdentifiers: hideIDs, PollIntervalS: 90,
		CommunityEnc: []byte(secretCommunity), V3AuthPassEnc: []byte(secretAuth), V3PrivPassEnc: []byte(secretAuth),
	}}
	alt := int64(123)
	snap := meinberg.Snapshot{
		Profile: "ltng", AtNs: 1_000_000_000,
		Device: meinberg.Device{Serial: str("SN-0042"), Firmware: str("7.10.016"), SysDescr: str("Meinberg LANTIME M400 V7.10.016")},
		NTP:    meinberg.NTP{State: "synchronized", Version: str("ntpd 4.2.8p15")},
		Refclocks: []meinberg.Refclock{{Position: &meinberg.Position{
			Latitude: str("N 52.0"), Longitude: str("E 13.0"), AltitudeM: &alt}}},
	}
	raw, err := json.Marshal(snap)
	require.NoError(t, err)
	fs.snapAt, fs.snapProf, fs.snapRaw, fs.snapOK = 1_000_000_000, "ltng", raw, true
	return fs
}

func fixedNow() time.Time { return time.Unix(0, 1_000_000_000).Add(90 * time.Second) }

func TestSNMPEndpointHidesPosition(t *testing.T) {
	rec := get(t, newHandler(snmpFixture(t, true), "host", "", fixedNow), "/api/v1/servers/1/snmp")
	require.Equal(t, 200, rec.Code)
	assert.NotContains(t, rec.Body.String(), "N 52.0")
	assert.NotContains(t, rec.Body.String(), "altitude")
	var out map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.Equal(t, "1000000000", out["t_ns"])
	assert.EqualValues(t, 90, out["age_s"])
	assert.Equal(t, "ltng", out["profile"])
	assert.Equal(t, false, out["untested"])
	assert.EqualValues(t, 90, out["poll_interval_s"])

	rec = get(t, newHandler(snmpFixture(t, false), "host", "", fixedNow), "/api/v1/servers/1/snmp")
	require.Equal(t, 200, rec.Code)
	assert.Contains(t, rec.Body.String(), "N 52.0")
	assert.Contains(t, rec.Body.String(), `"altitude_m":123`)
}

func TestSNMPEndpointUntestedAndNoSnapshot(t *testing.T) {
	fs := snmpFixture(t, true)
	fs.snapProf = "mbgos" // verified on a microSync
	rec := get(t, New(fs, "host", ""), "/api/v1/servers/1/snmp")
	assert.Contains(t, rec.Body.String(), `"untested":false`)
	// The flag follows the snapshot (one stored before verification).
	raw, err := json.Marshal(meinberg.Snapshot{Profile: "mbgos", Untested: true})
	require.NoError(t, err)
	fs.snapRaw = raw
	rec = get(t, New(fs, "host", ""), "/api/v1/servers/1/snmp")
	assert.Contains(t, rec.Body.String(), `"untested":true`)
	fs.snapOK = false
	assert.Equal(t, 404, get(t, New(fs, "host", ""), "/api/v1/servers/1/snmp").Code)
}

func TestSNMPEndpointNotPublic404(t *testing.T) {
	fs := snmpFixture(t, true)
	fs.targets = append(fs.targets, store.SNMPTarget{ServerID: 2})
	h := New(fs, "host", "")
	for _, p := range []string{"snmp", "reqrate", "snmp/metrics?key=k"} {
		assert.Equal(t, 404, get(t, h, "/api/v1/servers/2/"+p).Code, p)
		assert.Equal(t, 404, get(t, h, "/api/v1/servers/99/"+p).Code, p)
	}
	fs.targets = nil // public server without SNMP target
	assert.Equal(t, 404, get(t, h, "/api/v1/servers/1/snmp").Code)
}

func TestReqRateRangeAndCap(t *testing.T) {
	fs := snmpFixture(t, true)
	fs.rates = []meinberg.Rate{
		{AtNs: 10, PerSecond: 1.5, WindowNs: 60e9},
		{AtNs: 20, PerSecond: 2.5, WindowNs: 120e9},
		{AtNs: 30, PerSecond: 3.5, WindowNs: 60e9},
	}
	h := New(fs, "host", "")
	base := "/api/v1/servers/1/reqrate?from=2026-01-01T00:00:00Z&to="
	assert.Equal(t, 400, get(t, h, base+"2026-01-08T00:00:01Z").Code)
	assert.Equal(t, 400, get(t, h, "/api/v1/servers/1/reqrate?from=x").Code)
	rec := get(t, h, base+"2026-01-08T00:00:00Z")
	require.Equal(t, 200, rec.Code)
	assert.Equal(t, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).UnixNano(), fs.gotFrom)
	var out struct {
		Avg   *float64 `json:"average_over_s"`
		Rates []struct {
			TNs      string  `json:"t_ns"`
			Rate     float64 `json:"rate"`
			WindowNs string  `json:"window_ns"`
			WindowS  float64 `json:"window_s"`
		} `json:"rates"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.Len(t, out.Rates, 3)
	assert.Equal(t, "20", out.Rates[1].TNs)
	assert.Equal(t, "120000000000", out.Rates[1].WindowNs)
	assert.EqualValues(t, 120, out.Rates[1].WindowS)
	require.NotNil(t, out.Avg)
	assert.EqualValues(t, 60, *out.Avg)

	fs.rates = nil
	rec = get(t, h, "/api/v1/servers/1/reqrate")
	assert.JSONEq(t, `{"average_over_s":null,"rates":[]}`, rec.Body.String())
}

func TestMetricsPositionKey404WhenHidden(t *testing.T) {
	fs := snmpFixture(t, true)
	h := New(fs, "host", "")
	assert.Equal(t, 404, get(t, h, "/api/v1/servers/1/snmp/metrics?key=mbgLtNgRefclockGpsLatitude").Code)
	assert.Equal(t, 400, get(t, h, "/api/v1/servers/1/snmp/metrics").Code)

	fs.metrics = []metricPoint{
		{AtNs: 5, SNMPMetricRow: store.SNMPMetricRow{Int: func() *int64 { v := int64(-3); return &v }()}},
		{AtNs: 6, SNMPMetricRow: store.SNMPMetricRow{Uint: func() *uint64 { v := uint64(18446744073709551615); return &v }()}},
		{AtNs: 7, SNMPMetricRow: store.SNMPMetricRow{Text: str("hi")}},
	}
	rec := get(t, h, "/api/v1/servers/1/snmp/metrics?key=mbgLtNgNtpCCTotalRequests&idx=2")
	require.Equal(t, 200, rec.Code)
	assert.Equal(t, "mbgLtNgNtpCCTotalRequests", fs.gotMetaKey)
	assert.Equal(t, "2", fs.gotMetaIdx)
	assert.JSONEq(t, `{"key":"mbgLtNgNtpCCTotalRequests","idx":"2","points":[
{"t_ns":"5","int":-3,"uint":null,"text":null},
{"t_ns":"6","int":null,"uint":"18446744073709551615","text":null},
{"t_ns":"7","int":null,"uint":null,"text":"hi"}]}`, rec.Body.String())

	// Position objects are not on the public allowlist: 404 even when shown.
	fs2 := snmpFixture(t, false)
	assert.Equal(t, 404, get(t, New(fs2, "host", ""), "/api/v1/servers/1/snmp/metrics?key=mbgLtNgRefclockGpsLatitude").Code)
}

func TestSNMPEndpointNeverLeaksSecrets(t *testing.T) {
	fs := snmpFixture(t, true)
	fs.rates = []meinberg.Rate{{AtNs: 1, PerSecond: 1, WindowNs: 1e9}}
	h := New(fs, "host", "")
	for _, p := range []string{"/api/v1/servers", "/api/v1/servers/1/snmp", "/api/v1/servers/1/reqrate",
		"/api/v1/servers/1/snmp/metrics?key=k"} {
		body := get(t, h, p).Body.String()
		assert.False(t, strings.Contains(body, secretCommunity) || strings.Contains(body, secretAuth), p)
	}
}

func TestServersListHasSNMPFlag(t *testing.T) {
	fs := snmpFixture(t, true)
	var out []map[string]any
	rec := get(t, New(fs, "host", ""), "/api/v1/servers")
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.Equal(t, true, out[0]["snmp"])
	fs.targets = nil
	rec = get(t, New(fs, "host", ""), "/api/v1/servers")
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.Equal(t, false, out[0]["snmp"])
}

func TestSNMPSnapshotTimeIsDecimalString(t *testing.T) {
	fs := snmpFixture(t, true)
	raw, err := json.Marshal(meinberg.Snapshot{Profile: "ltng", AtNs: 1795513210975919001})
	require.NoError(t, err)
	fs.snapRaw, fs.snapAt = raw, 1795513210975919001
	rec := get(t, New(fs, "host", ""), "/api/v1/servers/1/snmp")
	require.Equal(t, 200, rec.Code)
	var out struct {
		TNs      string `json:"t_ns"`
		Snapshot struct {
			AtNs string `json:"at_ns"`
		} `json:"snapshot"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	assert.Equal(t, "1795513210975919001", out.Snapshot.AtNs)
	assert.Equal(t, "1795513210975919001", out.TNs)
}

func TestMetricsPositionObjectsAllGated(t *testing.T) {
	for name := range meinberg.PositionObjects {
		hidden := New(snmpFixture(t, true), "host", "")
		assert.Equal(t, 404, get(t, hidden, "/api/v1/servers/1/snmp/metrics?key="+name).Code, name)
		want := 404
		if publicMetrics[name] {
			want = 200
		}
		shown := New(snmpFixture(t, false), "host", "")
		assert.Equal(t, want, get(t, shown, "/api/v1/servers/1/snmp/metrics?key="+name).Code, name)
	}
}

// Only the public allowlist is served; every allowlisted key is a known MIB
// object, and a known object that is not allowlisted answers like an unknown
// key.
func TestMetricsServesOnlyAllowlist(t *testing.T) {
	h := New(snmpFixture(t, false), "host", "")
	require.NotEmpty(t, publicMetrics)
	for name := range publicMetrics {
		_, known := meinberg.ObjectByName(name)
		assert.True(t, known, name)
		assert.Equal(t, 200, get(t, h, "/api/v1/servers/1/snmp/metrics?key="+name+"&idx=0").Code, name)
	}
	for _, name := range []string{"mbgLtNgEthPortLinkState", "mbgLtNgClusterMasterIp", "mbgLtNgNtpStratum",
		"mbgOsNtpRefclkDelay", "mbgOsNtpPeerOffset", "mbgOsSysrefGlbStateMasterRefAccuracy", "mbgOsPtpPortDsPortState"} {
		_, known := meinberg.ObjectByName(name)
		require.True(t, known, name)
		rec := get(t, h, "/api/v1/servers/1/snmp/metrics?key="+name)
		assert.Equal(t, 404, rec.Code, name)
		assert.Equal(t, get(t, h, "/api/v1/servers/1/snmp/metrics?key=notAnObject").Body.String(), rec.Body.String(), name)
	}
}

// The MEINBERG-OS refclock offset is served under the refclock row the
// snapshot names (the dashboard's chart).
func TestMetricsMbgOSRefclockOffset(t *testing.T) {
	fs := snmpFixture(t, true)
	fs.metrics = []metricPoint{{AtNs: 7, SNMPMetricRow: store.SNMPMetricRow{Key: "mbgOsNtpRefclkOffset", Idx: "1", Int: i64(-3000)}}}
	rec := get(t, New(fs, "host", ""), "/api/v1/servers/1/snmp/metrics?key=mbgOsNtpRefclkOffset&idx=1")
	require.Equal(t, 200, rec.Code)
	assert.Contains(t, rec.Body.String(), `"int":-3000`)
}

// A MEINBERG-OS snapshot carries its own fields; the PTP clock and port
// identities (MAC-derived) are served only when identifiers are shown.
func TestSNMPEndpointMbgOSFields(t *testing.T) {
	body := func(hideIDs bool) string {
		fs := snmpFixtureIDs(t, true, hideIDs)
		ri, acc, cls := int64(1), int64(6), int64(6)
		raw, err := json.Marshal(meinberg.Snapshot{
			Profile: "mbgos", AtNs: 1_000_000_000,
			NTP:    meinberg.NTP{State: "sync", RefclockOffsetNs: i64(-3000), RefclockIndex: &ri},
			Sysref: &meinberg.Sysref{MasterRef: str("GNSS1 (CLK1)"), AccuracyNs: &acc, SysSync: "synchronized"},
			PTP: []meinberg.PTPInstance{{Index: 1, Running: "yes", Interface: str("lan2:0"), PortState: "disabled",
				ClockClass: &cls, ClockAccuracy: "accurateTo100ns", TimeSource: "gps",
				ClockIdentity: str("00:00:5e:ff:fe:00:53:01"), PortIdentity: str("00:00:5e:ff:fe:00:53:01/1"),
				GMClockIdentity: str("00:00:5e:ff:fe:00:53:01"), ParentPortIdentity: str("00:00:5e:ff:fe:00:53:01/0")}},
		})
		require.NoError(t, err)
		fs.snapProf, fs.snapRaw = "mbgos", raw
		rec := get(t, newHandler(fs, "host", "", fixedNow), "/api/v1/servers/1/snmp")
		require.Equal(t, 200, rec.Code)
		return rec.Body.String()
	}
	for _, hide := range []bool{true, false} {
		b := body(hide)
		for _, want := range []string{`"refclock_offset_ns":-3000`, `"refclock_index":1`, `"master_ref":"GNSS1 (CLK1)"`,
			`"accuracy_ns":6`, `"sys_sync":"synchronized"`, `"port_state":"disabled"`, `"clock_class":6`,
			`"clock_accuracy":"accurateTo100ns"`, `"time_source":"gps"`, `"interface":"lan2:0"`} {
			assert.Contains(t, b, want, "hide %v", hide)
		}
		if hide {
			assert.NotContains(t, b, "00:00:5e")
			assert.NotContains(t, b, "identity")
		} else {
			assert.Contains(t, b, `"clock_identity":"00:00:5e:ff:fe:00:53:01"`)
			assert.Contains(t, b, `"gm_clock_identity"`)
			assert.Contains(t, b, `"port_identity"`)
			assert.Contains(t, b, `"parent_port_identity"`)
		}
	}
}

func TestMetricsRefusesUnknownKeys(t *testing.T) {
	// A value whose OID the generated table does not know is stored under
	// its raw OID; it must never be served, hidden position or not.
	for _, hide := range []bool{true, false} {
		h := New(snmpFixture(t, hide), "host", "")
		assert.Equal(t, 404, get(t, h, "/api/v1/servers/1/snmp/metrics?key=1.3.6.1.4.1.5597.99.1.1").Code)
		assert.Equal(t, 404, get(t, h, "/api/v1/servers/1/snmp/metrics?key=notAnObject").Code)
	}
}

func TestSNMPEndpointHidesIdentifiers(t *testing.T) {
	rec := get(t, newHandler(snmpFixtureIDs(t, false, true), "host", "", fixedNow), "/api/v1/servers/1/snmp")
	require.Equal(t, 200, rec.Code)
	for _, leak := range []string{"SN-0042", "7.10.016", "ntpd", "sys_descr", "LANTIME", `"serial"`, `"firmware"`} {
		assert.NotContains(t, rec.Body.String(), leak)
	}
	assert.Contains(t, rec.Body.String(), `"state":"synchronized"`)
	// identifier hiding is independent of position hiding
	assert.Contains(t, rec.Body.String(), "N 52.0")

	rec = get(t, newHandler(snmpFixtureIDs(t, true, false), "host", "", fixedNow), "/api/v1/servers/1/snmp")
	require.Equal(t, 200, rec.Code)
	for _, want := range []string{"SN-0042", "7.10.016", "ntpd 4.2.8p15", "sys_descr", "LANTIME"} {
		assert.Contains(t, rec.Body.String(), want)
	}
	assert.NotContains(t, rec.Body.String(), "N 52.0")
}

func TestMetricsIdentifierObjectsAllGated(t *testing.T) {
	require.NotEmpty(t, meinberg.IdentifierObjects)
	for name := range meinberg.IdentifierObjects {
		fs := snmpFixtureIDs(t, false, true)
		fs.metrics = []metricPoint{{AtNs: 7, SNMPMetricRow: store.SNMPMetricRow{Text: str("x")}}}
		assert.Equal(t, 404, get(t, New(fs, "host", ""), "/api/v1/servers/1/snmp/metrics?key="+name).Code, name)
		fs = snmpFixtureIDs(t, true, false)
		fs.metrics = []metricPoint{{AtNs: 7, SNMPMetricRow: store.SNMPMetricRow{Text: str("x")}}}
		rec := get(t, New(fs, "host", ""), "/api/v1/servers/1/snmp/metrics?key="+name)
		if !publicMetrics[name] {
			assert.Equal(t, 404, rec.Code, name, "not on the public allowlist")
			continue
		}
		assert.Equal(t, 200, rec.Code, name)
		assert.Contains(t, rec.Body.String(), `"text":"x"`, name)
	}
}

// Pending alarms are listed with their MIB descriptions next to the raw text
// (only those the MIB defines; external events and unknown numbers are left out);
// the device's text is kept, and nothing is described when it is absent, not
// understood, or from a profile whose alarms are not LANTIME-NG trap numbers.
func TestSNMPEndpointAlarmList(t *testing.T) {
	alarms := func(prof string, text *string) (map[string]any, string) {
		fs := snmpFixture(t, false)
		var snap meinberg.Snapshot
		require.NoError(t, json.Unmarshal(fs.snapRaw, &snap))
		snap.Alarms = text
		raw, err := json.Marshal(snap)
		require.NoError(t, err)
		fs.snapRaw, fs.snapProf = raw, prof
		rec := get(t, newHandler(fs, "host", "", fixedNow), "/api/v1/servers/1/snmp")
		require.Equal(t, 200, rec.Code)
		var out map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		return out, rec.Body.String()
	}
	out, _ := alarms("ltng", str("current pending alarms: 25,79,42"))
	assert.Equal(t, "current pending alarms: 25,79,42", out["snapshot"].(map[string]any)["alarms"])
	assert.Equal(t, []any{
		map[string]any{"id": 79., "name": "SyncMon alert", "description": "SyncMon Alert occurs."},
	}, out["alarm_list"], "external events and alarms unknown to the MIB are filtered out")

	out, _ = alarms("ltng", str("current pending alarms: "))
	assert.Equal(t, []any{}, out["alarm_list"])
	out, _ = alarms("ltng", str("garbled"))
	assert.Nil(t, out["alarm_list"])
	out, _ = alarms("ltng", nil)
	assert.Nil(t, out["alarm_list"])
	out, _ = alarms("lt", str("current pending alarms: 79"))
	assert.Nil(t, out["alarm_list"])
}

// Alarms are served by default; with show_alarms_public false the public API
// serves neither the raw text, nor the decoded list, nor the alarm object's
// metric series.
func TestSNMPEndpointAlarmsHiddenBySetting(t *testing.T) {
	fs := snmpFixture(t, false)
	var snap meinberg.Snapshot
	require.NoError(t, json.Unmarshal(fs.snapRaw, &snap))
	snap.Alarms = str("current pending alarms: 25,79")
	raw, err := json.Marshal(snap)
	require.NoError(t, err)
	fs.snapRaw = raw
	h := newHandler(fs, "host", "", fixedNow)
	const metricsURL = "/api/v1/servers/1/snmp/metrics?key=mbgLtNgListOfPendingAlarms"

	rec := get(t, h, "/api/v1/servers/1/snmp")
	require.Equal(t, 200, rec.Code)
	out := decode(t, rec.Body.Bytes())
	assert.Equal(t, "current pending alarms: 25,79", out["snapshot"].(map[string]any)["alarms"])
	assert.Len(t, out["alarm_list"], 1) // 25 is an external event, filtered out
	assert.Equal(t, 200, get(t, h, metricsURL).Code)

	fs.settings[dashcfg.KeyShowAlarms] = "false"
	rec = get(t, h, "/api/v1/servers/1/snmp")
	require.Equal(t, 200, rec.Code)
	out = decode(t, rec.Body.Bytes())
	assert.NotContains(t, out["snapshot"].(map[string]any), "alarms")
	assert.Nil(t, out["alarm_list"])
	assert.NotContains(t, rec.Body.String(), "pending alarms")
	assert.Equal(t, 404, get(t, h, metricsURL).Code)
	assert.Equal(t, 200, get(t, h, "/api/v1/servers/1/snmp/metrics?key=mbgLtNgNtpCCTotalRequests").Code,
		"other objects stay served")

	// An invalid stored value reads as the default: shown.
	fs.settings[dashcfg.KeyShowAlarms] = "maybe"
	out = decode(t, get(t, h, "/api/v1/servers/1/snmp").Body.Bytes())
	assert.Len(t, out["alarm_list"], 1) // 25 is an external event, filtered out
}
