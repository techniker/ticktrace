package store

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/ntp"
	"sixtopia.net/ticktrace/internal/scheduler"
)

func TestServerLimitsRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)

	svs, err := s.ListServers(ctx)
	require.NoError(t, err)
	require.Equal(t, Limits{}, svs[0].Limits, "all limits empty by default")

	l := Limits{OffsetNs: ptr(int64(800_000)), RootDistNs: ptr(int64(5_000_000)), DelayNs: ptr(int64(20_000_000)), TempC: ptr(int64(55))}
	require.NoError(t, s.SetServerLimits(ctx, id, l))
	svs, err = s.ListServers(ctx)
	require.NoError(t, err)
	require.Equal(t, l, svs[0].Limits)

	require.NoError(t, s.SetServerLimits(ctx, id, Limits{TempC: ptr(int64(-5))}))
	svs, err = s.ListServers(ctx)
	require.NoError(t, err)
	require.Equal(t, Limits{TempC: ptr(int64(-5))}, svs[0].Limits)

	require.Error(t, s.SetServerLimits(ctx, id, Limits{OffsetNs: ptr(int64(-1))}), "negative limit rejected")
	require.ErrorIs(t, s.SetServerLimits(ctx, id+99, l), pgx.ErrNoRows)
}

func TestStatusEvents(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	a := addTestServer(t, s, "a.example", false)
	b := addTestServer(t, s, "b.example", false)
	addTestServer(t, s, "c.example", false) // no events

	cur, err := s.CurrentStatuses(ctx)
	require.NoError(t, err)
	require.Empty(t, cur)

	evs := []StatusEvent{
		{ServerID: a, TNs: realNs, State: "unreachable", Reason: "no measurement yet"},
		{ServerID: a, TNs: realNs + 64e9 + 7, State: "synchronized"},
		{ServerID: b, TNs: realNs + 1, State: "refused", Reason: "x"},
		// Older than b's first, inserted later: current is by time, not insertion.
		{ServerID: b, TNs: realNs - 64e9, State: "rate_limited", Reason: "y"},
	}
	for _, e := range evs {
		require.NoError(t, s.InsertStatusEvent(ctx, e))
	}
	cur, err = s.CurrentStatuses(ctx)
	require.NoError(t, err)
	require.Len(t, cur, 2)
	require.Equal(t, evs[1], cur[a])
	require.Equal(t, evs[2], cur[b])

	got, err := s.StatusEvents(ctx, a, realNs, realNs+64e9+7)
	require.NoError(t, err)
	require.Equal(t, []StatusEvent{evs[0]}, got, "half-open range, exact ns")
	got, err = s.StatusEvents(ctx, a, realNs, realNs+64e9+8)
	require.NoError(t, err)
	require.Equal(t, []StatusEvent{evs[0], evs[1]}, got)

	require.Error(t, s.InsertStatusEvent(ctx, StatusEvent{ServerID: a, TNs: realNs, State: "bogus"}))
}

func TestLatestCycleEpochSampleAndComparison(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	a := addTestServer(t, s, "a.example", false)
	const ep = int64(28_046_875) // Start(ep) ≈ 1.795e18
	from := scheduler.Start(ep - 5)

	_, ok, err := s.LatestCycle(ctx, a, from, ep+2)
	require.NoError(t, err)
	require.False(t, ok)

	base := scheduler.Start(ep) + 300_000_000
	require.NoError(t, s.InsertCycle(ctx, a, ep, 1, burst(base, false, 0), ntp.RejectNone))
	require.NoError(t, s.InsertCycle(ctx, a, ep+1, 1, ntp.CycleResult{Best: -1}, ntp.RejectTimeout))
	// A later epoch beyond maxEpoch is ignored.
	require.NoError(t, s.InsertCycle(ctx, a, ep+2, 1, burst(base+2*64e9, false, 0), ntp.RejectNone))

	c, ok, err := s.LatestCycle(ctx, a, from, ep+1)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, CycleInfo{Epoch: ep + 1, HasSample: false, Reason: "timeout"}, c)

	c, ok, err = s.LatestCycle(ctx, a, from, ep)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, CycleInfo{Epoch: ep, HasSample: true}, c)

	// Outside the time window: none.
	_, ok, err = s.LatestCycle(ctx, a, scheduler.Start(ep+1)+10e9, ep+1)
	require.NoError(t, err)
	require.False(t, ok)

	smp, ok, err := s.EpochSample(ctx, a, ep)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, base, smp.TNs)
	require.Equal(t, int64(-123456), smp.OffsetNs)
	require.Equal(t, int64(2_500_000), smp.UncertaintyNs)
	require.Equal(t, int64(1_000_000), smp.RootDelayNs)
	require.Equal(t, "10.1.2.3", smp.RefID)
	_, ok, err = s.EpochSample(ctx, a, ep+1)
	require.NoError(t, err)
	require.False(t, ok)

	d, u := int64(4200), int64(900)
	require.NoError(t, s.UpsertComparisons(ctx, []ComparisonRow{
		{Epoch: ep - 1, TNs: scheduler.Start(ep - 1), ServerID: a, Mode: "ensemble", DeltaNs: &d, UNs: &u, Members: 3},
		{Epoch: ep, TNs: scheduler.Start(ep), ServerID: a, Mode: "ensemble", Reason: "ensemble_too_few", Members: 2},
		{Epoch: ep + 2, TNs: scheduler.Start(ep + 2), ServerID: a, Mode: "ensemble", DeltaNs: &u, UNs: &u, Members: 3},
		{Epoch: ep - 1, TNs: scheduler.Start(ep - 1), ServerID: a, Mode: "reference", DeltaNs: &u, UNs: &u},
	}))
	r, ok, err := s.EpochComparison(ctx, a, "ensemble", ep)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, ep, r.Epoch)
	require.Nil(t, r.DeltaNs, "a gap row")
	r, ok, err = s.EpochComparison(ctx, a, "ensemble", ep-1)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, d, *r.DeltaNs)
	require.Equal(t, u, *r.UNs)
	_, ok, err = s.EpochComparison(ctx, a, "ensemble", ep+1)
	require.NoError(t, err)
	require.False(t, ok, "no row for the exact epoch: an older or newer one is never returned")
	_, ok, err = s.EpochComparison(ctx, a, "reference", ep)
	require.NoError(t, err)
	require.False(t, ok)
}

func TestDashboardContent(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	_, err := s.pool.Exec(ctx, `TRUNCATE dashboard_link, dashboard_text RESTART IDENTITY`)
	require.NoError(t, err)

	l1, err := s.AddLink(ctx, "Home", "https://example.org/")
	require.NoError(t, err)
	l2, err := s.AddLink(ctx, "Docs", "http://example.org/docs")
	require.NoError(t, err)
	_, err = s.AddLink(ctx, "Bad", "javascript:alert(1)")
	require.Error(t, err, "table rejects non-http(s) URLs")

	ls, err := s.ListLinks(ctx)
	require.NoError(t, err)
	require.Len(t, ls, 2)
	require.Equal(t, l1, ls[0].ID)
	require.NoError(t, s.MoveLink(ctx, l2, 0))
	ls, _ = s.ListLinks(ctx)
	require.Equal(t, l2, ls[0].ID)
	require.NoError(t, s.RemoveLink(ctx, l1))
	require.ErrorIs(t, s.RemoveLink(ctx, l1), pgx.ErrNoRows)
	require.ErrorIs(t, s.MoveLink(ctx, l1, 3), pgx.ErrNoRows)

	t1, err := s.AddText(ctx, "# one")
	require.NoError(t, err)
	t2, err := s.AddText(ctx, "two")
	require.NoError(t, err)
	require.NoError(t, s.MoveText(ctx, t2, -1))
	ts, err := s.ListTexts(ctx)
	require.NoError(t, err)
	require.Equal(t, []int64{t2, t1}, []int64{ts[0].ID, ts[1].ID})
	require.Equal(t, "two", ts[0].Markdown)
	require.NoError(t, s.RemoveText(ctx, t1))
	require.ErrorIs(t, s.RemoveText(ctx, t1), pgx.ErrNoRows)
}

func TestStatusCurrentUpsert(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	a := addTestServer(t, s, "a.example", false)
	b := addTestServer(t, s, "b.example", false)

	got, err := s.StatusCurrents(ctx)
	require.NoError(t, err)
	require.Empty(t, got)

	c1 := StatusCurrent{ServerID: a, State: "synchronized", WithinUncertaintyOfLimit: []string{"offset", "delta"},
		LimitBasis: "delta_reference", AsOfNs: realNs + 7, EvaluatedNs: realNs + 30e9 + 3}
	require.NoError(t, s.UpsertStatusCurrent(ctx, c1))
	require.NoError(t, s.UpsertStatusCurrent(ctx, StatusCurrent{ServerID: b, State: "unreachable", Reason: "r", AsOfNs: realNs, EvaluatedNs: realNs}))
	got, err = s.StatusCurrents(ctx)
	require.NoError(t, err)
	require.Equal(t, c1, got[a], "exact ns, text[] round trip")
	require.Equal(t, []string{}, got[b].WithinUncertaintyOfLimit, "nil stored as empty, read as empty")

	// Replaced, not appended.
	c2 := StatusCurrent{ServerID: a, State: "outside_limit", Reason: "x", AsOfNs: realNs + 64e9, EvaluatedNs: realNs + 94e9}
	c2.WithinUncertaintyOfLimit = []string{}
	require.NoError(t, s.UpsertStatusCurrent(ctx, c2))
	got, err = s.StatusCurrents(ctx)
	require.NoError(t, err)
	require.Len(t, got, 2)
	require.Equal(t, c2, got[a])

	require.Error(t, s.UpsertStatusCurrent(ctx, StatusCurrent{ServerID: a, State: "bogus"}))
	require.Error(t, s.UpsertStatusCurrent(ctx, StatusCurrent{ServerID: a + 99, State: "synchronized"}), "FK")
}

func TestStatusEventBefore(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	a := addTestServer(t, s, "a.example", false)
	day := int64(24 * 3600e9)
	for _, e := range []StatusEvent{
		{ServerID: a, TNs: realNs - 90*day + 5, State: "unreachable", Reason: "old"},
		{ServerID: a, TNs: realNs - 10*day + 7, State: "unsynchronized", Reason: "x"},
		{ServerID: a, TNs: realNs - 3*day, State: "synchronized"},
	} {
		require.NoError(t, s.InsertStatusEvent(ctx, e))
	}
	e, ok, err := s.StatusEventBefore(ctx, a, realNs-7*day)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "unsynchronized", e.State, "newest event before the instant, months-old chunk included")
	require.Equal(t, realNs-10*day+7, e.TNs)
	e, ok, _ = s.StatusEventBefore(ctx, a, realNs-3*day)
	require.True(t, ok)
	require.Equal(t, "unsynchronized", e.State, "strictly before")
	e, ok, _ = s.StatusEventBefore(ctx, a, realNs-3*day+1)
	require.Equal(t, "synchronized", e.State)
	_, ok, err = s.StatusEventBefore(ctx, a, realNs-100*day)
	require.NoError(t, err)
	require.False(t, ok)
}
