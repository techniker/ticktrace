package gnssenv

import (
	"math"
	"sort"
	"strings"

	"sixtopia.net/ticktrace/internal/store"
)

// Sky map thresholds (docs/meinberg.md, "Signal environment").
const (
	// ObstructionDeficitDB and ObstructionLockRatio: a cell whose median
	// C/N0 is this far below the clear-sky reference and where satellites
	// are locked less often than this is obstruction-like; so is any cell
	// with a lock ratio below LowLockRatio.
	ObstructionDeficitDB = 8.0
	ObstructionLockRatio = 0.8
	LowLockRatio         = 0.5
	// MultipathDeficitDB and MultipathResidualFactor: a cell with at least
	// this deficit (but not obstruction-like) whose pseudorange residual
	// RMS is more than this many times the site's median cell RMS is
	// multipath-like. Site-relative because the residual's unit is not
	// documented.
	MultipathDeficitDB      = 3.0
	MultipathResidualFactor = 2.0
	// MinResidualSamples is the number of residuals a cell's RMS needs.
	MinResidualSamples = 10

	// SiderealDayS is the GPS ground-track repeat (one sidereal day): a
	// satellite returns to the same place in the sky 236 s earlier each
	// day, so geometry-driven multipath repeats with this period.
	SiderealDayS = 86164
	// repeatBucketS, MinRepeatPairs and MinRepeatSats: residuals are
	// matched in 60 s buckets; a satellite needs 30 matched pairs and the
	// score 3 satellites.
	repeatBucketS  = 60
	MinRepeatPairs = 30
	MinRepeatSats  = 3
)

// Cell classes.
const (
	ClassObstruction = "obstruction"
	ClassMultipath   = "multipath"
)

// MapCell is one sky cell of the map over a window: the deficit of its
// median C/N0 against the clear-sky reference of its elevation (per
// system, combined weighted by locked observations), the observation
// count, the share of them locked, the raw residual RMS (poll rows) and
// the class, if any. Thin is set when the cell has fewer than
// MinCellSamples observations (no class then).
type MapCell struct {
	ElBin     int      `json:"el_bin"`
	AzBin     int      `json:"az_bin"`
	DeficitDB *float64 `json:"deficit_db"`
	N         int      `json:"n"`
	LockRatio float64  `json:"lock_ratio"`
	PRResRMS  *float64 `json:"pr_res_rms"`
	Class     string   `json:"class,omitempty"`
	Thin      bool     `json:"thin,omitempty"`
	Systems   []string `json:"systems"`
}

// SkyMap builds the map cells from the window's cell statistics and the
// clear-sky references (the 90th percentile C/N0 per system and elevation
// bin across all azimuths).
func SkyMap(cells []store.GNSSCellStat, refs []store.GNSSElBinStat, minN int) []MapCell {
	type rk struct {
		sys string
		el  int
	}
	ref := map[rk]float64{}
	for _, r := range refs {
		if r.N >= minN {
			ref[rk{strings.ToUpper(r.System), r.ElBin}] = r.P90
		}
	}
	type agg struct {
		n, nl, prn     int
		defW, w, prSum float64
		hasDef         bool
		systems        []string
	}
	by := map[[2]int]*agg{}
	for _, c := range cells {
		k := [2]int{c.ElBin, c.AzBin}
		a := by[k]
		if a == nil {
			a = &agg{}
			by[k] = a
		}
		a.n += c.N
		a.nl += c.NLocked
		a.systems = append(a.systems, c.System)
		if r, ok := ref[rk{strings.ToUpper(c.System), c.ElBin}]; ok && c.MedianCN0 != nil && c.NLocked > 0 {
			a.defW += (r - *c.MedianCN0) * float64(c.NLocked)
			a.w += float64(c.NLocked)
			a.hasDef = true
		}
		if c.PRResRMS != nil && c.PRResN > 0 {
			a.prSum += *c.PRResRMS * *c.PRResRMS * float64(c.PRResN)
			a.prn += c.PRResN
		}
	}
	out := make([]MapCell, 0, len(by))
	for k, a := range by {
		m := MapCell{ElBin: k[0], AzBin: k[1], N: a.n, Thin: a.n < minN, Systems: a.systems}
		if a.n > 0 {
			m.LockRatio = round2(float64(a.nl) / float64(a.n))
		}
		if a.hasDef {
			d := round1(a.defW / a.w)
			m.DeficitDB = &d
		}
		if a.prn >= MinResidualSamples {
			r := round2(math.Sqrt(a.prSum / float64(a.prn)))
			m.PRResRMS = &r
		}
		sort.Strings(m.Systems)
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ElBin != out[j].ElBin {
			return out[i].ElBin < out[j].ElBin
		}
		return out[i].AzBin < out[j].AzBin
	})
	classify(out)
	return out
}

// classify marks obstruction-like and multipath-like cells.
func classify(cells []MapCell) {
	var rms []float64
	for _, c := range cells {
		if !c.Thin && c.PRResRMS != nil {
			rms = append(rms, *c.PRResRMS)
		}
	}
	site := Median(rms)
	for i := range cells {
		c := &cells[i]
		if c.Thin {
			continue
		}
		def := math.Inf(-1)
		if c.DeficitDB != nil {
			def = *c.DeficitDB
		}
		switch {
		case c.LockRatio < LowLockRatio || (def >= ObstructionDeficitDB && c.LockRatio < ObstructionLockRatio):
			c.Class = ClassObstruction
		case def >= MultipathDeficitDB && c.PRResRMS != nil && site > 0 && *c.PRResRMS > MultipathResidualFactor*site:
			c.Class = ClassMultipath
		}
	}
}

// WorstCells returns up to n cells with the largest deficit (not thin),
// largest first.
func WorstCells(cells []MapCell, n int) []MapCell {
	var c []MapCell
	for _, x := range cells {
		if !x.Thin && x.DeficitDB != nil && *x.DeficitDB > 0 {
			c = append(c, x)
		}
	}
	sort.SliceStable(c, func(i, j int) bool { return *c[i].DeficitDB > *c[j].DeficitDB })
	if len(c) > n {
		c = c[:n]
	}
	return c
}

// ResPoint is one C/N0 residual (observation minus baseline) of a
// satellite.
type ResPoint struct {
	TNs int64
	Res float64
}

// Repeat is the sidereal repeatability: the median over satellites of the
// correlation of each satellite's residual with its own residual one
// sidereal day earlier. High: the C/N0 pattern repeats with the geometry
// (multipath from fixed reflectors); low: it is random.
type Repeat struct {
	Value float64 `json:"value"`
	Sats  int     `json:"sats"`
}

// Repeatability computes the sidereal repeatability of residual series
// keyed by satellite; false when too few satellites have enough pairs.
func Repeatability(series map[string][]ResPoint) (Repeat, bool) {
	shift := int64(math.Round(float64(SiderealDayS) / repeatBucketS))
	var rs []float64
	for _, pts := range series {
		at := map[int64]float64{}
		for _, p := range pts {
			at[p.TNs/1e9/repeatBucketS] = p.Res
		}
		var x, y []float64
		for b, v := range at {
			if w, ok := at[b-shift]; ok {
				x, y = append(x, v), append(y, w)
			}
		}
		if len(x) < MinRepeatPairs {
			continue
		}
		if r, ok := pearson(x, y); ok {
			rs = append(rs, r)
		}
	}
	if len(rs) < MinRepeatSats {
		return Repeat{}, false
	}
	return Repeat{Value: round2(Median(rs)), Sats: len(rs)}, true
}

func pearson(x, y []float64) (float64, bool) {
	n := float64(len(x))
	if len(x) < 2 || len(x) != len(y) {
		return 0, false
	}
	var mx, my float64
	for i := range x {
		mx += x[i]
		my += y[i]
	}
	mx, my = mx/n, my/n
	var sxy, sxx, syy float64
	for i := range x {
		dx, dy := x[i]-mx, y[i]-my
		sxy += dx * dy
		sxx += dx * dx
		syy += dy * dy
	}
	if sxx == 0 || syy == 0 {
		return 0, false
	}
	return sxy / math.Sqrt(sxx*syy), true
}
