package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/adminsvc"
	"sixtopia.net/ticktrace/internal/auth"
	"sixtopia.net/ticktrace/internal/dashcfg"
	"sixtopia.net/ticktrace/internal/httpsec"
	"sixtopia.net/ticktrace/internal/ntp"
	"sixtopia.net/ticktrace/internal/secret"
	"sixtopia.net/ticktrace/internal/store"
)

// TestPostgresFlowAndTOTPReplay runs the flow against the real store
// (make test-db): bootstrap account, forced password change, TOTP
// enrolment, then the same code submitted by several sessions at once;
// exactly one may succeed (the atomic totp_last_step update). Skipped
// without TICKTRACE_TEST_DB_URL.
func TestPostgresFlowAndTOTPReplay(t *testing.T) {
	url := os.Getenv("TICKTRACE_TEST_DB_URL")
	if url == "" {
		t.Skip("TICKTRACE_TEST_DB_URL not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	require.NoError(t, err)
	st, err := store.Open(ctx, url)
	require.NoError(t, err)
	t.Cleanup(st.Close)
	_, err = conn.Exec(ctx, `TRUNCATE admin_user, admin_recovery_code, admin_session RESTART IDENTITY CASCADE`)
	require.NoError(t, err)
	require.NoError(t, conn.Close(ctx))

	clk := &fakeClock{t: time.Now().UTC().Truncate(time.Second)}
	box, err := secret.New(bytes.Repeat([]byte{9}, 32))
	require.NoError(t, err)
	csrf, err := httpsec.NewCSRF(testOrigin)
	require.NoError(t, err)
	h, err := New(Deps{Store: st, Prober: &fakeProber{}, Sessions: auth.NewSessions(st, clk.Now), Hasher: auth.NewHasher(testParams, 4),
		Box: box, CSRF: csrf, Now: clk.Now, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), PublicOrigin: testOrigin,
		AuthLimit:    auth.RateLimit{Burst: 100000, Every: time.Millisecond, MaxClients: 100},
		SessionLimit: auth.RateLimit{Burst: 100000, Every: time.Millisecond, MaxClients: 100}})
	require.NoError(t, err)
	e := &env{t: t, clock: clk, h: h}

	phc, err := auth.NewHasher(testParams, 1).Hash(ctx, "initial-pw-from-env")
	require.NoError(t, err)
	id, created, err := st.BootstrapAdminUser(ctx, "root", phc, clk.Now().UnixNano())
	require.NoError(t, err)
	require.True(t, created)

	c := e.client()
	c.start()
	r := c.login("root", "initial-pw-from-env")
	require.Equal(t, 200, r.code, r.raw)
	require.Equal(t, true, r.body["must_change_password"])
	require.Equal(t, http.StatusForbidden, c.do("POST", "/api/admin/sessions/logout-others", nil).code)
	r = c.do("POST", "/api/admin/change-password", map[string]string{"current_password": "initial-pw-from-env", "new_password": goodPW})
	require.Equal(t, 200, r.code, r.raw)
	require.Equal(t, 200, c.do("GET", "/api/admin/me", nil).code)

	r = c.do("POST", "/api/admin/totp/enrol/start", map[string]string{"password": goodPW})
	require.Equal(t, 200, r.code, r.raw)
	key, err := auth.DecodeTOTPSecret(r.str("secret"))
	require.NoError(t, err)
	r = c.do("POST", "/api/admin/totp/enrol/confirm", map[string]string{"password": goodPW, "code": totpCode(key, clk.Now())})
	require.Equal(t, 200, r.code, r.raw)
	u, _, err := st.AdminUserByID(ctx, id)
	require.NoError(t, err)
	require.NotNil(t, u.TOTPEnc)
	left, err := st.UnusedRecoveryCodes(ctx, id)
	require.NoError(t, err)
	require.Equal(t, auth.RecoveryCodeCount, left)

	clk.Advance(30 * time.Second)
	const n = 6
	clients := make([]*client, n)
	for i := range clients {
		clients[i] = e.client()
		clients[i].start()
		require.Equal(t, "totp", clients[i].login("root", goodPW).str("stage"))
	}
	code := totpCode(key, clk.Now())
	results := make(chan int, n)
	var wg sync.WaitGroup
	gate := make(chan struct{})
	for _, cl := range clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-gate
			results <- cl.do("POST", "/api/admin/login/totp", map[string]string{"code": code}).code
		}()
	}
	close(gate)
	wg.Wait()
	close(results)
	ok := 0
	for c := range results {
		if c == 200 {
			ok++
		}
	}
	require.Equal(t, 1, ok, "a TOTP code is accepted once across sessions")
}

// pgEnv builds the handler on the real store (make test-db) with one
// enabled admin "root" who has changed the initial password. Skipped
// without TICKTRACE_TEST_DB_URL.
// pgAdmin is the account of the tests below; no other test uses the name,
// so its audit entries can be told apart in the shared, append-only log.
var pgAdmin = fmt.Sprintf("pgadmin%d", time.Now().UnixNano()%1_000_000_000)

func pgEnv(t *testing.T) (*env, *store.Store, *client, int64) {
	t.Helper()
	url := os.Getenv("TICKTRACE_TEST_DB_URL")
	if url == "" {
		t.Skip("TICKTRACE_TEST_DB_URL not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, url)
	require.NoError(t, err)
	st, err := store.Open(ctx, url)
	require.NoError(t, err)
	t.Cleanup(st.Close)
	_, err = conn.Exec(ctx, `TRUNCATE admin_user, admin_recovery_code, admin_session, server, dashboard_link, dashboard_text, graph_definition RESTART IDENTITY CASCADE`)
	require.NoError(t, err)
	_, err = conn.Exec(ctx, `DELETE FROM setting WHERE key LIKE 'retention.%' OR key = 'comparison_mode' OR key LIKE 'dashboard.%' OR key = 'site_title'`)
	require.NoError(t, err)
	require.NoError(t, conn.Close(ctx))

	clk := &fakeClock{t: time.Now().UTC().Truncate(time.Second)}
	box, err := secret.New(bytes.Repeat([]byte{9}, 32))
	require.NoError(t, err)
	csrf, err := httpsec.NewCSRF(testOrigin)
	require.NoError(t, err)
	prober := &fakeProber{}
	h, err := New(Deps{Store: st, Prober: prober, Poller: &leakyPoller{box: box}, Sessions: auth.NewSessions(st, clk.Now),
		Hasher: auth.NewHasher(testParams, 4), Box: box, CSRF: csrf, Now: clk.Now,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)), PublicOrigin: testOrigin, NetworkMode: "host",
		AuthLimit:    auth.RateLimit{Burst: 100000, Every: time.Millisecond, MaxClients: 100},
		SessionLimit: auth.RateLimit{Burst: 100000, Every: time.Millisecond, MaxClients: 100}})
	require.NoError(t, err)
	e := &env{t: t, clock: clk, h: h, box: box, prober: prober}

	phc, err := auth.NewHasher(testParams, 1).Hash(ctx, goodPW)
	require.NoError(t, err)
	id, err := st.CreateAdminUser(ctx, pgAdmin, phc, false, clk.Now().UnixNano())
	require.NoError(t, err)
	return e, st, e.loggedIn(pgAdmin, goodPW), id
}

// TestPostgresAdminAPI runs the management endpoints against the real
// store: what the in-memory store only imitates (constraints, transactions,
// the audit hypertable and its keyset) is exercised here for real.
func TestPostgresAdminAPI(t *testing.T) {
	e, st, c, _ := pgEnv(t)
	ctx := context.Background()

	// Servers and SNMP, with the atomic credential clearing on a host change.
	r := c.do("POST", "/api/admin/servers", map[string]any{"host": "NTP.Example.", "label": "Lab", "reference": true,
		"limits": map[string]any{"offset_ns": 5000, "temp_c": 70}})
	require.Equal(t, http.StatusCreated, r.code, r.raw)
	id := idOf(t, r)
	require.Equal(t, "ntp.example", r.str("host"))
	r = c.do("POST", "/api/admin/servers", map[string]any{"host": "ntp.example", "label": "Dup"})
	require.Equal(t, http.StatusConflict, r.code, r.raw)
	r = c.do("POST", "/api/admin/servers", map[string]any{"host": "ref2.example", "label": "Ref2", "reference": true})
	require.Equal(t, http.StatusConflict, r.code, r.raw)
	r = c.do("PUT", srvPath(id, "/snmp"), map[string]any{"enabled": true, "version": "3", "v3_user": "mon",
		"v3_auth_proto": "SHA256", "v3_auth_pass": secAuthPass, "v3_priv_proto": "AES", "v3_priv_pass": secPrivPass})
	require.Equal(t, 200, r.code, r.raw)
	r = c.do("PATCH", srvPath(id, ""), json.RawMessage(`{"label":"Renamed","limits":{"temp_c":null}}`))
	require.Equal(t, 200, r.code, r.raw)
	require.Nil(t, r.body["notice"])
	sv, _, err := st.GetServer(ctx, id)
	require.NoError(t, err)
	require.Equal(t, "Renamed", sv.Label)
	require.True(t, sv.IsReference)
	require.Nil(t, sv.Limits.TempC)
	require.Equal(t, int64(5000), *sv.Limits.OffsetNs)
	tg, has, err := st.GetSNMPTarget(ctx, id)
	require.NoError(t, err)
	require.True(t, has)
	require.NotEmpty(t, tg.V3AuthPassEnc)

	r = c.do("PATCH", srvPath(id, ""), map[string]any{"host": "moved.example", "port": 1123})
	require.Equal(t, 200, r.code, r.raw)
	require.Equal(t, adminsvc.NoticeSNMPClearedBoth, r.str("notice"))
	tg, has, err = st.GetSNMPTarget(ctx, id)
	require.NoError(t, err)
	require.True(t, has)
	require.False(t, tg.Enabled)
	require.Empty(t, tg.V3AuthPassEnc)
	require.Empty(t, tg.V3PrivPassEnc)

	// Test now and RATE reset.
	require.NoError(t, st.UpdateKoD(ctx, id, ntp.KoDState{BackoffMult: 8}))
	r = c.do("POST", srvPath(id, "/test"), nil)
	require.Equal(t, 200, r.code, r.raw)
	require.Equal(t, adminsvc.WarnBackoff, r.str("warning"))
	r = c.do("POST", srvPath(id, "/rate-reset"), nil)
	require.Equal(t, 200, r.code, r.raw)
	sv, _, _ = st.GetServer(ctx, id)
	require.Equal(t, 1, sv.BackoffMult)
	r = c.do("GET", "/api/admin/health", nil)
	require.Equal(t, 200, r.code, r.raw)
	require.Empty(t, list(t, r.body["backed_off"]))

	// Settings and content.
	require.Equal(t, 200, c.do("PUT", "/api/admin/comparison", map[string]any{"mode": "ensemble"}).code)
	require.Equal(t, "ensemble", c.do("GET", "/api/admin/comparison", nil).str("mode"))
	r = c.do("PUT", "/api/admin/dashboard", map[string]any{"values": map[string]string{dashcfg.KeySiteTitle: "Lab clock"}})
	require.Equal(t, 200, r.code, r.raw)
	var links []int64
	for i := range 3 {
		r = c.do("POST", "/api/admin/links", map[string]any{"title": fmt.Sprintf("L%d", i), "url": "https://example.org/"})
		require.Equal(t, http.StatusCreated, r.code, r.raw)
		links = append(links, idOf(t, r))
	}
	r = c.do("POST", "/api/admin/links/order", map[string]any{"ids": []int64{links[2], links[0], links[1]}})
	require.Equal(t, 200, r.code, r.raw)
	require.Equal(t, "L2", obj(t, list(t, r.body["links"])[0])["title"])
	r = c.do("POST", "/api/admin/links/order", map[string]any{"ids": []int64{links[2], links[0]}})
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	r = c.do("POST", "/api/admin/texts", map[string]any{"markdown": "# Hi"})
	require.Equal(t, http.StatusCreated, r.code, r.raw)

	// Retention: the real row count, then confirm.
	r = c.do("POST", "/api/admin/retention", map[string]any{"series": "ntp_request", "retention": "3d", "preview": true})
	require.Equal(t, 200, r.code, r.raw)
	require.NotNil(t, r.body["rows_up_to"])
	r = c.do("POST", "/api/admin/retention", map[string]any{"series": "ntp_request", "retention": "3d"})
	require.Equal(t, http.StatusConflict, r.code, r.raw)
	r = c.do("POST", "/api/admin/retention", map[string]any{"series": "ntp_request", "retention": "3d", "confirm": true})
	require.Equal(t, 200, r.code, r.raw)
	rs, err := st.RetentionSettings(ctx)
	require.NoError(t, err)
	require.Equal(t, 72*time.Hour, rs[store.SeriesNTPRequest].Effective)
	require.Equal(t, 200, c.do("POST", "/api/admin/retention", map[string]any{"series": "ntp_request", "retention": "7d"}).code)

	// Users: password set by an admin ends the sessions in the same transaction.
	r = c.do("POST", "/api/admin/users", map[string]any{"username": "bob", "password": newUserPW, "current_password": goodPW})
	require.Equal(t, http.StatusCreated, r.code, r.raw)
	bob := idOf(t, r)
	bc := e.loggedIn("bob", newUserPW)
	r = c.do("POST", fmt.Sprintf("/api/admin/users/%d/password", bob), map[string]any{"password": otherPW, "current_password": goodPW})
	require.Equal(t, 200, r.code, r.raw)
	require.Equal(t, http.StatusUnauthorized, bc.do("GET", "/api/admin/me", nil).code)
	require.Equal(t, http.StatusNotFound, c.do("POST", "/api/admin/users/98765/password", map[string]any{"password": otherPW, "current_password": goodPW}).code)
	r = c.do("DELETE", fmt.Sprintf("/api/admin/users/%d", bob), nil)
	require.Equal(t, 200, r.code, r.raw)

	// The audit log: every mutation above has its request and outcome row,
	// the diffs hold no secret, and the pages cover each entry once.
	// (The table is append-only and shared with other tests, hence the
	// account name of its own.)
	seen, requests, outcomes := map[float64]bool{}, 0, 0
	for cursor, pages := "", 0; ; pages++ {
		require.Less(t, pages, 200)
		r = c.do("GET", "/api/admin/audit?limit=7&actor="+pgAdmin+"&cursor="+cursor, nil)
		require.Equal(t, 200, r.code, r.raw)
		require.NotContains(t, r.raw, secAuthPass)
		require.NotContains(t, r.raw, secPrivPass)
		require.NotContains(t, r.raw, newUserPW)
		for _, x := range list(t, r.body["entries"]) {
			en := obj(t, x)
			id := en["id"].(float64)
			require.False(t, seen[id], "entry %v twice", id)
			seen[id] = true
			if en["result"] == resRequested {
				requests++
				require.Len(t, en["request_id"], 16)
			} else if en["request_id"] != "" {
				outcomes++
			}
		}
		if cursor = r.str("next_cursor"); cursor == "" {
			break
		}
	}
	require.Greater(t, requests, 20)
	require.Equal(t, requests, outcomes, "one outcome row per request row")
	r = c.do("GET", "/api/admin/audit?action=server.update&result=success&actor="+pgAdmin, nil)
	require.Equal(t, 200, r.code, r.raw)
	require.Len(t, list(t, r.body["entries"]), 2)
	moved := obj(t, obj(t, list(t, r.body["entries"])[0])["diff"])
	require.Equal(t, auth.RedactedValue, obj(t, moved["snmp"])["v3_auth_pass"])
}

// Two admins disable each other at the same moment on the real store: the
// row locks of the last-admin check let exactly one through.
func TestPostgresConcurrentMutualDisable(t *testing.T) {
	e, st, ca, root := pgEnv(t)
	ctx := context.Background()
	phc, err := auth.NewHasher(testParams, 1).Hash(ctx, goodPW)
	require.NoError(t, err)
	for round := range 5 {
		name := fmt.Sprintf("peer%d", round)
		peer, err := st.CreateAdminUser(ctx, name, phc, false, e.clock.Now().UnixNano())
		require.NoError(t, err)
		cb := e.loggedIn(name, goodPW)
		cb.ip = "198.51.100.11"
		gate := make(chan struct{})
		codes := make([]int, 2)
		var wg sync.WaitGroup
		for i, job := range []struct {
			c  *client
			id int64
		}{{ca, peer}, {cb, root}} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-gate
				codes[i] = job.c.do("POST", fmt.Sprintf("/api/admin/users/%d/disable", job.id), nil).code
			}()
		}
		close(gate)
		wg.Wait()
		sum, err := st.ListAdminUserSummaries(ctx)
		require.NoError(t, err)
		enabled := 0
		for _, u := range sum {
			if !u.Disabled {
				enabled++
			}
		}
		require.Equal(t, 1, enabled, "round %d: codes %v", round, codes)
		ok := 0
		for _, code := range codes {
			if code == 200 {
				ok++
			}
		}
		require.Equal(t, 1, ok, "round %d: codes %v", round, codes)
		// Back to one enabled first admin for the next round.
		require.NoError(t, st.SetAdminUserDisabled(ctx, root, false))
		require.NoError(t, st.DeleteAdminUser(ctx, peer))
		ca = e.loggedIn(pgAdmin, goodPW)
	}
}

// TestPostgresGraphAdminAPI runs the graph definition endpoints against the
// real store: its validation sentinels (which need the server and SNMP
// tables), the unique slug and the audit rows.
func TestPostgresGraphAdminAPI(t *testing.T) {
	_, st, c, _ := pgEnv(t)
	ctx := context.Background()
	mk := func(host string, ref bool) int64 {
		r := c.do("POST", "/api/admin/servers", map[string]any{"host": host, "label": host, "reference": ref})
		require.Equal(t, http.StatusCreated, r.code, r.raw)
		return idOf(t, r)
	}
	ref, a := mk("ref.example", true), mk("a.example", false)
	r := c.do("PUT", srvPath(a, "/snmp"), map[string]any{"enabled": true, "version": "2c", "community": secCommunity})
	require.Equal(t, 200, r.code, r.raw)

	r = c.do("POST", "/api/admin/graphs", map[string]any{"slug": "pg-offset", "type": "offset", "server_ids": []int64{ref, a}, "title": "Offsets", "public": true})
	require.Equal(t, http.StatusCreated, r.code, r.raw)
	g, err := st.GetGraph(ctx, "pg-offset")
	require.NoError(t, err)
	require.Equal(t, []int64{ref, a}, g.ServerIDs)
	require.True(t, g.Public)
	require.Equal(t, time.Unix(0, g.CreatedNs).UTC().Format(time.RFC3339Nano), r.str("created_at"))

	// Every sentinel of the store, as the API words it.
	for name, tc := range map[string]struct {
		body  map[string]any
		code  int
		field string
	}{
		"taken slug":            {map[string]any{"slug": "pg-offset", "type": "offset", "server_ids": []int64{a}}, 409, ""},
		"invalid slug":          {map[string]any{"slug": "pg_offset", "type": "offset", "server_ids": []int64{a}}, 400, "slug"},
		"invalid type":          {map[string]any{"slug": "x", "type": "pie", "server_ids": []int64{a}}, 400, "type"},
		"invalid range":         {map[string]any{"slug": "x", "type": "offset", "server_ids": []int64{a}, "default_range": "90d"}, 400, "default_range"},
		"unknown server":        {map[string]any{"slug": "x", "type": "offset", "server_ids": []int64{a, 987654}}, 400, "server_ids"},
		"too many servers":      {map[string]any{"slug": "x", "type": "stability", "server_ids": []int64{ref, a}}, 400, "server_ids"},
		"no SNMP target":        {map[string]any{"slug": "x", "type": "satellites", "server_ids": []int64{ref}}, 400, "server_ids"},
		"comparison of the ref": {map[string]any{"slug": "x", "type": "comparison", "server_ids": []int64{ref}}, 400, "server_ids"},
	} {
		r = c.do("POST", "/api/admin/graphs", tc.body)
		require.Equal(t, tc.code, r.code, "%s: %s", name, r.raw)
		if tc.field != "" {
			require.NotEmpty(t, obj(t, r.body["fields"])[tc.field], "%s: %s", name, r.raw)
		} else {
			require.Equal(t, "conflict", r.str("code"), name)
		}
	}
	r = c.do("POST", "/api/admin/graphs", map[string]any{"slug": "pg-temp", "type": "temperature", "server_ids": []int64{a}})
	require.Equal(t, http.StatusCreated, r.code, r.raw)

	r = c.do("PATCH", "/api/admin/graphs/pg-offset", map[string]any{"public": false, "default_range": "30d"})
	require.Equal(t, 200, r.code, r.raw)
	g2, err := st.GetGraph(ctx, "pg-offset")
	require.NoError(t, err)
	require.False(t, g2.Public)
	require.Equal(t, "30d", g2.DefaultRange)
	require.Equal(t, "Offsets", g2.Title)
	require.Equal(t, g.ID, g2.ID)
	require.Equal(t, g.CreatedNs, g2.CreatedNs)
	r = c.do("PATCH", "/api/admin/graphs/pg-offset", map[string]any{"type": "temperature"})
	require.Equal(t, http.StatusBadRequest, r.code, "the reference has no SNMP target: %s", r.raw)

	// A stale version loses against the stored row, for a change and for a
	// rename, and leaves it as it is; the current one works.
	cur := c.do("GET", "/api/admin/graphs/pg-offset", nil).str("version")
	require.Len(t, cur, 16)
	r = c.do("PATCH", "/api/admin/graphs/pg-offset", map[string]any{"title": "Lost", "version": "0000000000000000"})
	require.Equal(t, http.StatusConflict, r.code, r.raw)
	require.Equal(t, "version_mismatch", r.str("code"))
	r = c.do("POST", "/api/admin/graphs/pg-offset/rename", map[string]any{"slug": "pg-lost", "version": "0000000000000000"})
	require.Equal(t, http.StatusConflict, r.code, r.raw)
	require.Equal(t, "version_mismatch", r.str("code"))
	g3, err := st.GetGraph(ctx, "pg-offset")
	require.NoError(t, err)
	require.Equal(t, g2, g3)
	r = c.do("PATCH", "/api/admin/graphs/pg-offset", map[string]any{"title": "Offsets", "version": cur})
	require.Equal(t, 200, r.code, "a change that changes nothing, at the current version: %s", r.raw)
	require.Equal(t, cur, r.str("version"))

	r = c.do("POST", "/api/admin/graphs/pg-offset/rename", map[string]any{"slug": "pg-temp"})
	require.Equal(t, http.StatusConflict, r.code, r.raw)
	require.Equal(t, "conflict", r.str("code"))
	r = c.do("POST", "/api/admin/graphs/pg-offset/rename", map[string]any{"slug": "pg-renamed"})
	require.Equal(t, 200, r.code, r.raw)
	require.Contains(t, r.str("warning"), "/graph/pg-offset.png")
	_, err = st.GetGraph(ctx, "pg-offset")
	require.ErrorIs(t, err, store.ErrGraphNotFound)
	r = c.do("GET", "/api/admin/graphs", nil)
	require.Equal(t, 200, r.code, r.raw)
	require.Len(t, list(t, r.body["graphs"]), 2)

	r = c.do("DELETE", "/api/admin/graphs/pg-renamed", nil)
	require.Equal(t, 200, r.code, r.raw)
	require.Equal(t, http.StatusNotFound, c.do("DELETE", "/api/admin/graphs/pg-renamed", nil).code)
	require.Equal(t, http.StatusNotFound, c.do("GET", "/api/admin/graphs/pg-renamed", nil).code)

	// The audit rows as stored: the rename's diff, and a failure's reason.
	r = c.do("GET", "/api/admin/audit?action=graph.rename&result=success&actor="+pgAdmin, nil)
	require.Equal(t, 200, r.code, r.raw)
	en := obj(t, list(t, r.body["entries"])[0])
	require.Equal(t, "graph:pg-offset", en["object"])
	require.Equal(t, map[string]any{"from": "pg-offset", "to": "pg-renamed"}, obj(t, en["diff"])["slug"])
	// Every mutation left a "requested" row and an outcome row.
	r = c.do("GET", "/api/admin/audit?action=graph.*&limit=200&actor="+pgAdmin, nil)
	require.Equal(t, 200, r.code, r.raw)
	requests, outcomes := 0, 0
	for _, x := range list(t, r.body["entries"]) {
		if obj(t, x)["result"] == resRequested {
			requests++
		} else {
			outcomes++
		}
	}
	require.Equal(t, 19, outcomes)
	require.Equal(t, requests, outcomes, "one outcome row per request row")
}
