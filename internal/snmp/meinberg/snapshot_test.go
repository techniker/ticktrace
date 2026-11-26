package meinberg

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"sixtopia.net/ticktrace/internal/snmp"
)

func build(t *testing.T, s snmp.Session, p Profile) Snapshot {
	t.Helper()
	poll, err := Collect(context.Background(), s, p, func() time.Time { return time.Unix(2000, 0) })
	require.NoError(t, err)
	return BuildSnapshot(poll)
}

func TestSnapshotM400(t *testing.T) {
	snap := build(t, fixture(t, m400Walk), ProfileLTNG)
	require.False(t, snap.Untested)
	require.Equal(t, int64(2000_000_000_000), snap.AtNs)
	require.Equal(t, "7.10.016", *snap.Device.Firmware)
	require.Equal(t, "000000000001", *snap.Device.Serial)
	require.Equal(t, `"Meinberg LANTIME M400 V7.10.016"`, *snap.Device.SysDescr)
	require.Nil(t, snap.Device.Model)

	require.Len(t, snap.Refclocks, 1)
	rc := snap.Refclocks[0]
	require.EqualValues(t, 1, rc.Index)
	require.Equal(t, "gps180", rc.Model)
	require.Equal(t, FamilyGPS, rc.Family)
	require.NotEmpty(t, rc.FamilySource)
	require.Equal(t, FamilyGPS, rc.ActiveFamily)
	require.Equal(t, "primary", rc.Usage)
	require.Equal(t, "synchronized", rc.State)
	require.Equal(t, "gpsSync", rc.Substate)
	require.EqualValues(t, 10, *rc.SatsGood)
	require.EqualValues(t, 10, *rc.SatsInView)
	require.Nil(t, rc.FieldStrengthPct)
	require.Nil(t, rc.PZFCorrelationPct)
	require.EqualValues(t, 18, *rc.GPSUTCOffsetS)
	require.Equal(t, "1.1287", *rc.Tdop)
	require.Equal(t, "2.4027", *rc.Pdop)
	require.Equal(t, "not announced", *rc.LeapSecondDate)
	require.Nil(t, rc.LeapAnnounced)
	require.NotNil(t, rc.Position)
	require.NotNil(t, rc.Position.Latitude)
	require.NotNil(t, rc.Position.Text)

	require.Equal(t, "synchronized", snap.NTP.State)
	require.EqualValues(t, 1, *snap.NTP.Stratum)
	require.Equal(t, "GPS", *snap.NTP.RefclockName)
	require.EqualValues(t, -1079, *snap.NTP.RefclockOffsetNs)
	require.Contains(t, *snap.NTP.Version, "ntpd")

	require.EqualValues(t, 379, *snap.Clients)
	require.EqualValues(t, 20, *snap.TodaysClients)
	require.EqualValues(t, 248735, *snap.TotalRequests)
	require.EqualValues(t, 9, *snap.RequestsLastMinute)
	require.EqualValues(t, 581, *snap.RequestsLastHour)
	require.EqualValues(t, 4940, *snap.RequestsToday)
	require.EqualValues(t, 57, *snap.TempC)
	require.Equal(t, []PSU{{Index: 1, Status: "up"}}, snap.PSU)
	require.Equal(t, []Link{{Index: 1, State: "up"}}, snap.Links)
	require.Equal(t, "current pending alarms: 25,26,79", *snap.Alarms)
}

func TestSnapshotJSONCounterIsString(t *testing.T) {
	s := walkVariant(t, m400Walk, []string{"5597.30.0.2.8.4.0"},
		".1.3.6.1.4.1.5597.30.0.2.8.4.0 = Counter64: 18446744073709551615")
	snap := build(t, s, ProfileLTNG)
	require.Equal(t, uint64(18446744073709551615), *snap.TotalRequests)
	b, err := json.Marshal(snap)
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(b, &m))
	require.Equal(t, "18446744073709551615", m["total_requests"])
	require.Equal(t, "9", m["requests_last_minute"])
	require.EqualValues(t, 379, m["clients"])
	var back Snapshot
	require.NoError(t, json.Unmarshal(b, &back))
	require.Equal(t, snap.TotalRequests, back.TotalRequests)
}

func TestSnapshotAbsentObjectsAreNil(t *testing.T) {
	s := walkVariant(t, m400Walk, []string{
		"5597.30.0.5.2.1.0",                      // temperature
		"5597.30.0.5.0.2.1",                      // PSU table rows
		"5597.30.0.2.8.4.0", "5597.30.0.2.8.3.0", // counter, clients
		"5597.30.0.2.4.0", "5597.30.0.7.2.0", "5597.30.0.1.3.1.7", // offset, alarms, utc offset
	})
	snap := build(t, s, ProfileLTNG)
	require.Nil(t, snap.TempC)
	require.Nil(t, snap.PSU)
	require.Nil(t, snap.TotalRequests)
	require.Nil(t, snap.Clients)
	require.Nil(t, snap.NTP.RefclockOffsetNs)
	require.Nil(t, snap.Alarms)
	require.Nil(t, snap.Refclocks[0].GPSUTCOffsetS)
	b, err := json.Marshal(snap)
	require.NoError(t, err)
	for _, k := range []string{"temp_c", "psu", "total_requests", "clients", "refclock_offset_ns", "alarms", "gps_utc_offset_s"} {
		require.NotContains(t, string(b), `"`+k+`"`)
	}
}

func TestSnapshotUnparseableOffsetStaysAbsent(t *testing.T) {
	s := walkVariant(t, m400Walk, []string{"5597.30.0.2.4.0"},
		".1.3.6.1.4.1.5597.30.0.2.4.0 = STRING: \"n/a\"")
	require.Nil(t, build(t, s, ProfileLTNG).NTP.RefclockOffsetNs)
}

func refclockRows(typ, sub, a, maxA, b, maxB int) []string {
	pre := ".1.3.6.1.4.1.5597.30.0.1.2.1."
	r := func(col int, v int) string {
		return pre + itoa(col) + ".1 = " + map[bool]string{true: "INTEGER: ", false: "Gauge32: "}[col >= 2 && col <= 5] + itoa(v)
	}
	return []string{r(2, typ), r(5, sub), r(6, a), r(7, maxA), r(8, b), r(9, maxB)}
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

func typeNumber(t *testing.T, label string) int {
	t.Helper()
	o, _ := ObjectByName("mbgLtNgRefclockType")
	for n, l := range o.Enum {
		if l == label {
			return int(n)
		}
	}
	t.Fatalf("no refclock type %s", label)
	return 0
}

func TestStatusFieldsOnlyForDocumentedFamilies(t *testing.T) {
	drop := []string{"5597.30.0.1.2.1.2.1", "5597.30.0.1.2.1.5.1", "5597.30.0.1.2.1.6.1", "5597.30.0.1.2.1.7.1",
		"5597.30.0.1.2.1.8.1", "5597.30.0.1.2.1.9.1"}

	pzf := build(t, walkVariant(t, m400Walk, drop, refclockRows(typeNumber(t, "pzf180"), 1, 87, 100, 63, 100)...), ProfileLTNG).Refclocks[0]
	require.Equal(t, FamilyPZF, pzf.Family)
	require.Nil(t, pzf.SatsGood)
	require.Nil(t, pzf.SatsInView)
	require.EqualValues(t, 87, *pzf.PZFCorrelationPct)
	require.EqualValues(t, 63, *pzf.FieldStrengthPct)

	// a PZF value whose maximum is not the documented 100 is not shown
	odd := build(t, walkVariant(t, m400Walk, drop, refclockRows(typeNumber(t, "pzf180"), 1, 87, 9, 63, 9)...), ProfileLTNG).Refclocks[0]
	require.Nil(t, odd.PZFCorrelationPct)
	require.Nil(t, odd.FieldStrengthPct)

	gps := build(t, fixture(t, m400Walk), ProfileLTNG).Refclocks[0]
	require.NotNil(t, gps.SatsGood)
	require.Nil(t, gps.FieldStrengthPct)

	// unclassified family: StatusA/B are not interpreted at all
	require.Equal(t, FamilyUnclassified, RefclockFamily(int64(typeNumber(t, "gps166"))).Family)
	un := build(t, walkVariant(t, m400Walk, drop, refclockRows(typeNumber(t, "gps166"), 1, 9, 9, 50, 100)...), ProfileLTNG).Refclocks[0]
	require.Equal(t, FamilyUnclassified, un.Family)
	require.Nil(t, un.SatsGood)
	require.Nil(t, un.SatsInView)
	require.Nil(t, un.PZFCorrelationPct)
	require.Nil(t, un.FieldStrengthPct)
	require.Equal(t, "gps166", un.Model)
}

func TestSnapshotUnknownEnumValuesAndSubstate(t *testing.T) {
	drop := []string{"5597.30.0.1.2.1.2.1", "5597.30.0.1.2.1.5.1"}
	s := walkVariant(t, m400Walk, drop,
		".1.3.6.1.4.1.5597.30.0.1.2.1.2.1 = INTEGER: 9999",
		".1.3.6.1.4.1.5597.30.0.1.2.1.5.1 = INTEGER: 9998")
	rc := build(t, s, ProfileLTNG).Refclocks[0]
	require.Equal(t, "unknown (9999)", rc.Model)
	require.Equal(t, FamilyUnclassified, rc.Family)
	require.Equal(t, FamilyUnclassified, rc.ActiveFamily)
	require.Equal(t, "unknown (9998)", rc.Substate)
}

func TestSnapshotSubstateLabelKeptWhenActiveUnclassified(t *testing.T) {
	var sub int64 = -1
	o, _ := ObjectByName("mbgLtNgRefclockSubstate")
	for n, l := range o.Enum {
		if l == "mrsNtpSync" {
			sub = n
		}
	}
	require.NotEqual(t, int64(-1), sub)
	s := walkVariant(t, m400Walk, []string{"5597.30.0.1.2.1.5.1"},
		".1.3.6.1.4.1.5597.30.0.1.2.1.5.1 = INTEGER: "+itoa(int(sub)))
	rc := build(t, s, ProfileLTNG).Refclocks[0]
	require.Equal(t, "mrsNtpSync", rc.Substate)
	require.Equal(t, FamilyGPS, rc.Family)
}

func TestMbgOSSnapshotUntested(t *testing.T) {
	snap := build(t, fixture(t, mbgosWalk), ProfileMbgOS)
	require.True(t, snap.Untested)
	require.Equal(t, "Meinberg microSync synthetic fixture", *snap.Device.SysDescr)
	require.Equal(t, "sync", snap.NTP.State)
	require.EqualValues(t, 1, *snap.NTP.Stratum)
	require.Len(t, snap.Refclocks, 3)

	gnss := snap.Refclocks[0]
	require.EqualValues(t, 1, gnss.Index)
	require.Equal(t, "gps180", gnss.Model)
	require.Equal(t, FamilyByModelName("gps180").Family, gnss.Family)
	require.Equal(t, FamilyGPS, gnss.Family)
	require.Equal(t, "synchronized", gnss.State)
	require.EqualValues(t, 9, *gnss.SatsGood)
	require.EqualValues(t, 12, *gnss.SatsInView)
	require.Equal(t, "51.0000 10.0000 100m", *gnss.Position.Text)
	require.Equal(t, "yes", *gnss.LeapAnnounced)
	require.Nil(t, gnss.LeapSecondDate)

	other := snap.Refclocks[1]
	require.Equal(t, "no-such-card", other.Model)
	require.Equal(t, FamilyUnclassified, other.Family)
	require.Nil(t, other.SatsGood) // IsGnss is 'no': the satellite counts are not valid
	require.Nil(t, other.SatsInView)
	require.Nil(t, other.Position)

	// IsGnss yes but the receiver reports its DEFVALs: -1 counts, "n/a" position
	nodata := snap.Refclocks[2]
	require.EqualValues(t, 3, nodata.Index)
	require.Nil(t, nodata.SatsGood)
	require.Nil(t, nodata.SatsInView)
	require.Nil(t, nodata.Position)

	require.Nil(t, snap.TotalRequests)
	require.Nil(t, snap.TempC)
}

// TestMbgOSSnapshotMicroSync decodes the walk recorded from a microSync trx.
// The receiver reports state 4, coldBoot in the MEINBERG-OS-MIB, while it
// tracks 25 good satellites and the system is synchronised to it; the label
// is shown as the MIB defines it.
func TestMbgOSSnapshotMicroSync(t *testing.T) {
	snap := build(t, fixture(t, microSyncWalk), ProfileMbgOS)
	str := func(s string) *string { return &s }
	i64 := func(i int64) *int64 { return &i }
	want := Snapshot{
		Profile:  ProfileMbgOS,
		AtNs:     2000_000_000_000,
		Device:   Device{SysDescr: str("microSync trx")},
		Untested: true,
		Refclocks: []Refclock{{
			Index:         1,
			Model:         "GNS183", // slot CLK1; the MRI1 and IO1 slots hold no card ("n/a")
			Family:        FamilyUnclassified,
			ActiveFamily:  FamilyUnclassified,
			State:         "coldBoot",
			SatsGood:      i64(25),
			SatsInView:    i64(33),
			LeapAnnounced: str("noData"),
			Position:      &Position{Text: str("Lat.: 50 deg 0 min 0.0000 sec N, Long.: 10 deg 0 min 0.0000 sec E, Alt.: 100m")},
		}},
		NTP: NTP{State: "sync", Stratum: i64(1)},
	}
	require.Equal(t, want, snap)

	// Hidden by default: no position and no sysDescr in the public form.
	pub, err := json.Marshal(snap.RedactPosition().RedactIdentifiers())
	require.NoError(t, err)
	require.NotContains(t, string(pub), "position")
	require.NotContains(t, string(pub), "microSync")

	// The sysref and PTP subtrees are collected (stored, not in the snapshot).
	poll, err := Collect(context.Background(), fixture(t, microSyncWalk), ProfileMbgOS, time.Now)
	require.NoError(t, err)
	got := map[string]Value{}
	for _, v := range poll.Values {
		got[v.Name+"."+v.Index] = v
	}
	require.Equal(t, "GNSS1 (CLK1)", *got["mbgOsSysrefGlbStateMasterRef.0"].Str)
	require.Equal(t, "synchronized", got["mbgOsSysrefGlbStateSysSync.0"].Label)
	require.EqualValues(t, -8, *got["mbgOsSysrefSrcStateOffset.5"].Int)
	require.Equal(t, "ptp01", *got["mbgOsPtpMiscStackAlias.1"].Str)
	require.EqualValues(t, 6, *got["mbgOsPtpDefaultDsClockClass.1"].Uint)
	require.EqualValues(t, 37, *got["mbgOsPtpTimePropDsUTCOffset.1"].Uint)
	require.Equal(t, "00:00:5e:ff:fe:00:53:01", *got["mbgOsPtpDefaultDsClockIdentity.1"].Str)
	require.True(t, IdentifierObjects["mbgOsPtpDefaultDsClockIdentity"])
}

func TestSnapshotMIBSentinelsAreAbsent(t *testing.T) {
	s := walkVariant(t, m400Walk, []string{
		"5597.30.0.1.3.1.2.1", "5597.30.0.1.3.1.3.1", "5597.30.0.1.3.1.4.1", "5597.30.0.1.3.1.5.1",
		"5597.30.0.1.3.1.6.1", "5597.30.0.1.3.1.7.1", "5597.30.0.1.2.1.11.1", "5597.30.0.1.5.0",
	},
		".1.3.6.1.4.1.5597.30.0.1.3.1.2.1 = STRING: \"n/a\"",
		".1.3.6.1.4.1.5597.30.0.1.3.1.3.1 = STRING: \"n/a\"",
		".1.3.6.1.4.1.5597.30.0.1.3.1.4.1 = INTEGER: -1",
		".1.3.6.1.4.1.5597.30.0.1.3.1.5.1 = STRING: \"n/a\"",
		".1.3.6.1.4.1.5597.30.0.1.3.1.6.1 = STRING: \"n/a\"",
		".1.3.6.1.4.1.5597.30.0.1.3.1.7.1 = INTEGER: -1",
		".1.3.6.1.4.1.5597.30.0.1.2.1.11.1 = STRING: \"n/a\"",
		".1.3.6.1.4.1.5597.30.0.1.5.0 = STRING: \"n/a\"")
	rc := build(t, s, ProfileLTNG).Refclocks[0]
	require.Nil(t, rc.Position) // lat/lon "n/a": altitude -1 is not reported either
	require.Nil(t, rc.Tdop)
	require.Nil(t, rc.Pdop)
	require.Nil(t, rc.LeapSecondDate)
	require.Nil(t, rc.GPSUTCOffsetS)

	// no fix (lat/lon "n/a"): altitude is not reported even when numeric
	noFix := walkVariant(t, m400Walk, []string{"5597.30.0.1.3.1.2.1", "5597.30.0.1.3.1.3.1", "5597.30.0.1.5.0"},
		".1.3.6.1.4.1.5597.30.0.1.3.1.2.1 = STRING: \"n/a\"",
		".1.3.6.1.4.1.5597.30.0.1.3.1.3.1 = STRING: \"n/a\"")
	require.Nil(t, build(t, noFix, ProfileLTNG).Refclocks[0].Position)

	// valid fix: altitude -1 m is a real value and is kept
	fix := walkVariant(t, m400Walk, []string{"5597.30.0.1.3.1.4.1"},
		".1.3.6.1.4.1.5597.30.0.1.3.1.4.1 = INTEGER: -1")
	pos := build(t, fix, ProfileLTNG).Refclocks[0].Position
	require.NotNil(t, pos)
	require.EqualValues(t, -1, *pos.AltitudeM)

	// a real altitude is kept, with its unit in the name
	rc = build(t, fixture(t, m400Walk), ProfileLTNG).Refclocks[0]
	require.EqualValues(t, 100, *rc.Position.AltitudeM)
	b, _ := json.Marshal(rc)
	require.Contains(t, string(b), `"altitude_m":100`)
}

func TestRedactPosition(t *testing.T) {
	for _, snap := range []Snapshot{
		build(t, fixture(t, m400Walk), ProfileLTNG),
		build(t, fixture(t, mbgosWalk), ProfileMbgOS),
	} {
		var had bool
		for _, rc := range snap.Refclocks {
			had = had || rc.Position != nil
		}
		require.True(t, had)
		red := snap.RedactPosition()
		for _, rc := range red.Refclocks {
			require.Nil(t, rc.Position)
		}
		// the original is untouched
		had = false
		for _, rc := range snap.Refclocks {
			had = had || rc.Position != nil
		}
		require.True(t, had)
		b, err := json.Marshal(red)
		require.NoError(t, err)
		require.NotContains(t, string(b), "position")
		require.NotContains(t, string(b), "51.0000")
	}
	require.Empty(t, Snapshot{}.RedactPosition().Refclocks)
}

func TestPositionObjectsExist(t *testing.T) {
	for name := range PositionObjects {
		_, ok := ObjectByName(name)
		require.True(t, ok, name)
	}
}

func TestRedactIdentifiers(t *testing.T) {
	for _, snap := range []Snapshot{
		build(t, fixture(t, m400Walk), ProfileLTNG),
		build(t, fixture(t, mbgosWalk), ProfileMbgOS),
	} {
		red := snap.RedactIdentifiers()
		require.Nil(t, red.Device.Serial)
		require.Nil(t, red.Device.Firmware)
		require.Nil(t, red.Device.SysDescr)
		require.Nil(t, red.NTP.Version)
		// non-identifying fields survive
		require.Equal(t, snap.Device.Model, red.Device.Model)
		require.Equal(t, snap.NTP.State, red.NTP.State)
		require.Equal(t, snap.Refclocks, red.Refclocks)
		require.Equal(t, snap.AtNs, red.AtNs)
	}
	m400 := build(t, fixture(t, m400Walk), ProfileLTNG)
	require.NotNil(t, m400.Device.Serial)
	require.NotNil(t, m400.Device.Firmware)
	require.NotNil(t, m400.Device.SysDescr)
	require.NotNil(t, m400.NTP.Version)
	// the original is untouched
	_ = m400.RedactIdentifiers()
	require.Equal(t, "000000000001", *m400.Device.Serial)
	require.Equal(t, "7.10.016", *m400.Device.Firmware)
	require.NotNil(t, m400.Device.SysDescr)
	require.NotNil(t, m400.NTP.Version)
}

func TestRedactIdentifiersJSONLeaksNothing(t *testing.T) {
	snap := build(t, fixture(t, m400Walk), ProfileLTNG)
	b, err := json.Marshal(snap)
	require.NoError(t, err)
	for _, s := range []string{"serial", "7.10.016", "ntpd", "sys_descr", "firmware"} {
		require.Contains(t, string(b), s, "fixture must carry %q for this test to mean anything", s)
	}
	b, err = json.Marshal(snap.RedactIdentifiers())
	require.NoError(t, err)
	for _, s := range []string{"serial", "7.10.016", "ntpd", "sys_descr", "firmware", "000000000001", "Meinberg LANTIME"} {
		require.NotContains(t, string(b), s)
	}
}

func TestIdentifierObjectsExist(t *testing.T) {
	for name := range IdentifierObjects {
		_, ok := ObjectByName(name)
		require.True(t, ok, name)
	}
	// the M400 walk's two serial-like strings
	for oid, want := range map[string]string{
		"1.3.6.1.4.1.5597.30.0.0.3.0": "mbgLtNgSerialNumber",
		"1.3.6.1.4.1.5597.30.0.0.5.0": "mbgLtNgCpuSerialNumber",
		"1.3.6.1.4.1.5597.30.0.0.1.0": "mbgLtNgSnmpSubagentVersion",
	} {
		o, _, ok := Lookup(oid)
		require.True(t, ok, oid)
		require.Equal(t, want, o.Name)
		require.True(t, IdentifierObjects[want], want)
	}
}

// TestIdentifierObjectsCoverNames fails when a string object whose name says
// serial, version, MAC, UUID or identity is neither listed nor deliberately
// excluded, so a new MIB revision cannot silently add an identifier.
func TestIdentifierObjectsCoverNames(t *testing.T) {
	notIdentifiers := map[string]string{
		"mbgLtNgCfgSnmpEnabledVersion": "protocol version selector",
		"mbgLtNgCfgSnmpTrapRecVersion": "protocol version selector",
		"mbgOsPtpPortDsVersionNumber":  "PTP protocol version number",
		"mbgOsNtpSysStateRefId":        "NTP reference id",
		"mbgOsNtpRefclkStateRefId":     "NTP reference id",
		"mbgOsNtpPeerStateRefId":       "NTP reference id",
		"mbgOsSysrefSrcStateId":        "source label",
		"mbgOsSysrefGlbStateMasterRef": "source label",
	}
	for i := range generatedObjects {
		o := &generatedObjects[i]
		if o.Kind != KindString && o.Kind != KindOther {
			continue
		}
		n := strings.ToLower(o.Name)
		match := strings.Contains(n, "serial") || strings.Contains(n, "version") ||
			strings.HasSuffix(n, "mac") || strings.Contains(n, "uuid") ||
			strings.Contains(n, "identity") || strings.HasSuffix(n, "clockid") ||
			strings.Contains(n, "hostname") || strings.Contains(n, "domain") ||
			strings.Contains(n, "contact") || strings.Contains(n, "location")
		if !match || IdentifierObjects[o.Name] {
			continue
		}
		_, excused := notIdentifiers[o.Name]
		require.True(t, excused, "%s looks like an identifier but is not in IdentifierObjects", o.Name)
	}
}
