package meinberg

import (
	"regexp"
	"strconv"
	"strings"
)

// AlarmObjects names the MIB objects that carry a device's pending alarms.
// They are not shown publicly when the admin hides alarms (dashboard setting
// show_alarms_public).
var AlarmObjects = map[string]bool{
	"mbgLtNgListOfPendingAlarms": true,
}

// MIBTrap is a LANTIME-NG notification as the MIB defines it.
type MIBTrap struct {
	Name, Description string
}

// Alarm is one pending alarm of a LANTIME-NG device: its notification number
// in MBG-SNMP-LTNG-MIB (mbgLtNgTraps N), a readable name and the MIB's
// description.
type Alarm struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// noAlarmsRe matches the texts that say no alarm is pending.
var noAlarmsRe = regexp.MustCompile(`(?i)^(no( pending)? alarms?|none)$`)

// ParsePendingAlarms reads mbgLtNgListOfPendingAlarms ("current pending
// alarms: 25,26,79") into notification numbers. An empty list after the
// colon, "no alarms" and "none" mean no pending alarm. ok is false for a text
// it does not understand (then nothing is claimed about the alarms).
func ParsePendingAlarms(s string) (ids []int, ok bool) {
	rest := strings.TrimSpace(s)
	if i := strings.LastIndex(rest, ":"); i >= 0 {
		rest = strings.TrimSpace(rest[i+1:])
	}
	if rest == "" || noAlarmsRe.MatchString(rest) || noAlarmsRe.MatchString(strings.TrimSpace(s)) {
		return []int{}, true
	}
	ids = []int{}
	for _, f := range strings.Split(rest, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(f))
		if err != nil || n < 0 {
			return nil, false
		}
		ids = append(ids, n)
	}
	return ids, true
}

// DescribeAlarm maps a notification number to its MIB name and description.
// Numbers 20-29 are reserved in the MIB for external events; numbers the MIB
// does not define (newer firmware than the bundled MIB) are said to be
// undescribed.
func DescribeAlarm(id int) Alarm {
	if t, ok := generatedLtNgTraps[id]; ok {
		return Alarm{ID: id, Name: readableTrapName(t.Name), Description: plainDescription(t.Description)}
	}
	if id >= 20 && id <= 29 {
		return Alarm{ID: id, Name: "External event " + strconv.Itoa(id),
			Description: "Reserved in the MIB for external events."}
	}
	return Alarm{ID: id, Name: "Alarm " + strconv.Itoa(id),
		Description: "Not described in the bundled MIB (newer firmware?)."}
}

// PendingAlarms parses and describes a pending-alarms text; nil when the
// text is not understood. Only alarms the bundled MIB defines are listed:
// external events (20-29, reserved in the MIB) and numbers the MIB does not
// know are left out, so an empty list can mean "only such alarms pending".
func PendingAlarms(s string) []Alarm {
	ids, ok := ParsePendingAlarms(s)
	if !ok {
		return nil
	}
	out := make([]Alarm, 0, len(ids))
	for _, id := range ids {
		if _, known := generatedLtNgTraps[id]; !known {
			continue
		}
		out = append(out, DescribeAlarm(id))
	}
	return out
}

// acronyms are MIB name words written in mixed case that are acronyms or
// product names.
var acronyms = map[string]string{
	"Xmr": "XMR", "Ptp": "PTP", "Fdm": "FDM", "Ims": "IMS", "Mrs": "MRS", "Esi": "ESI",
	"Itu": "ITU", "Https": "HTTPS", "Xhe": "XHE", "Synce": "SyncE", "Ok": "OK",
}

// readableTrapName turns a MIB notification name into words:
// mbgLtNgTrapSyncMonAlert -> "SyncMon alert", mbgLtNgTrapNTPNotSync ->
// "NTP not sync".
func readableTrapName(name string) string {
	return joinWords(splitCamel(strings.TrimPrefix(name, "mbgLtNgTrap")))
}

// splitCamel splits at lower-to-upper changes, at letter/digit changes, and
// before the last capital of an upper-case run that starts a word
// ("NTPNot" -> "NTP", "Not").
func splitCamel(s string) []string {
	isU := func(c byte) bool { return c >= 'A' && c <= 'Z' }
	isL := func(c byte) bool { return c >= 'a' && c <= 'z' }
	isD := func(c byte) bool { return c >= '0' && c <= '9' }
	var words []string
	start := 0
	for i := 1; i < len(s); i++ {
		p, c := s[i-1], s[i]
		if (isL(p) && isU(c)) || (isD(p) != isD(c)) || (isU(p) && isU(c) && i+1 < len(s) && isL(s[i+1])) {
			words = append(words, s[start:i])
			start = i
		}
	}
	if start < len(s) {
		words = append(words, s[start:])
	}
	return words
}

func joinWords(words []string) string {
	var out []string
	for i := 0; i < len(words); i++ {
		w := words[i]
		if w == "Sync" && i+1 < len(words) && words[i+1] == "Mon" {
			out = append(out, "SyncMon")
			i++
			continue
		}
		switch {
		case acronyms[w] != "":
			out = append(out, acronyms[w])
		case isUpper(w):
			out = append(out, w)
		case len(out) == 0:
			out = append(out, w)
		default:
			out = append(out, strings.ToLower(w))
		}
	}
	return strings.Join(out, " ")
}

func isUpper(s string) bool {
	return s != "" && strings.ToUpper(s) == s && strings.ToLower(s) != s
}

// plainDescription turns the MIB's notification text ("trap to be sent if
// SyncMon Alert occurs", "trap to be sent when a power supply failure is
// detected. ") into a plain sentence ("SyncMon Alert occurs.").
func plainDescription(d string) string {
	d = strings.TrimSpace(d)
	lower := strings.ToLower(d)
	for _, p := range []string{"trap to be sent when ", "trap to be sent if ", "trap to be sent in case of ", "trap to be sent after ", "trap to be sent "} {
		if strings.HasPrefix(lower, p) {
			d = strings.TrimSpace(d[len(p):])
			break
		}
	}
	if d == "" {
		return d
	}
	d = strings.ToUpper(d[:1]) + d[1:]
	if !strings.HasSuffix(d, ".") {
		d += "."
	}
	return d
}
