package meinberg

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestParsePendingAlarms(t *testing.T) {
	for _, c := range []struct {
		in   string
		ids  []int
		okay bool
	}{
		{"current pending alarms: 25,26,79", []int{25, 26, 79}, true},
		{"current pending alarms: 79", []int{79}, true},
		{"current pending alarms: 25, 26 ,79 ", []int{25, 26, 79}, true},
		{"current pending alarms: ", []int{}, true},
		{"current pending alarms:", []int{}, true},
		{"no alarms", []int{}, true},
		{"No pending alarms", []int{}, true},
		{"none", []int{}, true},
		{"", []int{}, true},
		{"current pending alarms: 25,x", nil, false},
		{"something else", nil, false},
	} {
		ids, ok := ParsePendingAlarms(c.in)
		assert.Equal(t, c.okay, ok, c.in)
		assert.Equal(t, c.ids, ids, c.in)
	}
}

func TestDescribeAlarm(t *testing.T) {
	assert.Equal(t, Alarm{ID: 79, Name: "SyncMon alert", Description: "SyncMon Alert occurs."}, DescribeAlarm(79))
	assert.Equal(t, Alarm{ID: 25, Name: "External event 25",
		Description: "Reserved in the MIB for external events."}, DescribeAlarm(25))
	assert.Equal(t, "External event 20", DescribeAlarm(20).Name)
	assert.Equal(t, "External event 29", DescribeAlarm(29).Name)
	assert.Equal(t, Alarm{ID: 42, Name: "Alarm 42", Description: "Not described in the bundled MIB (newer firmware?)."}, DescribeAlarm(42))
	assert.Equal(t, "Alarm 1000", DescribeAlarm(1000).Name)

	// External events and alarms the MIB does not define are left out.
	assert.Equal(t, []Alarm{DescribeAlarm(79)}, PendingAlarms("current pending alarms: 25,79"))
	assert.Equal(t, []Alarm{DescribeAlarm(79)}, PendingAlarms("current pending alarms: 20,29,79,85,1000"))
	assert.Equal(t, []Alarm{}, PendingAlarms("current pending alarms: 25,26,85"))
	assert.Equal(t, []Alarm{}, PendingAlarms("current pending alarms: "))
	assert.Nil(t, PendingAlarms("garbled"))
}

// The table is generated from the official MIB, so its text is the MIB's.
func TestGeneratedTrapTable(t *testing.T) {
	assert.Equal(t, MIBTrap{Name: "mbgLtNgTrapSyncMonAlert", Description: "trap to be sent if SyncMon Alert occurs"}, generatedLtNgTraps[79])
	assert.Equal(t, "mbgLtNgTrapNTPNotSync", generatedLtNgTraps[1].Name)
	for n := 20; n <= 29; n++ {
		_, ok := generatedLtNgTraps[n]
		assert.False(t, ok, "%d is reserved", n)
	}
}

func TestReadableTrapName(t *testing.T) {
	for in, want := range map[string]string{
		"mbgLtNgTrapSyncMonAlert":                    "SyncMon alert",
		"mbgLtNgTrapNTPNotSync":                      "NTP not sync",
		"mbgLtNgTrapSHSTimeLimitError":               "SHS time limit error",
		"mbgLtNgTrapIMSOk":                           "IMS OK",
		"mbgLtNgTrapXmrRefDisconnect":                "XMR ref disconnect",
		"mbgLtNgTrapPowerSupplyFailure":              "Power supply failure",
		"mbgLtNgTrapSynceInputQualityLevelChanged":   "SyncE input quality level changed",
		"mbgLtNgTrapHttpsSelfSignedCertificateInUse": "HTTPS self signed certificate in use",
	} {
		assert.Equal(t, want, readableTrapName(in), in)
	}
}
