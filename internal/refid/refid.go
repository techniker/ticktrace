// Package refid gives the documented meaning of NTP reference identifiers.
//
// A reference identifier is only a clock-source code at stratum 1 (RFC 5905,
// section 7.3). At every other stratum it is an address or hash, so Meaning
// returns nothing there. Unlisted codes are opaque strings and are never
// interpreted.
package refid

import "strings"

// iana holds the Reference Identifier codes of the IANA "Network Time
// Protocol (NTP) Parameters" registry, verbatim.
// Source: https://www.iana.org/assignments/ntp-parameters/ntp-parameters-1.csv
var iana = map[string]string{
	"GOES": "Geosynchronous Orbit Environment Satellite",
	"GPS":  "Global Position System",
	"GAL":  "Galileo Positioning System",
	"PPS":  "Generic pulse-per-second",
	"IRIG": "Inter-Range Instrumentation Group",
	"WWVB": "LF Radio WWVB Ft. Collins, CO 60 kHz",
	"DCF":  "LF Radio DCF77 Mainflingen, DE 77.5 kHz",
	"HBG":  "LF Radio HBG Prangins, HB 75 kHz",
	"MSF":  "LF Radio MSF Anthorn, UK 60 kHz",
	"JJY":  "LF Radio JJY Fukushima, JP 40 kHz, Saga, JP 60 kHz",
	"LORC": "MF Radio LORAN C station, 100 kHz",
	"TDF":  "MF Radio Allouis, FR 162 kHz",
	"CHU":  "HF Radio CHU Ottawa, Ontario",
	"WWV":  "HF Radio WWV Ft. Collins, CO",
	"WWVH": "HF Radio WWVH Kauai, HI",
	"NIST": "NIST telephone modem",
	"ACTS": "NIST telephone modem",
	"USNO": "USNO telephone modem",
	"PTB":  "European telephone modem",
	"DFM":  "UTC(DFM)",
}

// meinberg holds the reference identifiers Meinberg documents for its own
// reference clocks ("NTP Reference IDs (REFID) used by Meinberg Products"),
// with Meinberg's descriptions verbatim except for a stray ")" removed from
// DCFp. LCL and LOCL (undisciplined local clock) are defined on the same
// page. www.meinberg.de/english/info/ntp-refid.htm redirects to this page.
// Source: https://www.meinbergglobal.com/english/info/ntp-refid.htm
var meinberg = map[string]string{
	"ATOM": "with ATOM PPS",
	"DCFa": "DCF77 with amplitude modulation",
	"DCFp": "DCF77 with phase modulation/pseudo random phase modulation",
	"GPSs": "GPS (with shared memory access - Meinberg)",
	"GPSi": "GPS (with interrupt based access - Meinberg)",
	"GLNs": "GPS/GLONASS (with shared memory access - Meinberg)",
	"GLNi": "GPS/GLONASS (with interrupt based access - Meinberg)",
	"LCL":  "Undisciplined local clock",
	"LOCL": "Undisciplined local clock",
}

// Meaning returns the documented meaning of refid for a stratum-1 server.
// known is false for any other stratum and for codes not in either list.
// Matching is exact (reference identifiers are case-sensitive ASCII) apart
// from the trailing NUL padding of codes shorter than four octets.
func Meaning(stratum uint8, refid string) (meaning string, known bool) {
	if stratum != 1 {
		return "", false
	}
	refid = strings.TrimRight(refid, "\x00")
	if m, ok := iana[refid]; ok {
		return m, true
	}
	if m, ok := meinberg[refid]; ok {
		return m, true
	}
	return "", false
}
