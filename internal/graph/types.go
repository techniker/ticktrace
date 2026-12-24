// Package graph renders TickTrace graphs as PNG images on the server, for
// embedding in other pages. It is a pure library: a graph definition and
// the data (already queried from the store, the stats API or the series
// builder) go in, PNG bytes come out. It makes no network or filesystem
// access at run time (the font is embedded).
//
// Honesty rules, shared with the web charts:
//   - a line or band is never drawn across missing data: series are split
//     into separate segments at gaps (an explicit gap row, a non-finite
//     value, or a spacing that shows a missed measurement);
//   - on the log-log stability axes, values and CI ends ≤ 0 or non-finite
//     are omitted (never clamped) and their number is printed;
//   - every graph carries a footer with the site, the time range and the
//     UTC render time, and says what is drawn (band meaning, comparison
//     base and caveat, stability N/τ0/gaps/CI level/approximation);
//   - numbers are printed at the resolution their uncertainty supports;
//   - a run denser than four points per pixel column is reduced per column
//     to its first, last, lowest and highest point (the band to its
//     per-column envelope), which draws the same image and keeps every
//     extreme.
package graph

import (
	"cmp"
	"errors"
	"math"
	"slices"

	"sixtopia.net/ticktrace/internal/scheduler"
	"sixtopia.net/ticktrace/internal/snmp/meinberg"
	"sixtopia.net/ticktrace/internal/stats"
	"sixtopia.net/ticktrace/internal/statsapi"
	"sixtopia.net/ticktrace/internal/store"
)

// Type is a graph type.
type Type string

// The graph types.
const (
	TypeOffset         Type = "offset"          // θ per server; raw: θ ± u band; aggregated: min–max band + minimum-delay θ
	TypeComparison     Type = "comparison"      // Δ ± u against the reference server or the ensemble median
	TypeReqRate        Type = "req_rate"        // NTP requests per second (SNMP)
	TypeRefclockOffset Type = "refclock_offset" // device-internal refclock offset (SNMP)
	TypeTemperature    Type = "temperature"     // device temperature (SNMP)
	TypeSatellites     Type = "satellites"      // good / in-view satellites (SNMP)
	TypeStability      Type = "stability"       // OADEV/MDEV/TDEV/MTIE, log-log with CI error bars
)

// Types lists every graph type.
var Types = []Type{TypeOffset, TypeComparison, TypeReqRate, TypeRefclockOffset, TypeTemperature, TypeSatellites, TypeStability}

// Valid reports whether t is a known graph type.
func (t Type) Valid() bool { return slices.Contains(Types, t) }

// Theme is the colour theme of a graph.
type Theme string

// The themes; the empty theme renders dark (the web default).
const (
	ThemeDark  Theme = "dark"
	ThemeLight Theme = "light"
)

// Size bounds and defaults in px.
const (
	MinWidth      = 320
	MaxWidth      = 2000
	MinHeight     = 200
	MaxHeight     = 1200
	DefaultWidth  = MaxWidth  // an image without w gets the highest resolution
	DefaultHeight = MaxHeight // an image without h gets the highest resolution
	// ReferenceWidth and ReferenceHeight are the size text and line widths
	// are designed for; larger images scale them up (see newLayout).
	ReferenceWidth  = 800
	ReferenceHeight = 400
)

// ErrInvalid is wrapped by the errors for a definition or input the renderer
// cannot draw: unknown type, theme or statistic, data of another type, an
// empty time window.
var ErrInvalid = errors.New("graph: invalid graph request")

// ErrBounds is returned for a width or height outside the size bounds.
var ErrBounds = errors.New("graph: size out of bounds (w 320-2000, h 200-1200 px)")

// Size applies the defaults (0 = default) and checks the bounds.
func Size(w, h int) (int, int, error) {
	if w == 0 {
		w = DefaultWidth
	}
	if h == 0 {
		h = DefaultHeight
	}
	if w < MinWidth || w > MaxWidth || h < MinHeight || h > MaxHeight {
		return 0, 0, ErrBounds
	}
	return w, h, nil
}

// Definition is what a stored graph definition says about the image.
type Definition struct {
	Type  Type
	Title string
	// Servers are the labels of the servers shown, in series order. The
	// renderer labels series by the data's own labels; Servers is the
	// definition's record of them.
	Servers []string
	// Range is the definition's named range (e.g. "24h", "7d"), printed in
	// the footer next to the resolved window.
	Range         string
	Width, Height int // px; 0 = default
	Theme         Theme
	// Bands draws the bands (± u raw, min–max aggregated) of θ and Δ
	// charts with several series. Off (the default), an overlay draws its
	// lines only and the y scale fits them, so small differences between
	// servers stay readable when their u is much larger; the footer says
	// so and the legend's "last x ± u" carries u. A single series always
	// has its band.
	Bands bool
	// Notes are extra footer lines after the type's own (caveats the
	// caller knows of: a changed comparison reference, an inferred
	// interval, an untested device profile).
	Notes []string
}

// Window is the resolved time range [FromNs, ToNs) in Unix ns. It is the
// x range of time-series graphs (the axis shows the whole requested range,
// not just the span of the data).
type Window struct{ FromNs, ToNs int64 }

// Data is the input of one graph type: OffsetData, ComparisonData,
// ReqRateData, RefclockData, TemperatureData, SatellitesData or
// StabilityData.
type Data interface{ graphType() Type }

// ValuePoint is one raw measurement with its uncertainty: θ ± u of a
// sample, or Δ ± u of a comparison. Gap marks a row that exists but has no
// value (a comparison gap); it breaks the line. Points of different Group
// (the reference server of a comparison) are never connected.
type ValuePoint struct {
	TNs, ValueNs, UNs int64
	Gap               bool
	Group             int64
}

// BucketPoint is one aggregate bucket: the min and max of the bucket, the
// value of its minimum-delay sample (comparison: of the minimum-u row) and
// that sample's u.
type BucketPoint struct {
	StartNs, MinNs, MaxNs, BestNs, UNs int64
	Group                              int64
}

// TimeSeries is the θ or Δ series of one server: raw points, or aggregate
// buckets when Agg is non-nil.
type TimeSeries struct {
	Label     string
	Raw       []ValuePoint
	Agg       []BucketPoint
	BucketS   int64   // aggregate bucket length (s)
	IntervalS float64 // configured probe interval (s): sets the gap threshold
}

// OffsetData is the input of TypeOffset.
type OffsetData struct{ Series []TimeSeries }

// The comparison modes, as stored (store.ComparisonRow.Mode).
const (
	ModeReference = "reference"
	ModeEnsemble  = "ensemble"
)

// EnsembleLabel is the base label of mode ensemble (docs/comparison-and-statistics.md).
const EnsembleLabel = "ensemble median"

// ComparisonData is the input of TypeComparison. BaseLabel names the base:
// the reference server's label (mode reference) or EnsembleLabel.
type ComparisonData struct {
	Mode      string
	BaseLabel string
	Series    []TimeSeries
}

// RatePoint is one request rate (meinberg.Rate).
type RatePoint struct {
	TNs       int64
	PerSecond float64
	WindowNs  int64
}

// RateSeries is the request rate of one device.
type RateSeries struct {
	Label     string
	Points    []RatePoint
	IntervalS float64 // SNMP poll interval (s)
}

// ReqRateData is the input of TypeReqRate.
type ReqRateData struct{ Series []RateSeries }

// MetricPoint is one numeric SNMP value.
type MetricPoint struct {
	TNs int64
	V   float64
}

// MetricSeries is one SNMP metric of one device.
type MetricSeries struct {
	Label     string
	Points    []MetricPoint
	IntervalS float64 // SNMP poll interval (s)
}

// RefclockData is the input of TypeRefclockOffset; values are ns.
type RefclockData struct{ Series []MetricSeries }

// Sources of the device series of a temperature or satellites graph: ""
// for SNMP only, SourceAPI when every series came from the device's REST
// API, SourceMixed for both.
const (
	SourceAPI   = "api"
	SourceMixed = "mixed"
)

// TemperatureData is the input of TypeTemperature; values are °C.
type TemperatureData struct {
	Series []MetricSeries
	Source string
}

// SatSeries is the satellite counts of one receiver.
type SatSeries struct {
	Label        string
	Good, InView []MetricPoint
	IntervalS    float64
}

// SatellitesData is the input of TypeSatellites.
type SatellitesData struct {
	Series []SatSeries
	Source string
}

// StabilityPoint is one averaging time; Lo and Hi are the CI bounds when
// HasCI (never for MTIE).
type StabilityPoint struct {
	TauS, Value float64
	Lo, Hi      float64
	HasCI       bool
}

// StabilitySeries is one computed statistic of one server.
type StabilitySeries struct {
	Label            string
	Points           []StabilityPoint
	N, Gaps          int     // present phase samples; NaN grid points between data
	Tau0S, Tau0OrigS float64 // grid spacing; before decimation
	Approximate      bool    // gaps, or a CI flagged approximate
	Source, Domain   string  // series.Source*, series.Domain*
}

// StabilityData is the input of TypeStability. CILevel is stats.CILevel.
type StabilityData struct {
	Stat    stats.Kind
	CILevel float64
	Series  []StabilitySeries
}

func (OffsetData) graphType() Type      { return TypeOffset }
func (ComparisonData) graphType() Type  { return TypeComparison }
func (ReqRateData) graphType() Type     { return TypeReqRate }
func (RefclockData) graphType() Type    { return TypeRefclockOffset }
func (TemperatureData) graphType() Type { return TypeTemperature }
func (SatellitesData) graphType() Type  { return TypeSatellites }
func (StabilityData) graphType() Type   { return TypeStability }

// Builders: from the existing query results to the renderer's input.

// RawOffsetSeries maps store.Samples rows; u is the stored uncertainty.
func RawOffsetSeries(label string, rows []store.SampleRow, intervalS float64) TimeSeries {
	ts := TimeSeries{Label: label, IntervalS: intervalS, Raw: make([]ValuePoint, 0, len(rows))}
	for _, r := range rows {
		ts.Raw = append(ts.Raw, ValuePoint{TNs: r.TNs, ValueNs: r.OffsetNs, UNs: r.UncertaintyNs})
	}
	sortRaw(ts.Raw)
	return ts
}

// AggOffsetSeries maps store.SampleAgg rows; u of the minimum-delay sample
// is δmin/2 (as on the web).
func AggOffsetSeries(label string, rows []store.AggRow, bucketS int64, intervalS float64) TimeSeries {
	ts := TimeSeries{Label: label, BucketS: bucketS, IntervalS: intervalS, Agg: make([]BucketPoint, 0, len(rows))}
	for _, r := range rows {
		ts.Agg = append(ts.Agg, BucketPoint{StartNs: r.BucketNs, MinNs: r.MinNs, MaxNs: r.MaxNs, BestNs: r.MinDelayOffsetNs, UNs: r.MinDelayNs / 2})
	}
	sortAgg(ts.Agg)
	return ts
}

// RawComparisonSeries maps store.Comparisons rows: a row without Δ is a
// gap; the reference server groups the points (no line across a
// reference change).
func RawComparisonSeries(label string, rows []store.ComparisonRow, intervalS float64) TimeSeries {
	ts := TimeSeries{Label: label, IntervalS: comparisonCadenceS(intervalS), Raw: make([]ValuePoint, 0, len(rows))}
	for _, r := range rows {
		p := ValuePoint{TNs: r.TNs, Group: refGroup(r.RefServerID)}
		if r.DeltaNs == nil || r.UNs == nil {
			p.Gap = true
		} else {
			p.ValueNs, p.UNs = *r.DeltaNs, *r.UNs
		}
		ts.Raw = append(ts.Raw, p)
	}
	sortRaw(ts.Raw)
	return ts
}

// AggComparisonSeries maps store.ComparisonAgg rows; the stored
// minimum-delay column of a comparison bucket already is the minimum u.
// Buckets of different reference servers are never connected.
func AggComparisonSeries(label string, rows []store.ComparisonAggRow, bucketS int64, intervalS float64) TimeSeries {
	ts := TimeSeries{Label: label, BucketS: bucketS, IntervalS: comparisonCadenceS(intervalS), Agg: make([]BucketPoint, 0, len(rows))}
	for _, r := range rows {
		ts.Agg = append(ts.Agg, BucketPoint{StartNs: r.BucketNs, MinNs: r.MinNs, MaxNs: r.MaxNs, BestNs: r.MinDelayOffsetNs, UNs: r.MinDelayNs, Group: refGroup(r.RefServerID)})
	}
	sortAgg(ts.Agg)
	return ts
}

// comparisonCadenceS is the spacing of comparison rows: one per 64 s epoch,
// or per probe cycle for intervals above it. A server probed faster than the
// epoch still has one comparison per epoch, so its probe interval must not
// set the gap threshold (every epoch step would look like a gap).
func comparisonCadenceS(intervalS float64) float64 {
	return math.Max(intervalS, float64(scheduler.EpochS))
}

func refGroup(id *int64) int64 {
	if id == nil {
		return 0
	}
	return *id
}

// RateSeriesFrom maps store.ReqRates rows.
func RateSeriesFrom(label string, rows []meinberg.Rate, intervalS float64) RateSeries {
	rs := RateSeries{Label: label, IntervalS: intervalS, Points: make([]RatePoint, 0, len(rows))}
	for _, r := range rows {
		rs.Points = append(rs.Points, RatePoint{TNs: r.AtNs, PerSecond: r.PerSecond, WindowNs: r.WindowNs})
	}
	slices.SortStableFunc(rs.Points, func(a, b RatePoint) int { return cmp.Compare(a.TNs, b.TNs) })
	return rs
}

// MetricSeriesFrom maps store.SNMPMetricSeries rows. Integer and unsigned
// values are used; text rows (written on change only) are not values of a
// time series and are skipped, as in the stats series builder.
func MetricSeriesFrom(label string, rows []store.SNMPMetricPoint, intervalS float64) MetricSeries {
	ms := MetricSeries{Label: label, IntervalS: intervalS}
	for _, r := range rows {
		switch {
		case r.Int != nil:
			ms.Points = append(ms.Points, MetricPoint{TNs: r.AtNs, V: float64(*r.Int)})
		case r.Uint != nil:
			ms.Points = append(ms.Points, MetricPoint{TNs: r.AtNs, V: float64(*r.Uint)})
		}
	}
	slices.SortStableFunc(ms.Points, func(a, b MetricPoint) int { return cmp.Compare(a.TNs, b.TNs) })
	return ms
}

// StabilityFromResult maps a statsapi result. Approximate follows the JSON
// API (gaps in the series, or any interval flagged approximate).
func StabilityFromResult(label string, r *statsapi.Result) StabilitySeries {
	s := r.Series
	ss := StabilitySeries{
		Label: label, N: r.N, Gaps: s.Gaps, Tau0S: s.Tau0S, Tau0OrigS: s.Tau0OrigS,
		Approximate: s.Gaps > 0, Source: s.Source, Domain: s.Domain,
		Points: make([]StabilityPoint, 0, len(r.Points)),
	}
	for _, p := range r.Points {
		sp := StabilityPoint{TauS: p.TauS, Value: p.Value}
		if p.CI != nil {
			sp.Lo, sp.Hi, sp.HasCI = p.CI.Lo, p.CI.Hi, true
			ss.Approximate = ss.Approximate || p.CI.Approximate
		}
		ss.Points = append(ss.Points, sp)
	}
	return ss
}

// StatName is the API name of a statistic (oadev, mdev, tdev, mtie).
func StatName(k stats.Kind) string {
	switch k {
	case stats.OADEV:
		return "oadev"
	case stats.MDEV:
		return "mdev"
	case stats.TDEV:
		return "tdev"
	case stats.MTIE:
		return "mtie"
	}
	return "unknown"
}

func sortRaw(p []ValuePoint) {
	slices.SortStableFunc(p, func(a, b ValuePoint) int { return cmp.Compare(a.TNs, b.TNs) })
}

func sortAgg(p []BucketPoint) {
	slices.SortStableFunc(p, func(a, b BucketPoint) int { return cmp.Compare(a.StartNs, b.StartNs) })
}
