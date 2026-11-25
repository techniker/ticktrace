package api

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/store"
)

func (f *fakeStore) Comparisons(_ context.Context, id int64, mode string, from, to int64) ([]store.ComparisonRow, error) {
	f.gotServer, f.gotFrom, f.gotTo = id, from, to
	f.gotMode = mode
	return f.cmp, nil
}
func (f *fakeStore) SampleAgg(_ context.Context, id int64, _ string, from, to int64) ([]store.AggRow, error) {
	f.gotServer, f.gotFrom, f.gotTo = id, from, to
	return f.agg, nil
}
func (f *fakeStore) ComparisonAgg(_ context.Context, id int64, mode, _ string, from, to int64) ([]store.ComparisonAggRow, error) {
	f.gotServer, f.gotFrom, f.gotTo = id, from, to
	f.gotMode = mode
	if f.cmpAgg != nil {
		return f.cmpAgg, nil
	}
	out := make([]store.ComparisonAggRow, 0, len(f.agg))
	for _, a := range f.agg {
		out = append(out, store.ComparisonAggRow{AggRow: a})
	}
	return out, nil
}
func (f *fakeStore) Setting(_ context.Context, key string) (string, bool, error) {
	v, ok := f.settings[key]
	return v, ok, nil
}

func i64(v int64) *int64 { return &v }

func decode(t *testing.T, body []byte) map[string]any {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal(body, &m))
	return m
}

func TestComparisonDefaultModeFromSetting(t *testing.T) {
	fs := fixture()
	h := New(fs, "host", "")
	rec := get(t, h, "/api/v1/servers/1/comparison")
	require.Equal(t, 200, rec.Code)
	assert.Equal(t, "reference", fs.gotMode)
	m := decode(t, rec.Body.Bytes())
	assert.Equal(t, "reference server", m["label"])
	assert.Equal(t, "Common-view cancellation is weaker when servers are on different networks (asymmetry differences remain).", m["note"])

	fs.settings["comparison_mode"] = "ensemble"
	rec = get(t, h, "/api/v1/servers/1/comparison")
	require.Equal(t, 200, rec.Code)
	assert.Equal(t, "ensemble", fs.gotMode)
	m = decode(t, rec.Body.Bytes())
	assert.Equal(t, "ensemble median", m["label"])
	assert.NotContains(t, m, "note")

	rec = get(t, h, "/api/v1/servers/1/comparison?mode=reference")
	assert.Equal(t, "reference", fs.gotMode)
	assert.Equal(t, 400, get(t, h, "/api/v1/servers/1/comparison?mode=bogus").Code)
	assert.Contains(t, get(t, h, "/api/v1/servers/1/comparison?mode=bogus").Body.String(), "reference or ensemble")
	assert.Equal(t, 400, get(t, h, "/api/v1/servers/1/comparison?from=2026-01-01T00:00:00Z&to=2026-01-09T00:00:00Z").Code)

	cfg := get(t, h, "/api/v1/config")
	assert.JSONEq(t, `{"comparison_mode":"ensemble","monitor":"enabled"}`, cfg.Body.String())
}

func TestComparisonGapsCarryReason(t *testing.T) {
	fs := fixture()
	fs.cmp = []store.ComparisonRow{
		{TNs: 1_700_000_000_123_456_789, ServerID: 1, Mode: "reference", RefServerID: i64(1), DeltaNs: i64(-5), UNs: i64(7), Members: 2},
		{TNs: 1_700_000_020_123_456_789, ServerID: 1, Mode: "reference", RefServerID: i64(1), Reason: "reference_unavailable"},
	}
	rec := get(t, New(fs, "host", ""), "/api/v1/servers/1/comparison")
	require.Equal(t, 200, rec.Code)
	pts := decode(t, rec.Body.Bytes())["points"].([]any)
	require.Len(t, pts, 2)
	p0, p1 := pts[0].(map[string]any), pts[1].(map[string]any)
	assert.Equal(t, "1700000000123456789", p0["t_ns"])
	assert.EqualValues(t, -5, p0["delta_ns"])
	assert.EqualValues(t, 7, p0["u_ns"])
	assert.EqualValues(t, 1, p0["ref_server_id"])
	assert.Nil(t, p1["delta_ns"])
	assert.Nil(t, p1["u_ns"])
	assert.Equal(t, "reference_unavailable", p1["reason"])
}

func TestComparisonRefHiddenWhenNotPublic(t *testing.T) {
	fs := fixture() // server 2 is not public
	fs.cmp = []store.ComparisonRow{{TNs: 1, ServerID: 1, Mode: "reference", RefServerID: i64(2), DeltaNs: i64(1), UNs: i64(1)}}
	rec := get(t, New(fs, "host", ""), "/api/v1/servers/1/comparison")
	require.Equal(t, 200, rec.Code)
	assert.NotContains(t, rec.Body.String(), `"ref_server_id":2`)
	p := decode(t, rec.Body.Bytes())["points"].([]any)[0].(map[string]any)
	assert.Contains(t, p, "ref_server_id")
	assert.Nil(t, p["ref_server_id"])
}

func TestAggregateRangeCaps(t *testing.T) {
	h := New(fixture(), "host", "")
	day := func(n int) string { // from=2000-01-01, to = from + n days
		return "from=2000-01-01T00:00:00Z&to=" + timeAdd(n)
	}
	for _, base := range []string{"/api/v1/servers/1/samples/agg?", "/api/v1/servers/1/comparison/agg?mode=ensemble&"} {
		assert.Equal(t, 200, get(t, h, base+"bucket=1m&"+day(31)).Code)
		assert.Equal(t, 400, get(t, h, base+"bucket=1m&"+day(32)).Code)
		assert.Equal(t, 200, get(t, h, base+"bucket=1h&"+day(3660)).Code)
		assert.Equal(t, 400, get(t, h, base+"bucket=1h&"+day(3661)).Code)
		assert.Equal(t, 400, get(t, h, base+"bucket=5m&"+day(1)).Code)
		assert.Equal(t, 400, get(t, h, base+day(1)).Code)
	}
	bad := get(t, h, "/api/v1/servers/1/comparison/agg?mode=x&bucket=1m")
	assert.Equal(t, 400, bad.Code)
}

func TestAggMeanIsString(t *testing.T) {
	fs := fixture()
	fs.agg = []store.AggRow{{BucketNs: 1_700_000_040_000_000_000, N: 3, MinNs: -4, MaxNs: 9, MeanNs: "1.333333", MinDelayOffsetNs: 2, MinDelayNs: 80}}
	h := New(fs, "host", "")
	for _, p := range []string{"/api/v1/servers/1/samples/agg?bucket=1m", "/api/v1/servers/1/comparison/agg?bucket=1m"} {
		rec := get(t, h, p)
		require.Equal(t, 200, rec.Code)
		var out []map[string]any
		if strings.Contains(p, "comparison") {
			var obj struct {
				Points []map[string]any `json:"points"`
			}
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &obj))
			out = obj.Points
		} else {
			require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
		}
		require.Len(t, out, 1)
		assert.Equal(t, "1.333333", out[0]["mean_ns"])
		assert.Equal(t, "1700000040000000000", out[0]["bucket_ns"])
		assert.EqualValues(t, 3, out[0]["n"])
		assert.EqualValues(t, -4, out[0]["min_ns"])
		assert.EqualValues(t, 9, out[0]["max_ns"])
		assert.EqualValues(t, 2, out[0]["min_delay_offset_ns"])
		assert.EqualValues(t, 80, out[0]["min_delay_ns"])
	}
	assert.Equal(t, "reference", fs.gotMode)
}

// Comparison aggregates are attributable: mode, label, note (mode
// reference) and the reference server of each bucket, shown only when that
// server is public (as on the raw endpoint).
func TestComparisonAggAttributable(t *testing.T) {
	fs := fixture() // server 1 public, server 2 not
	fs.cmpAgg = []store.ComparisonAggRow{
		{AggRow: store.AggRow{BucketNs: 60_000_000_000, N: 2, MeanNs: "5"}, RefServerID: i64(1)},
		{AggRow: store.AggRow{BucketNs: 60_000_000_000, N: 1, MeanNs: "-9"}, RefServerID: i64(2)},
	}
	h := New(fs, "host", "")
	rec := get(t, h, "/api/v1/servers/1/comparison/agg?bucket=1m&mode=reference")
	require.Equal(t, 200, rec.Code)
	m := decode(t, rec.Body.Bytes())
	assert.Equal(t, "reference", m["mode"])
	assert.Equal(t, "reference server", m["label"])
	assert.Equal(t, "Common-view cancellation is weaker when servers are on different networks (asymmetry differences remain).", m["note"])
	pts := m["points"].([]any)
	require.Len(t, pts, 2)
	p0, p1 := pts[0].(map[string]any), pts[1].(map[string]any)
	assert.EqualValues(t, 1, p0["ref_server_id"])
	assert.Equal(t, "5", p0["mean_ns"])
	assert.Contains(t, p1, "ref_server_id")
	assert.Nil(t, p1["ref_server_id"], "non-public reference hidden")
	assert.NotContains(t, rec.Body.String(), `"ref_server_id":2`)

	fs.cmpAgg = []store.ComparisonAggRow{{AggRow: store.AggRow{BucketNs: 60_000_000_000, N: 4, MeanNs: "1"}}}
	rec = get(t, h, "/api/v1/servers/1/comparison/agg?bucket=1h&mode=ensemble")
	require.Equal(t, 200, rec.Code)
	m = decode(t, rec.Body.Bytes())
	assert.Equal(t, "ensemble", m["mode"])
	assert.Equal(t, "ensemble median", m["label"])
	assert.NotContains(t, m, "note")
	p := m["points"].([]any)[0].(map[string]any)
	assert.Contains(t, p, "ref_server_id")
	assert.Nil(t, p["ref_server_id"])

	fs.cmpAgg = []store.ComparisonAggRow{}
	rec = get(t, h, "/api/v1/servers/1/comparison/agg?bucket=1m")
	require.Equal(t, 200, rec.Code)
	assert.Equal(t, []any{}, decode(t, rec.Body.Bytes())["points"])
}

func TestNonPublic404(t *testing.T) {
	h := New(fixture(), "host", "")
	for _, p := range []string{"comparison", "comparison/agg?bucket=1m", "samples/agg?bucket=1m"} {
		assert.Equal(t, 404, get(t, h, "/api/v1/servers/2/"+p).Code, p)
		assert.Equal(t, 404, get(t, h, "/api/v1/servers/99/"+p).Code, p)
	}
}

func timeAdd(days int) string {
	return time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, days).Format(time.RFC3339)
}

func TestInvalidStoredModeFallsBackToReference(t *testing.T) {
	fs := fixture()
	fs.settings = map[string]string{"comparison_mode": "bogus"}
	h := New(fs, "host", "")
	assert.JSONEq(t, `{"comparison_mode":"reference","monitor":"enabled"}`, get(t, h, "/api/v1/config").Body.String())
	require.Equal(t, 200, get(t, h, "/api/v1/servers/1/comparison").Code)
	assert.Equal(t, "reference", fs.gotMode)
}

func TestConfigNoSetting(t *testing.T) {
	rec := get(t, New(fixture(), "host", ""), "/api/v1/config")
	require.Equal(t, 200, rec.Code)
	assert.JSONEq(t, `{"comparison_mode":"reference","monitor":"enabled"}`, rec.Body.String())
}
