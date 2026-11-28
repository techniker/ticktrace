package deviceapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The poll, the sky history and "test now" share the device: however they
// are started, the unit never sees two requests from this process at once.
func TestDeviceRequestsNeverOverlap(t *testing.T) {
	d := &device{status: map[string]int{}}
	d.histFiles = []string{"f1", "f2"}
	d.hist = map[string][]byte{
		"f1": sky1(rec(t0, -1, entry(0, 1, 40, 45, 90, true))),
		"f2": sky1(rec(t0+60, -1, entry(0, 2, 41, 45, 91, true))),
	}
	var inFlight, peak atomic.Int32
	inner := d.handler(t)
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := inFlight.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(5 * time.Millisecond)
		inner.ServeHTTP(w, r)
		inFlight.Add(-1)
	}))
	t.Cleanup(srv.Close)

	box := testBox(t)
	tg := target(t, box, srv.URL, serverPin(srv))
	p := New(Deps{Store: &fakeStore{histFiles: map[string]bool{}}, Box: box, Now: fixedNow})
	p.historyPause = 0
	admin := New(Deps{Store: &fakeStore{}, Box: box, Now: fixedNow}) // a second poller, as the admin area has

	var wg sync.WaitGroup
	for range 3 {
		wg.Add(3)
		go func() { defer wg.Done(); _, _ = p.Poll(context.Background(), tg) }()
		go func() { defer wg.Done(); _, _ = p.IngestHistory(context.Background(), tg) }()
		go func() { defer wg.Done(); _, _ = admin.HistoryFileCount(context.Background(), tg) }()
	}
	wg.Wait()
	require.Positive(t, len(d.log()))
	assert.Equal(t, int32(1), peak.Load(), "requests to one device are serialised")
}

func TestAcquireDeviceHonoursContext(t *testing.T) {
	release, err := acquireDevice(context.Background(), 9001)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err = acquireDevice(ctx, 9001)
	require.ErrorIs(t, err, context.DeadlineExceeded, "a waiting request gives up with its context")
	release()
	release2, err := acquireDevice(context.Background(), 9001)
	require.NoError(t, err, "free again after release")
	release2()
}

func TestHistoryWaitsBeforeTheFirstRead(t *testing.T) {
	p := New(Deps{Store: &fakeStore{}, Now: fixedNow})
	assert.Equal(t, HistoryStartDelay, p.historyDelay)
	assert.GreaterOrEqual(t, HistoryStartDelay, time.Minute, "the first history read never coincides with the first poll")
	assert.Equal(t, 30*time.Minute, HistoryInterval)
}
