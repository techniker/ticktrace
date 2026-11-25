// Package statsapi computes stability statistics for the API: it builds the
// phase series, runs one estimator with its confidence intervals and caches
// the result until new data arrives.
package statsapi

import (
	"container/list"
	"context"
	"errors"
	"math"
	"sync"
	"time"

	"sixtopia.net/ticktrace/internal/stats"
	"sixtopia.net/ticktrace/internal/stats/series"
	"sixtopia.net/ticktrace/internal/store"
)

// DefaultCacheEntries bounds the result cache.
const DefaultCacheEntries = 256

// changeLookback bounds the "latest row" queries that decide whether a cached
// result is still valid: a server silent for longer reports no latest row,
// which is itself a stable marker.
const changeLookback = store.LateDataHorizon

// Store is the data access of the service; *store.Store implements it.
type Store interface {
	series.Store
	LatestSampleNs(ctx context.Context, serverID, sinceNs int64) (int64, bool, error)
	LatestComparisonNs(ctx context.Context, serverID, sinceNs int64) (int64, bool, error)
	LatestSNMPIntNs(ctx context.Context, serverID int64, key, idx string, sinceNs int64) (int64, bool, error)
}

// Point is one averaging time of a statistic. CI is nil where no interval
// exists (always for MTIE).
type Point struct {
	M     int
	TauS  float64
	Value float64
	Terms int
	CI    *stats.Interval
}

// Result is a computed statistic. Series carries the labels of the phase
// series; its X is dropped so cached results stay small.
type Result struct {
	Series series.Series
	Stat   stats.Kind
	N      int // present (non-NaN) phase samples
	Points []Point
}

// Analyze computes stat on the series. It is pure and does not retain s.X.
func Analyze(s series.Series, stat stats.Kind) *Result {
	n := 0
	for _, v := range s.X {
		if !math.IsNaN(v) {
			n++
		}
	}
	pts := stats.Compute(stat, s.X, s.Tau0S)
	ivs := stats.Intervals(stat, s.X, pts)
	r := &Result{Series: s, Stat: stat, N: n, Points: make([]Point, 0, len(pts))}
	r.Series.X = nil
	for i, p := range pts {
		pt := Point{M: p.M, TauS: p.TauS, Value: p.Dev, Terms: p.Terms}
		if i < len(ivs) {
			pt.CI = ivs[i]
		}
		r.Points = append(r.Points, pt)
	}
	return r
}

type key struct {
	server   int64
	series   series.Kind
	stat     stats.Kind
	from, to int64
}

// marker identifies the data a cached result was computed from.
type marker struct {
	sample, cmp, snmp          int64
	hasSample, hasCmp, hasSNMP bool
}

type entry struct {
	k   key
	m   marker
	res *Result
}

// Service computes and caches statistics. It is safe for concurrent use.
type Service struct {
	st    Store
	now   func() time.Time
	build func(ctx context.Context, serverID int64, kind series.Kind, fromNs, toNs int64) (series.Series, error)
	max   int

	slots    chan struct{}
	slotWait time.Duration
	flights  map[flightKey]*flight

	mu    sync.Mutex
	lru   *list.List // of *entry, front = most recent
	index map[key]*list.Element
}

// New returns a Service over st with a cache of maxEntries results
// (DefaultCacheEntries when not positive).
func New(st Store, maxEntries int) *Service {
	if maxEntries <= 0 {
		maxEntries = DefaultCacheEntries
	}
	s := &Service{st: st, now: time.Now, max: maxEntries, lru: list.New(), index: map[key]*list.Element{},
		slots: make(chan struct{}, maxBuilds), slotWait: slotWait, flights: map[flightKey]*flight{}}
	s.build = func(ctx context.Context, id int64, kind series.Kind, from, to int64) (series.Series, error) {
		return series.Build(ctx, st, id, kind, from, to)
	}
	return s
}

func (s *Service) marker(ctx context.Context, serverID int64, kind series.Kind) (marker, error) {
	since := s.now().Add(-changeLookback).UnixNano()
	var m marker
	var err error
	if m.sample, m.hasSample, err = s.st.LatestSampleNs(ctx, serverID, since); err != nil {
		return m, err
	}
	if m.cmp, m.hasCmp, err = s.st.LatestComparisonNs(ctx, serverID, since); err != nil {
		return m, err
	}
	if kind == series.KindSNMPRefclockOffset {
		m.snmp, m.hasSNMP, err = s.st.LatestSNMPIntNs(ctx, serverID, series.SNMPRefclockKey, series.SNMPRefclockIdx, since)
	}
	return m, err
}

// ErrBusy is returned when no build slot became free in time.
var ErrBusy = errors.New("statsapi: statistics busy")

const (
	// maxBuilds bounds concurrent series.Build + Analyze runs.
	maxBuilds = 2
	// slotWait is how long a request waits for a build slot.
	slotWait = 10 * time.Second
)

// flight is one in-progress build shared by identical requests.
type flight struct {
	done chan struct{}
	res  *Result
	err  error
}

type flightKey struct {
	k key
	m marker
}

// Stat returns the statistic of one server's series over [fromNs, toNs).
//
// A cached result is reused while the server's latest sample, comparison
// (and, for SNMP series, SNMP) times are unchanged. A window whose end is
// older than store.LateDataHorizon is final: it is kept without checking the
// markers and only leaves by LRU eviction. Retention deletions are not
// tracked by the cache.
//
// Identical concurrent requests (same key and marker) share one build, and at
// most maxBuilds builds run at once; a build that gets no slot within the
// wait returns ErrBusy (a cancelled context returns its own error). The returned Result is shared and must not be
// modified.
func (s *Service) Stat(ctx context.Context, serverID int64, kind series.Kind, stat stats.Kind, fromNs, toNs int64) (*Result, error) {
	k := key{serverID, kind, stat, fromNs, toNs}
	final := toNs < s.now().Add(-store.LateDataHorizon).UnixNano()
	var m marker
	if !final {
		var err error
		if m, err = s.marker(ctx, serverID, kind); err != nil {
			return nil, err
		}
	}
	for {
		s.mu.Lock()
		if el, ok := s.index[k]; ok {
			e := el.Value.(*entry)
			if e.m == m {
				s.lru.MoveToFront(el)
				s.mu.Unlock()
				return e.res, nil
			}
			s.lru.Remove(el)
			delete(s.index, k)
		}
		fk := flightKey{k, m}
		if f, ok := s.flights[fk]; ok {
			s.mu.Unlock()
			select {
			case <-f.done:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
			if f.err != nil && ctx.Err() == nil &&
				(errors.Is(f.err, context.Canceled) || errors.Is(f.err, context.DeadlineExceeded)) {
				continue // the leader's own context ended; try again
			}
			return f.res, f.err
		}
		f := &flight{done: make(chan struct{})}
		s.flights[fk] = f
		s.mu.Unlock()

		return s.lead(ctx, k, fk, f)
	}
}

// errBuildPanic is what followers of a panicking leader see.
var errBuildPanic = errors.New("statsapi: build failed")

// lead runs the build for flight f and publishes the outcome. The cleanup is
// deferred: if the build panics, the flight is removed and released with
// errBuildPanic so same-key requests are never left blocked, and the panic
// is re-raised so net/http still logs it.
func (s *Service) lead(ctx context.Context, k key, fk flightKey, f *flight) (*Result, error) {
	done := false
	defer func() {
		p := recover()
		if !done {
			f.res, f.err = nil, errBuildPanic
		}
		s.mu.Lock()
		delete(s.flights, fk)
		if f.err == nil {
			if el, ok := s.index[k]; ok {
				s.lru.Remove(el)
			}
			s.index[k] = s.lru.PushFront(&entry{k: k, m: fk.m, res: f.res})
			for s.lru.Len() > s.max {
				last := s.lru.Back()
				s.lru.Remove(last)
				delete(s.index, last.Value.(*entry).k)
			}
		}
		s.mu.Unlock()
		close(f.done)
		if p != nil {
			panic(p)
		}
	}()
	f.res, f.err = s.run(ctx, k)
	done = true
	return f.res, f.err
}

// run takes a build slot and computes the result.
func (s *Service) run(ctx context.Context, k key) (*Result, error) {
	timer := time.NewTimer(s.slotWait)
	defer timer.Stop()
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	case <-timer.C:
		return nil, ErrBusy
	case <-ctx.Done():
		return nil, ctx.Err() // a disconnect or handler timeout is not "busy"
	}
	ser, err := s.build(ctx, k.server, k.series, k.from, k.to)
	if err != nil {
		return nil, err
	}
	return Analyze(ser, k.stat), nil
}
