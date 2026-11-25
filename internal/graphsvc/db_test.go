package graphsvc

import (
	"context"
	"encoding/json"
	"image/png"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/graph"
	"sixtopia.net/ticktrace/internal/scheduler"
	"sixtopia.net/ticktrace/internal/snmp/meinberg"
	"sixtopia.net/ticktrace/internal/statsapi"
	"sixtopia.net/ticktrace/internal/store"
)

// openTestStore opens the test database (make test-db) and empties the
// tables this test writes. Skipped without TICKTRACE_TEST_DB_URL.
func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	url := os.Getenv("TICKTRACE_TEST_DB_URL")
	if url == "" {
		t.Skip("TICKTRACE_TEST_DB_URL not set")
	}
	ctx := context.Background()
	st, err := store.Open(ctx, url)
	require.NoError(t, err)
	t.Cleanup(st.Close)
	conn, err := pgx.Connect(ctx, url)
	require.NoError(t, err)
	defer func() { _ = conn.Close(ctx) }()
	_, err = conn.Exec(ctx, `TRUNCATE server, comparison, snmp_target, snmp_poll, snmp_metric, snmp_state,
		snmp_latest, ntp_req_rate, graph_definition, setting RESTART IDENTITY CASCADE`)
	require.NoError(t, err)
	return st
}

// TestRealStore drives the loader and the handler against the real store:
// a comparison whose rows name two reference servers, and a device graph
// (temperature) from an SNMP poll.
func TestRealStore(t *testing.T) {
	st := openTestStore(t)
	ctx := context.Background()
	add := func(host, label string, ref, public bool) int64 {
		id, err := st.AddServer(ctx, store.Server{Host: host, Label: label, IsReference: ref, Public: public, Enabled: true})
		require.NoError(t, err)
		return id
	}
	alpha := add("alpha.invalid", "Alpha", false, true)
	beta := add("beta.invalid", "Beta", true, true)
	gamma := add("gamma.invalid", "Gamma", false, true)
	hidden := add("hidden.invalid", "Hidden", false, false)

	now := time.Now()
	e0 := scheduler.Index(now.UnixNano()) - 1
	var rows []store.ComparisonRow
	for i := range int64(20) {
		ref := beta
		if i >= 10 {
			ref = gamma // the older half was measured against Gamma
		}
		if i == 15 {
			ref = hidden
		}
		ep := e0 - i
		d, u := 1000+i, int64(500)
		rows = append(rows, store.ComparisonRow{Epoch: ep, TNs: scheduler.Start(ep), ServerID: alpha, Mode: "reference",
			RefServerID: &ref, DeltaNs: &d, UNs: &u})
	}
	require.NoError(t, st.UpsertComparisons(ctx, rows))

	require.NoError(t, st.UpsertSNMPTarget(ctx, store.SNMPTarget{ServerID: alpha, Enabled: true, Version: "2c", Port: 161,
		PollIntervalS: 60, HidePosition: true, HideIdentifiers: true}))
	snap, err := json.Marshal(meinberg.Snapshot{Profile: meinberg.ProfileLTNG})
	require.NoError(t, err)
	for i := range int64(5) {
		temp := uint64(40 + i)
		at := now.Add(-time.Duration(i+1) * time.Minute).UnixNano()
		require.NoError(t, st.InsertSNMPPoll(ctx, store.SNMPPollRecord{ServerID: alpha, AtNs: at, Profile: "ltng", OK: true,
			Metrics:  []store.SNMPMetricRow{{Key: "mbgLtNgSysTempCelsius", Idx: "0", Uint: &temp}},
			Snapshot: snap}))
	}

	cmpG, err := st.CreateGraph(ctx, store.GraphInput{Slug: "db-cmp", Type: store.GraphComparison, ServerIDs: []int64{alpha, beta},
		DefaultRange: "1h", Title: "Δ", Public: true})
	require.NoError(t, err)
	tempG, err := st.CreateGraph(ctx, store.GraphInput{Slug: "db-temp", Type: store.GraphTemperature, ServerIDs: []int64{alpha},
		DefaultRange: "1h", Title: "Temperature", Public: true})
	require.NoError(t, err)

	ld := NewLoader(st, statsapi.New(st, 0))
	in, err := ld.Load(ctx, cmpG, "1h", now)
	require.NoError(t, err)
	cd := in.Data.(graph.ComparisonData)
	labels := []string{}
	n := 0
	for _, s := range cd.Series {
		labels = append(labels, s.Label)
		n += len(s.Raw)
	}
	assert.ElementsMatch(t, []string{"Alpha (vs Beta)", "Alpha (vs Gamma)", "Alpha (vs a non-public reference)"}, labels)
	assert.Equal(t, 20, n)
	assert.Equal(t, "", cd.BaseLabel)
	require.Len(t, in.Def.Notes, 1)
	assert.NotContains(t, in.Def.Notes[0], "Hidden")
	assert.Equal(t, []string{"Alpha"}, in.Def.Servers, "the reference has no Δ rows and is skipped")

	in, err = ld.Load(ctx, tempG, "1h", now)
	require.NoError(t, err)
	td := in.Data.(graph.TemperatureData)
	require.Len(t, td.Series, 1)
	assert.Len(t, td.Series[0].Points, 5)
	assert.Equal(t, 44.0, td.Series[0].Points[0].V)
	assert.Equal(t, 40.0, td.Series[0].Points[4].V)

	// Through the handler, with the real store as GraphStore.
	svc := New(Config{Graphs: st, Loader: ld})
	for _, slug := range []string{"db-cmp", "db-temp"} {
		rec := get(t, svc.Handler(), "GET", "/graph/"+slug+".png?w=500&h=250", nil)
		require.Equal(t, http.StatusOK, rec.Code, slug)
		img, err := png.Decode(rec.Body)
		require.NoError(t, err, slug)
		assert.Equal(t, 500, img.Bounds().Dx(), slug)
	}
	// Unpublished in the store: 404 at once.
	_, err = st.UpdateGraph(ctx, "db-temp", store.GraphInput{Type: store.GraphTemperature, ServerIDs: []int64{alpha}, DefaultRange: "1h", Public: false})
	require.NoError(t, err)
	assert.Equal(t, http.StatusNotFound, get(t, svc.Handler(), "GET", "/graph/db-temp.png?w=500&h=250", nil).Code)
	rec := get(t, svc.ListHandler(), "GET", "/api/v1/graphs", nil)
	assert.Contains(t, rec.Body.String(), "db-cmp")
	assert.NotContains(t, rec.Body.String(), "db-temp")
}
