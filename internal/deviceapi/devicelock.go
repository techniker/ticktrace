package deviceapi

import (
	"context"
	"sync"
)

// deviceSlots serialises every request to one device within this process:
// the poll, each sky history request and the admin "test now" take turns
// and never reach the unit at the same time. meinbergOS serves its REST API
// from a daemon that a watchdog restarts when it stops responding, and that
// restart discards the unit's sky history, so TickTrace never adds
// concurrent load of its own.
var deviceSlots sync.Map // server ID → chan struct{} (capacity 1)

// acquireDevice waits for the device of serverID to be free, or for ctx to
// end; the returned function releases it.
func acquireDevice(ctx context.Context, serverID int64) (func(), error) {
	v, _ := deviceSlots.LoadOrStore(serverID, make(chan struct{}, 1))
	slot := v.(chan struct{})
	select {
	case slot <- struct{}{}:
		return func() { <-slot }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
