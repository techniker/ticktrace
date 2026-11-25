package store

import (
	"context"
	"net/netip"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/ntp"
	"sixtopia.net/ticktrace/internal/scheduler"
)

// oneShot is a single-request cycle (a 1 s interval) at t1 with delay d and
// offset off.
func oneShot(t1, d, off int64) ntp.CycleResult {
	r := rec(t1, d, -20)
	r.OffsetNs = off
	r.T4 = t1 + d
	return ntp.CycleResult{Addr: netip.MustParseAddrPort("203.0.113.5:123"), Requests: []ntp.RequestRecord{r}, Best: 0, SlotNs: t1}
}

func TestEpochSamplesSeveralCyclesPerEpoch(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	fast := addTestServer(t, s, "fast.example", false)
	slow := addTestServer(t, s, "slow.example", true)
	const ep = int64(28_046_875)
	start := scheduler.Start(ep)
	sec := int64(time.Second)
	for i := int64(0); i < 64; i++ {
		d := int64(900_000)
		if i == 5 {
			d = 200_000
		}
		require.NoError(t, s.InsertCycle(ctx, fast, ep, 1, oneShot(start+i*sec+10_000_000, d, 1000+i), ntp.RejectNone))
	}
	require.NoError(t, s.InsertCycle(ctx, slow, ep, 64, burst(start+1e8, false, 0), ntp.RejectNone))

	got, err := s.EpochSamples(ctx, ep)
	require.NoError(t, err)
	require.Len(t, got, 65, "one sample per cycle")
	n := 0
	for _, g := range got {
		if g.ServerID != fast {
			// The 64 s burst keeps its centre over its own requests.
			require.Equal(t, start+1e8+3_000_000_000+1500, g.CenterNs)
			continue
		}
		// Each 1 s cycle's centre is over its own request only.
		require.Equal(t, g.TNs+g.DelayNs/2, g.CenterNs)
		require.Equal(t, start+(g.OffsetNs-1000)*sec+10_000_000, g.TNs)
		n++
	}
	require.Equal(t, 64, n)

	// The cycle rows keep the interval; a 1 s cycle has no epoch multiplier.
	require.Equal(t, 64, count(t, s, `SELECT count(*) FROM ntp_cycle WHERE server_id = $1 AND interval_s = 1 AND mult IS NULL`, fast))
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM ntp_cycle WHERE server_id = $1 AND interval_s = 64 AND mult = 1`, slow))

	// The status evaluator's epoch sample is the minimum-delay one.
	smp, ok, err := s.EpochSample(ctx, fast, ep)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, int64(1005), smp.OffsetNs)
	require.Equal(t, int64(200_000), smp.DelayNs)

	// The comparison row records the sample count.
	ref := slow
	d := int64(5)
	row := ComparisonRow{Epoch: ep, TNs: start, ServerID: fast, Mode: "reference", RefServerID: &ref, DeltaNs: &d, UNs: &d, Samples: 64}
	gap := ComparisonRow{Epoch: ep, TNs: start, ServerID: fast, Mode: "ensemble", Reason: "ensemble_too_few"}
	require.NoError(t, s.UpsertComparisons(ctx, []ComparisonRow{row, gap}))
	cs, err := s.Comparisons(ctx, fast, "reference", start, start+1)
	require.NoError(t, err)
	require.Len(t, cs, 1)
	require.Equal(t, 64, cs[0].Samples)
	cr, ok, err := s.EpochComparison(ctx, fast, "ensemble", ep)
	require.NoError(t, err)
	require.True(t, ok)
	require.Zero(t, cr.Samples, "unknown count reads as 0 (NULL)")
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM comparison WHERE samples IS NULL`))
}

func TestInsertCycleDNSFailuresStampedWithSlot(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	const ep = int64(28_046_875)
	start := scheduler.Start(ep)
	for i := int64(0); i < 4; i++ {
		cr := ntp.CycleResult{Best: -1, SlotNs: start + i*16*int64(time.Second)}
		require.NoError(t, s.InsertCycle(ctx, id, ep, 16, cr, ntp.RejectDNS))
	}
	require.Equal(t, 4, count(t, s, `SELECT count(*) FROM ntp_cycle WHERE server_id = $1 AND epoch = $2`, id, ep),
		"cycles without requests stay distinct")
}

func TestServerIntervalSeconds(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	for _, iv := range []int{1, 2, 4, 8, 16, 32, 64, 128, 1024} {
		id, err := s.AddServer(ctx, Server{Host: "h" + time.Duration(iv).String(), Port: 123, Label: "x", Enabled: true, IntervalS: iv})
		require.NoError(t, err)
		sv, ok, err := s.GetServer(ctx, id)
		require.NoError(t, err)
		require.True(t, ok)
		require.Equal(t, iv, sv.IntervalS)
	}
	for _, bad := range []int{3, 48, 2048} {
		_, err := s.AddServer(ctx, Server{Host: "bad" + time.Duration(bad).String(), Port: 123, Label: "x", Enabled: true, IntervalS: bad})
		require.Error(t, err, "interval %d", bad)
	}
}
