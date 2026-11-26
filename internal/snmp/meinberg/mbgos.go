package meinberg

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"sixtopia.net/ticktrace/internal/snmp"
)

// Walk roots for MEINBERG-OS, derived from column OIDs by dropping arcs
// (generated constants cover scalars and columns only).
var (
	osNtpSysState = trimArcs(OIDMbgOsNtpSysStateMain, 1)
	osNtpRefclk   = trimArcs(OIDMbgOsNtpRefclkStateValid, 3)
	osReceiver    = trimArcs(OIDMbgOsReceiverState, 2)
	osSysrefGlb   = trimArcs(OIDMbgOsSysrefGlbStateMasterRef, 1)
	osSysrefSrc   = trimArcs(OIDMbgOsSysrefSrcStateId, 3)
	osSlot        = trimArcs(OIDMbgOsSlotState, 2)
	osPtp         = trimArcs(OIDMbgOsPtpMiscRunning, 4)
)

// osPower is a power supply group a microSync trx returns below the
// MEINBERG-OS root, which the published MEINBERG-OS-MIB (2020-03-10) does
// not define. Observed on that unit (firmware not exposed over SNMP):
//
//	.1.3.6.1.4.1.5597.7.2.6.1.1.0 = Gauge32: 2
//	.1.3.6.1.4.1.5597.7.2.6.1.2.0 = Gauge32: 2
//	.1.3.6.1.4.1.5597.7.2.6.1.3.0 = Gauge32: 0
//	.1.3.6.1.4.1.5597.7.2.6.1.4.0 = Gauge32: 2
//	.1.3.6.1.4.1.5597.7.2.6.1.5.0 = Gauge32: 0
//	.1.3.6.1.4.1.5597.7.2.6.1.6.0 = INTEGER: 3
//	.1.3.6.1.4.1.5597.7.2.6.1.7.0 = STRING: "Power OK"
//	.1.3.6.1.4.1.5597.7.2.6.1.8.0 = INTEGER: 3
//	.1.3.6.1.4.1.5597.7.2.6.1.9.0 = STRING: "Power OK"
//
// Only the status texts are interpreted: each text scalar, in OID order, is
// one power supply's status as the device words it. The numbers have no
// documented meaning and are stored under their raw OID, not shown.
const osPower = "1.3.6.1.4.1.5597.7.2.6"

// Columns of the standard MIBs the microSync's net-snmp agent serves, walked
// one column at a time so that nothing else of those tables is read: no
// interface addresses (ifPhysAddress, ipAddrTable) and no traffic counters.
const (
	oidIfDescr         = "1.3.6.1.2.1.2.2.1.2"     // IF-MIB ifDescr
	oidIfType          = "1.3.6.1.2.1.2.2.1.3"     // IF-MIB ifType
	oidIfOperStatus    = "1.3.6.1.2.1.2.2.1.8"     // IF-MIB ifOperStatus
	oidIfName          = "1.3.6.1.2.1.31.1.1.1.1"  // IF-MIB ifName
	oidHrProcessorLoad = "1.3.6.1.2.1.25.3.3.1.2"  // HOST-RESOURCES-MIB, percent over the last minute
	oidLaLoad          = "1.3.6.1.4.1.2021.10.1.3" // UCD-SNMP-MIB laLoad, DisplayString
)

// physicalIfTypes are the IANAifType values of physical Ethernet ports;
// loopback, tunnel and other virtual interfaces have other types.
var physicalIfTypes = map[int64]bool{6: true, 62: true, 69: true, 117: true}

// ifOperStatus labels (IF-MIB).
var ifOperStatus = map[int64]string{1: "up", 2: "down", 3: "testing", 4: "unknown", 5: "dormant", 6: "notPresent", 7: "lowerLayerDown"}

// collectMbgOS walks the scalar groups and tables. The profile is built from
// the MEINBERG-OS-MIB and verified against a microSync trx
// (testdata/microsync-trx.walk).
func collectMbgOS(ctx context.Context, s snmp.Session, now func() time.Time) (Poll, error) {
	p := Poll{Profile: ProfileMbgOS}
	vbs, err := s.Get(ctx, []string{oidSysDescr})
	if err != nil {
		return Poll{}, err
	}
	p.Values = decodeAll(nil, vbs)
	if err := walkAll(ctx, s, &p, []string{osNtpSysState}); err != nil {
		return Poll{}, err
	}
	p.AtNs = now().UnixNano()
	err = walkAll(ctx, s, &p, []string{osNtpRefclk, osReceiver, osSysrefGlb, osSysrefSrc, osSlot, osPtp, osPower,
		oidIfDescr, oidIfType, oidIfOperStatus, oidIfName, oidHrProcessorLoad, oidLaLoad})
	return p, err
}

func buildMbgOS(p Poll) Snapshot {
	v := newView(p.Values)
	snap := Snapshot{Profile: p.Profile, AtNs: p.AtNs}
	snap.Device.SysDescr = v.str(trimArcs(oidSysDescr, 1), "0")

	cards := map[string]string{} // slot name -> card
	for _, n := range v.indexes(OIDMbgOsSlotName, OIDMbgOsSlotCard) {
		i := idxStr(n)
		if name, card := v.str(OIDMbgOsSlotName, i), v.str(OIDMbgOsSlotCard, i); name != nil && card != nil {
			cards[*name] = *card
		}
	}

	for _, n := range v.indexes(OIDMbgOsReceiverIndex, OIDMbgOsReceiverState, OIDMbgOsReceiverIsGnss,
		OIDMbgOsReceiverGoodSv, OIDMbgOsReceiverSv) {
		i := idxStr(n)
		rc := Refclock{Index: n, Family: FamilyUnclassified, ActiveFamily: FamilyUnclassified}
		if slot := v.str(OIDMbgOsReceiverSlot, i); slot != nil {
			if card, ok := cards[*slot]; ok {
				rc.Model = card
				c := FamilyByModelName(card)
				rc.Family, rc.FamilySource, rc.ActiveFamily = c.Family, c.Source, c.Family
			}
		}
		// A card the family table does not know (the microSync's GNS183) is
		// still classified when the device itself says the receiver is GNSS.
		if g := v.i64(OIDMbgOsReceiverIsGnss, i); rc.Family == FamilyUnclassified && g != nil && *g == 1 {
			rc.Family, rc.FamilySource, rc.ActiveFamily = FamilyGNSS, "device: mbgOsReceiverIsGnss = yes", FamilyGNSS
		}
		rc.State = receiverState(v, i)
		if l := v.label(OIDMbgOsReceiverLeapAnn, i); l != "" {
			rc.LeapAnnounced = &l
		}
		// GoodSv, Sv and Position are documented as valid only when
		// mbgOsReceiverIsGnss is 'yes'.
		if g := v.i64(OIDMbgOsReceiverIsGnss, i); g != nil && *g == 1 {
			// DEFVAL -1 means no data.
			rc.SatsGood = v.i64Above(OIDMbgOsReceiverGoodSv, i, 0)
			rc.SatsInView = v.i64Above(OIDMbgOsReceiverSv, i, 0)
			if pos := v.strNA(OIDMbgOsReceiverPosition, i); pos != nil {
				rc.Position = &Position{Text: pos}
			}
		}
		snap.Refclocks = append(snap.Refclocks, rc)
	}

	snap.NTP.State = v.label(OIDMbgOsNtpSysStateMain, "0")
	snap.NTP.Stratum = v.i64(OIDMbgOsNtpSysStateStratum, "0")
	// The refclock offset is that of the first valid row of the NTP
	// refclock table (rows are valid only when mbgOsNtpRefclkStateValid is
	// yes). The MIB gives UNITS "ns": a microSync trx reports multiples of
	// 1000 (for example -3000, -3 us, while its peers' offsets read
	// 1403000, 1.403 ms, matching ntpq), so the integer is exact ns as is.
	for _, n := range v.indexes(OIDMbgOsNtpRefclkStateValid) {
		i := idxStr(n)
		if ok := v.i64(OIDMbgOsNtpRefclkStateValid, i); ok == nil || *ok != 1 {
			continue
		}
		if off := v.i64(OIDMbgOsNtpRefclkOffset, i); off != nil {
			idx := n
			snap.NTP.RefclockOffsetNs, snap.NTP.RefclockIndex = off, &idx
		}
		break
	}
	snap.Sysref = buildSysref(v)
	snap.PTP = buildPTP(v)
	snap.PSU = buildPower(v)
	snap.Links = buildLinks(v)
	for _, n := range v.indexes(oidLaLoad) {
		// A value that is not a plain number is left out.
		if l := v.str(oidLaLoad, idxStr(n)); l != nil {
			if _, err := strconv.ParseFloat(*l, 64); err == nil {
				snap.LoadAvg = append(snap.LoadAvg, *l)
			}
		}
	}
	for _, n := range v.indexes(oidHrProcessorLoad) {
		if pct := v.i64(oidHrProcessorLoad, idxStr(n)); pct != nil && *pct >= 0 && *pct <= 100 {
			snap.CPULoadPct = append(snap.CPULoadPct, *pct)
		}
	}
	return snap
}

// buildLinks lists the operational state of the physical Ethernet ports
// (by ifType; an alias such as "lan2:0" or a VLAN "lan0.5" is skipped too),
// named by ifName or else ifDescr.
func buildLinks(v view) []Link {
	var out []Link
	for _, n := range v.indexes(oidIfOperStatus) {
		i := idxStr(n)
		t := v.i64(oidIfType, i)
		if t == nil || !physicalIfTypes[*t] {
			continue
		}
		name := v.str(oidIfName, i)
		if name == nil || *name == "" {
			name = v.str(oidIfDescr, i)
		}
		if name == nil || *name == "" || strings.ContainsAny(*name, ":.") {
			continue
		}
		st := v.i64(oidIfOperStatus, i)
		if st == nil {
			continue
		}
		label, ok := ifOperStatus[*st]
		if !ok {
			label = fmt.Sprintf("unknown (%d)", *st)
		}
		out = append(out, Link{Index: n, Name: *name, State: label})
	}
	return out
}

// buildPower lists the status texts of the undocumented power supply group
// (see osPower) as power supplies 1, 2, … in OID order.
func buildPower(v view) []PSU {
	prefix := osPower + ".1."
	type text struct {
		arc int64
		s   string
	}
	var texts []text
	for oid, x := range v {
		rest, ok := strings.CutPrefix(oid, prefix)
		if !ok || x.Raw.Type != snmp.VBString || x.Str == nil || *x.Str == "" {
			continue
		}
		arc, ok := strings.CutSuffix(rest, ".0")
		if !ok {
			continue
		}
		if n, err := strconv.ParseInt(arc, 10, 64); err == nil {
			texts = append(texts, text{n, *x.Str})
		}
	}
	sort.Slice(texts, func(i, j int) bool { return texts[i].arc < texts[j].arc })
	var out []PSU
	for i, t := range texts {
		out = append(out, PSU{Index: int64(i + 1), Status: t.s})
	}
	return out
}

// buildPTP reads one PTPInstance per row of the PTP misc table. The other
// PTP tables share its index. Labels are the MIB enum labels; clock
// accuracy and time source are the IEEE 1588 enumerations the MIB names.
func buildPTP(v view) []PTPInstance {
	var out []PTPInstance
	for _, n := range v.indexes(OIDMbgOsPtpMiscRunning) {
		i := idxStr(n)
		p := PTPInstance{
			Index:     n,
			Running:   v.label(OIDMbgOsPtpMiscRunning, i),
			Interface: v.str(OIDMbgOsPtpMiscNetworkIntfLabel, i),
		}
		// "When PTP instance is not running all other values should be
		// ignored and are NOT valid."
		if r := v.i64(OIDMbgOsPtpMiscRunning, i); r != nil && *r == 1 {
			p.PortState = v.label(OIDMbgOsPtpPortDsPortState, i)
			p.ClockClass = v.i64(OIDMbgOsPtpDefaultDsClockClass, i)
			p.ClockAccuracy = v.label(OIDMbgOsPtpDefaultDsClockAccuracy, i)
			p.UTCOffsetS = v.i64(OIDMbgOsPtpTimePropDsUTCOffset, i)
			p.UTCOffsetValid = v.label(OIDMbgOsPtpTimePropDsUTCOffsetValid, i)
			p.TimeTraceable = v.label(OIDMbgOsPtpTimePropDsTimeTraceable, i)
			p.FrequencyTraceable = v.label(OIDMbgOsPtpTimePropDsFrequencyTraceable, i)
			p.TimeSource = v.label(OIDMbgOsPtpTimePropDsTimeSource, i)
			p.UnicastSlaves = v.i64(OIDMbgOsPtpMiscUnicastSlaves, i)
			p.ClockIdentity = v.str(OIDMbgOsPtpDefaultDsClockIdentity, i)
			p.PortIdentity = v.str(OIDMbgOsPtpPortDsPortIdentity, i)
			p.GMClockIdentity = v.str(OIDMbgOsPtpParentDsGmClockId, i)
			p.ParentPortIdentity = v.str(OIDMbgOsPtpParentDsPortIdentity, i)
		}
		out = append(out, p)
	}
	return out
}

// buildSysref reads the global system reference state. The accuracy and
// variance are documented as valid only when a master reference is
// available, so they are kept only with one (not empty, not "n/a").
func buildSysref(v view) *Sysref {
	sr := Sysref{SysSync: v.label(OIDMbgOsSysrefGlbStateSysSync, "0")}
	if ref := v.strNA(OIDMbgOsSysrefGlbStateMasterRef, "0"); ref != nil && *ref != "" {
		sr.MasterRef = ref
		sr.Accuracy = v.i64(OIDMbgOsSysrefGlbStateMasterRefAccuracy, "0")
		sr.Variance = v.i64(OIDMbgOsSysrefGlbStateMasterRefVariance, "0")
	}
	if sr == (Sysref{}) {
		return nil
	}
	return &sr
}

// receiverState is the receiver state label. The MEINBERG-OS-MIB (2020-03-10)
// calls 4 coldBoot, but a microSync trx reports 4 while its web interface
// shows "Normal Operation" and the clock LOCKED (GNSS tracking 23 of 32
// satellites, NTP and the system reference synchronized); for that value the
// device's own reading wins. The other values keep their MIB labels.
func receiverState(v view, i string) string {
	if raw := v.i64(OIDMbgOsReceiverState, i); raw != nil && *raw == 4 {
		return "normalOperation"
	}
	return v.label(OIDMbgOsReceiverState, i)
}
