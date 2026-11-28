package deviceapi

// Snapshot is the decoded state of one poll, stored unredacted as JSON
// (device_api_latest). Every part is optional: a device that does not
// report it leaves it out. The parts are the public data groups: the
// public API removes the groups the administrator made private
// (Redact), the position unless the server's position flag shows it, and
// the identifiers unless its identifier flag does.
type Snapshot struct {
	Module      string       `json:"module,omitempty"` // the state/modules key read, e.g. "clk1"
	Receiver    *Receiver    `json:"receiver,omitempty"`
	Antenna     *Antenna     `json:"antenna,omitempty"`
	Position    *Position    `json:"position,omitempty"`
	System      *System      `json:"system,omitempty"`
	Skyplot     *Skyplot     `json:"skyplot,omitempty"`
	Identifiers *Identifiers `json:"identifiers,omitempty"`
}

// Receiver is the GNSS receiver and the clock it disciplines.
type Receiver struct {
	Model         string `json:"model,omitempty"`          // e.g. GNS183
	OperationMode string `json:"operation_mode,omitempty"` // e.g. NORMAL OPERATION
	// ClockState and ClockStateDetails are the global reference state
	// (state/references global), e.g. LOCKED and "Clock synchronized".
	ClockState        string   `json:"clock_state,omitempty"`
	ClockStateDetails []string `json:"clock_state_details,omitempty"`
	// EstimatedQuality is the device's text ("100 ns"); EstimatedQualityNs
	// the same parsed, when it parses.
	EstimatedQuality   string      `json:"estimated_quality,omitempty"`
	EstimatedQualityNs *float64    `json:"estimated_quality_ns,omitempty"`
	MasterRef          string      `json:"master_ref,omitempty"`
	MasterRefType      string      `json:"master_ref_type,omitempty"`
	HoldoverState      string      `json:"holdover_state,omitempty"`
	Oscillator         *Oscillator `json:"oscillator,omitempty"`
	Satellites         *Satellites `json:"satellites,omitempty"`
}

// Oscillator is the disciplined oscillator.
type Oscillator struct {
	Type string `json:"type,omitempty"` // e.g. OCXO HQ
	// WarmedUp is set from the clock state details ("Oscillator warmed
	// up"); nil when the device says nothing either way.
	WarmedUp *bool `json:"warmed_up,omitempty"`
	// DAC values of the steering, as the device reports them (no unit).
	DACFine        *int `json:"dac_fine,omitempty"`
	DACCalibration *int `json:"dac_calibration,omitempty"`
}

// Satellites are the receiver's counts per constellation.
type Satellites struct {
	TotalInView *int    `json:"total_in_view,omitempty"`
	TotalUsed   *int    `json:"total_used,omitempty"`
	Systems     []SatSy `json:"systems,omitempty"`
}

// SatSy is one constellation: in view, used and the numbers of the
// satellites used.
type SatSy struct {
	Type    string `json:"type"` // GPS, GLONASS, GALILEO, BEIDOU, ...
	InView  int    `json:"in_view"`
	Used    int    `json:"used"`
	UsedIDs []int  `json:"used_ids"`
}

// Antenna is the GNSS antenna and its supply.
type Antenna struct {
	// Status is "OK", "short circuit" or "disconnected", from the
	// receiver's flags (short circuit wins).
	Status       string `json:"status"`
	Connected    *bool  `json:"connected,omitempty"`
	ShortCircuit *bool  `json:"short_circuit,omitempty"`
	// Details are the antenna's own reports (one per antenna).
	Details []AntennaDetail `json:"details,omitempty"`
}

// AntennaDetail is what a smart antenna reports. Units are those the
// device's web interface shows: °C, V, mA; delays and frequencies are the
// device's texts.
type AntennaDetail struct {
	Status           string   `json:"status,omitempty"`
	TempC            *float64 `json:"temp_c,omitempty"`
	SupplyVoltageV   *float64 `json:"supply_voltage_v,omitempty"`
	SupplyCurrentMA  *float64 `json:"supply_current_ma,omitempty"`
	Delays           []string `json:"delays,omitempty"` // per band, e.g. "22 ns"
	GainsDB          []int    `json:"gains_db,omitempty"`
	CenterFrequency  string   `json:"center_frequency,omitempty"`
	OutputFrequency  string   `json:"output_frequency,omitempty"`
	SoftwareRevision string   `json:"software_revision,omitempty"`
}

// Position is the receiver's position (WGS84).
type Position struct {
	LatitudeDeg  *float64 `json:"latitude_deg,omitempty"`
	LongitudeDeg *float64 `json:"longitude_deg,omitempty"`
	AltitudeM    *float64 `json:"altitude_m,omitempty"`
	Text         string   `json:"text,omitempty"`
}

// System is the device itself.
type System struct {
	Model         string    `json:"model,omitempty"` // e.g. microSync TRX200
	CPUPct        *float64  `json:"cpu_pct,omitempty"`
	RAMPct        *float64  `json:"ram_pct,omitempty"` // used share of RAM
	RAMSizeMB     *float64  `json:"ram_size_mb,omitempty"`
	Load          []float64 `json:"load,omitempty"` // 1, 5, 15 min
	UptimeS       *int64    `json:"uptime_s,omitempty"`
	PowerSupplies []PSU     `json:"power_supplies,omitempty"`
	PSUFailed     *int      `json:"psu_failed,omitempty"`
}

// PSU is one power supply's state as the device words it.
type PSU struct {
	Index int    `json:"index"`
	State string `json:"state"`
}

// Skyplot is the satellite geometry of the latest poll.
type Skyplot struct {
	Satellites []SkySat `json:"satellites"`
}

// SkySat is one tracked satellite: constellation and number, azimuth and
// elevation in degrees, carrier-to-noise density in dB-Hz, locked or not,
// and the pseudorange residual as the device reports it (raw: the unit is
// not documented).
type SkySat struct {
	System       string `json:"system"`
	SV           int    `json:"sv"`
	AzimuthDeg   int    `json:"azimuth_deg"`
	ElevationDeg int    `json:"elevation_deg"`
	CN0DBHz      int    `json:"cn0_dbhz"`
	Locked       bool   `json:"locked"`
	PRRes        *int   `json:"pr_res,omitempty"`
}

// Identifiers reveal the exact unit and its patch level.
type Identifiers struct {
	ReceiverFirmware string   `json:"receiver_firmware,omitempty"`
	ReceiverFPGA     string   `json:"receiver_fpga,omitempty"`
	ReceiverSerial   string   `json:"receiver_serial,omitempty"`
	SystemSerial     string   `json:"system_serial,omitempty"`
	AntennaSerials   []string `json:"antenna_serials,omitempty"`
}

// Groups are the public data groups. SignalEnv is the signal environment
// analysis (internal/gnssenv): it is not part of the snapshot but decides
// the gnss-env endpoint and its metric keys.
type Groups struct {
	Receiver, Antenna, System, Skyplot, SignalEnv bool
	Position, Identifiers                         bool
}

// Redact returns the snapshot with every group not in show removed.
func (s Snapshot) Redact(show Groups) Snapshot {
	if !show.Receiver {
		s.Receiver = nil
	}
	if !show.Antenna {
		s.Antenna = nil
	}
	if !show.System {
		s.System = nil
	}
	if !show.Skyplot {
		s.Skyplot = nil
	}
	if !show.Position {
		s.Position = nil
	}
	if !show.Identifiers {
		s.Identifiers = nil
	}
	return s
}

// Metric keys of the numeric series (device_api_metric), with the group
// that decides whether the public API may serve them.
const (
	MetricAntennaTempC     = "antenna_temp_c"
	MetricAntennaVoltageV  = "antenna_voltage_v"
	MetricAntennaCurrentMA = "antenna_current_ma"
	MetricSatsInView       = "sats_in_view" // idx: constellation (lower case) or "total"
	MetricSatsUsed         = "sats_used"
	MetricEstQualityNs     = "est_quality_ns"
	MetricOscDACFine       = "osc_dac_fine"
	MetricCPUPct           = "cpu_pct"
	MetricRAMPct           = "ram_pct"
	MetricCN0Mean          = "cn0_mean"   // idx: constellation; mean C/N0 of locked satellites
	MetricSkyLocked        = "sky_locked" // idx: constellation; locked satellites in the skyplot
	// MetricInterferenceDB is the signal environment's interference index
	// (internal/gnssenv), idx: frequency group in lower case (l1, g1, b1).
	MetricInterferenceDB = "gnss_interference_db"
	// The receiver position, for the position jump hint only (never served).
	MetricPosLatDeg = "pos_lat_deg"
	MetricPosLonDeg = "pos_lon_deg"
	MetricPosAltM   = "pos_alt_m"
)

// MetricGroup names the group of each metric key.
var MetricGroup = map[string]string{
	MetricAntennaTempC: "antenna", MetricAntennaVoltageV: "antenna", MetricAntennaCurrentMA: "antenna",
	MetricSatsInView: "receiver", MetricSatsUsed: "receiver", MetricEstQualityNs: "receiver", MetricOscDACFine: "receiver",
	MetricCPUPct: "system", MetricRAMPct: "system",
	MetricCN0Mean: "skyplot", MetricSkyLocked: "skyplot",
	MetricInterferenceDB: "signal_env",
	MetricPosLatDeg:      "position_internal", MetricPosLonDeg: "position_internal", MetricPosAltM: "position_internal",
}

// Allowed reports whether a metric's group is public under show.
func (show Groups) Allowed(key string) bool {
	switch MetricGroup[key] {
	case "antenna":
		return show.Antenna
	case "receiver":
		return show.Receiver
	case "system":
		return show.System
	case "skyplot":
		return show.Skyplot
	case "signal_env":
		return show.SignalEnv
	}
	return false
}
