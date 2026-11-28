package gnssenv

import (
	"context"
	"sort"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/store"
)

// memStore is an in-memory Store for the runner.
type memStore struct {
	obs      []store.GNSSObs
	baseline []store.GNSSBaselineCell
	state    store.GNSSEnvState
	backfill int64
	metrics  []store.DeviceAPIMetricAt
	events   map[int64]store.GNSSEvent
	maps     map[int]int64
	settings map[string]string
	recomp   int
}

func (m *memStore) ListServers(context.Context) ([]store.Server, error) {
	return []store.Server{{ID: 1, Enabled: true}}, nil
}
func (m *memStore) ListDeviceAPITargets(context.Context) ([]store.DeviceAPITarget, error) {
	return []store.DeviceAPITarget{{ServerID: 1, Enabled: true, PollIntervalS: 60}}, nil
}
func (m *memStore) Setting(_ context.Context, k string) (string, bool, error) {
	v, ok := m.settings[k]
	return v, ok, nil
}
func (m *memStore) GNSSFirstObs(context.Context, int64) (int64, bool, error) {
	if len(m.obs) == 0 {
		return 0, false, nil
	}
	first := m.obs[0].TNs
	for _, o := range m.obs {
		first = min(first, o.TNs)
	}
	return first, true, nil
}
func (m *memStore) RecomputeGNSSBaseline(_ context.Context, _ int64, from, to int64) error {
	m.recomp++
	var in []store.GNSSObs
	for _, o := range m.obs {
		if o.TNs >= from && o.TNs < to {
			in = append(in, o)
		}
	}
	m.baseline = baselineOf(in)
	return nil
}
func (m *memStore) GNSSBaseline(context.Context, int64) ([]store.GNSSBaselineCell, error) {
	return m.baseline, nil
}
func (m *memStore) GetGNSSEnvState(context.Context, int64) (store.GNSSEnvState, error) {
	return m.state, nil
}
func (m *memStore) SaveGNSSEnvState(_ context.Context, st store.GNSSEnvState) error {
	st.BackfillNs = m.state.BackfillNs
	m.state = st
	return nil
}
func (m *memStore) TakeGNSSBackfill(context.Context, int64) (int64, error) {
	b := m.backfill
	m.backfill = 0
	return b, nil
}
func (m *memStore) GNSSObsRange(_ context.Context, _ int64, from, to int64, minEl int, system string) ([]store.GNSSObs, error) {
	var out []store.GNSSObs
	for _, o := range m.obs {
		if o.TNs >= from && o.TNs < to && o.El >= minEl && (system == "" || o.System == system) {
			out = append(out, o)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].TNs < out[j].TNs })
	return out, nil
}
func (m *memStore) GNSSUnindexedTimes(_ context.Context, _ int64, from, to int64, _ string) ([]int64, error) {
	have := map[int64]bool{}
	for _, r := range m.metrics {
		have[r.AtNs] = true
	}
	seen := map[int64]bool{}
	var out []int64
	for _, o := range m.obs {
		if o.TNs >= from && o.TNs < to && !have[o.TNs] && !seen[o.TNs] {
			seen[o.TNs] = true
			out = append(out, o.TNs)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}
func (m *memStore) InsertDeviceAPIMetrics(_ context.Context, _ int64, rows []store.DeviceAPIMetricAt) error {
	m.metrics = append(m.metrics, rows...)
	return nil
}
func (m *memStore) DeviceAPIMetricSeries(context.Context, int64, string, string, bool, int64, int64) ([]store.DeviceAPIPoint, error) {
	return nil, nil
}
func (m *memStore) SaveGNSSEvent(_ context.Context, e store.GNSSEvent) (int64, error) {
	if m.events == nil {
		m.events = map[int64]store.GNSSEvent{}
	}
	if e.ID == 0 {
		e.ID = int64(len(m.events) + 1)
	}
	m.events[e.ID] = e
	return e.ID, nil
}
func (m *memStore) GNSSCellStats(context.Context, int64, int64, int64) ([]store.GNSSCellStat, error) {
	return nil, nil
}
func (m *memStore) GNSSElBinP90(context.Context, int64, int64, int64) ([]store.GNSSElBinStat, error) {
	return nil, nil
}
func (m *memStore) GNSSSatResiduals(context.Context, int64, int64, int64, int, int) ([]store.GNSSSatResidual, error) {
	return nil, nil
}
func (m *memStore) GNSSObsTimes(context.Context, int64, int64, int64) ([]store.GNSSObsTime, error) {
	return nil, nil
}
func (m *memStore) SaveGNSSEnvMap(_ context.Context, _ int64, windowS int, ns int64, _ []byte) error {
	if m.maps == nil {
		m.maps = map[int]int64{}
	}
	m.maps[windowS] = ns
	return nil
}

func (m *memStore) addEpochs(from time.Time, n int, step time.Duration, drop map[Group]int) {
	for i := 0; i < n; i++ {
		t := from.Add(time.Duration(i) * step).UnixNano()
		for _, o := range epoch(0, drop, sky).Obs {
			o.TNs = t
			m.obs = append(m.obs, o)
		}
	}
}

func TestRunnerLearnsThenIndexesAndDetects(t *testing.T) {
	now := time.Unix(1795515060, 0)
	m := &memStore{}
	clock := now
	r := NewRunner(m, func() time.Time { return clock }, nil)
	ctx := context.Background()

	// Two days of data: still learning, nothing computed.
	m.addEpochs(now.Add(-2*day), 48, time.Hour, nil)
	r.RunOnce(ctx)
	assert.Zero(t, m.recomp)
	assert.Empty(t, m.metrics)
	assert.Zero(t, m.state.BaselineNs)

	// Four days: the baseline, the maps and the index of the window.
	m.obs = nil
	m.addEpochs(now.Add(-4*day), 96, time.Hour, nil)
	r.RunOnce(ctx)
	assert.Equal(t, 1, m.recomp)
	assert.Equal(t, now.UnixNano(), m.state.BaselineNs)
	assert.Equal(t, DefaultBaselineDays, m.state.BaselineDays)
	assert.Len(t, m.maps, 3)
	require.NotNil(t, m.state.RhoBase)
	assert.Greater(t, *m.state.RhoBase, 0.9)
	// Catching up runs in chunks of maxChunk.
	for i := 0; i < 80; i++ {
		r.RunOnce(ctx)
	}
	assert.Equal(t, 1, m.recomp, "not again within the hour")
	assert.Equal(t, now.Add(-processLag).UnixNano(), m.state.CursorNs)
	assert.Len(t, m.metrics, 96*3, "three groups per epoch")
	for _, x := range m.metrics {
		assert.Equal(t, 0.0, x.Value)
	}

	// A wideband drop over the next minutes opens an event.
	m.addEpochs(now.Add(time.Minute), 4, time.Minute, map[Group]int{L1: 9, G1: 9, B1: 9})
	clock = now.Add(6 * time.Minute)
	r.RunOnce(ctx)
	require.Len(t, m.events, 1)
	e := m.events[1]
	assert.Nil(t, e.EndNs)
	assert.Equal(t, KindWideband, e.Kind)
	assert.Equal(t, -9.0, e.WorstDB)

	// History rows behind the cursor get an index (backfill), once.
	before := len(m.metrics)
	m.addEpochs(now.Add(-90*time.Minute+30*time.Second), 2, time.Minute, nil)
	m.backfill = now.Add(-90*time.Minute + 30*time.Second).UnixNano()
	r.RunOnce(ctx)
	assert.Len(t, m.metrics, before+2*3)

	// A changed window setting recomputes at once.
	m.settings = map[string]string{BaselineDaysKey: "7"}
	r.RunOnce(ctx)
	assert.Equal(t, 2, m.recomp)
	assert.Equal(t, 7, m.state.BaselineDays)
}

func TestRunnerHoldsRecentHistoryEpochs(t *testing.T) {
	now := time.Unix(1795515060, 0)
	clock := now
	m := &memStore{}
	m.addEpochs(now.Add(-4*day), 96, time.Hour, nil)
	r := NewRunner(m, func() time.Time { return clock }, nil)
	ctx := context.Background()
	for i := 0; i < 80; i++ {
		r.RunOnce(ctx)
	}
	require.Equal(t, now.Add(-processLag).UnixNano(), m.state.CursorNs)
	before := len(m.metrics)

	// A history record 50 s after the cursor waits: the next poll may still
	// replace it.
	h := now.Add(20 * time.Second)
	for _, o := range epoch(0, nil, sky).Obs {
		o.TNs, o.Source = h.UnixNano(), store.GNSSSourceHistory
		m.obs = append(m.obs, o)
	}
	clock = now.Add(90 * time.Second)
	r.RunOnce(ctx)
	assert.Len(t, m.metrics, before)
	assert.Equal(t, h.UnixNano(), m.state.CursorNs, "the cursor stops at the held epoch")

	// Once older than the hold it is indexed like any other.
	clock = h.Add(historyHold(60) + time.Second)
	r.RunOnce(ctx)
	assert.Len(t, m.metrics, before+3)
}
