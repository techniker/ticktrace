package meinberg

import "strings"

// Family is the display family of a reference clock.
type Family string

const (
	FamilyGPS          Family = "gps"
	FamilyGNSS         Family = "gnss"
	FamilyPZF          Family = "pzf"
	FamilyLongwave     Family = "longwave"
	FamilyTimecode     Family = "timecode"
	FamilyPTP          Family = "ptp"
	FamilyMRS          Family = "mrs"
	FamilyOscillator   Family = "oscillator"
	FamilyOther        Family = "distribution/module/other"
	FamilyUnclassified Family = "unclassified"
)

// Classification is a family together with the Meinberg document that states
// it. Source is empty only when Family is FamilyUnclassified.
type Classification struct {
	Family Family
	Source string
}

var unclassified = Classification{Family: FamilyUnclassified}

func refclockTypeObject() *Object     { o, _ := ObjectByName("mbgLtNgRefclockType"); return o }
func refclockSubstateObject() *Object { o, _ := ObjectByName("mbgLtNgRefclockSubstate"); return o }

// RefclockModel returns the verbatim mbgLtNgRefclockType label for typ, or
// "unknown (N)".
func RefclockModel(typ int64) string {
	return refclockTypeObject().Label(typ)
}

// RefclockFamily returns the documented family of the refclock type typ.
func RefclockFamily(typ int64) Classification {
	label, ok := refclockTypeObject().Enum[typ]
	if !ok {
		return unclassified
	}
	if c, ok := refclockFamilies[label]; ok {
		return c
	}
	return unclassified
}

// SubstateSource reports whether substate names the source the refclock is
// currently synchronised to, and if so that source's family.
func SubstateSource(substate int64) (Classification, bool) {
	label, ok := refclockSubstateObject().Enum[substate]
	if !ok {
		return unclassified, false
	}
	d, ok := substateSources[label]
	if !ok || !d.active {
		return unclassified, false
	}
	return d.Classification, true
}

// ActiveFamily is the family to display: the substate's source when the
// substate names one, otherwise the refclock type's family.
func ActiveFamily(typ, substate int64) Family {
	if c, ok := SubstateSource(substate); ok {
		return c.Family
	}
	return RefclockFamily(typ).Family
}

// FamilyByModelName matches name case-insensitively against the
// mbgLtNgRefclockType labels (used for mbgos slot card names).
func FamilyByModelName(name string) Classification {
	for label, c := range refclockFamilies {
		if strings.EqualFold(label, name) {
			return c
		}
	}
	return unclassified
}

// refclockFamilies has one entry per mbgLtNgRefclockType label, in enum
// order. A family is set only where the cited Meinberg page or manual names
// the model and states its receiver type or function; the comment above each
// entry quotes that statement. A label is matched to a document only when the
// document uses the same model name (ignoring case and separators). Every
// other label is unclassified, including models whose name suggests a
// receiver type but for which no such document was found.
//
// German pages under www.meinberg.de/german/ are cited because
// www.meinberg.de/english/ redirects to www.meinbergglobal.com.
var refclockFamilies = map[string]Classification{
	"unknown": unclassified,
	"gps166":  unclassified,
	// "GPS167: GPS Satellitenempfänger"
	"gps167": {FamilyGPS, "https://www.meinberg.de/german/archive/gps167.htm"},
	// "GPS167SV: GPS Satellitenempfänger (Europakarte)"
	"gps167SV": {FamilyGPS, "https://www.meinberg.de/german/archive/gps167sv.htm"},
	// "GPS167PC: GPS Rechner-Funkuhr (ISA-Bus)"
	"gps167PC":  {FamilyGPS, "https://www.meinberg.de/german/archive/gps167pc.htm"},
	"gps167PCI": unclassified,
	// "GPS163: GPS Satellitenempfänger"
	"gps163":    {FamilyGPS, "https://www.meinberg.de/german/archive/gps163.htm"},
	"gps168PCI": unclassified,
	// "GPS161: GPS Empfänger OEM Board"
	"gps161": {FamilyGPS, "https://www.meinberg.de/german/archive/gps161.htm"},
	// "GPS169PCI: GPS Rechner-Funkuhr (PCI/PCI-X Bus)"
	"gps169PCI": {FamilyGPS, "https://www.meinberg.de/german/archive/gps169pci.htm"},
	// "IRIG-Zeitcode-Empfänger und Generator als Rechner-Einsteckkarte"
	"tcr167PCI": {FamilyTimecode, "https://www.meinberg.de/german/archive/tcr167pci.htm"},
	// "GPS164: GPS Satellitenempfänger mit integriertem Zeitcodegenerator"
	"gps164": {FamilyGPS, "https://www.meinberg.de/german/archive/gps164.htm"},
	// "GPS170PCI: GPS Rechner-Funkuhr (PCI/PCI-X Bus)"
	"gps170PCI": {FamilyGPS, "https://www.meinberg.de/german/archive/gps170pci.htm"},
	// "DCF77 PZF-Korrelationsempfänger PZF511"
	"pzf511": {FamilyPZF, "https://www.meinberg.de/german/archive/pzf511.htm"},
	// "GPS170: GPS Satellitenempfänger"
	"gps170": {FamilyGPS, "https://www.meinberg.de/german/archive/gps170.htm"},
	// "TCR511: IRIG Zeitcode-Empfänger (Europakarte)"
	"tcr511": {FamilyTimecode, "https://www.meinberg.de/german/archive/tcr511.htm"},
	"am511":  unclassified,
	"msf511": unclassified,
	"grc170": unclassified,
	// "GPS170PEX: GPS Rechner-Funkuhr (PCI Express)"
	"gps170PEX": {FamilyGPS, "https://www.meinberg.de/german/archive/gps170pex.htm"},
	// "GPS162: GPS Empfänger OEM Board"
	"gps162": {FamilyGPS, "https://www.meinberg.de/german/archive/gps162.htm"},
	// "PTP270PEX: IEEE1588-2008 Einsteckkarte"
	"ptp270PEX": {FamilyPTP, "https://www.meinberg.de/german/archive/ptp270pex.htm"},
	"frc511PEX": unclassified,
	// "GEN170: DCF77 Code-Generator"
	"gen170": {FamilyOther, "https://www.meinberg.de/german/archive/gen170.htm"},
	// "IRIG-Zeitcode-Empfänger und Generator als Rechner-Einsteckkarte"
	"tcr170PEX": {FamilyTimecode, "https://www.meinberg.de/german/archive/tcr170pex.htm"},
	"wwvb511":   unclassified,
	"mgr170":    unclassified,
	"jjy511":    unclassified,
	// "DCF77 PZF-Korrelationsempfänger PZF600"
	"pzf600": {FamilyPZF, "https://www.meinberg.de/german/archive/pzf600.htm"},
	"tcr600": unclassified,
	// "GPS Uhr GPS180"; "GPS Satellitenempfänger: Baugruppenträger-Einschubmodul"
	"gps180": {FamilyGPS, "https://www.meinberg.de/german/archive/gps180.htm"},
	"gln170": unclassified,
	// "GPS180PEX: GPS Rechner-Funkuhr (PCIe Low Profile Board)"
	"gps180PEX": {FamilyGPS, "https://www.meinberg.de/german/archive/gps180pex.htm"},
	// "IRIG-Zeitcode-Empfänger und Generator als Rechner-Einsteckkarte"
	"tcr180PEX": {FamilyTimecode, "https://www.meinberg.de/german/products/pci-express-irig-empfaenger-generator.htm"},
	// "Quadraturempfänger zur optimalen Auswertung des DCF Signals (Amplituden und Phasenmodulation)"
	"pzf180PEX": {FamilyPZF, "https://www.meinberg.de/german/products/pci-express-dcf77-uhr.htm"},
	"mgr180":    unclassified,
	"msf600":    unclassified,
	"wwvb600":   unclassified,
	"jjy600":    unclassified,
	"gps180HS":  unclassified,
	// "GPS Rechner-Funkuhr GPS180AMC"
	"gps180AMC": {FamilyGPS, "https://www.meinberg.de/german/archive/gps180amc.htm"},
	"esi180":    unclassified,
	"cpe180":    unclassified,
	// "LNO180: 10 MHz Sinus Ausgabemodul"
	"lno180": {FamilyOther, "https://www.meinberg.de/german/archive/lno180.htm"},
	"grc180": unclassified,
	// "IMS-LIU: T1 / E1 Telecom Signale", generates reference clocks
	"liu": {FamilyOther, "https://www.meinberg.de/german/products/ims-liu.htm"},
	// "DCF77 Funkuhr"; "Schmalbandiger Geradeausempfänger ... Empfangsfrequenz: 77,5 kHz"
	"dcf600HS": {FamilyLongwave, "https://www.meinberg.de/german/products/din-rail-dcf77-uhr.htm"},
	"dcf600RS": unclassified,
	// "IMS-MRI: IRIG, 1PPS, 10MHz Eingangskarte" (IMS input module)
	"mri": {FamilyOther, "https://www.meinberg.de/german/products/ims-mri.htm"},
	// "IMS-BPE: Basic Port Expansion - IMS-Modul für Standard Ausgangssignale"
	"bpe": {FamilyOther, "https://www.meinberg.de/german/products/ims-bpe.htm"},
	// "GLN180PEX: Kombinierte GPS / GLONASS Rechner-Funkuhr"
	"gln180Pex": {FamilyGNSS, "https://www.meinberg.de/german/archive/gln180pex.htm"},
	"n2x":       unclassified,
	// IMS-RSC180 "RSC Switch Card", switches between clocks
	"rsc180":    {FamilyOther, "https://www.meinberg.de/download/docs/manuals/english/setup-guide-rsc180.pdf"},
	"lneGb":     unclassified,
	"lnePpg180": unclassified,
	// "IMS-SCG: Studio Clock Generator"
	"scg":    {FamilyOther, "https://www.meinberg.de/german/products/ims-scg.htm"},
	"mdu300": unclassified,
	// "MDU Eingangsmodul (SDI- Signal Distribution Input)"
	"sdi": {FamilyOther, "https://www.meinberg.de/german/products/modularer-signalverteiler.htm"},
	// FDM180: "Netzfrequenzanalyse in 50/60 Hz Stromleitungsnetzen"
	"fdm180": {FamilyOther, "https://www.meinberg.de/german/products/zeit-und-frequenz-ueberwachung-in-stromnetzen-mit-ims-systemen.htm"},
	// "SPT Switch Card"
	"spt": {FamilyOther, "https://www.meinberg.de/download/docs/manuals/english/ims-mdu-312.pdf"},
	// "DCF77 PZF-Korrelationsempfänger PZF180"
	"pzf180": {FamilyPZF, "https://www.meinberg.de/german/products/3he-dcf77-korrelations-empfaenger.htm"},
	// "Das REL1000 Error-Relaismodul"
	"rel1000": {FamilyOther, "https://www.meinberg.de/german/products/ims-rel.htm"},
	// "IMS-HPS100: PTP / SyncE / Hardware NTP Interface"; "PTP Betrieb, als Grandmaster oder Slave"
	"hps100": {FamilyPTP, "https://www.meinberg.de/german/products/ptp-synce-hardware-ntp-interface.htm"},
	// "IMS-VSG180: Video-Sync Generator"
	"vsg180":  {FamilyOther, "https://www.meinberg.de/german/archive/vsg180.htm"},
	"msf180":  unclassified,
	"wwvb180": unclassified,
	"cpc180":  unclassified,
	"ctc100":  unclassified,
	// "IRIG Zeitcode-Empfänger und Generator TCR180"
	"tcr180":    {FamilyTimecode, "https://www.meinberg.de/german/products/ims-tcr-receiver.htm"},
	"lue180":    unclassified,
	"cpc01":     unclassified,
	"tsu01":     unclassified,
	"cmc01":     unclassified,
	"scu01":     unclassified,
	"fcu01":     unclassified,
	"mssb100":   unclassified,
	"lne180sfp": unclassified,
	"gts180":    unclassified,
	"gps180csm": unclassified,
	// "Kombinierter GPS/GLONASS/BeiDou Satellitenempfänger GRC181"
	"grc181":    {FamilyGNSS, "https://www.meinberg.de/german/archive/grc181.htm"},
	"n2x180":    unclassified,
	"gns180pex": unclassified,
	"mdu180":    unclassified,
	// "IMS-MDU312 ... MDU Modular Distribution Unit"
	"mdu312": {FamilyOther, "https://www.meinberg.de/download/docs/manuals/english/ims-mdu-312.pdf"},
	// "GPS165: GPS Satellitenempfänger mit integriertem Zeitcodegenerator"
	"gps165": {FamilyGPS, "https://www.meinberg.de/german/archive/gps165.htm"},
	// "Clock-Modul mit GPS- und Galileo-Satellitenempfänger". The page titles the
	// product "IMS-GNS-UC"; the name "GNS181-UC" appears only in its image
	// caption ("GNS181-UC mit u-blox Empfängermodul"). The linked short info
	// (info_ims-gns-uc-receiver.pdf) does not name GNS181-UC either.
	"gns181uc":  {FamilyGNSS, "https://www.meinberg.de/german/products/gps-galileo-empfaenger-up-converter.htm"},
	"psx4GE":    unclassified,
	"rsc180rdu": unclassified,
	"cpc200":    unclassified,
	// FDM180M: "Netzfrequenzanalyse in 50/60Hz Versorgungsnetzen"
	"fdm180m": {FamilyOther, "https://www.meinberg.de/german/products/netzfrequenz-ueberwachungs-monitor.htm"},
	// "IMS-LSG: Line Signal Generator" (LSG180)
	"lsg180": {FamilyOther, "https://www.meinberg.de/german/products/telekom-signalgenerator.htm"},
	"gps190": unclassified,
	// "Kombinierter GPS / GLONASS / Galileo / BeiDou Satellitenempfänger GNS181"
	"gns181": {FamilyGNSS, "https://www.meinberg.de/german/archive/gns181.htm"},
	// "IMS-Moduls PIO180 (PIO = Programmable Input/Output)"
	"pio180": {FamilyOther, "https://www.meinberg.de/german/products/signaleingang-signalausgang-modul.htm"},
	"fcm180": unclassified,
	// "TCR180USB: IRIG Time Code Reader"
	"tcr180usb": {FamilyTimecode, "https://www.meinberg.de/german/products/usb-irig-empfaenger.htm"},
	"ssp100":    unclassified,
	// "GPS, GLONASS, Galileo and BeiDou Satellitenempfänger GNS165"
	"gns165":     {FamilyGNSS, "https://www.meinberg.de/german/archive/gns165.htm"},
	"rsc180rdmp": unclassified,
	"gps16x":     unclassified,
	"mshps100":   unclassified,
	"bpestm":     unclassified,
	// IMS VSI180 input module for Black Burst, LTC and Word Clock references
	"vsi180": {FamilyOther, "https://www.meinberg.de/download/docs/manuals/english/vsi180.pdf"},
	// "GNM181 Multiband-GNSS-Empfängermodul" (GPS, BeiDou, Galileo, GLONASS)
	"gnm181":    {FamilyGNSS, "https://www.meinberg.de/german/products/breitband-gnss-empfaenger.htm"},
	"rscrduttl": unclassified,
	"rsc2000":   unclassified,
	"fcu200":    unclassified,
	"rel1000rc": unclassified,
	"wsiug2864": unclassified,
	// "IMS VSG181 - Video-Sync Generator"
	"vsg181":  {FamilyOther, "https://www.meinberg.de/german/products/audio-video-signal-generator-modul.htm"},
	"bps2xxx": unclassified,
	// BPE2352 listed as a BPE output module
	"bpe2352": {FamilyOther, "https://www.meinberg.de/german/products/ims-bpe.htm"},
	"bpe8XXX": unclassified,
	// "BPE Modules with Other Outputs ... BPE-6042"
	"bpe6042":      {FamilyOther, "https://www.meinberg.de/download/docs/manuals/english/m3000_base.pdf"},
	"gns190":       unclassified,
	"gps180msbc":   unclassified,
	"gns181msbc":   unclassified,
	"gns181ucmsbc": unclassified,
	"prs181":       unclassified,
	"ecm180":       unclassified,
	"mro181":       unclassified,
	"vsg181msbc":   unclassified,
	"scg181":       unclassified,
	"nimbra100":    unclassified,
	"rsc180scu":    unclassified,
	"pmu190":       unclassified,
	"gns190uc":     unclassified,
	"vmx180":       unclassified,
	"rcg181":       unclassified,
	"gns191":       unclassified,
	// IMS-VSG181H Video-Sync Generator outputs
	"vsg181h":  {FamilyOther, "https://www.meinberg.de/german/products/audio-video-signal-generator-modul.htm"},
	"gps182":   unclassified,
	"rsc1000":  unclassified,
	"gns182":   unclassified,
	"gns182uc": unclassified,
	"gsr190":   unclassified,
	// "GEN182: DCF77 Code-Generator"
	"gen182": {FamilyOther, "https://www.meinberg.de/german/products/3he-dcf77-generator.htm"},
	"cpe182": unclassified,
	// IMS-FDM182: measures "the grid frequency of an input AC voltage"
	"fdm182":  {FamilyOther, "https://www.meinberg.de/download/docs/manuals/english/ims-fdm.pdf"},
	"fdm182m": unclassified,
	// "Quadrature receiver for optimum processing of a DCF77 signal (amplitude-modulated and phase-modulated components)"
	"pzf182": {FamilyPZF, "https://www.meinberg.de/download/docs/manuals/english/ims-pzf182_sug.pdf"},
	// "Quadrature receiver for optimum processing of a DCF77 signal (amplitude-modulated and phase-modulated components)"
	"pzf183":  {FamilyPZF, "https://www.meinberg.de/download/docs/manuals/english/ims-pzf183_sug.pdf"},
	"bpe8nnn": unclassified,
	"n2x185":  unclassified,
	// "ANZ141: Zeit- und Datumsanzeige"
	"anz141":     {FamilyOther, "https://www.meinberg.de/german/products/netzwerk-zeit-datum-anzeige-fuer-bedienfelder.htm"},
	"msf182":     unclassified,
	"rel1002":    unclassified,
	"gps-gns183": unclassified,
	// IMS-GXL183: "448-Kanal GPS- / Galileo- / GLONASS- / Beidou-Multi-Band-Empfänger"
	"gxl183": {FamilyGNSS, "https://www.meinberg.de/german/products/ims-gxl-receiver.htm"},
	"m3t":    unclassified,
}

// substateDecision records whether a substate names the active source.
type substateDecision struct {
	active bool
	Classification
}

// mibSource is the official Meinberg MIB archive; the substate decisions are
// read from the mbgLtNgRefclockSubstate enum names and DESCRIPTION in it.
const mibSource = "https://www.meinberg.de/download/firmware/lantime/snmp/meinberg-mibs.zip"

// substateSources decides every mbgLtNgRefclockSubstate value. The MIB
// DESCRIPTION groups them as: 0 no substate; 1-6 GPS refclock (non-MRS);
// 50-52 long wave; 100-101 time code (IRIG); 149-170 MRS systems.
//
// Only the MRS group names the reference an MRS system has selected. The
// 1-6, 50-52 and 100-101 values report the state of the refclock's own
// receiver, so they do not override the type's family. An MRS value that
// names a source no display family covers (frequency, pulse or NTP inputs,
// for example) is still active, but unclassified: the type's family would
// be wrong while that input is in use.
var substateSources = map[string]substateDecision{
	"mrsRefNone":             {},
	"notAvailable":           {},
	"gpsSync":                {},
	"gpsTracking":            {},
	"gpsAntennaDisconnected": {},
	"gpsWarmBoot":            {},
	"gpsColdBoot":            {},
	"gpsAntennaShortCircuit": {},
	"lwNeverSync":            {},
	"lwNotSync":              {},
	"lwSync":                 {},
	"tcrNotSync":             {},
	"tcrSync":                {},
	"mrsReserved":            {},

	"mrsIntOscSync":      {true, Classification{FamilyOscillator, mibSource}},
	"mrsGpsSync":         {true, Classification{FamilyGPS, mibSource}},
	"mrsIrigSync":        {true, Classification{FamilyTimecode, mibSource}},
	"mrsPtpIeee1588Sync": {true, Classification{FamilyPTP, mibSource}},
	"mrsPtpOverE1Sync":   {true, Classification{FamilyPTP, mibSource}},
	"mrsDcf77PzfSync":    {true, Classification{FamilyPZF, mibSource}},
	"mrsLongwaveSync":    {true, Classification{FamilyLongwave, mibSource}},
	"mrsGlonassGpsSync":  {true, Classification{FamilyGNSS, mibSource}},
	"mrsExtOscSync":      {true, Classification{FamilyOscillator, mibSource}},
	"mrsOscSync":         {true, Classification{FamilyOscillator, mibSource}},

	"mrs10MhzSync":       {true, unclassified},
	"mrsPpsInSync":       {true, unclassified},
	"mrs10MhzPpsInSync":  {true, unclassified},
	"mrsNtpSync":         {true, unclassified},
	"mrsFixedFreqInSync": {true, unclassified},
	"mrsPpsStringSync":   {true, unclassified},
	"mrsVarFreqGpioSync": {true, unclassified},
	"mrsHavequickSync":   {true, unclassified},
	"mrsSyncE":           {true, unclassified},
	"mrsVideoInSync":     {true, unclassified},
	"mrsLtcSync":         {true, unclassified},
}
