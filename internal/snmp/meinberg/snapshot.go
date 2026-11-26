package meinberg

// PositionObjects names the MIB objects that carry the device's physical
// position. They must never be shown publicly (see Snapshot.RedactPosition).
var PositionObjects = map[string]bool{
	"mbgLtNgRefclockGpsLatitude":  true,
	"mbgLtNgRefclockGpsLongitude": true,
	"mbgLtNgRefclockGpsAltitude":  true,
	"mbgLtNgRefclockGpsPos":       true,
	"mbgOsReceiverPosition":       true,
	"mbgLtRefGpsPosition":         true,
}

// Snapshot is the JSON-ready state of one device. Pointer fields are nil
// when the device did not return the object, so absent is never zero.
// Counter64 values (the request counters) are decimal strings in JSON.
type Snapshot struct {
	Profile Profile `json:"profile"`
	AtNs    int64   `json:"at_ns,string"`
	Device  Device  `json:"device"`
	// Untested is true for profiles never verified against hardware. Every
	// current profile is verified, so no build sets it; snapshots stored
	// before mbgos was verified still carry it until the next poll.
	Untested  bool       `json:"untested,omitempty"`
	Refclocks []Refclock `json:"refclocks,omitempty"`
	NTP       NTP        `json:"ntp"`

	Clients            *uint64 `json:"clients,omitempty"`
	TodaysClients      *uint64 `json:"todays_clients,omitempty"`
	TotalRequests      *uint64 `json:"total_requests,omitempty,string"`
	RequestsLastMinute *uint64 `json:"requests_last_minute,omitempty,string"`
	RequestsLastHour   *uint64 `json:"requests_last_hour,omitempty,string"`
	RequestsToday      *uint64 `json:"requests_today,omitempty,string"`

	PSU    []PSU   `json:"psu,omitempty"`
	TempC  *int64  `json:"temp_c,omitempty"`
	Links  []Link  `json:"links,omitempty"`
	Alarms *string `json:"alarms,omitempty"`

	// The fields below are filled by the mbgos profile only.

	// Sysref is the global system reference state.
	Sysref *Sysref `json:"sysref,omitempty"`
	// PTP lists the PTP instances (rows of the mbgOsPtp tables).
	PTP []PTPInstance `json:"ptp,omitempty"`
	// LoadAvg is the 1, 5 and 15 minute load average as the host agent
	// reports it (UCD-SNMP-MIB laLoad, decimal strings).
	LoadAvg []string `json:"load_avg,omitempty"`
	// CPULoadPct is the load of each processor over the last minute in
	// percent (HOST-RESOURCES-MIB hrProcessorLoad).
	CPULoadPct []int64 `json:"cpu_load_pct,omitempty"`
}

// Sysref is the global system reference state of a MEINBERG-OS device. The
// accuracy and variance are valid only while a master reference is
// available, so they are nil without one.
type Sysref struct {
	MasterRef *string `json:"master_ref,omitempty"`
	// Accuracy is mbgOsSysrefGlbStateMasterRefAccuracy as reported. The MIB
	// declares UNITS "ns", but a microSync trx reports 6 while its web
	// interface shows an estimated quality of 100 ns, so no unit is claimed.
	Accuracy *int64 `json:"accuracy,omitempty"`
	// Variance is mbgOsSysrefGlbStateMasterRefVariance verbatim: the MIB
	// gives no unit ("master reference variance depending on oscillator
	// type").
	Variance *int64 `json:"variance,omitempty"`
	// SysSync is the mbgOsSysrefGlbStateSysSync label.
	SysSync string `json:"sys_sync,omitempty"`
}

// PTPInstance is one PTP stack instance. Labels are the MIB enum labels
// verbatim. The MIB says every value except Running is invalid while the
// instance is not running, so only Running and Interface are set then. The
// clock and port identities are MAC-derived identifiers (see
// RedactIdentifiers).
type PTPInstance struct {
	Index              int64   `json:"index"`
	Running            string  `json:"running"`
	Interface          *string `json:"interface,omitempty"`
	PortState          string  `json:"port_state,omitempty"`
	ClockClass         *int64  `json:"clock_class,omitempty"`
	ClockAccuracy      string  `json:"clock_accuracy,omitempty"`
	UTCOffsetS         *int64  `json:"utc_offset_s,omitempty"` // TAI - UTC, MIB: seconds
	UTCOffsetValid     string  `json:"utc_offset_valid,omitempty"`
	TimeTraceable      string  `json:"time_traceable,omitempty"`
	FrequencyTraceable string  `json:"frequency_traceable,omitempty"`
	TimeSource         string  `json:"time_source,omitempty"`
	UnicastSlaves      *int64  `json:"unicast_slaves,omitempty"`

	ClockIdentity      *string `json:"clock_identity,omitempty"`
	PortIdentity       *string `json:"port_identity,omitempty"`
	GMClockIdentity    *string `json:"gm_clock_identity,omitempty"`
	ParentPortIdentity *string `json:"parent_port_identity,omitempty"`
}

// Device identifies the device. Model is nil: no Meinberg MIB object states
// a chassis model; per-refclock models are in Refclock.Model.
type Device struct {
	Model    *string `json:"model,omitempty"`
	Firmware *string `json:"firmware,omitempty"`
	Serial   *string `json:"serial,omitempty"`
	SysDescr *string `json:"sys_descr,omitempty"`
}

// Refclock is one reference clock. Labels are the MIB enum labels verbatim
// ("unknown (N)" for undocumented values). Substate is shown next to
// ActiveFamily so a UI can name the active source even when ActiveFamily is
// unclassified.
type Refclock struct {
	Index        int64  `json:"index"`
	Model        string `json:"model,omitempty"`
	Family       Family `json:"family"`
	FamilySource string `json:"family_source,omitempty"`
	ActiveFamily Family `json:"active_family"`
	Usage        string `json:"usage,omitempty"`
	State        string `json:"state,omitempty"`
	Substate     string `json:"substate,omitempty"`

	// Interpreted only for the families the MIB DESCRIPTION names.
	SatsGood          *int64 `json:"sats_good,omitempty"`
	SatsInView        *int64 `json:"sats_in_view,omitempty"`
	PZFCorrelationPct *int64 `json:"pzf_correlation_pct,omitempty"`
	FieldStrengthPct  *int64 `json:"field_strength_pct,omitempty"`

	Tdop          *string `json:"tdop,omitempty"`
	Pdop          *string `json:"pdop,omitempty"`
	GPSUTCOffsetS *int64  `json:"gps_utc_offset_s,omitempty"` // MIB UNITS "sec"
	// LeapSecondDate is the leap second date string (ltng only).
	LeapSecondDate *string `json:"leap_second_date,omitempty"`
	// LeapAnnounced is the receiver's leap announcement label: yes, no or
	// noData (mbgos only).
	LeapAnnounced *string   `json:"leap_announced,omitempty"`
	Position      *Position `json:"position,omitempty"`
}

// Position is the receiver position as the device reports it. AltitudeM is
// in metres (MIB UNITS "m"); the latitude and longitude strings carry no
// UNITS clause and are shown verbatim. A position exists only
// with a latitude and longitude ("n/a" is absent); AltitudeM is only part of
// such a position, and -1 m is kept as measured.
type Position struct {
	Latitude  *string `json:"latitude,omitempty"`
	Longitude *string `json:"longitude,omitempty"`
	AltitudeM *int64  `json:"altitude_m,omitempty"`
	Text      *string `json:"text,omitempty"`
}

// NTP is the device's NTP daemon state. RefclockOffsetNs is exact.
type NTP struct {
	State            string  `json:"state,omitempty"`
	Stratum          *int64  `json:"stratum,omitempty"`
	RefclockName     *string `json:"refclock_name,omitempty"`
	RefclockOffsetNs *int64  `json:"refclock_offset_ns,omitempty"`
	Version          *string `json:"version,omitempty"`
	// RefclockIndex is the mbgOsNtpRefclkStateTable row the offset comes
	// from (mbgos only); its metric is stored under that index.
	RefclockIndex *int64 `json:"refclock_index,omitempty"`
}

// The metrics that hold a device's refclock offset as exact integer ns,
// written on every poll: the LTNG string (ms) parsed by the poller, and the
// MEINBERG-OS integer (MIB UNITS "ns", stored as is).
const (
	RefclockOffsetKeyLTNG  = "mbgLtNgNtpRefclockOffset"
	RefclockOffsetKeyMbgOS = "mbgOsNtpRefclkOffset"
)

// RefclockOffsetMetric returns the metric key and index of the device's
// refclock offset series for the snapshot's profile; ok is false when the
// profile or snapshot names none.
func (s Snapshot) RefclockOffsetMetric() (key, idx string, ok bool) {
	switch s.Profile {
	case ProfileLTNG:
		return RefclockOffsetKeyLTNG, "0", true
	case ProfileMbgOS:
		if s.NTP.RefclockIndex != nil {
			return RefclockOffsetKeyMbgOS, idxStr(*s.NTP.RefclockIndex), true
		}
	}
	return "", "", false
}

// PSU is one power supply.
type PSU struct {
	Index  int64  `json:"index"`
	Status string `json:"status"`
}

// Link is one Ethernet port link. Name is the interface name (mbgos only,
// from IF-MIB; Index is then the ifIndex).
type Link struct {
	Index int64  `json:"index"`
	Name  string `json:"name,omitempty"`
	State string `json:"state"`
}

// BuildSnapshot interprets a Poll.
func BuildSnapshot(p Poll) Snapshot {
	switch p.Profile {
	case ProfileLTNG:
		return buildLTNG(p)
	case ProfileMbgOS:
		return buildMbgOS(p)
	case ProfileLT:
		return buildLT(p)
	}
	return Snapshot{Profile: p.Profile, AtNs: p.AtNs}
}

// RedactPosition returns a copy of s with every position field cleared. The
// receiver and its slices are not modified.
func (s Snapshot) RedactPosition() Snapshot {
	if s.Refclocks == nil {
		return s
	}
	rcs := make([]Refclock, len(s.Refclocks))
	copy(rcs, s.Refclocks)
	for i := range rcs {
		rcs[i].Position = nil
	}
	s.Refclocks = rcs
	return s
}

// IdentifierObjects names the MIB objects that identify a device: serial
// numbers, firmware, software and agent version strings (they reveal the
// patch level), MAC addresses, UUIDs and PTP clock or port identities. They
// must never be shown publicly (see Snapshot.RedactIdentifiers).
var IdentifierObjects = map[string]bool{
	// LTNG serial numbers
	"mbgLtNgSerialNumber":        true,
	"mbgLtNgCpuSerialNumber":     true,
	"mbgLtNgClusterMasterSerial": true,
	"mbgLtNgCfgVP100Display1SN":  true,
	"mbgLtNgCfgVP100Display2SN":  true,
	// LT (legacy) serial numbers
	"mbgLtCfgVP100Display1SN": true,
	"mbgLtCfgVP100Display2SN": true,
	// firmware, software and agent versions
	"mbgLtNgFirmwareVersion":     true,
	"mbgLtFirmwareVersion":       true,
	"mbgLtFirmwareVersionVal":    true,
	"mbgLtNgNtpVersion":          true,
	"mbgLtNtpVersion":            true,
	"mbgLtNgSnmpSubagentVersion": true,
	// MAC addresses and UUIDs
	"mbgLtNgPtpGrandmasterMac":  true,
	"mbgLtNgPtpLocalMac":        true,
	"mbgLtNgPtpGrandmasterUuid": true,
	"mbgLtNgCfgPhysicalIfMac":   true,
	"mbgLtNgCfgVirtualIfMac":    true,
	// host names, domains, SNMP contact and location (identify the host/site)
	"mbgLtNgCfgEthernetHostname":            true,
	"mbgLtNgCfgEthernetDomain":              true,
	"mbgLtNgCfgPtpHostname":                 true,
	"mbgLtNgCfgPtpDomainname":               true,
	"mbgLtNgCfgVirtualIfIpv4DomainFromDhcp": true,
	"mbgLtNgCfgSnmpContact":                 true,
	"mbgLtNgCfgSnmpLocation":                true,
	"mbgLtCfgHostname":                      true,
	"mbgLtCfgDomainname":                    true,
	"mbgLtCfgSNMPContact":                   true,
	"mbgLtCfgSNMPLocation":                  true,
	// PTP clock and port identities (EUI-64, usually derived from a MAC)
	"mbgOsPtpDefaultDsClockIdentity": true,
	"mbgOsPtpParentDsGmClockId":      true,
	"mbgOsPtpParentDsPortIdentity":   true,
	"mbgOsPtpPortDsPortIdentity":     true,
}

// RedactIdentifiers returns a copy of s with every device identifier field
// cleared: serial, firmware, sysDescr, the NTP daemon version and the PTP
// clock and port identities. The receiver and its slices are not modified.
func (s Snapshot) RedactIdentifiers() Snapshot {
	s.Device.Serial = nil
	s.Device.Firmware = nil
	s.Device.SysDescr = nil
	s.NTP.Version = nil
	if s.PTP != nil {
		ptp := make([]PTPInstance, len(s.PTP))
		copy(ptp, s.PTP)
		for i := range ptp {
			ptp[i].ClockIdentity, ptp[i].PortIdentity = nil, nil
			ptp[i].GMClockIdentity, ptp[i].ParentPortIdentity = nil, nil
		}
		s.PTP = ptp
	}
	return s
}
