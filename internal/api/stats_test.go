package api

import (
	"context"
	"math"
	"math/rand"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/scheduler"
	"sixtopia.net/ticktrace/internal/stats"
	"sixtopia.net/ticktrace/internal/stats/series"
	"sixtopia.net/ticktrace/internal/statsapi"
)

type fakeStats struct {
	mu             sync.Mutex
	ser            series.Series
	err            error
	gotID          int64
	gotKind        series.Kind
	gotStat        stats.Kind
	gotFrom, gotTo int64
	calls          int
}

func (f *fakeStats) Stat(_ context.Context, id int64, kind series.Kind, stat stats.Kind, from, to int64) (*statsapi.Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.gotID, f.gotKind, f.gotStat, f.gotFrom, f.gotTo = id, kind, stat, from, to
	if f.err != nil {
		return nil, f.err
	}
	return statsapi.Analyze(f.ser, stat), nil
}

func statsSeries(n int, gaps bool) series.Series {
	r := rand.New(rand.NewSource(3))
	x := make([]float64, n)
	for i := 1; i < n; i++ {
		x[i] = x[i-1] + r.NormFloat64()*1e-6
	}
	g := 0
	if gaps {
		for i := 50; i < 60; i++ {
			x[i] = math.NaN()
			g++
		}
	}
	return series.Series{X: x, Tau0S: 64, Tau0OrigS: 128, StartNs: 1_795_000_000_000_000_000, Gaps: g,
		Source: series.SourceRaw, Domain: series.DomainMon, IntervalInferred: true, HistorySparse: true}
}

func statsHandlerFor(fs *fakeStats) http.Handler {
	return newHandler(fixture(), "host", "", statsNow, WithStats(fs))
}

func statsNow() time.Time { return time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC) }

const statsBase = "/api/v1/servers/1/stats?series=offset&stat="

func TestStatsEndpointLabels(t *testing.T) {
	fs := &fakeStats{ser: statsSeries(600, true)}
	ref := int64(1) // public in fixture
	fs.ser.RefServerID = &ref
	rec := get(t, statsHandlerFor(fs), statsBase+"oadev")
	require.Equal(t, 200, rec.Code, rec.Body.String())
	m := decode(t, rec.Body.Bytes())
	assert.Equal(t, "offset", m["series"])
	assert.Equal(t, "oadev", m["stat"])
	assert.Equal(t, "monitor", m["domain"])
	assert.Equal(t, "raw", m["source"])
	assert.EqualValues(t, 64, m["tau0_s"])
	assert.EqualValues(t, 128, m["tau0_original_s"])
	assert.Equal(t, true, m["decimated"])
	assert.EqualValues(t, 590, m["n"])
	assert.EqualValues(t, 10, m["gaps"])
	assert.Equal(t, stats.CILevel, m["ci_level"])
	assert.Equal(t, true, m["approximate"])
	assert.Equal(t, true, m["interval_inferred"])
	assert.Equal(t, true, m["history_sparse"])
	assert.Equal(t, false, m["raw_capped"])
	assert.EqualValues(t, 1, m["ref_server_id"])
	pts := m["points"].([]any)
	require.NotEmpty(t, pts)
	p := pts[0].(map[string]any)
	for _, k := range []string{"tau_s", "value", "terms", "ci_lo", "ci_hi", "edf", "alpha", "alpha_raw", "alpha_reused", "alpha_clamped"} {
		assert.Contains(t, p, k)
	}
	assert.NotNil(t, p["ci_lo"])
	assert.Less(t, p["ci_lo"], p["value"])
	assert.Greater(t, p["ci_hi"], p["value"])

	// default window: last 24 h before "now"
	toNs := scheduler.Start(scheduler.Index(statsNow().UnixNano()))
	assert.Equal(t, toNs-int64(24*time.Hour), fs.gotFrom)
	assert.Equal(t, toNs, fs.gotTo)
	assert.Equal(t, int64(1), fs.gotID)
	assert.Equal(t, series.KindOffset, fs.gotKind)
}

func TestStatsNonPublicReferenceHidden(t *testing.T) {
	fs := &fakeStats{ser: statsSeries(200, false)}
	ref := int64(2) // not public
	fs.ser.RefServerID = &ref
	m := decode(t, get(t, statsHandlerFor(fs), statsBase+"tdev").Body.Bytes())
	assert.Nil(t, m["ref_server_id"])
	assert.Equal(t, false, m["approximate"])
}

func TestStatsNonPublic404(t *testing.T) {
	fs := &fakeStats{ser: statsSeries(200, false)}
	h := statsHandlerFor(fs)
	assert.Equal(t, 404, get(t, h, "/api/v1/servers/2/stats?series=offset&stat=oadev").Code)
	assert.Equal(t, 404, get(t, h, "/api/v1/servers/99/stats?series=offset&stat=oadev").Code)
	assert.Equal(t, 0, fs.calls)
}

func TestStatsMTIENoCI(t *testing.T) {
	fs := &fakeStats{ser: statsSeries(300, false)}
	m := decode(t, get(t, statsHandlerFor(fs), statsBase+"mtie").Body.Bytes())
	pts := m["points"].([]any)
	require.NotEmpty(t, pts)
	for _, a := range pts {
		p := a.(map[string]any)
		for _, k := range []string{"ci_lo", "ci_hi", "edf", "alpha", "alpha_raw", "alpha_reused", "alpha_clamped"} {
			require.Contains(t, p, k)
			assert.Nil(t, p[k], k)
		}
		assert.NotNil(t, p["value"])
	}
}

func TestStatsBadParams(t *testing.T) {
	h := statsHandlerFor(&fakeStats{ser: statsSeries(200, false)})
	for _, path := range []string{
		"/api/v1/servers/1/stats",
		"/api/v1/servers/1/stats?stat=oadev",
		"/api/v1/servers/1/stats?series=offset",
		"/api/v1/servers/1/stats?series=bogus&stat=oadev",
		"/api/v1/servers/1/stats?series=offset&stat=hdev",
		statsBase + "oadev&from=x",
		statsBase + "oadev&from=2026-01-02T00:00:00Z&to=2026-01-01T00:00:00Z",
		statsBase + "oadev&from=2000-01-01T00:00:00Z&to=2026-01-01T00:00:00Z", // > 3660 days
	} {
		rec := get(t, h, path)
		assert.Equal(t, 400, rec.Code, path)
		assert.Contains(t, rec.Body.String(), "error", path)
	}
	assert.Contains(t, get(t, h, "/api/v1/servers/1/stats?stat=oadev").Body.String(), "snmp_refclock_offset")
	// exactly 3660 days is accepted
	to := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	from := to.Add(-3660 * 24 * time.Hour)
	assert.Equal(t, 200, get(t, h, statsBase+"oadev&from="+from.Format(time.RFC3339)+"&to="+to.Format(time.RFC3339)).Code)
}

func TestStatsNoSNMPTarget404AndInternalError(t *testing.T) {
	fs := &fakeStats{err: series.ErrNoSNMPTarget}
	h := statsHandlerFor(fs)
	assert.Equal(t, 404, get(t, h, "/api/v1/servers/1/stats?series=snmp_refclock_offset&stat=oadev").Code)
	fs.err = context.DeadlineExceeded
	rec := get(t, h, statsBase+"oadev")
	assert.Equal(t, 500, rec.Code)
	assert.NotContains(t, rec.Body.String(), "deadline")
}

func TestStatsRouteAbsentWithoutService(t *testing.T) {
	assert.Equal(t, 404, get(t, New(fixture(), "host", ""), statsBase+"oadev").Code)
}

func TestStatsDefaultWindowEpochAligned(t *testing.T) {
	now := time.Date(2026, 11, 24, 12, 0, 5, 0, time.UTC)
	fs := &fakeStats{ser: statsSeries(200, false)}
	cur := &now
	h := newHandler(fixture(), "host", "", func() time.Time { return *cur }, WithStats(fs))
	get(t, h, statsBase+"oadev")
	from1, to1 := fs.gotFrom, fs.gotTo
	assert.Equal(t, scheduler.Start(scheduler.Index(to1)), to1)
	assert.Equal(t, to1-int64(24*time.Hour), from1)
	assert.LessOrEqual(t, to1, now.UnixNano())
	assert.Greater(t, to1, now.UnixNano()-int64(scheduler.Epoch))

	later := now.Add(time.Second) // same epoch (64 s)
	if scheduler.Index(later.UnixNano()) == scheduler.Index(now.UnixNano()) {
		cur = &later
		get(t, h, statsBase+"oadev")
		assert.Equal(t, from1, fs.gotFrom)
		assert.Equal(t, to1, fs.gotTo)
	}
	// explicit values stay as given
	get(t, h, statsBase+"oadev&from=2026-11-20T00:00:00.123Z&to=2026-11-21T00:00:00.456Z")
	assert.Equal(t, time.Date(2026, 11, 20, 0, 0, 0, 123_000_000, time.UTC).UnixNano(), fs.gotFrom)
	assert.Equal(t, time.Date(2026, 11, 21, 0, 0, 0, 456_000_000, time.UTC).UnixNano(), fs.gotTo)
	// only to given: from = to - 24 h exactly
	get(t, h, statsBase+"oadev&to=2026-11-21T00:00:00.456Z")
	assert.Equal(t, fs.gotTo-int64(24*time.Hour), fs.gotFrom)
}

func TestStatsRawCappedLabel(t *testing.T) {
	ser := statsSeries(200, false)
	ser.Source, ser.Tau0S, ser.Tau0OrigS, ser.RawCapped = series.SourceAgg1h, 3600, 3600, true
	rec := get(t, statsHandlerFor(&fakeStats{ser: ser}), statsBase+"oadev")
	require.Equal(t, 200, rec.Code, rec.Body.String())
	m := decode(t, rec.Body.Bytes())
	assert.Equal(t, "agg_1h", m["source"])
	assert.Equal(t, true, m["raw_capped"])
}

func TestStatsFutureToClampedToCurrentEpoch(t *testing.T) {
	fs := &fakeStats{ser: statsSeries(200, false)}
	h := statsHandlerFor(fs)
	nowEpoch := scheduler.Start(scheduler.Index(statsNow().UnixNano()))
	rec := get(t, h, statsBase+"oadev&from=2026-11-20T00:00:00Z&to=2030-01-01T00:00:00Z")
	require.Equal(t, 200, rec.Code, rec.Body.String())
	assert.Equal(t, nowEpoch, fs.gotTo)
	assert.Equal(t, time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC).UnixNano(), fs.gotFrom)

	// A window entirely after the current epoch start has nothing to analyse.
	fs.calls = 0
	rec = get(t, h, statsBase+"oadev&from=2027-01-01T00:00:00Z&to=2027-01-02T00:00:00Z")
	assert.Equal(t, 400, rec.Code)
	assert.Equal(t, 0, fs.calls)
}

func TestStatsBusy503(t *testing.T) {
	fs := &fakeStats{err: statsapi.ErrBusy}
	rec := get(t, statsHandlerFor(fs), statsBase+"oadev")
	assert.Equal(t, 503, rec.Code)
	assert.Equal(t, "5", rec.Header().Get("Retry-After"))
	assert.JSONEq(t, `{"error":"statistics busy"}`, rec.Body.String())
}
