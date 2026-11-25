// Package collector drives measurement: once per 64 s epoch it probes every
// due server concurrently, records the host clock state, and writes results
// to the store. A server with an interval shorter than an epoch is probed
// at the grid times epoch start + n x interval inside the epoch. Store
// outages never stall probing; unwritten cycles wait in a bounded buffer.
package collector

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/netip"
	"sync"
	"time"

	"sixtopia.net/ticktrace/internal/hostclock"
	"sixtopia.net/ticktrace/internal/ntp"
	"sixtopia.net/ticktrace/internal/scheduler"
	"sixtopia.net/ticktrace/internal/store"
)

// storeCallTimeout bounds every store call, so a hanging database cannot
// stall the epoch loop.
const storeCallTimeout = 5 * time.Second

// writePhaseTimeout bounds all writes of one epoch (host clock, buffer
// flush, new cycles, KoD updates). Cycles not written by then are buffered.
const writePhaseTimeout = 20 * time.Second

// maxJitter bounds the per-server start delay within an epoch.
const maxJitter = 500 * time.Millisecond

// lateEpochGrace is how late an epoch may still be started when the
// previous one overran its end (a sub-epoch server's last cycle ends just
// before the next epoch, and its write can take a few milliseconds more);
// a later start skips the epoch (logged).
const lateEpochGrace = 2 * time.Second

// Store is the subset of the repository the collector uses.
type Store interface {
	ListServers(ctx context.Context) ([]store.Server, error)
	InsertCycle(ctx context.Context, serverID, epoch int64, intervalS int, cr ntp.CycleResult, cycleReason ntp.RejectReason) error
	InsertHostClock(ctx context.Context, r hostclock.Reading) error
	UpdateKoD(ctx context.Context, id int64, s ntp.KoDState) error
	LastCycleEpoch(ctx context.Context, serverID int64) (int64, bool, error)
}

// Resolver looks up the addresses of a host name.
type Resolver func(ctx context.Context, host string) ([]netip.Addr, error)

// Deps are the collector's collaborators. Nil function fields and a zero
// Burst get production defaults in New.
type Deps struct {
	Store         Store
	Transport     ntp.Transport
	Resolve       Resolver
	Burst         ntp.BurstConfig
	Now           func() time.Time
	SleepUntil    func(ctx context.Context, t time.Time) error
	ReadHostClock func() (hostclock.Reading, error)
	Log           *slog.Logger
	// Jitter returns the delay before a server's burst starts, in [0, 500 ms).
	// For a sub-epoch interval it is scaled down to [0, interval/8) so the
	// cycle stays inside its slot.
	Jitter func() time.Duration
	// MaxProbesPerSecond caps the NTP requests sent per second across all
	// servers (a token bucket with a burst of the same size), so that a
	// misconfiguration cannot flood the network. Requests over the cap
	// wait; slots that can no longer be met are skipped. 0 means no cap.
	MaxProbesPerSecond int
}

// Collector runs the epoch loop.
type Collector struct {
	d   Deps
	buf cycleBuffer
	// storeTimeout bounds each store call, writeTimeout the whole write
	// phase of an epoch. Tests shorten them.
	storeTimeout time.Duration
	writeTimeout time.Duration
	// kodOverride holds kiss-o'-death states not yet persisted. It is
	// applied to every ListServers snapshot, so a RATE or DENY is honoured
	// even while the store write fails, and retried each epoch until the
	// write succeeds. Only the epoch loop touches it.
	kodOverride map[int64]ntp.KoDState
	// permanentDropped counts cycles dropped because the store rejected
	// them with an integrity error (store.IsPermanent).
	permanentDropped uint64
	// lastProbed holds the last epoch each server was due in. For a server
	// under a RATE back-off it is seeded once from the store (seeded marks
	// that), so a restart cannot shorten the back-off.
	// Only the epoch loop touches these.
	lastProbed map[int64]int64
	seeded     map[int64]bool
	// lastSlot holds the grid time (Unix ns) of each server's last
	// scheduled cycle. A sub-epoch server skips slots closer than its
	// effective interval to it, so a RATE back-off received in one epoch
	// is not shortened by the grid of the next. Only the epoch loop
	// touches it.
	lastSlot map[int64]int64
}

// New returns a collector, filling unset dependencies with defaults.
func New(d Deps) *Collector {
	if d.Resolve == nil {
		d.Resolve = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	if d.Burst.Count == 0 {
		d.Burst = ntp.DefaultBurstConfig()
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.SleepUntil == nil {
		d.SleepUntil = sleepUntil
	}
	if d.ReadHostClock == nil {
		d.ReadHostClock = hostclock.Read
	}
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	if d.Jitter == nil {
		d.Jitter = func() time.Duration { return rand.N(maxJitter) }
	}
	if d.MaxProbesPerSecond > 0 {
		d.Transport = &limitedTransport{Transport: d.Transport, lim: newTokenBucket(d.MaxProbesPerSecond)}
	}
	return &Collector{
		d:            d,
		storeTimeout: storeCallTimeout,
		writeTimeout: writePhaseTimeout,
		kodOverride:  map[int64]ntp.KoDState{},
		lastProbed:   map[int64]int64{},
		seeded:       map[int64]bool{},
		lastSlot:     map[int64]int64{},
	}
}

func sleepUntil(ctx context.Context, t time.Time) error {
	d := time.Until(t)
	if d <= 0 {
		return ctx.Err()
	}
	tm := time.NewTimer(d)
	defer tm.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-tm.C:
		return nil
	}
}

// finalFlushTimeout bounds the buffer flush performed on shutdown.
const finalFlushTimeout = 5 * time.Second

// Run probes at every epoch boundary until ctx ends, then flushes the
// write buffer once more and returns nil. Bursts still in flight when ctx
// ends are discarded.
//
// Epochs never overlap: the next epoch is chosen after RunEpoch returns
// (see nextEpoch). Worst case an epoch takes storeCallTimeout + one burst
// + one storeCallTimeout per pending KoD update + writePhaseTimeout; KoD
// updates are rare (a server kisses at most once per burst). With
// sub-epoch servers RunEpoch lasts until their last slot, just before the
// next epoch; an overrun of up to lateEpochGrace starts the next epoch
// late instead of skipping it.
func (c *Collector) Run(ctx context.Context) error {
	var last int64
	haveLast := false
	for {
		nowNs := c.d.Now().UnixNano()
		n := scheduler.Index(nowNs) + 1
		if haveLast && n == last+2 && nowNs-scheduler.Start(last+1) < int64(lateEpochGrace) {
			// The previous epoch overran its end by a little (its last
			// sub-epoch cycle and write): run the next one late rather
			// than skip it.
			n = last + 1
		}
		k := c.nextEpoch(n, last, haveLast)
		if err := c.d.SleepUntil(ctx, time.Unix(0, scheduler.Start(k))); err != nil || ctx.Err() != nil {
			break
		}
		c.RunEpoch(ctx, k)
		last, haveLast = k, true
	}
	fctx, cancel := context.WithTimeout(context.Background(), finalFlushTimeout)
	defer cancel()
	c.flush(fctx, c.d.Log.With("phase", "shutdown"))
	if n := c.buf.len(); n > 0 {
		c.d.Log.Warn("shutdown with unwritten cycles", "pending", n, "dropped", c.buf.dropped)
	}
	return nil
}

// nextEpoch picks the epoch to run after last, given n = Index(now)+1.
// Normal progress or a backward step of at most one epoch gives
// max(n, last+1), so no epoch runs twice; a forward jump skips epochs
// (logged). A backward step of more than one epoch resumes at n rather
// than idling until the clock catches up with last (logged).
func (c *Collector) nextEpoch(n, last int64, haveLast bool) int64 {
	if !haveLast {
		return n
	}
	if n < last {
		c.d.Log.Warn("monitor clock stepped back", "epochs", last+1-n, "last", last, "next", n)
		return n
	}
	k := max(n, last+1)
	if k > last+1 {
		c.d.Log.Warn("skipped epochs", "skipped", k-last-1, "last", last, "next", k)
	}
	return k
}

// RunEpoch performs epoch k: it reads the host clock, probes all due
// servers concurrently (a sub-epoch server at each of its slots, its
// cycles one after another), then writes the results. Every store call is
// bounded by storeTimeout; unwritten cycles are buffered.
//
// The write phase (KoD, host clock, buffer flush, cycles) starts once every
// due server has delivered its first cycle of the epoch, bounded by
// writeTimeout as before; without sub-epoch servers that is after all
// bursts. Later cycles of sub-epoch servers are written as they complete,
// each bounded by storeTimeout and by the time left in the epoch; after
// the first failed write of the epoch the rest are buffered without trying.
// A kiss stops the server's remaining slots in the epoch at once.
func (c *Collector) RunEpoch(ctx context.Context, k int64) {
	log := c.d.Log.With("epoch", k)
	hc, hcErr := c.d.ReadHostClock()
	if hcErr != nil {
		log.Warn("host clock read failed; continuing without it", "err", hcErr)
	}

	lctx, lcancel := context.WithTimeout(ctx, c.storeTimeout)
	servers, err := c.d.Store.ListServers(lctx)
	lcancel()
	if err != nil {
		log.Warn("list servers failed; skipping probes and flush this epoch", "err", err)
		if hcErr == nil {
			c.writeHostClock(ctx, log, hc)
		}
		return
	}

	listed := make(map[int64]bool, len(servers))
	byID := make(map[int64]store.Server, len(servers))
	entries := make([]scheduler.Entry, 0, len(servers))
	for _, s := range servers {
		listed[s.ID] = true
		s = c.withOverride(s)
		if !s.Probed() {
			continue
		}
		byID[s.ID] = s
		e := scheduler.Entry{
			ID:          s.ID,
			Mult:        scheduler.MultOf(scheduler.EffectiveIntervalS(s.IntervalS, s.BackoffMult)),
			Backoff:     scheduler.BackoffEpochs(s.IntervalS, s.BackoffMult),
			IsReference: s.IsReference,
		}
		if e.Backoff > 1 {
			c.seedLastProbed(ctx, log, s.ID, k)
		}
		if lp, ok := c.lastProbed[s.ID]; ok && lp > k {
			// The monitor clock stepped back past the last probe; the
			// real gap is unknown, so count it as a probe now.
			c.lastProbed[s.ID] = k
		}
		e.LastProbed, e.HasLast = c.lastProbed[s.ID]
		entries = append(entries, e)
	}
	due := scheduler.Due(k, entries)
	intervals := intendedIntervals(byID)
	for _, id := range due {
		c.lastProbed[id] = k
	}
	for _, m := range []map[int64]int64{c.lastProbed, c.lastSlot} {
		for id := range m {
			if !listed[id] {
				delete(m, id)
			}
		}
	}
	for id := range c.seeded {
		if !listed[id] {
			delete(c.seeded, id)
		}
	}

	jobs := make([]job, 0, len(due))
	total := 0
	for _, id := range due {
		s := byID[id]
		eff := scheduler.EffectiveIntervalS(s.IntervalS, s.BackoffMult)
		j := job{s: s, effS: eff, recordS: intervals[id], slots: c.slots(k, id, eff)}
		if len(j.slots) == 0 {
			continue
		}
		jobs = append(jobs, j)
		total += len(j.slots)
	}

	// The channel holds every cycle the epoch can produce, so a slow
	// store never blocks probing.
	results := make(chan pending, total)
	var wg sync.WaitGroup
	for _, j := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.runJob(ctx, log, k, j, results)
		}()
	}
	go func() {
		wg.Wait()
		close(results)
	}()

	var batch []pending
	first := make(map[int64]bool, len(jobs))
	phaseDone, storeFailed := false, false
	for p := range results {
		if ctx.Err() != nil {
			continue // drained; nothing more is recorded (see below)
		}
		c.lastSlot[p.serverID] = p.cr.SlotNs
		if !phaseDone {
			batch = append(batch, p)
			first[p.serverID] = true
			if len(first) == len(jobs) {
				phaseDone = true
				storeFailed = !c.writePhase(ctx, log, hc, hcErr, listed, byID, batch)
			}
			continue
		}
		if p.cr.Kiss != "" {
			c.applyKoD(ctx, log, byID[p.serverID], p.cr.Kiss)
		}
		if storeFailed {
			c.buffer(log, p)
			continue
		}
		storeFailed = !c.writeInEpoch(ctx, log, k, p)
	}

	if ctx.Err() != nil {
		log.Info("shutdown during epoch; partial bursts not recorded")
		return
	}
	if !phaseDone {
		c.writePhase(ctx, log, hc, hcErr, listed, byID, batch)
	}
}

// job is the probing plan of one due server in one epoch.
type job struct {
	s       store.Server
	effS    int     // effective interval (s), RATE back-off included
	recordS int     // interval recorded with each cycle (see intendedIntervals)
	slots   []int64 // grid times (Unix ns) of its cycles, ascending
}

// slots returns the grid times of server id's cycles in epoch k for the
// effective interval effS: the epoch start, or every slot of a sub-epoch
// interval except those closer than effS after the server's last
// scheduled slot (a back-off is never shortened by the grid).
func (c *Collector) slots(k, id int64, effS int) []int64 {
	start := scheduler.Start(k)
	last, hasLast := c.lastSlot[id]
	sub := scheduler.SubEpoch(effS)
	var out []int64
	for _, off := range scheduler.SlotOffsets(effS) {
		t := start + int64(off)
		if sub && hasLast && t > last && t-last < int64(effS)*int64(time.Second) {
			continue
		}
		out = append(out, t)
	}
	return out
}

// runJob runs one server's cycles of the epoch one after another and sends
// each completed cycle to out. A cycle starts on its slot or not at all: a
// slot that has already begun when the previous cycle ends (a reply slower
// than the interval, or the probe cap, made that cycle overrun) is skipped,
// so a late reply costs the next slot. Running it late instead would put
// it closer than the interval to the following on-time cycle. Every cycle
// thus starts on the grid, consecutive cycles are at least the interval
// minus the start jitter apart, and the last one starts before the epoch
// ends. The first slot always runs. A kiss ends the server's epoch. A
// cycle cut short by ctx is not sent.
func (c *Collector) runJob(ctx context.Context, log *slog.Logger, k int64, j job, out chan<- pending) {
	cfg := burstFor(c.d.Burst, j.effS)
	skipped := 0
	for i, slot := range j.slots {
		if ctx.Err() != nil {
			return
		}
		if i > 0 && c.d.Now().UnixNano() > slot {
			skipped++
			continue
		}
		if slot != scheduler.Start(k) {
			if err := c.d.SleepUntil(ctx, time.Unix(0, slot)); err != nil {
				return
			}
		}
		p := c.probe(ctx, log, j.s, k, cfg, j.effS)
		if ctx.Err() != nil {
			return
		}
		p.cr.SlotNs = slot
		p.intervalS = j.recordS
		out <- p
		if p.cr.Kiss != "" {
			break
		}
	}
	if skipped > 0 {
		log.Warn("late slots skipped", "server", j.s.ID, "skipped", skipped, "interval_s", j.effS)
	}
}

// subEpochJitter is the jitter bound for a sub-epoch interval: interval/8,
// at most maxJitter.
func subEpochJitter(effS int) time.Duration {
	if !scheduler.SubEpoch(effS) {
		return maxJitter
	}
	return min(maxJitter, time.Duration(effS)*time.Second/8)
}

// minReplyTimeout is the shortest reply timeout of a sub-epoch burst. A
// server that answers in more than 3/4 of a short interval is slow, not
// unreachable; its late reply costs the next slot instead (see runJob).
const minReplyTimeout = 1500 * time.Millisecond

// burstFor adapts the burst to the interval so that one cycle (jitter +
// burst + last reply timeout) normally ends before the server's next slot.
// An interval of an epoch or more, and 16 or 32 s, keep the base burst (4
// requests, 2 s apart, 1.5 s timeout). Shorter intervals get the largest
// burst that fits: 3 requests at 8 s, one request at 4, 2 and 1 s. The
// reply timeout is max(3/4 of the interval, minReplyTimeout), never more
// than the base timeout: 1.5 s at every interval with the defaults. Only
// at 1 s can a cycle then overrun its slot (a reply after 1 s); the next
// slot is skipped (see runJob). At those rates the per-epoch
// minimum-delay selection over the cycles does the burst's work (clock
// filter).
func burstFor(base ntp.BurstConfig, effS int) ntp.BurstConfig {
	if !scheduler.SubEpoch(effS) {
		return base
	}
	iv := time.Duration(effS) * time.Second
	cfg := base
	if t := max(iv*3/4, minReplyTimeout); cfg.Timeout <= 0 || cfg.Timeout > t {
		cfg.Timeout = t
	}
	n := 1
	if room := iv - cfg.Timeout - subEpochJitter(effS); room > 0 && base.Spacing > 0 {
		n = int((room-1)/base.Spacing) + 1
	}
	cfg.Count = max(1, min(base.Count, n))
	return cfg
}

// writePhase is the epoch's main write phase over the cycles collected so
// far: earlier unpersisted KoD states first, then the kisses of batch,
// each on its own deadline derived from ctx rather than the write phase,
// so a slow store cannot make a RATE or DENY be forgotten; then, within
// writeTimeout, the host clock reading, the buffer flush and the cycles.
// It reports whether the store took every write.
func (c *Collector) writePhase(ctx context.Context, log *slog.Logger, hc hostclock.Reading, hcErr error,
	listed map[int64]bool, byID map[int64]store.Server, batch []pending) bool {
	c.retryKoD(ctx, log, listed)
	for _, p := range batch {
		if p.cr.Kiss != "" {
			c.applyKoD(ctx, log, byID[p.serverID], p.cr.Kiss)
		}
	}

	wctx, wcancel := context.WithTimeout(ctx, c.writeTimeout)
	defer wcancel()
	if hcErr == nil {
		c.writeHostClock(wctx, log, hc)
	}
	c.flush(wctx, log)
	ok := c.buf.len() == 0
	for _, p := range batch {
		if wctx.Err() != nil {
			c.buffer(log, p)
			ok = false
		} else if !c.write(wctx, log, p) {
			ok = false
		}
	}
	if wctx.Err() != nil {
		log.Warn("write phase deadline reached; remaining cycles buffered", "pending", c.buf.len())
		ok = false
	}
	return ok
}

// writeInEpoch writes a cycle completed after the write phase, bounded by
// storeTimeout and by the time left before the next epoch (a cycle that
// cannot be tried in time is buffered). It reports success.
func (c *Collector) writeInEpoch(ctx context.Context, log *slog.Logger, k int64, p pending) bool {
	left := time.Duration(scheduler.Start(k+1)-c.d.Now().UnixNano()) - 100*time.Millisecond
	if left <= 0 {
		c.buffer(log, p)
		return false
	}
	wctx, cancel := context.WithTimeout(ctx, left)
	defer cancel()
	return c.write(wctx, log, p)
}

// intendedIntervals returns, per probed server, the probing interval in
// seconds in force at probe time: scheduler.EffectiveIntervalS for a
// normal server. A reference that follows the others is probed only in
// epochs in which another server is due, i.e. every m epochs at its phase
// (m: the smallest scheduler.MultOf among the others). It records its own
// sub-epoch interval when the others are due in every epoch (m = 1), else
// max(its own interval from scheduler.Interval, m epochs). The series
// builder then finds a complete regular grid. A reference probed alone
// follows its own effective interval.
func intendedIntervals(byID map[int64]store.Server) map[int64]int {
	minOther := 0
	for _, s := range byID {
		if s.IsReference {
			continue
		}
		if m := scheduler.MultOf(scheduler.EffectiveIntervalS(s.IntervalS, s.BackoffMult)); minOther == 0 || m < minOther {
			minOther = m
		}
	}
	followsOthers := minOther > 0
	out := make(map[int64]int, len(byID))
	for id, s := range byID {
		iv := int(scheduler.Interval(s.IntervalS, s.BackoffMult, s.IsReference, followsOthers) / time.Second)
		if s.IsReference && followsOthers && !(scheduler.SubEpoch(iv) && minOther == 1) {
			iv = max(iv, minOther*scheduler.EpochS)
		}
		out[id] = iv
	}
	return out
}

func (c *Collector) writeHostClock(ctx context.Context, log *slog.Logger, r hostclock.Reading) {
	cctx, cancel := context.WithTimeout(ctx, c.storeTimeout)
	defer cancel()
	if err := c.d.Store.InsertHostClock(cctx, r); err != nil {
		log.Warn("host clock write failed", "err", err)
	}
}

// probe resolves s and runs one burst (cfg) against the first address,
// after a start jitter scaled to the interval effS.
func (c *Collector) probe(ctx context.Context, log *slog.Logger, s store.Server, k int64, cfg ntp.BurstConfig, effS int) pending {
	j := c.d.Jitter()
	if scheduler.SubEpoch(effS) {
		j = time.Duration(int64(j) * int64(subEpochJitter(effS)) / int64(maxJitter))
	}
	if j > 0 {
		if err := c.d.SleepUntil(ctx, c.d.Now().Add(j)); err != nil {
			return pending{serverID: s.ID, epoch: k, cr: ntp.CycleResult{Best: -1}}
		}
	}
	addr, err := c.resolve(ctx, s.Host)
	if err != nil {
		log.Warn("resolve failed", "server", s.ID, "host", s.Host, "err", err)
		return pending{serverID: s.ID, epoch: k, cr: ntp.CycleResult{Best: -1}, reason: ntp.RejectDNS}
	}
	cr := ntp.Burst(ctx, c.d.Transport, netip.AddrPortFrom(addr, s.Port), cfg)
	return pending{serverID: s.ID, epoch: k, cr: cr, reason: cycleReason(cr)}
}

type errNoAddrs struct{ host string }

func (e errNoAddrs) Error() string { return "no addresses for " + e.host }

func (c *Collector) resolve(ctx context.Context, host string) (netip.Addr, error) {
	if a, err := netip.ParseAddr(host); err == nil {
		return a, nil
	}
	addrs, err := c.d.Resolve(ctx, host)
	if err != nil {
		return netip.Addr{}, err
	}
	if len(addrs) == 0 {
		return netip.Addr{}, errNoAddrs{host}
	}
	return addrs[0].Unmap(), nil
}

// cycleReason is the reason recorded for a cycle: none when a sample was selected or the
// burst ended in a kiss, else the reject reason of the last request.
func cycleReason(cr ntp.CycleResult) ntp.RejectReason {
	if cr.Best >= 0 || cr.Kiss != "" || len(cr.Requests) == 0 {
		return ntp.RejectNone
	}
	return cr.Requests[len(cr.Requests)-1].Reject
}

func (c *Collector) applyKoD(ctx context.Context, log *slog.Logger, s store.Server, kiss string) {
	cur := ntp.KoDState{BackoffMult: s.BackoffMult, Refused: s.State == "refused"}
	next := cur.Apply(kiss)
	if next == cur {
		return
	}
	log.Info("kiss-o'-death", "server", s.ID, "kiss", kiss, "backoff_mult", next.BackoffMult, "refused", next.Refused)
	c.kodOverride[s.ID] = next
	c.persistKoD(ctx, log, s.ID, next)
}

// seedLastProbed loads a backed-off server's last probed epoch from the store
// once per process, unless this process already probed it. A failed read
// is treated as a probe in epoch k: the back-off is never shortened, at
// the cost of at most one back-off period of delay. The seed is the latest
// cycle that reached the store; cycles still buffered or dropped when the
// previous process stopped are not seen. The read runs before this epoch's
// probes and can delay them by up to storeTimeout, once per process.
func (c *Collector) seedLastProbed(ctx context.Context, log *slog.Logger, id, k int64) {
	if c.seeded[id] {
		return
	}
	if _, ok := c.lastProbed[id]; ok {
		c.seeded[id] = true
		return
	}
	sctx, cancel := context.WithTimeout(ctx, c.storeTimeout)
	last, ok, err := c.d.Store.LastCycleEpoch(sctx, id)
	cancel()
	c.seeded[id] = true
	switch {
	case err != nil:
		log.Warn("probe history unavailable; holding server for one back-off period", "server", id, "err", err)
		c.lastProbed[id] = k
	case ok:
		c.lastProbed[id] = last
	}
}

// retryKoD retries KoD states that earlier epochs could not persist.
// Servers no longer listed (removed) are forgotten.
func (c *Collector) retryKoD(ctx context.Context, log *slog.Logger, listed map[int64]bool) {
	for id, st := range c.kodOverride {
		if !listed[id] {
			delete(c.kodOverride, id)
			continue
		}
		c.persistKoD(ctx, log, id, st)
	}
}

// persistKoD writes st on its own timeout; on success the in-memory
// override is dropped, on failure it stays and is retried next epoch.
func (c *Collector) persistKoD(ctx context.Context, log *slog.Logger, id int64, st ntp.KoDState) {
	cctx, cancel := context.WithTimeout(ctx, c.storeTimeout)
	defer cancel()
	if err := c.d.Store.UpdateKoD(cctx, id, st); err != nil {
		log.Warn("kod state write failed; kept in memory and retried next epoch", "server", id, "err", err)
		return
	}
	delete(c.kodOverride, id)
}

// withOverride applies an unpersisted KoD state to a listed server.
func (c *Collector) withOverride(s store.Server) store.Server {
	o, ok := c.kodOverride[s.ID]
	if !ok {
		return s
	}
	s.BackoffMult = o.BackoffMult
	if o.Refused {
		s.State = "refused"
	}
	return s
}

// pendingKoD returns the number of KoD states not yet persisted.
func (c *Collector) pendingKoD() int { return len(c.kodOverride) }

// flush writes buffered cycles oldest first, stopping at the first
// transient failure. A cycle the store rejects permanently (an integrity
// violation, e.g. its server was removed) is dropped so it cannot block
// the cycles behind it.
func (c *Collector) flush(ctx context.Context, log *slog.Logger) {
	for {
		p, ok := c.buf.peek()
		if !ok {
			return
		}
		if err := c.insert(ctx, p); err != nil {
			if store.IsPermanent(err) {
				c.dropPermanent(log, p, err)
				c.buf.pop()
				continue
			}
			log.Warn("buffered cycle write failed", "pending", c.buf.len(), "err", err)
			return
		}
		c.buf.pop()
	}
}

// dropPermanent discards p after a permanent store error, counting it.
func (c *Collector) dropPermanent(log *slog.Logger, p pending, err error) {
	c.permanentDropped++
	log.Warn("cycle rejected permanently by the store; dropped",
		"server", p.serverID, "epoch", p.epoch, "dropped_permanent", c.permanentDropped, "err", err)
}

// insert writes p with a per-call timeout.
func (c *Collector) insert(ctx context.Context, p pending) error {
	cctx, cancel := context.WithTimeout(ctx, c.storeTimeout)
	defer cancel()
	return c.d.Store.InsertCycle(cctx, p.serverID, p.epoch, p.intervalS, p.cr, p.reason)
}

// write inserts p, buffering it on a transient failure, which it reports
// as false. A permanent failure drops p and counts as done.
func (c *Collector) write(ctx context.Context, log *slog.Logger, p pending) bool {
	err := c.insert(ctx, p)
	if err == nil {
		return true
	}
	if store.IsPermanent(err) {
		c.dropPermanent(log, p, err)
		return true
	}
	log.Warn("cycle write failed; buffering", "server", p.serverID, "err", err)
	c.buffer(log, p)
	return false
}

// buffer queues p for a later write.
func (c *Collector) buffer(log *slog.Logger, p pending) {
	if c.buf.push(p) {
		log.Warn("cycle buffer full; dropped oldest", "dropped", c.buf.dropped)
	}
}
