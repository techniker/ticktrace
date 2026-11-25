package meinberg

import (
	"math"
	"testing"

	"sixtopia.net/ticktrace/internal/snmp"
)

func TestRateDiscontinuities(t *testing.T) {
	const minWin = int64(1e9)
	s := func(at int64, total, up, started uint64) CounterSample {
		return CounterSample{AtNs: at, Total: total, Uptime: up, HasUptime: true, StartedAt: started, HasStartedAt: true}
	}
	base := s(0, 1000, 100, 7)
	tests := []struct {
		name     string
		prev     CounterSample
		cur      CounterSample
		minWin   int64
		wantGap  Gap
		wantRate float64
		wantWin  int64
	}{
		{"normal", base, s(60e9, 1600, 160, 7), minWin, GapNone, 10.0, 60e9},
		{"clock equal", base, s(0, 1600, 160, 7), minWin, GapClock, 0, 0},
		{"clock backwards", base, s(-5, 1600, 160, 7), minWin, GapClock, 0, 0},
		{"reboot", base, s(60e9, 1600, 50, 7), minWin, GapReboot, 0, 0},
		{"restart", base, s(60e9, 1600, 160, 8), minWin, GapRestart, 0, 0},
		{"decrease", base, s(60e9, 900, 160, 7), minWin, GapDecrease, 0, 0},
		{"wrap", s(0, math.MaxUint64-9, 100, 7), s(15e9, 5, 115, 7), minWin, GapNone, 1.0, 15e9},
		{"too short", base, s(500e6, 1010, 100, 7), minWin, GapTooShort, 0, 0},
		{"no uptime skips reboot check", CounterSample{AtNs: 0, Total: 10}, CounterSample{AtNs: 10e9, Total: 20}, minWin, GapNone, 1.0, 10e9},
		{"zero delta", base, s(60e9, 1000, 160, 7), minWin, GapNone, 0, 60e9},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r, gap := ComputeRate(tc.prev, tc.cur, tc.minWin)
			if gap != tc.wantGap {
				t.Fatalf("gap = %q, want %q", gap, tc.wantGap)
			}
			if r.PerSecond != tc.wantRate || r.WindowNs != tc.wantWin {
				t.Fatalf("rate = %+v, want %v/s window %d", r, tc.wantRate, tc.wantWin)
			}
			if gap == GapNone && r.AtNs != tc.cur.AtNs {
				t.Fatalf("AtNs = %d, want %d", r.AtNs, tc.cur.AtNs)
			}
		})
	}
}

func TestSampleFromPoll(t *testing.T) {
	u := func(oid string, n uint64) Value {
		return Value{Uint: &n, Raw: snmp.VarBind{OID: oid + ".0"}}
	}
	p := Poll{Profile: ProfileLTNG, AtNs: 42, Values: []Value{
		u(OIDMbgLtNgNtpCCTotalRequests, 99),
		u(OIDMbgLtNgSubagentTimeticks, 5),
		u(OIDMbgLtNgNtpCCStartedAt, 1700000000),
	}}
	got, ok := SampleFromPoll(p)
	want := CounterSample{AtNs: 42, Total: 99, Uptime: 5, HasUptime: true, StartedAt: 1700000000, HasStartedAt: true}
	if !ok || got != want {
		t.Fatalf("got %+v ok=%v, want %+v", got, ok, want)
	}
	p.Values = p.Values[:1]
	got, ok = SampleFromPoll(p)
	if !ok || got.HasUptime || got.HasStartedAt {
		t.Fatalf("optional fields should be absent: %+v ok=%v", got, ok)
	}
	if _, ok := SampleFromPoll(Poll{Profile: ProfileLTNG}); ok {
		t.Fatal("absent counter must give false")
	}
	if _, ok := SampleFromPoll(Poll{Profile: ProfileMbgOS, Values: p.Values}); ok {
		t.Fatal("non-LTNG must give false")
	}
}
