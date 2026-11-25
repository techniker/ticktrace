package store

import (
	"context"
	"net/netip"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/ntp"
	"sixtopia.net/ticktrace/internal/scheduler"
)

const realNs = int64(1_795_000_000_000_000_000)

func burst(base int64, txUser bool, lastT4Extra int64) ntp.CycleResult {
	rs := []ntp.RequestRecord{rec(base+2e9, 4_000_000, -20), rec(base, 5_000_000, -20), rec(base+6e9, 3_000_000, -20)}
	rs[2].T4 += lastT4Extra
	if txUser {
		for i := range rs {
			rs[i].TxSrc = ntp.TSUser
		}
	}
	return ntp.CycleResult{Addr: netip.MustParseAddrPort("203.0.113.5:123"), Requests: rs, Best: 1}
}

func TestEpochSamplesBurstCentre(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	a := addTestServer(t, s, "a.example", false)
	b := addTestServer(t, s, "b.example", false)
	const ep = int64(28_046_875)
	base := scheduler.Start(ep) + 1 // a: min t1 = base, max t4 = base+6e9+3000+1 -> sum odd (2*base+6e9+3001), floor.
	require.NoError(t, s.InsertCycle(ctx, a, ep, 0, burst(base, false, 1), ntp.RejectNone))
	require.NoError(t, s.InsertCycle(ctx, b, ep, 0, burst(base+5e8, true, 0), ntp.RejectNone))
	require.NoError(t, s.InsertCycle(ctx, b, ep+1, 0, burst(base+2e10, false, 0), ntp.RejectNone))

	got, err := s.EpochSamples(ctx, ep)
	require.NoError(t, err)
	require.Len(t, got, 2)
	byID := map[int64]int{got[0].ServerID: 0, got[1].ServerID: 1}
	sa, sb := got[byID[a]], got[byID[b]]
	require.Equal(t, (2*(base)+6e9+3001-1)/2, sa.CenterNs) // floor of odd sum (positive: truncation == floor)
	require.Equal(t, base+3_000_000_000+1500, sa.CenterNs)
	require.False(t, sa.TxUser)
	require.True(t, sb.TxUser)
	require.Equal(t, base+5e8+3_000_000_000+1500, sb.CenterNs)
	require.Equal(t, int64(-123456), sa.OffsetNs)
	require.Equal(t, uint8(2), sa.Stratum)
	require.Equal(t, uint8(0), sa.LI)
	require.Equal(t, int64(2_500_000), sa.UncertaintyNs)

	empty, err := s.EpochSamples(ctx, ep+50)
	require.NoError(t, err)
	require.Empty(t, empty)
}

func TestMidpointFloor(t *testing.T) {
	require.Equal(t, int64(3), midpoint(2, 5))
	require.Equal(t, int64(-4), midpoint(-3, -4)) // -3.5 -> -4
	require.Equal(t, int64(-1), midpoint(-4, 3))  // -0.5 -> -1
	require.Equal(t, int64(0), midpoint(-3, 3))
	require.Equal(t, int64(4), midpoint(3, 5))
	max := int64(1<<63 - 1)
	require.Equal(t, max, midpoint(max, max))
	require.Equal(t, max-2, midpoint(max, max-3))
	require.Equal(t, int64(-1<<63), midpoint(-1<<63, -1<<63))
	require.Equal(t, realNs+1, midpoint(realNs, realNs+3))
}

func TestUpsertComparisonsReplaces(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	a := addTestServer(t, s, "a.example", false)
	ref := addTestServer(t, s, "r.example", true)
	tns := realNs + 123456789
	gap := ComparisonRow{Epoch: 5, TNs: tns, ServerID: a, Mode: "reference", RefServerID: &ref, Reason: "reference_unavailable", Members: 0}
	require.NoError(t, s.UpsertComparisons(ctx, []ComparisonRow{gap}))
	got, err := s.Comparisons(ctx, a, "reference", tns, tns+1)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Nil(t, got[0].DeltaNs)
	require.Nil(t, got[0].UNs)
	require.Equal(t, "reference_unavailable", got[0].Reason)

	d, u := int64(-1_234_567_890_123), int64(2_000_000)
	val := gap
	val.DeltaNs, val.UNs, val.Reason, val.Members = &d, &u, "", 2
	require.NoError(t, s.UpsertComparisons(ctx, []ComparisonRow{val}))
	got, err = s.Comparisons(ctx, a, "reference", tns, tns+1)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, d, *got[0].DeltaNs)
	require.Equal(t, u, *got[0].UNs)
	require.Equal(t, "", got[0].Reason)
	require.Equal(t, 2, got[0].Members)
	require.Equal(t, ref, *got[0].RefServerID)
	require.Equal(t, tns, got[0].TNs)
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM comparison`))

	e, ok, err := s.LastComparisonEpoch(ctx)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, int64(5), e)
}

func TestLastComparisonEpochEmpty(t *testing.T) {
	s := newTestStore(t)
	_, ok, err := s.LastComparisonEpoch(context.Background())
	require.NoError(t, err)
	require.False(t, ok)
}

func TestComparisonsRange(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	a := addTestServer(t, s, "a.example", false)
	var rows []ComparisonRow
	for i := int64(0); i < 5; i++ {
		d := i
		rows = append(rows, ComparisonRow{Epoch: 100 + i, TNs: realNs + 123456789 + i*20_000_000_000, ServerID: a, Mode: "ensemble", DeltaNs: &d, UNs: &d})
	}
	// Other mode must not leak in.
	rows = append(rows, ComparisonRow{Epoch: 101, TNs: rows[1].TNs, ServerID: a, Mode: "reference", Reason: "x"})
	require.NoError(t, s.UpsertComparisons(ctx, rows))

	got, err := s.Comparisons(ctx, a, "ensemble", rows[1].TNs, rows[4].TNs)
	require.NoError(t, err)
	require.Len(t, got, 3) // [from,to): rows 1,2,3
	require.Equal(t, int64(101), got[0].Epoch)
	require.Equal(t, int64(103), got[2].Epoch)
	require.Equal(t, rows[1].TNs, got[0].TNs)

	// Sub-microsecond boundary: to = t_ns of row 2 + 1 includes it, == excludes it.
	got, err = s.Comparisons(ctx, a, "ensemble", rows[2].TNs, rows[2].TNs+1)
	require.NoError(t, err)
	require.Len(t, got, 1)
	got, err = s.Comparisons(ctx, a, "ensemble", rows[2].TNs-5, rows[2].TNs)
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestComparisonCascadeOnServerRemoval(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	a := addTestServer(t, s, "a.example", false)
	require.NoError(t, s.UpsertComparisons(ctx, []ComparisonRow{{Epoch: 1, TNs: realNs, ServerID: a, Mode: "reference", Reason: "x"}}))
	_, err := s.pool.Exec(ctx, `DELETE FROM server WHERE id=$1`, a)
	require.NoError(t, err)
	require.Equal(t, 0, count(t, s, `SELECT count(*) FROM comparison`))
}

func TestEpochSamplesTimeMargin(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	a := addTestServer(t, s, "a.example", false)
	const epoch = int64(28_046_875) // Start = 1.795e18 ns
	start := scheduler.Start(epoch)
	// Burst begins 30 s before the epoch start (clock step): inside the margin.
	require.NoError(t, s.InsertCycle(ctx, a, epoch, 0, burst(start-30e9, false, 0), ntp.RejectNone))
	got, err := s.EpochSamples(ctx, epoch)
	require.NoError(t, err)
	require.Len(t, got, 1)

	// Chunk exclusion: a sample 200 days back is not scanned for this epoch.
	require.NoError(t, s.InsertCycle(ctx, a, epoch-200*86400/64, 0, burst(start-200*86400e9, false, 0), ntp.RejectNone))
	var plan string
	rows, err := s.pool.Query(ctx, `EXPLAIN SELECT 1 FROM ntp_sample WHERE epoch = $1::bigint AND t >= $2 AND t < $3`,
		epoch, tsz(start-int64(scheduler.Epoch)), tsz(start+2*int64(scheduler.Epoch)))
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var l string
		require.NoError(t, rows.Scan(&l))
		plan += l + "\n"
	}
	t.Log(plan)
	require.Contains(t, plan, "ntp_sample")
	require.Equal(t, 1, strings.Count(plan, "Heap Scan on _hyper"), "only the epoch chunk is scanned")
}

func TestEpochCycles(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	a := addTestServer(t, s, "a.example", false)
	b := addTestServer(t, s, "b.example", false)
	c := addTestServer(t, s, "c.example", false)
	d := addTestServer(t, s, "d.example", false)
	const ep = int64(28_046_875) // Start = 1.795e18 ns
	start := scheduler.Start(ep)
	require.NoError(t, s.InsertCycle(ctx, a, ep, 0, burst(start+1e8, false, 0), ntp.RejectNone))
	require.NoError(t, s.InsertCycle(ctx, b, ep, 0, ntp.CycleResult{Best: -1}, ntp.RejectDNS)) // failed attempt
	require.NoError(t, s.InsertCycle(ctx, c, ep+1, 0, burst(start+64e9, false, 0), ntp.RejectNone))
	// Clock step: a burst 30 s before the epoch start is inside the margin.
	require.NoError(t, s.InsertCycle(ctx, d, ep, 0, burst(start-30e9, false, 0), ntp.RejectNone))
	// Two cycles of one server in one epoch give one ID.
	require.NoError(t, s.InsertCycle(ctx, a, ep, 0, burst(start+2e9, false, 0), ntp.RejectNone))

	got, err := s.EpochCycles(ctx, ep)
	require.NoError(t, err)
	require.Equal(t, []int64{a, b, d}, got)

	got, err = s.EpochCycles(ctx, ep+1)
	require.NoError(t, err)
	require.Equal(t, []int64{c}, got)

	got, err = s.EpochCycles(ctx, ep+50)
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestEpochsMissingComparisons(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	a := addTestServer(t, s, "a.example", false)
	const ep = int64(28_046_875)
	for i := int64(0); i < 6; i++ {
		require.NoError(t, s.InsertCycle(ctx, a, ep+i, 0, burst(scheduler.Start(ep+i)+1e8, false, 0), ntp.RejectNone))
	}
	// A failed cycle without a sample does not count.
	require.NoError(t, s.InsertCycle(ctx, a, ep+7, 0, ntp.CycleResult{Best: -1}, ntp.RejectDNS))
	// Epochs ep+1 and ep+3 already have comparisons.
	for _, k := range []int64{ep + 1, ep + 3} {
		require.NoError(t, s.UpsertComparisons(ctx, []ComparisonRow{{Epoch: k, TNs: scheduler.Start(k), ServerID: a, Mode: "ensemble", Reason: "ensemble_too_few", Members: 1}}))
	}
	from, to := scheduler.Start(ep), scheduler.Start(ep+10)
	got, err := s.EpochsMissingComparisons(ctx, from, to, 200)
	require.NoError(t, err)
	require.Equal(t, []int64{ep, ep + 2, ep + 4, ep + 5}, got)

	got, err = s.EpochsMissingComparisons(ctx, from, to, 2)
	require.NoError(t, err)
	require.Equal(t, []int64{ep, ep + 2}, got, "limit keeps the oldest")

	got, err = s.EpochsMissingComparisons(ctx, scheduler.Start(ep+2), scheduler.Start(ep+5), 200)
	require.NoError(t, err)
	require.Equal(t, []int64{ep + 2, ep + 4}, got, "time bounds")
}

// An epoch is missing as long as one of its sampled servers has no
// mode-ensemble row (mode c emits one per sampled server), so a partially
// flushed epoch is healed again when the rest arrives.
func TestEpochsMissingComparisonsPerServer(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	a := addTestServer(t, s, "a.example", false)
	b := addTestServer(t, s, "b.example", false)
	const ep = int64(28_046_875)
	for i := int64(0); i < 3; i++ {
		require.NoError(t, s.InsertCycle(ctx, a, ep+i, 0, burst(scheduler.Start(ep+i)+1e8, false, 0), ntp.RejectNone))
		require.NoError(t, s.InsertCycle(ctx, b, ep+i, 0, burst(scheduler.Start(ep+i)+2e8, false, 0), ntp.RejectNone))
	}
	row := func(k, id int64, mode string) ComparisonRow {
		return ComparisonRow{Epoch: k, TNs: scheduler.Start(k), ServerID: id, Mode: mode, Reason: "ensemble_too_few", Members: 1}
	}
	// ep: complete. ep+1: only a has its ensemble row. ep+2: b has only a
	// mode-reference row.
	require.NoError(t, s.UpsertComparisons(ctx, []ComparisonRow{
		row(ep, a, "ensemble"), row(ep, b, "ensemble"),
		row(ep+1, a, "ensemble"),
		row(ep+2, a, "ensemble"), row(ep+2, b, "reference"),
	}))
	got, err := s.EpochsMissingComparisons(ctx, scheduler.Start(ep), scheduler.Start(ep+10), 200)
	require.NoError(t, err)
	require.Equal(t, []int64{ep + 1, ep + 2}, got)
}
