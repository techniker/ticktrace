package deviceapi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/store"
)

// fixture returns the "data" member of a redacted capture (or the body).
func fixture(t *testing.T, name string) json.RawMessage {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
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

func fixtureRaw(t *testing.T) Raw {
	return Raw{Modules: fixture(t, "state_modules.json"), References: fixture(t, "state_references.json"),
		System: fixture(t, "state_system.json"), SatPositions: fixture(t, "satellite_positions.json")}
}

func metric(ms []store.DeviceAPIMetricRow, key, idx string) (float64, bool) {
	for _, m := range ms {
		if m.Key == key && m.Idx == idx {
			return m.Value, true
		}
	}
	return 0, false
}

func TestDecodeMicroSyncFixture(t *testing.T) {
	raw := fixtureRaw(t)
	mod, err := ReceiverModule(raw.Modules)
	require.NoError(t, err)
	require.Equal(t, "clk1", mod)
	s, ms := Decode(raw, mod)

	require.NotNil(t, s.Receiver)
	assert.Equal(t, "GNS183", s.Receiver.Model)
	assert.Equal(t, "NORMAL OPERATION", s.Receiver.OperationMode)
	assert.Equal(t, "LOCKED", s.Receiver.ClockState)
	assert.Contains(t, s.Receiver.ClockStateDetails, "Antenna connected")
	assert.Equal(t, "100 ns", s.Receiver.EstimatedQuality)
	require.NotNil(t, s.Receiver.EstimatedQualityNs)
	assert.Equal(t, 100.0, *s.Receiver.EstimatedQualityNs)
	assert.Equal(t, "GNSS1 (CLK1)", s.Receiver.MasterRef)
	require.NotNil(t, s.Receiver.Oscillator)
	assert.Equal(t, "OCXO HQ", s.Receiver.Oscillator.Type)
	require.NotNil(t, s.Receiver.Oscillator.WarmedUp)
	assert.True(t, *s.Receiver.Oscillator.WarmedUp)
	assert.Equal(t, 584, *s.Receiver.Oscillator.DACFine)
	sats := s.Receiver.Satellites
	require.NotNil(t, sats)
	assert.Equal(t, 32, *sats.TotalInView)
	assert.Equal(t, 21, *sats.TotalUsed)
	require.Len(t, sats.Systems, 4)
	assert.Equal(t, SatSy{Type: "GPS", InView: 11, Used: 6, UsedIDs: []int{1, 2, 8, 10, 27, 32}}, sats.Systems[0])
	assert.Equal(t, SatSy{Type: "BEIDOU", InView: 0, Used: 0, UsedIDs: []int{}}, sats.Systems[2])

	require.NotNil(t, s.Antenna)
	assert.Equal(t, "OK", s.Antenna.Status)
	require.Len(t, s.Antenna.Details, 1)
	d := s.Antenna.Details[0]
	assert.Equal(t, 1.5, *d.TempC)
	assert.Equal(t, 4.324, *d.SupplyVoltageV)
	assert.Equal(t, 28.52, *d.SupplyCurrentMA)
	assert.Equal(t, []string{"22 ns", "28 ns"}, d.Delays)
	assert.Equal(t, []int{37, 37}, d.GainsDB)
	assert.Equal(t, "1207.50/1575.42 MHz", d.CenterFrequency)
	assert.Equal(t, "1.07", d.SoftwareRevision)

	require.NotNil(t, s.Position)
	assert.Equal(t, 50.0, *s.Position.LatitudeDeg)
	assert.Equal(t, 10.0, *s.Position.LongitudeDeg)
	assert.Equal(t, 100.0, *s.Position.AltitudeM)

	require.NotNil(t, s.System)
	assert.Equal(t, "microSync TRX200", s.System.Model)
	assert.Equal(t, 8.74, *s.System.CPUPct)
	assert.Equal(t, 41.3, *s.System.RAMPct) // (1005-590)/1005
	assert.Equal(t, []PSU{{0, "Power OK"}, {1, "Power OK"}}, s.System.PowerSupplies)
	assert.Equal(t, 0, *s.System.PSUFailed)
	assert.Len(t, s.System.Load, 3)

	require.NotNil(t, s.Identifiers)
	assert.Equal(t, "1.36", s.Identifiers.ReceiverFirmware)
	assert.Equal(t, "RCVSERIAL001", s.Identifiers.ReceiverSerial)
	assert.Equal(t, "SYSSERIAL001", s.Identifiers.SystemSerial)
	assert.Equal(t, []string{"ANTSERIAL000"}, s.Identifiers.AntennaSerials)

	require.NotNil(t, s.Skyplot)
	assert.Len(t, s.Skyplot.Satellites, 34)
	for _, st := range s.Skyplot.Satellites {
		assert.True(t, st.AzimuthDeg >= 0 && st.AzimuthDeg < 360)
		assert.True(t, st.ElevationDeg >= -90 && st.ElevationDeg <= 90)
	}

	for key, idx := range map[string]string{MetricAntennaTempC: "", MetricAntennaVoltageV: "", MetricAntennaCurrentMA: "",
		MetricCPUPct: "", MetricRAMPct: "", MetricEstQualityNs: "", MetricOscDACFine: ""} {
		_, ok := metric(ms, key, idx)
		assert.True(t, ok, key)
	}
	v, ok := metric(ms, MetricSatsUsed, "gps")
	require.True(t, ok)
	assert.Equal(t, 6.0, v)
	v, _ = metric(ms, MetricSatsInView, "total")
	assert.Equal(t, 32.0, v)
	v, _ = metric(ms, MetricSatsUsed, "beidou")
	assert.Equal(t, 0.0, v)
	_, ok = metric(ms, MetricCN0Mean, "gps")
	assert.True(t, ok)
	_, ok = metric(ms, MetricSkyLocked, "galileo")
	assert.True(t, ok)
}

// The board temperature equals tempVal × 10^−tempExp on the unit; without
// boardTemperature the pair is used.
func TestAntennaTemperature(t *testing.T) {
	d := object(json.RawMessage(`{"tempVal":150,"tempExp":2}`))
	assert.Equal(t, 1.5, *antennaTemp(d))
	d = object(json.RawMessage(`{"tempVal":-35,"tempExp":1,"boardTemperature":-3.5}`))
	assert.Equal(t, -3.5, *antennaTemp(d))
	d = object(json.RawMessage(`{"tempVal":-35,"tempExp":1}`))
	assert.Equal(t, -3.5, *antennaTemp(d))
	assert.Nil(t, antennaTemp(object(json.RawMessage(`{"tempVal":"x"}`))))
}

func TestAntennaStatus(t *testing.T) {
	for in, want := range map[string]string{
		`{"isConnected":true,"hasShortCircuit":false}`:  "OK",
		`{"isConnected":true,"hasShortCircuit":true}`:   "short circuit",
		`{"isConnected":false,"hasShortCircuit":false}`: "disconnected",
	} {
		mods := json.RawMessage(`{"clk1":{"receiver":{"antenna":` + in + `}}}`)
		s, _ := Decode(Raw{Modules: mods}, "clk1")
		require.NotNil(t, s.Antenna, in)
		assert.Equal(t, want, s.Antenna.Status, in)
	}
}

// Fields of an unexpected type are absent, not fatal; unknown modules are
// skipped; a module without a receiver is not chosen.
func TestDecodeTolerant(t *testing.T) {
	mods := json.RawMessage(`{"io1":{"ioPorts":{}},"clk2":{"receiver":{"satellites":{"totalUsed":"many","systems":[{"type":"GPS","inView":"x","used":1}]}}}}`)
	m, err := ReceiverModule(mods)
	require.NoError(t, err)
	assert.Equal(t, "clk2", m)
	s, ms := Decode(Raw{Modules: mods, References: json.RawMessage(`[]`), System: json.RawMessage(`"x"`)}, m)
	require.NotNil(t, s.Receiver)
	assert.Nil(t, s.Receiver.Satellites.TotalUsed)
	assert.Empty(t, s.Receiver.Satellites.Systems)
	assert.Empty(t, ms)
	_, err = ReceiverModule(json.RawMessage(`{"io1":{}}`))
	assert.ErrorIs(t, err, ErrNoReceiver)
	_, err = ReceiverModule(json.RawMessage(`{"../x":{"receiver":{}}}`))
	assert.ErrorIs(t, err, ErrNoReceiver, "a key that is not a plain module name is never used in a path")
}

func TestSkyplotWrappers(t *testing.T) {
	sat := `{"satellites":[{"type":"GPS","svno":1,"azimuth":285,"elevation":61,"cn-ratio":35,"is-locked":true},` +
		`{"type":"GLONASS","svno":5,"azimuth":360,"elevation":-3,"cn-ratio":0,"is-locked":false},` +
		`{"type":"GPS","svno":2,"azimuth":400,"elevation":10}]}`
	for _, raw := range []string{`{"output":` + sat + `}`, sat} {
		sky, ok := decodeSkyplot(json.RawMessage(raw))
		require.True(t, ok)
		require.Len(t, sky.Satellites, 2, "out-of-range azimuth dropped")
		assert.Equal(t, SkySat{System: "GLONASS", SV: 5, AzimuthDeg: 0, ElevationDeg: -3}, sky.Satellites[0])
		assert.Equal(t, SkySat{System: "GPS", SV: 1, AzimuthDeg: 285, ElevationDeg: 61, CN0DBHz: 35, Locked: true}, sky.Satellites[1])
	}
	_, ok := decodeSkyplot(json.RawMessage(`{"output":{}}`))
	assert.False(t, ok)
}

func TestParseDurationNs(t *testing.T) {
	for in, want := range map[string]float64{"100 ns": 100, "1.5 us": 1500, "2 µs": 2000, "3 ms": 3e6, "1 s": 1e9, "250ns": 250} {
		got, ok := ParseDurationNs(in)
		require.True(t, ok, in)
		assert.Equal(t, want, got, in)
	}
	for _, in := range []string{"", "n/a", "100 parsecs", "1 2 3"} {
		_, ok := ParseDurationNs(in)
		assert.False(t, ok, in)
	}
}

func TestRedactGroups(t *testing.T) {
	s, _ := Decode(fixtureRaw(t), "clk1")
	r := s.Redact(Groups{})
	assert.Nil(t, r.Receiver)
	assert.Nil(t, r.Antenna)
	assert.Nil(t, r.System)
	assert.Nil(t, r.Skyplot)
	assert.Nil(t, r.Position)
	assert.Nil(t, r.Identifiers)
	all := Groups{Receiver: true, Antenna: true, System: true, Skyplot: true, Position: true, Identifiers: true}
	assert.Equal(t, s, s.Redact(all))
	assert.True(t, Groups{Antenna: true}.Allowed(MetricAntennaTempC))
	assert.False(t, Groups{Receiver: true}.Allowed(MetricAntennaTempC))
	assert.False(t, all.Allowed("unknown"))
}

// The snapshot is built field by field from known names: an address, a MAC
// or a host name anywhere in the state never reaches it.
func TestDecodeNeverCopiesAddresses(t *testing.T) {
	canary := `"ipAddress":"192.0.2.99","macAddress":"02:00:5e:10:00:01","hostname":"canary-host.invalid","sourceAddress":"198.51.100.7"`
	inject := func(raw json.RawMessage) json.RawMessage {
		s := string(raw)
		return json.RawMessage("{" + canary + "," + s[1:])
	}
	r := fixtureRaw(t)
	r.Modules, r.References, r.System = inject(r.Modules), inject(r.References), inject(r.System)
	mods := object(r.Modules)
	mods["clk1"] = inject(mods["clk1"])
	b, _ := json.Marshal(mods)
	r.Modules = b
	s, ms := Decode(r, "clk1")
	out, err := json.Marshal(struct {
		S Snapshot
		M []store.DeviceAPIMetricRow
	}{s, ms})
	require.NoError(t, err)
	for _, c := range []string{"192.0.2.99", "02:00:5e", "canary-host", "198.51.100.7"} {
		assert.NotContains(t, string(out), c)
	}
}
