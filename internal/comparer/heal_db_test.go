package comparer

import (
	"context"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/ntp"
	"sixtopia.net/ticktrace/internal/scheduler"
	"sixtopia.net/ticktrace/internal/store"
)

// openTestStore opens the test database (skipping when it is not
// configured) and removes every server, which cascades to all
// measurements and comparisons.
func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	url := os.Getenv("TICKTRACE_TEST_DB_URL")
	if url == "" {
		t.Skip("TICKTRACE_TEST_DB_URL not set")
	}
	ctx := context.Background()
	st, err := store.Open(ctx, url)
	require.NoError(t, err)
	t.Cleanup(st.Close)
	list, err := st.ListServers(ctx)
	require.NoError(t, err)
	for _, s := range list {
		require.NoError(t, st.RemoveServer(ctx, s.ID))
	}
	return st
}

// oneShot is a single-request burst at t1 with the given offset.
func oneShot(t1, offset int64) ntp.CycleResult {
	r := ntp.RequestRecord{
		T1: t1, T2: t1 + 1000, T3: t1 + 2000, T4: t1 + 3000,
		OffsetNs: offset, DelayNs: 2_000_000, Stratum: 1, Poll: 6, Precision: -20,
		RootDelayNs: 1000, RootDispNs: 1000, RefID: [4]byte{'G', 'P', 'S', 0},
		TxSrc: ntp.TSKernel, RxSrc: ntp.TSKernel, HasHeader: true, HasTimes: true,
	}
	return ntp.CycleResult{Addr: netip.MustParseAddrPort("192.0.2.7:123"), Requests: []ntp.RequestRecord{r}, Best: 0}
}

// A collector buffer flush can write an epoch partially (the
// reference's sample first, another server's later). Healing works per
// (server, epoch), so the second part is computed too, with a real Δ.
func TestHealPartialFlushDB(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	ref, err := st.AddServer(ctx, store.Server{Host: "ref.example", Port: 123, Label: "ref", IsReference: true, Enabled: true, IntervalS: 64, BackoffMult: 1})
	require.NoError(t, err)
	srvID, err := st.AddServer(ctx, store.Server{Host: "b.example", Port: 123, Label: "b", Enabled: true, IntervalS: 64, BackoffMult: 1})
	require.NoError(t, err)

	k := scheduler.Index(time.Now().UnixNano())
	e := k - 100 // older than the lookback, inside the 24 h heal window
	start := scheduler.Start(e)
	c := New(Deps{Store: st})

	require.NoError(t, st.InsertCycle(ctx, ref, e, 0, oneShot(start+100_000_000, 1_000), ntp.RejectNone))
	c.pass(ctx, k)
	rows, err := st.Comparisons(ctx, ref, ModeEnsemble, start, start+1)
	require.NoError(t, err)
	require.Len(t, rows, 1, "first part healed")

	// The rest of the epoch arrives later.
	require.NoError(t, st.InsertCycle(ctx, srvID, e, 0, oneShot(start+200_000_000, 5_000), ntp.RejectNone))
	c.pass(ctx, k)
	rows, err = st.Comparisons(ctx, srvID, ModeReference, start, start+1)
	require.NoError(t, err)
	require.Len(t, rows, 1, "late server healed in mode reference")
	require.NotNil(t, rows[0].DeltaNs, "reason %q", rows[0].Reason)
	require.Equal(t, int64(4_000), *rows[0].DeltaNs)
	rows, err = st.Comparisons(ctx, srvID, ModeEnsemble, start, start+1)
	require.NoError(t, err)
	require.Len(t, rows, 1, "late server healed in mode ensemble")
}
