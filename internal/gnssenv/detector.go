package gnssenv

import (
	"fmt"
	"math"
	"slices"
	"time"
)

// Event thresholds (docs/meinberg.md, "Signal environment").
const (
	// OpenThresholdDB and OpenCount: a group whose index is at or below
	// -6 dB for 3 consecutive observations opens an event.
	OpenThresholdDB = -6.0
	OpenCount       = 3
	// CloseThresholdDB and CloseCount: an affected group recovers after 3
	// consecutive observations above -3 dB; the event closes when every
	// affected group has recovered.
	CloseThresholdDB = -3.0
	CloseCount       = 3
	// StaleGap: an open event is closed at its last observation when the
	// next one is further away than this (the poller or the device was
	// down); the index cannot tell what happened in between.
	StaleGap = 15 * time.Minute
	// LockDropMin and LockDropShare: locks (or satellites used) dropped
	// when the lowest count during the event is at least this many and
	// this share below the median of the observations before it.
	LockDropMin   = 2
	LockDropShare = 0.2
	// preEventObs is how many observations before an event give the
	// reference count of locked and used satellites.
	preEventObs = 10
)

// Event kinds.
const (
	// KindWideband: every group with data was affected.
	KindWideband = "wideband"
	// KindNarrowband: some groups were affected, others not.
	KindNarrowband = "narrowband"
	// KindSingleBand: only one group had data, so wide and narrow cannot
	// be told apart.
	KindSingleBand = "single_band"
)

// Event is one interference event as the detector sees it. EndNs is 0
// while it is open.
type Event struct {
	ID           int64   `json:"id"`
	StartNs      int64   `json:"start_ns"`
	EndNs        int64   `json:"end_ns"`
	LastNs       int64   `json:"last_ns"`
	WorstDB      float64 `json:"worst_db"`
	Groups       []Group `json:"groups"`
	Seen         []Group `json:"seen"`
	NObs         int     `json:"n_obs"`
	RefLocked    int     `json:"ref_locked"`
	MinLocked    int     `json:"min_locked"`
	RefUsed      int     `json:"ref_used"` // -1: unknown
	MinUsed      int     `json:"min_used"`
	LocksDropped bool    `json:"locks_dropped"`
	UsedDropped  bool    `json:"used_dropped"`
	Kind         string  `json:"kind"`
}

// Open reports whether the event is still open.
func (e Event) Open() bool { return e.EndNs == 0 }

// Title is the event's headline: what is suspected, never what happened.
func (e Event) Title() string {
	switch e.Kind {
	case KindWideband:
		return "Wideband interference suspected"
	case KindNarrowband:
		return "Narrowband interference suspected (" + groupList(e.Groups) + ")"
	}
	return "Interference suspected (" + groupList(e.Groups) + "; no other band observed)"
}

// Scope names the signals affected: "all signals" or the groups.
func (e Event) Scope() string {
	if e.Kind == KindWideband {
		return "all signals"
	}
	return groupList(e.Groups)
}

// Summary is the event's numbers in one sentence, e.g. "C/N0 fell 8 dB on
// all signals for 3 observations". Observations are polls and, where the
// unit's sky history filled in, its records.
func (e Event) Summary() string {
	n := "observations"
	if e.NObs == 1 {
		n = "observation"
	}
	return fmt.Sprintf("C/N0 fell %s dB on %s for %d %s", fmtDB(-e.WorstDB), e.Scope(), e.NObs, n)
}

func fmtDB(v float64) string {
	if math.Abs(v-math.Round(v)) < 0.05 {
		return fmt.Sprintf("%.0f", v)
	}
	return fmt.Sprintf("%.1f", v)
}

func groupList(gs []Group) string {
	s := ""
	for i, g := range gs {
		if i > 0 {
			s += ", "
		}
		s += string(g)
	}
	return s
}

type groupState struct {
	Below      int     `json:"below"`
	BelowStart int64   `json:"below_start"`
	BelowMin   float64 `json:"below_min"`
	Above      int     `json:"above"`
	AboveStart int64   `json:"above_start"`
	Active     bool    `json:"active"`
}

// Detector turns the index into events. Its state is plain data (JSON),
// stored between runs, so a restart continues where it left off.
type Detector struct {
	Groups map[Group]*groupState `json:"groups"`
	Event  *Event                `json:"event,omitempty"`
	LastNs int64                 `json:"last_ns"`
	Locked []int                 `json:"locked"`
	Used   []int                 `json:"used"`
}

func (d *Detector) group(g Group) *groupState {
	if d.Groups == nil {
		d.Groups = map[Group]*groupState{}
	}
	st := d.Groups[g]
	if st == nil {
		st = &groupState{}
		d.Groups[g] = st
	}
	return st
}

func addGroup(list []Group, g Group) []Group {
	if slices.Contains(list, g) {
		return list
	}
	list = append(list, g)
	slices.SortFunc(list, func(a, b Group) int { return slices.Index(Groups, a) - slices.Index(Groups, b) })
	return list
}

func medianInt(v []int) int {
	if len(v) == 0 {
		return 0
	}
	f := make([]float64, len(v))
	for i, x := range v {
		f[i] = float64(x)
	}
	return int(math.Round(Median(f)))
}

func dropped(ref, low int) bool {
	if ref <= 0 || low < 0 {
		return false
	}
	need := max(LockDropMin, int(math.Ceil(LockDropShare*float64(ref))))
	return ref-low >= need
}

func (d *Detector) finish(e *Event) Event {
	if len(e.Seen) >= 2 && len(e.Groups) == len(e.Seen) {
		e.Kind = KindWideband
	} else if len(e.Seen) <= 1 {
		e.Kind = KindSingleBand
	} else {
		e.Kind = KindNarrowband
	}
	e.LocksDropped = dropped(e.RefLocked, e.MinLocked)
	e.UsedDropped = e.RefUsed >= 0 && dropped(e.RefUsed, e.MinUsed)
	e.WorstDB = round1(e.WorstDB)
	return *e
}

func (d *Detector) reset() {
	for _, st := range d.Groups {
		*st = groupState{}
	}
}

// Step feeds one index point (and the satellites used at that time, -1
// when unknown) and returns the events that opened, changed or closed.
func (d *Detector) Step(p IndexPoint, used int) []Event {
	var out []Event
	if d.LastNs > 0 && p.TNs-d.LastNs > int64(StaleGap) {
		if d.Event != nil {
			d.Event.EndNs = d.Event.LastNs
			out = append(out, d.finish(d.Event))
			d.Event = nil
		}
		d.reset()
	}
	recovered := int64(0)
	for _, g := range Groups {
		st := d.group(g)
		v, ok := p.Values[g]
		if !ok {
			// No value breaks a run towards an event; it does not count
			// towards recovery either.
			st.Below = 0
			continue
		}
		if v <= OpenThresholdDB {
			if st.Below == 0 {
				st.BelowStart, st.BelowMin = p.TNs, v
			}
			st.Below++
			st.BelowMin = math.Min(st.BelowMin, v)
		} else {
			st.Below = 0
		}
		if v > CloseThresholdDB {
			if st.Above == 0 {
				st.AboveStart = p.TNs
			}
			st.Above++
		} else {
			st.Above = 0
		}
		if !st.Active && st.Below >= OpenCount {
			st.Active, st.Above = true, 0
			if d.Event == nil {
				d.Event = &Event{StartNs: st.BelowStart, WorstDB: st.BelowMin, NObs: st.Below - 1,
					RefLocked: medianInt(d.Locked), MinLocked: p.Locked, RefUsed: -1, MinUsed: -1}
				if len(d.Used) > 0 {
					d.Event.RefUsed = medianInt(d.Used)
				}
			}
			d.Event.Groups = addGroup(d.Event.Groups, g)
			d.Event.WorstDB = math.Min(d.Event.WorstDB, st.BelowMin)
		}
		if st.Active {
			d.Event.WorstDB = math.Min(d.Event.WorstDB, v)
			if st.Above >= CloseCount {
				st.Active = false
				recovered = max(recovered, st.AboveStart)
			}
		}
	}
	if d.Event != nil {
		e := d.Event
		for g := range p.Values {
			e.Seen = addGroup(e.Seen, g)
		}
		e.NObs++
		e.LastNs = p.TNs
		e.MinLocked = min(e.MinLocked, p.Locked)
		if used >= 0 {
			if e.MinUsed < 0 {
				e.MinUsed = used
			} else {
				e.MinUsed = min(e.MinUsed, used)
			}
		}
		active := false
		for _, g := range e.Groups {
			active = active || d.group(g).Active
		}
		if !active {
			e.EndNs = recovered
			out = append(out, d.finish(e))
			d.Event = nil
		} else {
			out = append(out, d.finish(e))
		}
	} else {
		d.Locked = pushRing(d.Locked, p.Locked)
		if used >= 0 {
			d.Used = pushRing(d.Used, used)
		}
	}
	d.LastNs = p.TNs
	return out
}

func pushRing(r []int, v int) []int {
	r = append(r, v)
	if len(r) > preEventObs {
		r = r[len(r)-preEventObs:]
	}
	return r
}
