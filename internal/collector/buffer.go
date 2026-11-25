package collector

import "sixtopia.net/ticktrace/internal/ntp"

// bufferCap is the number of unwritten cycles kept while the store is
// unavailable: about 2.8 hours of one server probed every second, or
// about 7 days of 1.5 servers at 64 s. A cycle at a sub-epoch interval
// holds one or a few requests, so the buffer stays at a few megabytes.
const bufferCap = 10_000

// pending is a cycle waiting to be written.
type pending struct {
	serverID, epoch int64
	intervalS       int // intended probing interval at probe time, in seconds
	cr              ntp.CycleResult
	reason          ntp.RejectReason
}

// cycleBuffer is a bounded FIFO of unwritten cycles. When full, pushing
// drops the oldest entry and counts it in dropped. It is not safe for
// concurrent use; only the collector's write phase touches it.
type cycleBuffer struct {
	items   []pending
	dropped uint64
}

// push appends p, dropping the oldest entry if the buffer is full. It
// reports whether an entry was dropped.
func (b *cycleBuffer) push(p pending) bool {
	dropped := false
	if len(b.items) >= bufferCap {
		b.items[0] = pending{}
		b.items = b.items[1:]
		b.dropped++
		dropped = true
	}
	b.items = append(b.items, p)
	return dropped
}

// peek returns the oldest entry.
func (b *cycleBuffer) peek() (pending, bool) {
	if len(b.items) == 0 {
		return pending{}, false
	}
	return b.items[0], true
}

// pop removes the oldest entry.
func (b *cycleBuffer) pop() {
	if len(b.items) == 0 {
		return
	}
	b.items[0] = pending{}
	b.items = b.items[1:]
	if len(b.items) == 0 {
		b.items = nil
	}
}

func (b *cycleBuffer) len() int { return len(b.items) }
