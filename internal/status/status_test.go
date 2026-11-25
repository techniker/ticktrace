package status

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/snmp/meinberg"
	"sixtopia.net/ticktrace/internal/store"
)

func p64(v int64) *int64    { return &v }
func pstr(v string) *string { return &v }

// healthy is a reachable, synchronised server with a good sample and a
// healthy Meinberg snapshot.
func healthy() Input {
	return Input{
		Server:             store.Server{ID: 1, Enabled: true, State: "active", BackoffMult: 1, IntervalS: 64},
		HasCycle:           true,
		LastCycleHasSample: true,
		Last: &store.SampleRow{
			TNs: 1_795_000_000_000_000_000, OffsetNs: 120_000, DelayNs: 900_000, UncertaintyNs: 450_000,
			RootDelayNs: 0, RootDispNs: 15_000, Stratum: 1, LI: 0,
		},
		Snapshot: &meinberg.Snapshot{
			NTP:       meinberg.NTP{State: "synchronized"},
			Refclocks: []meinberg.Refclock{{Index: 1, Usage: "primary", State: "synchronized", Substate: "gpsSync"}},
			TempC:     p64(40),
		},
	}
}

func TestStatusPrecedence(t *testing.T) {
	type mod func(*Input)
	refused := func(in *Input) { in.Server.State = "refused" }
	noCycle := func(in *Input) { in.HasCycle, in.LastCycleHasSample, in.Last = false, false, nil }
	noSample := func(in *Input) { in.LastCycleHasSample, in.Last, in.LastCycleReason = false, nil, "timeout" }
	li3 := func(in *Input) { in.Last.LI = 3 }
	st16 := func(in *Input) { in.Last.Stratum = 16 }
	unsyncFlag := func(in *Input) { in.Last.Unsync = true }
	snmpNTP := func(in *Input) { in.Snapshot.NTP.State = "notSynchronized" }
	snmpOSNTP := func(in *Input) { in.Snapshot.NTP.State = "notSync" }
	primaryRC := func(in *Input) { in.Snapshot.Refclocks[0].State = "notSynchronized" }
	rate := func(in *Input) { in.Server.BackoffMult = 4 }
	tracking := func(in *Input) { in.Snapshot.Refclocks[0].Substate = "gpsTracking" }
	overLimit := func(in *Input) { in.Server.Limits.DelayNs = p64(500_000) }

	cases := []struct {
		name   string
		mods   []mod
		want   State
		reason string
	}{
		{"synchronized", nil, StateSynchronized, ""},
		{"refused", []mod{refused}, StateRefused, ReasonRefused},
		{"no measurement yet", []mod{noCycle}, StateUnreachable, "no measurement yet"},
		{"no valid response", []mod{noSample}, StateUnreachable, "no valid response in the last cycle (timeout)"},
		{"LI 3", []mod{li3}, StateUnsynchronized, "leap indicator 3 (not synchronized)"},
		{"stratum 16", []mod{st16}, StateUnsynchronized, "stratum 16 (not synchronized)"},
		{"unsync flag", []mod{unsyncFlag}, StateUnsynchronized, "server reports not synchronized"},
		{"snmp ntp state", []mod{snmpNTP}, StateUnsynchronized, "device NTP state notSynchronized"},
		{"mbgos ntp state", []mod{snmpOSNTP}, StateUnsynchronized, "device NTP state notSync"},
		{"primary refclock", []mod{primaryRC}, StateUnsynchronized, "primary refclock 1 notSynchronized"},
		{"rate limited", []mod{rate}, StateRateLimited, "kiss-o'-death RATE: probing backed off ×4"},
		{"refclock degraded", []mod{tracking}, StateRefclockDegraded, "refclock 1 substate gpsTracking"},
		{"outside limit", []mod{overLimit}, StateOutsideLimit, "δ above limit"},

		// The most severe state wins.
		{"refused beats all", []mod{refused, noSample, rate, tracking, overLimit}, StateRefused, ReasonRefused},
		{"unreachable beats rate", []mod{noSample, rate, tracking}, StateUnreachable, "no valid response in the last cycle (timeout)"},
		{"unsync beats rate", []mod{li3, rate, tracking, overLimit}, StateUnsynchronized, "leap indicator 3 (not synchronized)"},
		{"several unsync reasons", []mod{li3, st16, snmpNTP}, StateUnsynchronized,
			"leap indicator 3 (not synchronized); stratum 16 (not synchronized); device NTP state notSynchronized"},
		{"rate beats degraded", []mod{rate, tracking, overLimit}, StateRateLimited, "kiss-o'-death RATE: probing backed off ×4"},
		{"degraded beats limit", []mod{tracking, overLimit}, StateRefclockDegraded, "refclock 1 substate gpsTracking"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := healthy()
			for _, m := range c.mods {
				m(&in)
			}
			got := Evaluate(in)
			assert.Equal(t, c.want, got.State)
			assert.Equal(t, c.reason, got.Reason)
		})
	}
}

func TestStatusWithoutSnapshot(t *testing.T) {
	in := healthy()
	in.Snapshot = nil
	in.Server.Limits.TempC = p64(0) // no device data: never judged
	got := Evaluate(in)
	assert.Equal(t, StateSynchronized, got.State)
}

func TestLimitBeyondUncertainty(t *testing.T) {
	limit := p64(800_000) // 0.8 ms
	eval := func(theta, u int64) Result {
		in := healthy()
		in.Last.OffsetNs, in.Last.UncertaintyNs = theta, u
		in.Server.Limits.OffsetNs = limit
		return Evaluate(in)
	}

	// |θ| = 1.0 ms, u = 0.3 ms: 1.0 − 0.3 = 0.7 ≤ 0.8, not proven.
	r := eval(1_000_000, 300_000)
	assert.Equal(t, StateSynchronized, r.State)
	assert.Equal(t, []string{LimitOffset}, r.WithinUncertaintyOfLimit)
	assert.Equal(t, BasisTheta, r.LimitBasis)

	// |θ| = 1.2 ms: 1.2 − 0.3 = 0.9 > 0.8, proven.
	r = eval(-1_200_000, 300_000)
	assert.Equal(t, StateOutsideLimit, r.State)
	assert.Equal(t, "|θ| beyond limit including uncertainty", r.Reason)
	assert.Empty(t, r.WithinUncertaintyOfLimit)

	// Exactly at the boundary |θ| − u = limit: not a breach (strict).
	r = eval(1_100_000, 300_000)
	assert.Equal(t, StateSynchronized, r.State)
	assert.Equal(t, []string{LimitOffset}, r.WithinUncertaintyOfLimit)

	// |θ| ≤ limit < |θ| + u: within uncertainty.
	r = eval(600_000, 300_000)
	assert.Equal(t, []string{LimitOffset}, r.WithinUncertaintyOfLimit)

	// |θ| + u = limit: clearly inside.
	r = eval(500_000, 300_000)
	assert.Equal(t, StateSynchronized, r.State)
	assert.Empty(t, r.WithinUncertaintyOfLimit)

	// No limit set: nothing judged.
	in := healthy()
	in.Last.OffsetNs = 1e9
	r = Evaluate(in)
	assert.Equal(t, StateSynchronized, r.State)
	assert.Empty(t, r.WithinUncertaintyOfLimit)
}

func TestDeltaLimit(t *testing.T) {
	for _, c := range []struct{ mode, basis string }{
		{"reference", BasisDeltaReference},
		{"ensemble", BasisDeltaEnsemble},
	} {
		t.Run(c.mode, func(t *testing.T) {
			in := healthy()
			in.Server.Limits.OffsetNs = p64(800_000)
			in.DeltaMode = c.mode
			in.DeltaNs, in.DeltaUNs = p64(1_000_000), p64(300_000)
			r := Evaluate(in)
			assert.Equal(t, StateSynchronized, r.State)
			assert.Equal(t, []string{LimitDelta}, r.WithinUncertaintyOfLimit)
			assert.Equal(t, c.basis, r.LimitBasis)

			in.DeltaNs = p64(-1_200_000)
			r = Evaluate(in)
			assert.Equal(t, StateOutsideLimit, r.State)
			assert.Equal(t, "|Δ| beyond limit including uncertainty", r.Reason)
			assert.Equal(t, c.basis, r.LimitBasis)
		})
	}
}

// When a Δ exists the offset limit is checked on Δ only, never also on θ.
func TestDeltaReplacesTheta(t *testing.T) {
	in := healthy()
	in.Server.Limits.OffsetNs = p64(800_000)
	in.Last.OffsetNs, in.Last.UncertaintyNs = 5_000_000, 100_000 // θ far beyond: the monitor's own error
	in.DeltaMode, in.DeltaNs, in.DeltaUNs = "reference", p64(100_000), p64(300_000)
	r := Evaluate(in)
	assert.Equal(t, StateSynchronized, r.State)
	assert.Empty(t, r.WithinUncertaintyOfLimit)
	assert.Equal(t, BasisDeltaReference, r.LimitBasis)

	// θ within, Δ breached: Δ decides.
	in.Last.OffsetNs = 0
	in.DeltaNs = p64(2_000_000)
	r = Evaluate(in)
	assert.Equal(t, StateOutsideLimit, r.State)
	assert.Equal(t, "|Δ| beyond limit including uncertainty", r.Reason)

	// No Δ value (gap, or Δ without u): θ is the fallback.
	in.DeltaNs, in.DeltaUNs = nil, nil
	in.Last.OffsetNs = 5_000_000
	r = Evaluate(in)
	assert.Equal(t, StateOutsideLimit, r.State)
	assert.Equal(t, "|θ| beyond limit including uncertainty", r.Reason)
	assert.Equal(t, BasisTheta, r.LimitBasis)
	in.DeltaNs = p64(0)
	assert.Equal(t, BasisTheta, Evaluate(in).LimitBasis, "a Δ without its uncertainty is not used")

	// No offset limit: no basis.
	in.Server.Limits.OffsetNs = nil
	assert.Equal(t, "", Evaluate(in).LimitBasis)
}

func TestRateKissIsReachable(t *testing.T) {
	rateCycle := func(in *Input) {
		in.LastCycleHasSample, in.Last, in.LastCycleReason, in.LastCycleKiss = false, nil, "", "RATE"
	}
	in := healthy()
	rateCycle(&in)
	in.Server.BackoffMult = 2
	in.Server.Limits.OffsetNs = p64(0)
	r := Evaluate(in)
	assert.Equal(t, StateRateLimited, r.State)
	assert.Equal(t, "kiss-o'-death RATE: probing backed off ×2", r.Reason)
	assert.Equal(t, "", r.LimitBasis, "no sample: no limit judged")

	// The back-off write has not landed yet: the kiss still decides.
	in.Server.BackoffMult = 1
	r = Evaluate(in)
	assert.Equal(t, StateRateLimited, r.State)
	assert.Equal(t, "kiss-o'-death RATE received", r.Reason)

	// The device still reports unsynchronized: that is more severe.
	in.Snapshot.NTP.State = "notSynchronized"
	assert.Equal(t, StateUnsynchronized, Evaluate(in).State)

	// DENY/RSTR stay refused; another failed cycle stays unreachable.
	in = healthy()
	rateCycle(&in)
	in.Server.State = "refused"
	assert.Equal(t, StateRefused, Evaluate(in).State)
	in = healthy()
	rateCycle(&in)
	in.LastCycleKiss, in.LastCycleReason = "", "timeout"
	assert.Equal(t, StateUnreachable, Evaluate(in).State)
}

func TestDirectLimits(t *testing.T) {
	in := healthy()
	// Root distance = 2 ms / 2 + 0.5 ms = 1.5 ms.
	in.Last.RootDelayNs, in.Last.RootDispNs = 2_000_000, 500_000
	in.Server.Limits.RootDistNs = p64(1_500_000)
	assert.Equal(t, StateSynchronized, Evaluate(in).State, "equal is not above")
	in.Server.Limits.RootDistNs = p64(1_499_999)
	r := Evaluate(in)
	assert.Equal(t, StateOutsideLimit, r.State)
	assert.Equal(t, "root distance above limit", r.Reason)

	in = healthy()
	in.Server.Limits.TempC = p64(40)
	assert.Equal(t, StateSynchronized, Evaluate(in).State)
	in.Server.Limits.TempC = p64(39)
	r = Evaluate(in)
	assert.Equal(t, StateOutsideLimit, r.State)
	assert.Equal(t, "device temperature above limit", r.Reason)

	// Several breaches, in a fixed order.
	in.Server.Limits.OffsetNs = p64(0)
	in.Last.OffsetNs, in.Last.UncertaintyNs = 1_000_000, 10
	in.Server.Limits.DelayNs = p64(1)
	r = Evaluate(in)
	assert.Equal(t, "|θ| beyond limit including uncertainty; δ above limit; device temperature above limit", r.Reason)
}

func TestRefclockDegraded(t *testing.T) {
	cases := []struct {
		name   string
		mod    func(*meinberg.Snapshot)
		reason string
	}{
		{"substate gpsTracking", func(s *meinberg.Snapshot) { s.Refclocks[0].Substate = "gpsTracking" }, "refclock 1 substate gpsTracking"},
		{"usage not primary", func(s *meinberg.Snapshot) { s.Refclocks[0].Usage = "secondary" }, "no primary refclock (refclock 1 usage secondary)"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := healthy()
			c.mod(in.Snapshot)
			r := Evaluate(in)
			assert.Equal(t, StateRefclockDegraded, r.State)
			assert.Equal(t, c.reason, r.Reason)
		})
	}

	ok := func(name string, mod func(*meinberg.Snapshot)) {
		t.Run(name, func(t *testing.T) {
			in := healthy()
			mod(in.Snapshot)
			assert.Equal(t, StateSynchronized, Evaluate(in).State)
		})
	}
	ok("mrs sync substate", func(s *meinberg.Snapshot) { s.Refclocks[0].Substate = "mrsGpsSync" })
	ok("SyncE substate", func(s *meinberg.Snapshot) { s.Refclocks[0].Substate = "mrsSyncE" })
	ok("no substate available", func(s *meinberg.Snapshot) { s.Refclocks[0].Substate = "notAvailable" })
	ok("substate absent", func(s *meinberg.Snapshot) { s.Refclocks[0].Substate = "" })
	ok("usage absent (mbgos)", func(s *meinberg.Snapshot) { s.Refclocks[0].Usage = "" })
	ok("pending alarms do not degrade the refclock", func(s *meinberg.Snapshot) { s.Alarms = pstr("current pending alarms: 25,26,79") })
	ok("empty alarm list", func(s *meinberg.Snapshot) { s.Alarms = pstr("current pending alarms: ") })
	ok("synchronized secondary next to primary", func(s *meinberg.Snapshot) {
		s.Refclocks = append(s.Refclocks, meinberg.Refclock{Index: 2, Usage: "secondary", State: "synchronized", Substate: "lwSync"})
	})
	ok("substate of an unsynchronized secondary is not judged", func(s *meinberg.Snapshot) {
		s.Refclocks = append(s.Refclocks, meinberg.Refclock{Index: 2, Usage: "secondary", State: "notAvailable", Substate: "lwNeverSync"})
	})

	// A secondary that is synchronized but tracking is degraded too.
	in := healthy()
	in.Snapshot.Refclocks = append(in.Snapshot.Refclocks, meinberg.Refclock{Index: 2, Usage: "secondary", State: "synchronized", Substate: "gpsTracking"})
	r := Evaluate(in)
	require.Equal(t, StateRefclockDegraded, r.State)
	assert.Equal(t, "refclock 2 substate gpsTracking", r.Reason)
}

func TestStaleAfterSubEpoch(t *testing.T) {
	for iv, want := range map[time.Duration]time.Duration{
		time.Second:        192 * time.Second,
		2 * time.Second:    192 * time.Second,
		16 * time.Second:   192 * time.Second,
		32 * time.Second:   192 * time.Second,
		64 * time.Second:   192 * time.Second,
		128 * time.Second:  320 * time.Second,
		1024 * time.Second: 2112 * time.Second,
		0:                  192 * time.Second,
		8192 * time.Second: 16448 * time.Second,
	} {
		assert.Equal(t, want, StaleAfter(iv), "interval %s", iv)
	}
}
