package graph

import (
	"testing"

	"sixtopia.net/ticktrace/internal/snmp/meinberg"
	"sixtopia.net/ticktrace/internal/stats"
	"sixtopia.net/ticktrace/internal/stats/series"
	"sixtopia.net/ticktrace/internal/statsapi"
	"sixtopia.net/ticktrace/internal/store"
)

func ptr[T any](v T) *T { return &v }

func TestBuilders(t *testing.T) {
	raw := RawOffsetSeries("ntp1", []store.SampleRow{{TNs: 2, OffsetNs: 10, UncertaintyNs: 3}, {TNs: 1, OffsetNs: 5, UncertaintyNs: 4}}, 64)
	if len(raw.Raw) != 2 || raw.Raw[0].TNs != 1 || raw.Raw[0].ValueNs != 5 || raw.Raw[0].UNs != 4 || raw.Agg != nil {
		t.Errorf("raw offset: %+v", raw)
	}

	agg := AggOffsetSeries("ntp1", []store.AggRow{{BucketNs: 0, MinNs: -5, MaxNs: 9, MinDelayOffsetNs: 2, MinDelayNs: 40}}, 3600, 64)
	if b := agg.Agg[0]; b.MinNs != -5 || b.MaxNs != 9 || b.BestNs != 2 || b.UNs != 20 || agg.BucketS != 3600 {
		t.Errorf("agg offset: %+v", agg)
	}

	// Comparison gap rows stay gaps; the reference id groups the points.
	cmp := RawComparisonSeries("ntp2", []store.ComparisonRow{
		{TNs: 1, DeltaNs: ptr[int64](7), UNs: ptr[int64](2), RefServerID: ptr[int64](1)},
		{TNs: 2, Reason: "no_sample", RefServerID: ptr[int64](1)},
		{TNs: 3, DeltaNs: ptr[int64](8), UNs: ptr[int64](2), RefServerID: ptr[int64](4)},
	}, 64)
	if !cmp.Raw[1].Gap || cmp.Raw[0].Gap || cmp.Raw[0].Group != 1 || cmp.Raw[2].Group != 4 {
		t.Errorf("raw comparison: %+v", cmp.Raw)
	}
	cagg := AggComparisonSeries("ntp2", []store.ComparisonAggRow{
		{AggRow: store.AggRow{BucketNs: 0, MinNs: 1, MaxNs: 3, MinDelayOffsetNs: 2, MinDelayNs: 5}, RefServerID: ptr[int64](1)},
		{AggRow: store.AggRow{BucketNs: 0, MinNs: 4, MaxNs: 6, MinDelayOffsetNs: 5, MinDelayNs: 5}, RefServerID: ptr[int64](4)},
	}, 3600, 64)
	if cagg.Agg[0].UNs != 5 || cagg.Agg[0].Group == cagg.Agg[1].Group {
		t.Errorf("agg comparison: %+v", cagg.Agg)
	}

	rs := RateSeriesFrom("m3", []meinberg.Rate{{AtNs: 5, PerSecond: 12.5, WindowNs: 60e9}}, 60)
	if rs.Points[0].PerSecond != 12.5 || rs.Points[0].TNs != 5 {
		t.Errorf("rates: %+v", rs)
	}

	ms := MetricSeriesFrom("m3", []store.SNMPMetricPoint{
		{AtNs: 1, SNMPMetricRow: store.SNMPMetricRow{Int: ptr[int64](-250)}},
		{AtNs: 2, SNMPMetricRow: store.SNMPMetricRow{Text: ptr("0.000250")}}, // change-only text row: not a value
		{AtNs: 3, SNMPMetricRow: store.SNMPMetricRow{Uint: ptr[uint64](41)}},
	}, 60)
	if len(ms.Points) != 2 || ms.Points[0].V != -250 || ms.Points[1].V != 41 {
		t.Errorf("metric: %+v", ms)
	}

	res := &statsapi.Result{
		Series: series.Series{Tau0S: 128, Tau0OrigS: 64, Gaps: 0, Source: series.SourceRaw, Domain: series.DomainMon},
		Stat:   stats.OADEV,
		N:      900,
		Points: []statsapi.Point{
			{M: 1, TauS: 128, Value: 1e-9, CI: &stats.Interval{Lo: 0.9e-9, Hi: 1.1e-9}},
			{M: 2, TauS: 256, Value: 5e-10, CI: &stats.Interval{Lo: 4e-10, Hi: 6e-10, Approximate: true}},
			{M: 4, TauS: 512, Value: 3e-10},
		},
	}
	ss := StabilityFromResult("ntp1", res)
	if ss.N != 900 || ss.Tau0S != 128 || ss.Tau0OrigS != 64 || !ss.Approximate || len(ss.Points) != 3 {
		t.Errorf("stability: %+v", ss)
	}
	if !ss.Points[0].HasCI || ss.Points[2].HasCI || ss.Points[1].Lo != 4e-10 {
		t.Errorf("stability points: %+v", ss.Points)
	}
	if StatName(stats.MTIE) != "mtie" || StatName(stats.OADEV) != "oadev" {
		t.Error("StatName")
	}
}

// A server probed faster than the epoch still has one comparison per epoch:
// its 16 s interval must not make every 64 s step a gap.
func TestComparisonCadenceIsAtLeastTheEpoch(t *testing.T) {
	if got := RawComparisonSeries("a", nil, 16).IntervalS; got != 64 {
		t.Errorf("raw cadence at 16 s = %v, want 64", got)
	}
	if got := AggComparisonSeries("a", nil, 60, 1).IntervalS; got != 64 {
		t.Errorf("agg cadence at 1 s = %v, want 64", got)
	}
	if got := RawComparisonSeries("a", nil, 128).IntervalS; got != 128 {
		t.Errorf("raw cadence at 128 s = %v, want 128", got)
	}
}
