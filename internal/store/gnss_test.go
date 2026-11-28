package store

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGNSSObsPollAndHistoryDeduplicate(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "gnss.example", false)
	t0 := time.Now().Truncate(time.Second).Add(-time.Hour).UnixNano()
	pr := -12
	poll := []GNSSObs{
		{TNs: t0, System: "GPS", SV: 1, Az: 10, El: 45, CN0: 44, Locked: true, PRRes: &pr, Source: GNSSSourcePoll},
		{TNs: t0, System: "GALILEO", SV: 3, Az: 200, El: 20, CN0: 38, Locked: true, Source: GNSSSourcePoll},
	}
	require.NoError(t, s.InsertDeviceAPIPoll(ctx, DeviceAPIPollRecord{ServerID: id, AtNs: t0 + 5e8, Obs: poll}))

	// The same second from the history: the poll rows stay, one new row is added.
	hist := []GNSSObs{
		{TNs: t0, System: "GPS", SV: 1, Az: 10, El: 45, CN0: 43, Locked: true, Source: GNSSSourceHistory},
		{TNs: t0 - 60e9, System: "GPS", SV: 1, Az: 11, El: 44, CN0: 42, Locked: true, Source: GNSSSourceHistory},
	}
	n, err := s.InsertGNSSHistory(ctx, id, hist)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	n, err = s.InsertGNSSHistory(ctx, id, hist)
	require.NoError(t, err)
	assert.Equal(t, 0, n, "a re-read file inserts nothing")

	obs, err := s.GNSSObsRange(ctx, id, t0-120e9, t0+1e9, 0, "")
	require.NoError(t, err)
	require.Len(t, obs, 3)
	assert.Equal(t, GNSSSourceHistory, obs[0].Source)
	assert.Equal(t, GNSSSourcePoll, obs[2].Source)
	assert.Equal(t, 44, obs[2].CN0, "the poll row wins")
	require.NotNil(t, obs[2].PRRes)
	assert.Equal(t, -12, *obs[2].PRRes)
	gps, err := s.GNSSObsRange(ctx, id, t0-120e9, t0+1e9, 30, "GPS")
	require.NoError(t, err)
	assert.Len(t, gps, 2)

	// The history row behind the cursor is reported once.
	bf, err := s.TakeGNSSBackfill(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, t0-60e9, bf)
	bf, err = s.TakeGNSSBackfill(ctx, id)
	require.NoError(t, err)
	assert.Zero(t, bf)

	first, ok, err := s.GNSSFirstObs(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, t0-60e9, first)

	times, err := s.GNSSObsTimes(ctx, id, t0-120e9, t0+1e9)
	require.NoError(t, err)
	assert.Equal(t, []GNSSObsTime{{TNs: t0 - 60e9}, {TNs: t0, Poll: true}}, times)

	require.NoError(t, s.InsertDeviceAPIMetrics(ctx, id, []DeviceAPIMetricAt{{AtNs: t0, DeviceAPIMetricRow: DeviceAPIMetricRow{Key: "gnss_interference_db", Idx: "l1", Value: -1}}}))
	un, err := s.GNSSUnindexedTimes(ctx, id, t0-120e9, t0+1e9, "gnss_interference_db")
	require.NoError(t, err)
	assert.Equal(t, []int64{t0 - 60e9}, un)
}

func TestGNSSHistoryFilesBaselineAndStats(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "gnss2.example", false)

	files, err := s.GNSSHistoryFiles(ctx, id)
	require.NoError(t, err)
	assert.Empty(t, files)
	require.NoError(t, s.MarkGNSSHistoryFile(ctx, id, "1795711900", true, 1))
	require.NoError(t, s.MarkGNSSHistoryFile(ctx, id, "1795799973", false, 1))
	require.NoError(t, s.MarkGNSSHistoryFile(ctx, id, "1795799973", true, 2))
	files, err = s.GNSSHistoryFiles(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"1795711900": true, "1795799973": true}, files)

	// Cell (el 45..49, az 10..19): C/N0 40, 42, 44 (locked) and one unlocked.
	t0 := time.Now().Truncate(time.Second).Add(-2 * time.Hour).UnixNano()
	pr1, pr2 := 3, 4
	var obs []GNSSObs
	for i, c := range []int{40, 42, 44} {
		obs = append(obs, GNSSObs{TNs: t0 + int64(i)*60e9, System: "GPS", SV: 1, Az: 15, El: 47, CN0: c, Locked: true, Source: GNSSSourcePoll})
	}
	obs[0].PRRes, obs[1].PRRes = &pr1, &pr2
	obs = append(obs, GNSSObs{TNs: t0 + 180e9, System: "GPS", SV: 1, Az: 15, El: 47, CN0: 0, Locked: false, Source: GNSSSourcePoll})
	obs = append(obs, GNSSObs{TNs: t0, System: "GPS", SV: 2, Az: 355, El: 46, CN0: 50, Locked: true, Source: GNSSSourcePoll})
	obs = append(obs, GNSSObs{TNs: t0, System: "GPS", SV: 3, Az: 100, El: 90, CN0: 48, Locked: true, Source: GNSSSourcePoll})
	_, err = s.InsertGNSSHistory(ctx, id, obs)
	require.NoError(t, err)

	from, to := t0-1, t0+int64(time.Hour)
	require.NoError(t, s.RecomputeGNSSBaseline(ctx, id, from, to))
	base, err := s.GNSSBaseline(ctx, id)
	require.NoError(t, err)
	byKey := map[[2]int]GNSSBaselineCell{}
	for _, c := range base {
		byKey[[2]int{c.ElBin, c.AzBin}] = c
	}
	assert.Equal(t, GNSSBaselineCell{System: "GPS", ElBin: 9, AzBin: 1, CN0: 42, N: 3}, byKey[[2]int{9, 1}])
	assert.Equal(t, GNSSBaselineCell{System: "GPS", ElBin: 9, AzBin: 35, CN0: 50, N: 1}, byKey[[2]int{9, 35}])
	assert.Equal(t, GNSSBaselineCell{System: "GPS", ElBin: 9, AzBin: -1, CN0: 43, N: 4}, byKey[[2]int{9, -1}])
	assert.Equal(t, 17, byKey[[2]int{17, 10}].ElBin, "elevation 90 joins the top bin")

	cells, err := s.GNSSCellStats(ctx, id, from, to)
	require.NoError(t, err)
	var c1 GNSSCellStat
	for _, c := range cells {
		if c.ElBin == 9 && c.AzBin == 1 {
			c1 = c
		}
	}
	assert.Equal(t, 4, c1.N)
	assert.Equal(t, 3, c1.NLocked)
	require.NotNil(t, c1.MedianCN0)
	assert.InDelta(t, 42, *c1.MedianCN0, 1e-9)
	require.NotNil(t, c1.PRResRMS)
	assert.InDelta(t, 3.5355, *c1.PRResRMS, 1e-3)
	assert.Equal(t, 2, c1.PRResN)

	p90, err := s.GNSSElBinP90(ctx, id, from, to)
	require.NoError(t, err)
	require.Len(t, p90, 2)
	assert.Equal(t, 9, p90[0].ElBin)
	assert.Equal(t, 4, p90[0].N)

	res, err := s.GNSSSatResiduals(ctx, id, from, to, 15, 2)
	require.NoError(t, err)
	// SV 1 against its cell (n 3): 40-42, 42-42, 44-42 → median 0. SV 2's
	// cell is thin (n 1): elevation bin 43 → +7. SV 3: bin 17 has n 1 → none.
	require.Len(t, res, 2)
	assert.Equal(t, GNSSSatResidual{System: "GPS", SV: 1, MedianDB: 0, N: 3}, res[0])
	assert.Equal(t, GNSSSatResidual{System: "GPS", SV: 2, MedianDB: 7, N: 1}, res[1])
}

func TestGNSSEnvStateEventsAndMaps(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "gnss3.example", false)

	st, err := s.GetGNSSEnvState(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, GNSSEnvState{ServerID: id}, st)
	rho := 0.6
	st = GNSSEnvState{ServerID: id, BaselineNs: 5, BaselineDays: 14, CursorNs: 7, Detector: []byte(`{"a": 1}`), RhoBase: &rho}
	require.NoError(t, s.SaveGNSSEnvState(ctx, st))
	got, err := s.GetGNSSEnvState(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, st, got)

	_, ok, err := s.ActiveGNSSEvent(ctx, id)
	require.NoError(t, err)
	assert.False(t, ok)
	e := GNSSEvent{ServerID: id, StartNs: 100, LastNs: 300, WorstDB: -8.5, Groups: []string{"L1"}, Seen: []string{"L1", "G1"},
		Kind: "narrowband", NObs: 3}
	e.ID, err = s.SaveGNSSEvent(ctx, e)
	require.NoError(t, err)
	act, ok, err := s.ActiveGNSSEvent(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, e, act)
	end := int64(400)
	e.EndNs, e.NObs, e.LocksDropped = &end, 6, true
	_, err = s.SaveGNSSEvent(ctx, e)
	require.NoError(t, err)
	_, ok, err = s.ActiveGNSSEvent(ctx, id)
	require.NoError(t, err)
	assert.False(t, ok)
	evs, err := s.GNSSEvents(ctx, id, 350, 10)
	require.NoError(t, err)
	require.Len(t, evs, 1)
	assert.Equal(t, e, evs[0])
	evs, err = s.GNSSEvents(ctx, id, 401, 10)
	require.NoError(t, err)
	assert.Empty(t, evs)

	_, _, ok, err = s.GNSSEnvMap(ctx, id, 86400)
	require.NoError(t, err)
	assert.False(t, ok)
	require.NoError(t, s.SaveGNSSEnvMap(ctx, id, 86400, 9, []byte(`{"cells": []}`)))
	ns, p, ok, err := s.GNSSEnvMap(ctx, id, 86400)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, int64(9), ns)
	assert.JSONEq(t, `{"cells": []}`, string(p))

	// Buckets: the lowest value per bucket and index.
	t0 := time.Now().Truncate(time.Hour).Add(-time.Hour).UnixNano()
	var rows []DeviceAPIMetricAt
	for i, v := range []float64{-1, -7, -2, 0} {
		rows = append(rows, DeviceAPIMetricAt{AtNs: t0 + int64(i)*60e9, DeviceAPIMetricRow: DeviceAPIMetricRow{Key: "gnss_interference_db", Idx: "l1", Value: v}})
	}
	require.NoError(t, s.InsertDeviceAPIMetrics(ctx, id, rows))
	b, err := s.DeviceAPIMetricBuckets(ctx, id, "gnss_interference_db", t0, t0+int64(time.Hour), 120e9)
	require.NoError(t, err)
	assert.Equal(t, []DeviceAPIPoint{{AtNs: t0, Idx: "l1", Value: -7}, {AtNs: t0 + 120e9, Idx: "l1", Value: -2}}, b)

	d, err := s.EffectiveRetention(ctx, SeriesGNSSObs)
	require.NoError(t, err)
	assert.Positive(t, d)
}

// histRecord is one history record of two satellites at t.
func histRecord(t int64) []GNSSObs {
	return []GNSSObs{
		{TNs: t, System: "GPS", SV: 1, Az: 10, El: 45, CN0: 43, Locked: true, Source: GNSSSourceHistory},
		{TNs: t, System: "GLONASS", SV: 7, Az: 200, El: 30, CN0: 40, Locked: true, Source: GNSSSourceHistory},
	}
}

func pollRecord(id, t int64) DeviceAPIPollRecord {
	return DeviceAPIPollRecord{ServerID: id, AtNs: t, Obs: []GNSSObs{
		{TNs: t, System: "GPS", SV: 1, Az: 10, El: 45, CN0: 44, Locked: true, Source: GNSSSourcePoll},
		{TNs: t, System: "GLONASS", SV: 7, Az: 200, El: 30, CN0: 41, Locked: true, Source: GNSSSourcePoll},
	}}
}

func TestGNSSHistoryOnlyFillsGaps(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "gaps.example", false)
	start := time.Now().Truncate(time.Minute).Add(-2 * time.Hour).UnixNano()
	end := start + int64(time.Hour)
	// Polls every 60 s, except for ten minutes (20..29 min).
	polls := 0
	for i := int64(0); i < 60; i++ {
		if i >= 20 && i < 30 {
			continue
		}
		require.NoError(t, s.InsertDeviceAPIPoll(ctx, pollRecord(id, start+i*60e9+7e9)))
		polls++
	}
	// The unit's history: a record every 61 s over the same hour (up to the
	// last poll).
	var hist []GNSSObs
	for tn := start; tn < start+59*60e9+7e9; tn += 61e9 {
		hist = append(hist, histRecord(tn)...)
	}
	n, err := s.InsertGNSSHistory(ctx, id, hist)
	require.NoError(t, err)
	times, err := s.GNSSObsTimes(ctx, id, start, end+60e9)
	require.NoError(t, err)
	assert.InDelta(t, 60, len(times), 2, "one observation a minute, not two")
	fill := 0
	for _, x := range times {
		if !x.Poll {
			fill++
			assert.True(t, x.TNs >= start+19*60e9 && x.TNs <= start+30*60e9+7e9, "history only inside the gap: %d", (x.TNs-start)/1e9)
		}
	}
	assert.GreaterOrEqual(t, fill, 9, "the ten minutes without polls are filled from the history")
	assert.Equal(t, 2*fill, n)
	assert.Equal(t, polls, len(times)-fill)
}

func TestGNSSPollReplacesEarlierHistory(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "race.example", false)
	t0 := time.Now().Truncate(time.Minute).Add(-time.Hour).UnixNano()
	// The history file is read while the poll for that minute is still
	// running: its record lands first, the poll 25 s later.
	n, err := s.InsertGNSSHistory(ctx, id, append(histRecord(t0), histRecord(t0+61e9)...))
	require.NoError(t, err)
	require.Equal(t, 4, n)
	require.NoError(t, s.InsertDeviceAPIPoll(ctx, pollRecord(id, t0+25e9)))
	times, err := s.GNSSObsTimes(ctx, id, t0-1e9, t0+120e9)
	require.NoError(t, err)
	assert.Equal(t, []GNSSObsTime{{TNs: t0 + 25e9, Poll: true}, {TNs: t0 + 61e9}}, times,
		"the history record within 30 s of the poll is gone, the one 36 s away stays")
}
