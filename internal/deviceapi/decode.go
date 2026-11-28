package deviceapi

import (
	"encoding/json"
	"errors"
	"math"
	"sort"
	"strconv"
	"strings"

	"sixtopia.net/ticktrace/internal/store"
)

// Raw is the undecoded data of one poll: the "data" members of the three
// state paths and of the satellite position query. A part that could not
// be read is nil.
type Raw struct {
	Modules, References, System, SatPositions json.RawMessage
}

// The decoder reads the JSON through loose accessors: a field of an
// unexpected type is treated as absent, never as an error, so one changed
// field in a firmware update costs that field only.
type jobj map[string]json.RawMessage

func object(raw json.RawMessage) jobj {
	var m jobj
	if json.Unmarshal(raw, &m) != nil {
		return nil
	}
	return m
}

func (m jobj) obj(k string) jobj { return object(m[k]) }

func (m jobj) arr(k string) []json.RawMessage {
	var a []json.RawMessage
	if json.Unmarshal(m[k], &a) != nil {
		return nil
	}
	return a
}

func (m jobj) num(k string) *float64 {
	var f float64
	if json.Unmarshal(m[k], &f) != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return nil
	}
	return &f
}

func (m jobj) intp(k string) *int {
	f := m.num(k)
	if f == nil || *f != math.Trunc(*f) || math.Abs(*f) > 1<<31 {
		return nil
	}
	i := int(*f)
	return &i
}

func (m jobj) str(k string) string {
	var s string
	if json.Unmarshal(m[k], &s) != nil {
		return ""
	}
	return strings.TrimSpace(s)
}

func (m jobj) boolp(k string) *bool {
	var b bool
	if json.Unmarshal(m[k], &b) != nil {
		return nil
	}
	return &b
}

func (m jobj) strs(k string) []string {
	var out []string
	for _, r := range m.arr(k) {
		var s string
		if json.Unmarshal(r, &s) == nil && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

func (m jobj) ints(k string) []int {
	out := []int{}
	for _, r := range m.arr(k) {
		var f float64
		if json.Unmarshal(r, &f) == nil && f == math.Trunc(f) {
			out = append(out, int(f))
		}
	}
	return out
}

// ErrNoReceiver is returned when state/modules has no module with a
// receiver.
var ErrNoReceiver = errors.New("state/modules: no module with a receiver")

// ReceiverModule returns the first module key (in sorted order) of
// state/modules that has a receiver, e.g. "clk1".
func ReceiverModule(modules json.RawMessage) (string, error) {
	m := object(modules)
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if _, ok := SatellitePositionsPath(k); ok && m.obj(k).obj("receiver") != nil {
			return k, nil
		}
	}
	return "", ErrNoReceiver
}

// Decode turns the raw parts into a snapshot and the numeric series of the
// poll.
func Decode(r Raw, module string) (Snapshot, []store.DeviceAPIMetricRow) {
	s := Snapshot{Module: module}
	var ms []store.DeviceAPIMetricRow
	add := func(key, idx string, v *float64) {
		if v != nil {
			ms = append(ms, store.DeviceAPIMetricRow{Key: key, Idx: idx, Value: *v})
		}
	}

	mod := object(r.Modules).obj(module)
	rcv := mod.obj("receiver")
	glob := object(r.References).obj("global")
	if rcv != nil || glob != nil {
		rv := &Receiver{
			Model:             mod.obj("system").obj("hardware").str("modelName"),
			OperationMode:     rcv.obj("satellites").str("operationMode"),
			ClockState:        glob.str("clockState"),
			ClockStateDetails: glob.strs("clockStateDetails"),
			EstimatedQuality:  glob.str("estimatedTimeQuality"),
			MasterRef:         glob.str("masterRef"),
			MasterRefType:     glob.str("masterRefType"),
			HoldoverState:     glob.str("holdoverState"),
		}
		if ns, ok := ParseDurationNs(rv.EstimatedQuality); ok {
			rv.EstimatedQualityNs = &ns
			add(MetricEstQualityNs, "", &ns)
		}
		osc := &Oscillator{Type: glob.str("oscillatorType")}
		if osc.Type == "" {
			osc.Type = mod.obj("system").obj("hardware").str("oscillatorType")
		}
		for _, d := range rv.ClockStateDetails {
			l := strings.ToLower(d)
			if strings.Contains(l, "oscillator") && strings.Contains(l, "warm") {
				w := !strings.Contains(l, "not")
				osc.WarmedUp = &w
			}
		}
		if o := rcv.obj("oscillator"); o != nil {
			osc.DACFine, osc.DACCalibration = o.intp("dacFineValue"), o.intp("dacCalibrationValue")
			if osc.DACFine != nil {
				v := float64(*osc.DACFine)
				add(MetricOscDACFine, "", &v)
			}
		}
		if *osc != (Oscillator{}) {
			rv.Oscillator = osc
		}
		if sat := rcv.obj("satellites"); sat != nil {
			ss := &Satellites{TotalInView: sat.intp("totalInView"), TotalUsed: sat.intp("totalUsed")}
			for _, raw := range sat.arr("systems") {
				sy := object(raw)
				t := sy.str("type")
				iv, used := sy.intp("inView"), sy.intp("used")
				if t == "" || iv == nil || used == nil {
					continue
				}
				ss.Systems = append(ss.Systems, SatSy{Type: t, InView: *iv, Used: *used, UsedIDs: sy.ints("usedIDs")})
				fi, fu := float64(*iv), float64(*used)
				add(MetricSatsInView, strings.ToLower(t), &fi)
				add(MetricSatsUsed, strings.ToLower(t), &fu)
			}
			if ss.TotalInView != nil {
				v := float64(*ss.TotalInView)
				add(MetricSatsInView, "total", &v)
			}
			if ss.TotalUsed != nil {
				v := float64(*ss.TotalUsed)
				add(MetricSatsUsed, "total", &v)
			}
			rv.Satellites = ss
		}
		s.Receiver = rv
	}

	if ant := rcv.obj("antenna"); ant != nil {
		a := &Antenna{Connected: ant.boolp("isConnected"), ShortCircuit: ant.boolp("hasShortCircuit")}
		switch {
		case a.ShortCircuit != nil && *a.ShortCircuit:
			a.Status = "short circuit"
		case a.Connected != nil && !*a.Connected:
			a.Status = "disconnected"
		case a.Connected != nil:
			a.Status = "OK"
		}
		ids := &Identifiers{}
		for i, raw := range ant.arr("details") {
			d := object(raw)
			ad := AntennaDetail{
				Status: d.str("status"), TempC: antennaTemp(d),
				SupplyVoltageV: d.num("supplyVoltage"), SupplyCurrentMA: d.num("supplyCurrent"),
				CenterFrequency: d.str("centerFrequency"), OutputFrequency: d.str("outputFrequency"),
				SoftwareRevision: d.str("softwareRevision"),
			}
			for _, k := range []string{"delay0Str", "delay1Str"} {
				if v := d.str(k); v != "" {
					ad.Delays = append(ad.Delays, v)
				}
			}
			for _, k := range []string{"gain0", "gain1"} {
				if v := d.intp(k); v != nil {
					ad.GainsDB = append(ad.GainsDB, *v)
				}
			}
			if sn := d.str("serialNumber"); sn != "" {
				ids.AntennaSerials = append(ids.AntennaSerials, sn)
			}
			if i == 0 { // the series follow the first antenna
				add(MetricAntennaTempC, "", ad.TempC)
				add(MetricAntennaVoltageV, "", ad.SupplyVoltageV)
				add(MetricAntennaCurrentMA, "", ad.SupplyCurrentMA)
			}
			a.Details = append(a.Details, ad)
		}
		if a.Status == "" && len(a.Details) > 0 {
			a.Status = a.Details[0].Status
		}
		s.Antenna = a
		s.Identifiers = ids
	}

	if pos := rcv.obj("position"); pos != nil {
		p := &Position{LatitudeDeg: pos.obj("latitude").num("decimal"), LongitudeDeg: pos.obj("longitude").num("decimal"),
			AltitudeM: pos.num("altitude"), Text: pos.str("brief")}
		if *p != (Position{}) {
			s.Position = p
		}
		// The position series feed the signal environment's position jump
		// hint only; they are never served (no public group).
		if p.LatitudeDeg != nil && p.LongitudeDeg != nil && math.Abs(*p.LatitudeDeg) <= 90 && math.Abs(*p.LongitudeDeg) <= 180 &&
			!(*p.LatitudeDeg == 0 && *p.LongitudeDeg == 0) {
			add(MetricPosLatDeg, "", p.LatitudeDeg)
			add(MetricPosLonDeg, "", p.LongitudeDeg)
			add(MetricPosAltM, "", p.AltitudeM)
		}
	}

	ids := s.Identifiers
	if ids == nil {
		ids = &Identifiers{}
	}
	if sys := mod.obj("system"); sys != nil {
		ids.ReceiverFirmware = sys.obj("firmware").str("versionLegacy")
		ids.ReceiverFPGA = sys.obj("firmware").str("fpgaVersionLegacy")
		ids.ReceiverSerial = sys.obj("hardware").str("serialNumber")
	}

	if sys := object(r.System); sys != nil {
		ids.SystemSerial = sys.obj("hardware").str("serialNumber")
		sy := &System{Model: sys.obj("hardware").str("modelName")}
		res := sys.obj("resources")
		sy.CPUPct = res.num("cpuUtilization")
		add(MetricCPUPct, "", sy.CPUPct)
		size, free := res.num("ramSize"), res.num("ramFree")
		if size != nil && free != nil && *size > 0 && *free >= 0 && *free <= *size {
			pct := math.Round((*size-*free)/(*size)*1000) / 10
			sy.RAMPct, sy.RAMSizeMB = &pct, size
			add(MetricRAMPct, "", &pct)
		}
		for _, k := range []string{"load1M", "load5M", "load15M"} {
			if v := res.num(k); v != nil {
				sy.Load = append(sy.Load, *v)
			}
		}
		if up := res.num("uptimeSec"); up != nil && *up >= 0 {
			u := int64(*up)
			sy.UptimeS = &u
		}
		ps := sys.obj("powerSupplies")
		for _, raw := range ps.arr("list") {
			p := object(raw)
			if i := p.intp("index"); i != nil {
				sy.PowerSupplies = append(sy.PowerSupplies, PSU{Index: *i, State: p.str("state")})
			}
		}
		sy.PSUFailed = ps.intp("failed")
		s.System = sy
	}
	if !ids.empty() {
		s.Identifiers = ids
	} else {
		s.Identifiers = nil
	}

	if sky, ok := decodeSkyplot(r.SatPositions); ok {
		s.Skyplot = sky
		type agg struct{ sum, n float64 }
		per := map[string]*agg{}
		for _, st := range sky.Satellites {
			k := strings.ToLower(st.System)
			if per[k] == nil {
				per[k] = &agg{}
			}
			if st.Locked {
				per[k].sum += float64(st.CN0DBHz)
				per[k].n++
			}
		}
		keys := make([]string, 0, len(per))
		for k := range per {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			a := per[k]
			n := a.n
			add(MetricSkyLocked, k, &n)
			if a.n > 0 {
				m := math.Round(a.sum/a.n*10) / 10
				add(MetricCN0Mean, k, &m)
			}
		}
	}
	return s, ms
}

func (i *Identifiers) empty() bool {
	return i.ReceiverFirmware == "" && i.ReceiverFPGA == "" && i.ReceiverSerial == "" && i.SystemSerial == "" &&
		len(i.AntennaSerials) == 0
}

// antennaTemp is the antenna board temperature in °C: the device's
// boardTemperature, or else tempVal × 10^−tempExp (the pair it is derived
// from: tempVal 150 with tempExp 2 is 1.5 °C).
func antennaTemp(d jobj) *float64 {
	if t := d.num("boardTemperature"); t != nil {
		return t
	}
	v, e := d.num("tempVal"), d.intp("tempExp")
	if v == nil || e == nil || *e < -9 || *e > 9 {
		return nil
	}
	t := math.Round(*v*math.Pow10(-*e)*1000) / 1000
	return &t
}

// decodeSkyplot reads the satellite position query's output. The output
// sits under "output" (or directly in "data"); the client already removed
// "data".
func decodeSkyplot(raw json.RawMessage) (*Skyplot, bool) {
	if raw == nil {
		return nil, false
	}
	m := object(raw)
	if out := m.obj("output"); out != nil {
		m = out
	}
	if _, ok := m["satellites"]; !ok {
		return nil, false
	}
	sky := &Skyplot{Satellites: []SkySat{}}
	for _, r := range m.arr("satellites") {
		s := object(r)
		sv, az, el, cn := s.intp("svno"), s.intp("azimuth"), s.intp("elevation"), s.intp("cn-ratio")
		t := s.str("type")
		if t == "" || sv == nil || az == nil || el == nil || *az < 0 || *az > 360 || *el < -90 || *el > 90 {
			continue
		}
		st := SkySat{System: t, SV: *sv, AzimuthDeg: *az % 360, ElevationDeg: *el}
		if cn != nil && *cn >= 0 && *cn <= 255 {
			st.CN0DBHz = *cn
		}
		if l := s.boolp("is-locked"); l != nil {
			st.Locked = *l
		}
		// pr-residual: an integer whose unit the API does not document
		// (u-blox receivers report 0.1 m); kept raw.
		st.PRRes = s.intp("pr-residual")
		sky.Satellites = append(sky.Satellites, st)
	}
	sort.SliceStable(sky.Satellites, func(i, j int) bool {
		a, b := sky.Satellites[i], sky.Satellites[j]
		if a.System != b.System {
			return a.System < b.System
		}
		return a.SV < b.SV
	})
	return sky, true
}

// ParseDurationNs parses a device duration text such as "100 ns",
// "1.5 us", "2 µs", "3 ms" or "1 s" into nanoseconds.
func ParseDurationNs(s string) (float64, bool) {
	f := strings.Fields(strings.TrimSpace(s))
	if len(f) == 0 || len(f) > 2 {
		return 0, false
	}
	num, unit := f[0], ""
	if len(f) == 2 {
		unit = f[1]
	} else {
		i := strings.IndexFunc(num, func(r rune) bool { return (r < '0' || r > '9') && r != '.' && r != '-' && r != '+' })
		if i > 0 {
			num, unit = num[:i], num[i:]
		}
	}
	v, err := strconv.ParseFloat(num, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	mult := map[string]float64{"ns": 1, "us": 1e3, "µs": 1e3, "μs": 1e3, "ms": 1e6, "s": 1e9}[strings.ToLower(unit)]
	if mult == 0 {
		return 0, false
	}
	return v * mult, true
}
