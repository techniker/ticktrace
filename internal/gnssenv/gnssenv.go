// Package gnssenv analyses the per-satellite C/N0 the device API delivers
// (internal/deviceapi, gnss_obs) for signs of RF interference, multipath or
// obstructions and spoofing, as deviations from this site's own normal.
//
// Everything here is an indicator, never a verdict: the receiver reports
// C/N0 in whole dB-Hz once a minute, a weak interferer below the thermal
// noise floor changes nothing it reports, and a deliberate spoofer can
// imitate a normal sky. The wording of every result says what deviated and
// by how much ("C/N0 fell 8 dB on all signals for 3 polls"), not what
// caused it.
//
// The functions of this file and of detector.go, skymap.go, hints.go and
// coverage.go are pure; runner.go connects them to the store.
package gnssenv

import (
	"math"
	"slices"
	"sort"
	"strings"

	"sixtopia.net/ticktrace/internal/store"
)

// Obs is one satellite at one time (see store.GNSSObs).
type Obs = store.GNSSObs

// Thresholds and sizes of the analysis (documented in the README section
// "Signal environment").
const (
	// MinElevationDeg: only satellites at or above this elevation, and
	// locked, enter the interference index and the spoofing hints; low
	// satellites are dominated by multipath and the antenna pattern.
	MinElevationDeg = 15
	// MinGroupSats is the number of qualifying satellites a frequency
	// group needs for an index value.
	MinGroupSats = 4
	// MinCellSamples is the number of observations a sky cell's baseline
	// needs; a thinner cell falls back to its elevation bin's median.
	MinCellSamples = 20

	// DefaultBaselineDays, MinBaselineDays and MaxBaselineDays: the
	// trailing window of the baseline (setting gnss_baseline_days). The
	// analysis waits for MinBaselineDays of data before it says anything.
	DefaultBaselineDays = 14
	MinBaselineDays     = 3
	MaxBaselineDays     = 30
)

// Group is a frequency group: satellites whose signals share a band, so
// that an interferer in that band lowers all of them together.
type Group string

// The frequency groups.
const (
	// L1: GPS L1 C/A, Galileo E1, SBAS (WAAS, EGNOS), QZSS: 1575.42 MHz.
	L1 Group = "L1"
	// G1: GLONASS L1OF, FDMA around 1602 MHz.
	G1 Group = "G1"
	// B1: BeiDou B1I, 1561.098 MHz.
	B1 Group = "B1"
)

// Groups lists the frequency groups in display order.
var Groups = []Group{L1, G1, B1}

// GroupOf returns the frequency group of a constellation as the device
// names it, false for one outside the three groups.
func GroupOf(system string) (Group, bool) {
	switch strings.ToUpper(system) {
	case "GPS", "GALILEO", "SBAS", "WAAS", "EGNOS", "QZSS":
		return L1, true
	case "GLONASS":
		return G1, true
	case "BEIDOU":
		return B1, true
	}
	return "", false
}

// GroupName is the frequency group's label with its band, for texts.
func GroupName(g Group) string {
	switch g {
	case L1:
		return "L1 (GPS, Galileo, SBAS, QZSS)"
	case G1:
		return "G1 (GLONASS)"
	case B1:
		return "B1 (BeiDou)"
	}
	return string(g)
}

// Qualifies reports whether an observation enters the index and the
// hints: locked, at or above MinElevationDeg.
func Qualifies(o Obs) bool { return o.Locked && o.El >= MinElevationDeg && o.El <= 90 }

// CellOf returns the sky cell of a position: 5° elevation bins 0..17 (90°
// joins the top bin) and 10° azimuth bins 0..35.
func CellOf(el, az int) (elBin, azBin int) {
	elBin = min(max(el, 0)/store.GNSSCellElDeg, store.GNSSElBins-1)
	azBin = ((az%360 + 360) % 360) / store.GNSSCellAzDeg
	return elBin, azBin
}

type cellKey struct {
	system       string
	elBin, azBin int
}

// Baseline is the site's normal C/N0 per system and sky cell.
type Baseline struct {
	cells map[cellKey]store.GNSSBaselineCell
	minN  int
}

// NewBaseline indexes baseline cells (see store.GNSSBaselineCell). Cells
// with fewer than minN observations are not used.
func NewBaseline(cells []store.GNSSBaselineCell, minN int) *Baseline {
	b := &Baseline{cells: make(map[cellKey]store.GNSSBaselineCell, len(cells)), minN: minN}
	for _, c := range cells {
		b.cells[cellKey{strings.ToUpper(c.System), c.ElBin, c.AzBin}] = c
	}
	return b
}

// Empty reports whether the baseline has no usable cell.
func (b *Baseline) Empty() bool {
	if b == nil {
		return true
	}
	for _, c := range b.cells {
		if c.N >= b.minN {
			return false
		}
	}
	return true
}

// Lookup returns the normal C/N0 of a system at a position: the cell's
// median when the cell has enough observations, else the elevation bin's.
func (b *Baseline) Lookup(system string, el, az int) (float64, bool) {
	if b == nil {
		return 0, false
	}
	eb, ab := CellOf(el, az)
	sys := strings.ToUpper(system)
	if c, ok := b.cells[cellKey{sys, eb, ab}]; ok && c.N >= b.minN {
		return c.CN0, true
	}
	if c, ok := b.cells[cellKey{sys, eb, store.GNSSFallbackAz}]; ok && c.N >= b.minN {
		return c.CN0, true
	}
	return 0, false
}

// Epoch is the observations of one time.
type Epoch struct {
	TNs int64
	Obs []Obs
}

// Epochs groups observations by time, oldest first.
func Epochs(obs []Obs) []Epoch {
	by := map[int64][]Obs{}
	for _, o := range obs {
		by[o.TNs] = append(by[o.TNs], o)
	}
	out := make([]Epoch, 0, len(by))
	for t, list := range by {
		out = append(out, Epoch{TNs: t, Obs: list})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TNs < out[j].TNs })
	return out
}

// IndexPoint is the interference index of one epoch: per group the median
// deviation of the qualifying satellites' C/N0 from the baseline (dB) and
// how many satellites it is the median of. A group with fewer than
// MinGroupSats satellites has no value. Locked counts every locked
// satellite above the horizon.
type IndexPoint struct {
	TNs    int64
	Values map[Group]float64
	N      map[Group]int
	Locked int
}

// Index computes the interference index of an epoch.
func Index(ep Epoch, b *Baseline) IndexPoint {
	p := IndexPoint{TNs: ep.TNs, Values: map[Group]float64{}, N: map[Group]int{}}
	dev := map[Group][]float64{}
	for _, o := range ep.Obs {
		if o.Locked && o.El >= 0 {
			p.Locked++
		}
		if !Qualifies(o) {
			continue
		}
		g, ok := GroupOf(o.System)
		if !ok {
			continue
		}
		ref, ok := b.Lookup(o.System, o.El, o.Az)
		if !ok {
			continue
		}
		dev[g] = append(dev[g], float64(o.CN0)-ref)
	}
	for g, d := range dev {
		if len(d) >= MinGroupSats {
			p.Values[g] = round1(Median(d))
			p.N[g] = len(d)
		}
	}
	return p
}

// Median returns the median of v (NaN for none); v is not changed.
func Median(v []float64) float64 { return Quantile(v, 0.5) }

// Quantile returns the q-quantile of v with linear interpolation between
// closest ranks (as percentile_cont); NaN for none.
func Quantile(v []float64, q float64) float64 {
	if len(v) == 0 {
		return math.NaN()
	}
	s := slices.Clone(v)
	slices.Sort(s)
	pos := q * float64(len(s)-1)
	lo := int(math.Floor(pos))
	hi := int(math.Ceil(pos))
	return s[lo] + (s[hi]-s[lo])*(pos-float64(lo))
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

func round2(v float64) float64 { return math.Round(v*100) / 100 }
