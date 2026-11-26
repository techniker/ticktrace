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
}

// PSU is one power supply.
type PSU struct {
	Index  int64  `json:"index"`
	Status string `json:"status"`
}

// Link is one Ethernet port link.
type Link struct {
	Index int64  `json:"index"`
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
// cleared: serial, firmware, sysDescr and the NTP daemon version. The
// receiver is not modified.
func (s Snapshot) RedactIdentifiers() Snapshot {
	s.Device.Serial = nil
	s.Device.Firmware = nil
	s.Device.SysDescr = nil
	s.NTP.Version = nil
	return s
}
