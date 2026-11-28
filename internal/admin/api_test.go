package admin

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/adminsvc"
	"sixtopia.net/ticktrace/internal/auth"
	"sixtopia.net/ticktrace/internal/dashcfg"
	"sixtopia.net/ticktrace/internal/deviceapi"
	"sixtopia.net/ticktrace/internal/hostclock"
	"sixtopia.net/ticktrace/internal/httpsec"
	"sixtopia.net/ticktrace/internal/ntp"
	"sixtopia.net/ticktrace/internal/secret"
	"sixtopia.net/ticktrace/internal/secretscan"
	"sixtopia.net/ticktrace/internal/snmppoll"
	"sixtopia.net/ticktrace/internal/store"
)

// Secrets configured through the API in these tests; none may come back.
const (
	secCommunity = "comm-Secret-7f3a"
	secAuthPass  = "auth-Passphrase-91c2"
	secPrivPass  = "priv-Passphrase-44d8"
	secAPIPass   = "api-Password-5be1"
	newUserPW    = "saffron-harbour-lantern-quill"
)

// fakeProber is the NTP side of "test now".
type fakeProber struct {
	mu    sync.Mutex
	calls int
	host  string
	port  uint16
	block chan struct{} // when set, Probe waits for it (or ctx)
}

func (p *fakeProber) Probe(ctx context.Context, host string, port uint16) (ntp.CycleResult, error) {
	p.mu.Lock()
	p.calls++
	p.host, p.port = host, port
	block := p.block
	p.mu.Unlock()
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return ntp.CycleResult{Best: -1}, ctx.Err()
		}
	}
	return ntp.CycleResult{Addr: netip.MustParseAddrPort("192.0.2.7:123"), Best: -1, Kiss: "RATE"}, nil
}

func (p *fakeProber) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

// leakyPoller echoes the target's own credentials (opened with the box, as
// the real poller does) wherever an SNMP library might: error text, metric
// text, state labels and the snapshot.
type leakyPoller struct {
	box *secret.Box
}

func (p *leakyPoller) Poll(_ context.Context, srv store.Server, t store.SNMPTarget) (store.SNMPPollRecord, error) {
	open := func(b []byte, field string) string {
		if len(b) == 0 {
			return ""
		}
		pt, err := p.box.Open(b, secret.AAD(t.ServerID, field))
		if err != nil {
			panic(err)
		}
		return string(pt)
	}
	leak := "x " + strings.Join([]string{open(t.CommunityEnc, snmppoll.FieldCommunity),
		open(t.V3AuthPassEnc, snmppoll.FieldV3AuthPass), open(t.V3PrivPassEnc, snmppoll.FieldV3PrivPass)}, " ")
	quoted, _ := json.Marshal(leak)
	txt := "sysDescr " + leak
	return store.SNMPPollRecord{
		ServerID: srv.ID, AtNs: 1_700_000_000_000_000_000, DurationNs: 5e6, Profile: "ltng", OK: false, Err: "timeout " + leak,
		Metrics:  []store.SNMPMetricRow{{Key: "sysDescr", Text: &txt}},
		States:   []store.SNMPStateRow{{Key: "state", Value: 1, Label: leak}},
		Snapshot: []byte(`{"model":"M400","octets":18446744073709551615,"note":` + string(quoted) + `}`),
	}, nil
}

// leakyAPIPoller echoes the device API password (opened with the box, as
// the real poller does) in the error, the partial notes, the certificate
// error and the snapshot.
type leakyAPIPoller struct{ box *secret.Box }

func (p leakyAPIPoller) Poll(_ context.Context, t store.DeviceAPITarget) (deviceapi.Result, error) {
	pt, err := p.box.Open(t.PasswordEnc, secret.AADFor(deviceapi.SecretTable, t.ServerID, deviceapi.FieldPassword))
	if err != nil {
		panic(err)
	}
	leak := "x " + string(pt)
	return deviceapi.Result{AtNs: 1_700_000_000_000_000_000, Partial: []string{"sat " + leak},
		TLS:      deviceapi.TLSInfo{FingerprintSHA256: strings.Repeat("ab", 32), ChainError: "x509 " + leak},
		Snapshot: deviceapi.Snapshot{Module: "clk1", Receiver: &deviceapi.Receiver{OperationMode: leak}}}, errors.New("HTTP 500 " + leak)
}

// jsonText encodes v as a client would read it (no HTML escaping).
func jsonText(t *testing.T, v any) string {
	t.Helper()
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	require.NoError(t, enc.Encode(v))
	return b.String()
}

// admin returns a logged-in client of a fresh account "alice".
func (e *env) admin() (*client, int64) {
	e.t.Helper()
	id := e.addUser("alice", goodPW, false)
	return e.loggedIn("alice", goodPW), id
}

// obj returns a nested object of a response body.
func obj(t *testing.T, v any) map[string]any {
	t.Helper()
	m, ok := v.(map[string]any)
	require.True(t, ok, "want an object, got %T (%v)", v, v)
	return m
}

func list(t *testing.T, v any) []any {
	t.Helper()
	l, ok := v.([]any)
	require.True(t, ok, "want an array, got %T (%v)", v, v)
	return l
}

func idOf(t *testing.T, r resp) int64 {
	t.Helper()
	f, ok := r.body["id"].(float64)
	require.True(t, ok, "no id in %s", r.raw)
	return int64(f)
}

func (e *env) createServer(c *client, host, label string) int64 {
	e.t.Helper()
	r := c.do("POST", "/api/admin/servers", map[string]any{"host": host, "label": label})
	require.Equal(e.t, http.StatusCreated, r.code, r.raw)
	return idOf(e.t, r)
}

func srvPath(id int64, rest string) string {
	return "/api/admin/servers/" + strconv.FormatInt(id, 10) + rest
}

// outcome returns the last audit row of action and checks what every
// mutation's row must carry: actor, client address, user agent, object.
func (e *env) outcome(action, actor string) store.AuditRow {
	e.t.Helper()
	row := e.lastAudit(action)
	assert.Equal(e.t, actor, row.ActorName, action)
	assert.NotZero(e.t, row.ActorID, action)
	assert.Equal(e.t, ip("198.51.100.10"), row.IP, action)
	assert.Equal(e.t, "tt-test-agent", row.UA, action)
	assert.NotEmpty(e.t, row.Object, action)
	return row
}

func withUA(r *http.Request) { r.Header.Set("User-Agent", "tt-test-agent") }

// endpoint is one admin API route with a body that is valid for it.
type endpoint struct {
	method, path string
	body         any
}

// adminEndpoints lists every route of the admin API beyond the
// authentication ones. A new route must be added here: the tests
// below prove for each one that it needs a full session and, if it
// changes anything, a CSRF token.
func adminEndpoints(server, link, text, user int64) []endpoint {
	sp := func(rest string) string { return srvPath(server, rest) }
	n := func(base string, id int64, rest string) string { return base + strconv.FormatInt(id, 10) + rest }
	return []endpoint{
		{"GET", "/api/admin/servers", nil},
		{"POST", "/api/admin/servers", map[string]any{"host": "new.example", "label": "New"}},
		{"GET", sp(""), nil},
		{"PATCH", sp(""), map[string]any{"label": "Patched"}},
		{"DELETE", sp(""), nil},
		{"GET", sp("/snmp"), nil},
		{"PUT", sp("/snmp"), map[string]any{"enabled": true, "version": "2c", "community": secCommunity}},
		{"DELETE", sp("/snmp"), nil},
		{"GET", sp("/api"), nil},
		{"PUT", sp("/api"), map[string]any{"enabled": true, "username": "mon", "password": secAPIPass}},
		{"POST", sp("/api/test"), nil},
		{"DELETE", sp("/api"), nil},
		{"POST", sp("/test"), nil},
		{"POST", sp("/rate-reset"), nil},
		{"GET", "/api/admin/comparison", nil},
		{"PUT", "/api/admin/comparison", map[string]any{"mode": "ensemble"}},
		{"GET", "/api/admin/dashboard", nil},
		{"PUT", "/api/admin/dashboard", map[string]any{"values": map[string]string{dashcfg.KeySiteTitle: "Lab"}}},
		{"GET", "/api/admin/links", nil},
		{"POST", "/api/admin/links", map[string]any{"title": "T", "url": "https://example.org/"}},
		{"PUT", n("/api/admin/links/", link, ""), map[string]any{"title": "T2", "url": "https://example.org/2"}},
		{"DELETE", n("/api/admin/links/", link, ""), nil},
		{"POST", "/api/admin/links/order", map[string]any{"ids": []int64{link}}},
		{"GET", "/api/admin/texts", nil},
		{"POST", "/api/admin/texts", map[string]any{"markdown": "hello"}},
		{"PUT", n("/api/admin/texts/", text, ""), map[string]any{"markdown": "bye"}},
		{"DELETE", n("/api/admin/texts/", text, ""), nil},
		{"POST", "/api/admin/texts/order", map[string]any{"ids": []int64{text}}},
		{"POST", "/api/admin/texts/preview", map[string]any{"markdown": "*x*"}},
		{"GET", "/api/admin/retention", nil},
		{"POST", "/api/admin/retention", map[string]any{"series": "ntp_request", "retention": "30d", "preview": true}},
		{"GET", "/api/admin/users", nil},
		{"POST", "/api/admin/users", map[string]any{"username": "carol", "password": newUserPW, "current_password": goodPW}},
		{"POST", n("/api/admin/users/", user, "/disable"), nil},
		{"POST", n("/api/admin/users/", user, "/enable"), nil},
		{"POST", n("/api/admin/users/", user, "/unlock"), nil},
		{"POST", n("/api/admin/users/", user, "/password"), map[string]any{"password": newUserPW, "current_password": goodPW}},
		{"DELETE", n("/api/admin/users/", user, ""), nil},
		{"GET", "/api/admin/graphs", nil},
		{"POST", "/api/admin/graphs", map[string]any{"slug": "new-graph", "type": "offset", "server_ids": []int64{server}}},
		{"GET", "/api/admin/graphs/" + fixtureGraph, nil},
		{"PATCH", "/api/admin/graphs/" + fixtureGraph, map[string]any{"title": "Patched"}},
		{"POST", "/api/admin/graphs/" + fixtureGraph + "/rename", map[string]any{"slug": fixtureGraph}},
		{"GET", "/api/admin/graphs/" + fixtureGraph + "/preview.png", nil},
		{"DELETE", "/api/admin/graphs/" + fixtureGraph, nil},
		{"GET", "/api/admin/audit", nil},
		{"GET", "/api/admin/health", nil},
		{"POST", "/api/admin/recovery-codes/regenerate", map[string]any{"password": goodPW, "code": "000000"}},
	}
}

// authRoutes are the authentication routes (and the recovery-code
// regeneration, which is in adminEndpoints too).
var authRoutes = []string{
	"GET /api/admin/csrf", "POST /api/admin/login", "POST /api/admin/login/totp", "POST /api/admin/login/recovery",
	"POST /api/admin/logout", "POST /api/admin/change-password", "GET /api/admin/me",
	"POST /api/admin/totp/enrol/start", "POST /api/admin/totp/enrol/confirm", "POST /api/admin/totp/disable",
	"POST /api/admin/sessions/logout-others",
}

var numericSegment = regexp.MustCompile(`/\d+`)

// pattern is the route pattern a request of ep matches: numeric ids are
// {id}, the fixture graph's slug is {slug}.
func (ep endpoint) pattern() string {
	p := numericSegment.ReplaceAllString(ep.path, "/{id}")
	return ep.method + " " + strings.Replace(p, "/graphs/"+fixtureGraph, "/graphs/{slug}", 1)
}

// The table the security tests iterate over is exactly what the handler
// registers: a route added without a line in adminEndpoints fails here, so
// none can escape the session, CSRF, audit and secret checks.
func TestRouteTableIsComplete(t *testing.T) {
	e := newEnv(t)
	want := append([]string{"/api/admin/"}, authRoutes...)
	for _, ep := range adminEndpoints(1, 2, 3, 4) {
		want = append(want, ep.pattern())
	}
	got := slices.Clone(e.h.patterns)
	slices.Sort(want)
	slices.Sort(got)
	require.Equal(t, want, got)
	require.Len(t, slices.Compact(slices.Clone(got)), len(got), "no pattern twice")
}

// fixture creates one object of each kind as admin c.
func (e *env) fixture(c *client) (server, link, text, user int64) {
	e.t.Helper()
	server = e.createServer(c, "ntp.example", "A")
	r := c.do("POST", "/api/admin/links", map[string]any{"title": "Docs", "url": "https://example.org/docs"})
	require.Equal(e.t, http.StatusCreated, r.code, r.raw)
	link = idOf(e.t, r)
	r = c.do("POST", "/api/admin/texts", map[string]any{"markdown": "# Hi"})
	require.Equal(e.t, http.StatusCreated, r.code, r.raw)
	text = idOf(e.t, r)
	user = e.addUser("bob", goodPW, false)
	e.createGraph(c, fixtureGraph, server)
	return
}

// stateOf is everything a request could change, to prove it did not.
func (e *env) stateOf() string {
	st := e.st
	st.mu.Lock()
	defer st.mu.Unlock()
	users := map[int64]store.AdminUser{}
	for id, u := range st.users {
		users[id] = *u
	}
	return fmt.Sprintf("%v|%v|%v|%v|%v|%v|%v|%d|%v|%v", st.dom.servers, st.dom.targets, st.dom.links, st.dom.texts, st.dom.ret,
		st.settings, users, len(st.sessions), st.codes, st.dom.graphs)
}

func TestAdminEndpointsRequireFullSession(t *testing.T) {
	e := newEnv(t)
	adm, _ := e.admin()
	server, link, text, user := e.fixture(adm)
	e.addUser("fresh", goodPW, true) // must change the password first

	anon := e.client() // no session at all
	pre := e.client()  // the login form's anonymous pre-session, with its CSRF token
	pre.start()
	must := e.loggedIn("fresh", goodPW)
	// A pre-session bound to a user who still owes the second factor.
	enrolTOTP(t, e, adm, goodPW)
	e.clock.Advance(time.Minute)
	half := e.client()
	half.start()
	require.Equal(t, "totp", half.login("alice", goodPW).str("stage"))

	before := e.stateOf()
	probes := e.prober.count()
	audits := len(e.st.auditRows())
	for _, ep := range adminEndpoints(server, link, text, user) {
		name := ep.method + " " + ep.path
		r := anon.do(ep.method, ep.path, ep.body)
		if ep.method == "GET" {
			assert.Equal(t, http.StatusUnauthorized, r.code, "%s without a session: %s", name, r.raw)
		} else {
			// No session means no CSRF token either: the CSRF layer refuses first.
			assert.Equal(t, http.StatusForbidden, r.code, "%s without a session: %s", name, r.raw)
		}
		for who, c := range map[string]*client{"anonymous pre-session": pre, "pre-session awaiting TOTP": half} {
			r = c.do(ep.method, ep.path, ep.body)
			assert.Equal(t, http.StatusForbidden, r.code, "%s with an %s: %s", name, who, r.raw)
			assert.Equal(t, "pre_auth", r.str("code"), "%s with an %s", name, who)
		}
		r = must.do(ep.method, ep.path, ep.body)
		assert.Equal(t, http.StatusForbidden, r.code, "%s before the forced password change: %s", name, r.raw)
		assert.Equal(t, true, r.body["must_change_password"], name)
		assert.Equal(t, "no-store", r.hdr.Get("Cache-Control"), name)
	}
	assert.Equal(t, before, e.stateOf(), "nothing may change without a full session")
	assert.Equal(t, probes, e.prober.count(), "no probe without a full session")
	for _, row := range e.st.auditRows()[audits:] {
		assert.NotEqual(t, resRequested, row.Result, "no handler ran: %v", row)
	}
}

func TestAdminMutationsNeedCSRF(t *testing.T) {
	e := newEnv(t)
	adm, _ := e.admin()
	server, link, text, user := e.fixture(adm)
	before := e.stateOf()
	probes := e.prober.count()
	requests := 0
	for _, row := range e.st.auditRows() {
		if row.Result == resRequested {
			requests++
		}
	}
	rejects := 0
	for _, ep := range adminEndpoints(server, link, text, user) {
		if ep.method == "GET" {
			continue
		}
		name := ep.method + " " + ep.path
		for what, mod := range map[string]func(*http.Request){
			"no token":    func(r *http.Request) { r.Header.Del(httpsec.CSRFHeader) },
			"wrong token": func(r *http.Request) { r.Header.Set(httpsec.CSRFHeader, strings.Repeat("A", len(adm.csrf))) },
			"cross-site": func(r *http.Request) {
				r.Header.Set("Sec-Fetch-Site", "cross-site")
				r.Header.Set("Origin", "https://evil.example")
			},
			"cross-origin without fetch metadata": func(r *http.Request) {
				r.Header.Del("Sec-Fetch-Site")
				r.Header.Set("Origin", "https://evil.example")
			},
		} {
			r := adm.do(ep.method, ep.path, ep.body, mod)
			assert.Equal(t, http.StatusForbidden, r.code, "%s, %s: %s", name, what, r.raw)
			rejects++
		}
	}
	require.NotZero(t, rejects)
	assert.Equal(t, before, e.stateOf(), "a forged request changes nothing")
	assert.Equal(t, probes, e.prober.count())
	got, csrfRows := 0, 0
	for _, row := range e.st.auditRows() {
		switch {
		case row.Result == resRequested:
			got++
		case row.Action == actCSRFReject:
			csrfRows++
		}
	}
	assert.Equal(t, requests, got, "a rejected request never reaches a handler")
	assert.NotZero(t, csrfRows, "rejections are audited (bounded per client)")

	// The same requests with the session's token work (spot check).
	r := adm.do("PUT", "/api/admin/comparison", map[string]any{"mode": "ensemble"})
	require.Equal(t, 200, r.code, r.raw)
}

// A GET never changes state, whatever it is given.
func TestAdminGETChangesNothing(t *testing.T) {
	e := newEnv(t)
	adm, _ := e.admin()
	server, link, text, user := e.fixture(adm)
	before := e.stateOf()
	audits := len(e.st.auditRows())
	for _, ep := range adminEndpoints(server, link, text, user) {
		// Every route's path, as a GET with the mutation's body.
		r := adm.do("GET", ep.path, ep.body)
		assert.Contains(t, []int{200, 404, 405}, r.code, "GET %s: %s", ep.path, r.raw)
	}
	assert.Equal(t, before, e.stateOf())
	assert.Len(t, e.st.auditRows(), audits, "reads are not audited and write nothing")
}

func TestServersCRUD(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()

	r := c.do("GET", "/api/admin/servers", nil)
	require.Equal(t, 200, r.code, r.raw)
	require.Equal(t, `{"servers":[]}`, strings.TrimSpace(r.raw))

	r = c.do("POST", "/api/admin/servers", map[string]any{"host": " NTP.Example. ", "label": "Lab", "public": true,
		"limits": map[string]any{"offset_ns": 5000}}, withUA)
	require.Equal(t, http.StatusCreated, r.code, r.raw)
	id := idOf(t, r)
	assert.Equal(t, "ntp.example", r.str("host"))
	assert.Equal(t, float64(123), r.body["port"])
	assert.Equal(t, true, r.body["enabled"], "a new server is monitored unless stated otherwise")
	assert.Equal(t, true, r.body["public"])
	assert.Equal(t, float64(64), r.body["interval_s"])
	assert.Equal(t, float64(5000), obj(t, r.body["limits"])["offset_ns"])

	row := e.outcome(actServerCreate, "alice")
	assert.Equal(t, "server:"+strconv.FormatInt(id, 10), row.Object)
	assert.Equal(t, resSuccess, row.Result)
	assert.Equal(t, map[string]any{"from": nil, "to": "ntp.example"}, row.Diff["host"])
	// The two rows of the mutation share the request id the response carries.
	rows := e.st.auditRows()
	req := rows[len(rows)-2]
	assert.Equal(t, actServerCreate, req.Action)
	assert.Equal(t, "POST /api/admin/servers", req.Object)
	assert.Equal(t, resRequested, req.Result, "not an outcome yet")
	assert.Empty(t, req.Diff)
	assert.Equal(t, "alice", req.ActorName)
	assert.Len(t, req.RequestID, 16)
	assert.Equal(t, req.RequestID, row.RequestID)
	assert.Equal(t, req.RequestID, r.hdr.Get("X-Request-ID"))

	r = c.do("GET", srvPath(id, ""), nil)
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, "Lab", r.str("label"))
	assert.Nil(t, r.body["snmp"])

	r = c.do("GET", "/api/admin/servers", nil)
	require.Len(t, list(t, r.body["servers"]), 1)

	// Validation: 400 with the field, nothing internal.
	r = c.do("POST", "/api/admin/servers", map[string]any{"host": "http://x", "label": "Bad"})
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	assert.Equal(t, "validation", r.str("code"))
	assert.Contains(t, obj(t, r.body["fields"]), "host")
	fail := e.lastAudit(actServerCreate)
	assert.Equal(t, resFailure, fail.Result)
	assert.Contains(t, fail.Reason, "host")
	r = c.do("POST", "/api/admin/servers", map[string]any{"host": "b.example", "label": "B", "interval_s": 65})
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	assert.Contains(t, obj(t, r.body["fields"]), "interval_s")

	// Conflicts: 409.
	r = c.do("POST", "/api/admin/servers", map[string]any{"host": "ntp.EXAMPLE", "label": "Dup"})
	require.Equal(t, http.StatusConflict, r.code, r.raw)
	assert.Equal(t, "conflict", r.str("code"))
	r = c.do("POST", "/api/admin/servers", map[string]any{"host": "ref.example", "label": "Ref", "reference": true})
	require.Equal(t, http.StatusCreated, r.code, r.raw)
	r = c.do("POST", "/api/admin/servers", map[string]any{"host": "ref2.example", "label": "Ref2", "reference": true})
	require.Equal(t, http.StatusConflict, r.code, r.raw)
	assert.Contains(t, r.str("error"), "reference")
	r = c.do("PATCH", srvPath(id, ""), map[string]any{"reference": true})
	require.Equal(t, http.StatusConflict, r.code, r.raw)

	// Not found: 404.
	for _, p := range []string{srvPath(9999, ""), "/api/admin/servers/abc", "/api/admin/servers/0", "/api/admin/servers/-3",
		"/api/admin/servers/99999999999999999999"} {
		assert.Equal(t, http.StatusNotFound, c.do("GET", p, nil).code, p)
	}
	assert.Equal(t, http.StatusNotFound, c.do("PATCH", srvPath(9999, ""), map[string]any{"label": "x"}).code)
	assert.Equal(t, http.StatusNotFound, c.do("DELETE", srvPath(9999, ""), nil).code)

	// Strict JSON: unknown fields, trailing data, wrong types, wrong media type.
	r = c.do("POST", "/api/admin/servers", map[string]any{"host": "c.example", "label": "C", "backoff_mult": 1})
	assert.Equal(t, http.StatusBadRequest, r.code, "unknown field: %s", r.raw)
	r = c.do("PATCH", srvPath(id, ""), map[string]any{"id": 7})
	assert.Equal(t, http.StatusBadRequest, r.code, "the id is not patchable: %s", r.raw)
	r = c.do("PATCH", srvPath(id, ""), map[string]any{"port": "123"})
	assert.Equal(t, http.StatusBadRequest, r.code, r.raw)
	r = c.do("PATCH", srvPath(id, ""), map[string]any{"label": "x"}, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	assert.Equal(t, http.StatusUnsupportedMediaType, r.code, r.raw)
	// Body size limit.
	r = c.do("PATCH", srvPath(id, ""), map[string]any{"description": strings.Repeat("x", maxBody)})
	assert.Equal(t, http.StatusBadRequest, r.code, r.raw)
	got, _ := e.st.server(id)
	assert.Equal(t, "Lab", got.Label, "none of the refused requests changed the server")

	r = c.do("DELETE", srvPath(id, ""), nil, withUA)
	require.Equal(t, 200, r.code, r.raw)
	_, ok := e.st.server(id)
	assert.False(t, ok)
	row = e.outcome(actServerDelete, "alice")
	assert.Equal(t, map[string]any{"from": "ntp.example", "to": nil}, row.Diff["host"])
}

// PATCH merges onto the stored record: fields left out keep their value.
func TestServerPatchMerges(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()
	r := c.do("POST", "/api/admin/servers", map[string]any{"host": "ntp.example", "port": 1123, "label": "Lab",
		"description": "rack 3", "public": true, "interval_s": 256,
		"limits": map[string]any{"offset_ns": 5000, "temp_c": 70}})
	require.Equal(t, http.StatusCreated, r.code, r.raw)
	id := idOf(t, r)

	r = c.do("PATCH", srvPath(id, ""), map[string]any{"label": "Renamed"}, withUA)
	require.Equal(t, 200, r.code, r.raw)
	sv, _ := e.st.server(id)
	assert.Equal(t, "Renamed", sv.Label)
	assert.Equal(t, "ntp.example", sv.Host)
	assert.Equal(t, uint16(1123), sv.Port)
	assert.Equal(t, "rack 3", sv.Description)
	assert.True(t, sv.Public)
	assert.True(t, sv.Enabled)
	assert.Equal(t, 256, sv.IntervalS)
	require.NotNil(t, sv.Limits.OffsetNs)
	assert.Equal(t, int64(5000), *sv.Limits.OffsetNs)
	assert.Equal(t, int64(70), *sv.Limits.TempC)
	row := e.outcome(actServerUpdate, "alice")
	assert.Equal(t, map[string]any{"label": map[string]any{"from": "Lab", "to": "Renamed"}}, row.Diff, "only what changed")

	// One limit set, one cleared with null, the others untouched.
	r = c.do("PATCH", srvPath(id, ""), json.RawMessage(`{"limits":{"delay_ns":900,"temp_c":null}}`))
	require.Equal(t, 200, r.code, r.raw)
	sv, _ = e.st.server(id)
	assert.Equal(t, int64(5000), *sv.Limits.OffsetNs)
	assert.Equal(t, int64(900), *sv.Limits.DelayNs)
	assert.Nil(t, sv.Limits.TempC)
	assert.Nil(t, sv.Limits.RootDistNs)

	r = c.do("PATCH", srvPath(id, ""), map[string]any{"enabled": false, "public": false, "description": ""})
	require.Equal(t, 200, r.code, r.raw)
	sv, _ = e.st.server(id)
	assert.False(t, sv.Enabled)
	assert.False(t, sv.Public)
	assert.Empty(t, sv.Description)
	assert.Equal(t, "Renamed", sv.Label)

	// An empty patch is a valid no-op with an empty diff.
	r = c.do("PATCH", srvPath(id, ""), map[string]any{})
	require.Equal(t, 200, r.code, r.raw)
	assert.Empty(t, e.lastAudit(actServerUpdate).Diff)
	// Re-enabling through PATCH lifts a refusal.
	e.st.setKoD(id, 4, "refused")
	r = c.do("PATCH", srvPath(id, ""), map[string]any{"enabled": true})
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, "active", r.str("state"))
	assert.Equal(t, float64(4), r.body["backoff_mult"])
}

func TestServerSNMP(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()
	id := e.createServer(c, "ntp.example", "A")

	r := c.do("GET", srvPath(id, "/snmp"), nil)
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, `{"snmp":null}`, strings.TrimSpace(r.raw))
	assert.Equal(t, http.StatusNotFound, c.do("GET", srvPath(999, "/snmp"), nil).code)
	assert.Equal(t, http.StatusNotFound, c.do("DELETE", srvPath(id, "/snmp"), nil).code, "nothing to remove")

	r = c.do("PUT", srvPath(id, "/snmp"), map[string]any{"enabled": true, "version": "2c", "community": secCommunity,
		"show_position": true}, withUA)
	require.Equal(t, 200, r.code, r.raw)
	assert.NotContains(t, r.raw, secCommunity)
	snmp := obj(t, r.body["snmp"])
	assert.Equal(t, "set", snmp["community"])
	assert.Equal(t, "not set", snmp["v3_auth_pass"])
	assert.Equal(t, float64(161), snmp["port"])
	tg, ok := e.st.target(id)
	require.True(t, ok)
	pt, err := e.box.Open(tg.CommunityEnc, secret.AAD(id, snmppoll.FieldCommunity))
	require.NoError(t, err, "sealed as the poller opens it")
	assert.Equal(t, secCommunity, string(pt))
	row := e.outcome(actSNMPSet, "alice")
	assert.Equal(t, "server:"+strconv.FormatInt(id, 10), row.Object)
	assert.NotContains(t, jsonText(t, row.Diff), secCommunity)
	assert.Contains(t, jsonText(t, row.Diff), auth.RedactedValue)

	r = c.do("GET", srvPath(id, "/snmp"), nil)
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, "set", obj(t, r.body["snmp"])["community"])
	assert.NotContains(t, r.raw, secCommunity)

	// Omitted or null secrets keep the stored value; an empty one is refused,
	// never taken as "clear".
	r = c.do("PUT", srvPath(id, "/snmp"), json.RawMessage(`{"enabled":true,"version":"2c","interval_s":30,"community":null}`))
	require.Equal(t, 200, r.code, r.raw)
	kept, _ := e.st.target(id)
	assert.Equal(t, tg.CommunityEnc, kept.CommunityEnc)
	assert.Equal(t, 30, kept.PollIntervalS)
	r = c.do("PUT", srvPath(id, "/snmp"), map[string]any{"enabled": true, "version": "2c", "community": ""})
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	assert.Contains(t, obj(t, r.body["fields"]), "snmp.community")
	r = c.do("PUT", srvPath(id, "/snmp"), map[string]any{"enabled": true, "version": "2c", "community": "abc"})
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	assert.NotContains(t, r.raw, `"abc"`)
	// A secret must be a string; a refused body never echoes it.
	r = c.do("PUT", srvPath(id, "/snmp"), map[string]any{"enabled": true, "version": "2c", "community": secCommunity, "bogus": 1})
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	assert.NotContains(t, r.raw, secCommunity)

	// Version switch needs the new credentials and drops the old.
	r = c.do("PUT", srvPath(id, "/snmp"), map[string]any{"enabled": true, "version": "3", "v3_user": "mon",
		"v3_auth_proto": "SHA256", "v3_priv_proto": "AES"})
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	r = c.do("PUT", srvPath(id, "/snmp"), map[string]any{"enabled": true, "version": "3", "v3_user": "mon",
		"v3_auth_proto": "SHA256", "v3_auth_pass": secAuthPass, "v3_priv_proto": "AES", "v3_priv_pass": secPrivPass})
	require.Equal(t, 200, r.code, r.raw)
	assert.NotContains(t, r.raw, secAuthPass)
	assert.NotContains(t, r.raw, secPrivPass)
	snmp = obj(t, r.body["snmp"])
	assert.Equal(t, "not set", snmp["community"])
	assert.Equal(t, "set", snmp["v3_auth_pass"])
	assert.Equal(t, "set", snmp["v3_priv_pass"])
	for _, s := range []string{secCommunity, secAuthPass, secPrivPass} {
		assert.NotContains(t, jsonText(t, e.lastAudit(actSNMPSet).Diff), s)
	}

	// A new host clears the credentials and says so.
	r = c.do("PATCH", srvPath(id, ""), map[string]any{"host": "moved.example"}, withUA)
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, adminsvc.NoticeSNMPClearedHost, r.str("notice"))
	snmp = obj(t, r.body["snmp"])
	assert.Equal(t, false, snmp["enabled"])
	assert.Equal(t, "not set", snmp["v3_auth_pass"])
	moved, _ := e.st.target(id)
	assert.Empty(t, moved.V3AuthPassEnc)
	assert.Empty(t, moved.V3PrivPassEnc)
	d := obj(t, e.outcome(actServerUpdate, "alice").Diff["snmp"])
	assert.Equal(t, auth.RedactedValue, d["v3_auth_pass"])
	assert.Equal(t, auth.RedactedValue, d["v3_priv_pass"])
	r = c.do("PATCH", srvPath(id, ""), map[string]any{"label": "again"})
	require.Equal(t, 200, r.code, r.raw)
	assert.NotContains(t, r.body, "notice")

	// Removing the block is the explicit way to clear credentials.
	r = c.do("PUT", srvPath(id, "/snmp"), map[string]any{"enabled": true, "version": "2c", "community": secCommunity})
	require.Equal(t, 200, r.code, r.raw)
	r = c.do("DELETE", srvPath(id, "/snmp"), nil, withUA)
	require.Equal(t, 200, r.code, r.raw)
	assert.Nil(t, r.body["snmp"])
	_, ok = e.st.target(id)
	assert.False(t, ok)
	row = e.outcome(actSNMPRemove, "alice")
	assert.NotContains(t, jsonText(t, row.Diff), secCommunity)
}

func TestTestNow(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()
	id := e.createServer(c, "ntp.example", "A")

	r := c.do("POST", srvPath(id, "/test"), nil, withUA)
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, 1, e.prober.count())
	assert.Equal(t, "ntp.example", e.prober.host, "the target is the configured server, nothing from the request")
	assert.Equal(t, uint16(123), e.prober.port)
	assert.Equal(t, "RATE", obj(t, r.body["ntp"])["kiss"])
	assert.Equal(t, "not configured", r.str("snmp_status"))
	assert.Nil(t, r.body["snmp"])
	sv, _ := e.st.server(id)
	assert.Equal(t, 1, sv.BackoffMult, "a kiss seen in a test is shown, not applied")
	row := e.outcome(actServerTest, "alice")
	assert.Equal(t, "server:"+strconv.FormatInt(id, 10), row.Object)
	assert.Equal(t, resSuccess, row.Result)

	// The target cannot be chosen by the caller: no body, no query.
	r = c.do("POST", srvPath(id, "/test"), map[string]any{"host": "victim.example"})
	assert.Equal(t, http.StatusBadRequest, r.code, r.raw)
	assert.Equal(t, 1, e.prober.count())
	assert.Equal(t, http.StatusNotFound, c.do("POST", srvPath(4242, "/test"), nil).code)

	// Cooldown: 429 with Retry-After, and no probe.
	r = c.do("POST", srvPath(id, "/test"), nil)
	require.Equal(t, http.StatusTooManyRequests, r.code, r.raw)
	assert.Equal(t, "cooldown", r.str("code"))
	assert.Equal(t, "10", r.hdr.Get("Retry-After"))
	assert.Equal(t, 1, e.prober.count())
	assert.Equal(t, resFailure, e.lastAudit(actServerTest).Result)
	e.clock.Advance(adminsvc.TestCooldown)

	// With SNMP: the poller's echo of the credentials is scrubbed.
	r = c.do("PUT", srvPath(id, "/snmp"), map[string]any{"enabled": true, "version": "3", "v3_user": "mon",
		"v3_auth_proto": "SHA256", "v3_auth_pass": secAuthPass, "v3_priv_proto": "AES", "v3_priv_pass": secPrivPass})
	require.Equal(t, 200, r.code, r.raw)
	e.st.setKoD(id, 8, "active")
	r = c.do("POST", srvPath(id, "/test"), nil)
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, "polled", r.str("snmp_status"))
	assert.Equal(t, adminsvc.WarnBackoff, r.str("warning"))
	assert.NotContains(t, r.raw, secAuthPass)
	assert.NotContains(t, r.raw, secPrivPass)
	assert.Contains(t, r.raw, "18446744073709551615", "Counter64 values keep their digits")
	assert.Contains(t, obj(t, r.body["snmp"])["error"], "timeout")

	// One test per server at a time: 409 while one runs.
	e.clock.Advance(adminsvc.TestCooldown)
	block := make(chan struct{})
	e.prober.mu.Lock()
	e.prober.block = block
	e.prober.mu.Unlock()
	done := make(chan resp, 1)
	c2 := &client{e: e, tok: c.tok, csrf: c.csrf, ip: c.ip}
	go func() { done <- c2.do("POST", srvPath(id, "/test"), nil) }()
	require.Eventually(t, func() bool { return e.prober.count() == 3 }, 5*time.Second, 5*time.Millisecond)
	c3 := &client{e: e, tok: c.tok, csrf: c.csrf, ip: c.ip}
	r = c3.do("POST", srvPath(id, "/test"), nil)
	assert.Equal(t, http.StatusConflict, r.code, r.raw)
	assert.Equal(t, "busy", r.str("code"))
	close(block)
	assert.Equal(t, 200, (<-done).code)
}

// "Test now" is bounded: a probe that never returns ends with the handler's
// timeout, as part of the result.
func TestTestNowBounded(t *testing.T) {
	e := newEnv(t, func(d *Deps) { d.TestTimeout = 50 * time.Millisecond })
	c, _ := e.admin()
	id := e.createServer(c, "ntp.example", "A")
	e.prober.block = make(chan struct{}) // never closed
	start := time.Now()
	r := c.do("POST", srvPath(id, "/test"), nil)
	require.Equal(t, 200, r.code, r.raw)
	assert.Less(t, time.Since(start), 5*time.Second)
	assert.NotEmpty(t, obj(t, r.body["ntp"])["error"])
}

func TestRateReset(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()
	id := e.createServer(c, "ntp.example", "A")
	e.st.setKoD(id, 16, "active")

	r := c.do("GET", "/api/admin/health", nil)
	require.Equal(t, 200, r.code, r.raw)
	backed := list(t, r.body["backed_off"])
	require.Len(t, backed, 1)
	assert.Equal(t, float64(16), obj(t, backed[0])["backoff_mult"])

	r = c.do("POST", srvPath(id, "/rate-reset"), nil, withUA)
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, float64(1), r.body["backoff_mult"])
	sv, _ := e.st.server(id)
	assert.Equal(t, 1, sv.BackoffMult)
	row := e.outcome(actRateReset, "alice")
	assert.Equal(t, "server:"+strconv.FormatInt(id, 10), row.Object)
	assert.Equal(t, map[string]any{"backoff_mult": map[string]any{"from": json.Number("16"), "to": json.Number("1")}}, row.Diff)

	r = c.do("GET", "/api/admin/health", nil)
	assert.Empty(t, list(t, r.body["backed_off"]))
	// A refusal is not lifted by a RATE reset.
	e.st.setKoD(id, 4, "refused")
	r = c.do("POST", srvPath(id, "/rate-reset"), nil)
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, "refused", r.str("state"))
	assert.Equal(t, http.StatusNotFound, c.do("POST", srvPath(77, "/rate-reset"), nil).code)
	// It takes no body.
	assert.Equal(t, http.StatusBadRequest, c.do("POST", srvPath(id, "/rate-reset"), map[string]any{"mult": 1}).code)
}

func TestComparisonAndDashboard(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()

	r := c.do("GET", "/api/admin/comparison", nil)
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, "reference", r.str("mode"))
	r = c.do("PUT", "/api/admin/comparison", map[string]any{"mode": "ensemble"}, withUA)
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, "ensemble", r.str("mode"))
	assert.Equal(t, "ensemble", e.st.setting("comparison_mode"))
	row := e.outcome(actComparisonSet, "alice")
	assert.Equal(t, map[string]any{"comparison_mode": map[string]any{"from": "reference", "to": "ensemble"}}, row.Diff)
	r = c.do("PUT", "/api/admin/comparison", map[string]any{"mode": "vote"})
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	assert.Equal(t, "ensemble", e.st.setting("comparison_mode"))

	r = c.do("GET", "/api/admin/dashboard", nil)
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, dashcfg.Defaults[dashcfg.KeySiteTitle], obj(t, r.body["values"])[dashcfg.KeySiteTitle])
	assert.Len(t, list(t, r.body["keys"]), len(dashcfg.Keys))
	r = c.do("PUT", "/api/admin/dashboard", map[string]any{"values": map[string]string{dashcfg.KeySiteTitle: "Lab clock"}}, withUA)
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, "Lab clock", obj(t, r.body["values"])[dashcfg.KeySiteTitle])
	assert.Equal(t, "Lab clock", e.st.setting(dashcfg.KeySiteTitle))
	row = e.outcome(actDashboardSet, "alice")
	assert.Contains(t, row.Diff, dashcfg.KeySiteTitle)
	// All or nothing.
	r = c.do("PUT", "/api/admin/dashboard", map[string]any{"values": map[string]string{dashcfg.KeySiteTitle: "Other", "no_such_key": "1"}})
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	assert.Equal(t, "Lab clock", e.st.setting(dashcfg.KeySiteTitle))
	r = c.do("PUT", "/api/admin/dashboard", map[string]any{})
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
}

func TestLinksAndTexts(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()

	require.Equal(t, `{"links":[]}`, strings.TrimSpace(c.do("GET", "/api/admin/links", nil).raw))
	require.Equal(t, `{"texts":[]}`, strings.TrimSpace(c.do("GET", "/api/admin/texts", nil).raw))
	var links []int64
	for i, title := range []string{"One", "Two", "Three"} {
		r := c.do("POST", "/api/admin/links", map[string]any{"title": title, "url": fmt.Sprintf("https://example.org/%d", i)}, withUA)
		require.Equal(t, http.StatusCreated, r.code, r.raw)
		links = append(links, idOf(t, r))
	}
	row := e.outcome(actLinkCreate, "alice")
	assert.Equal(t, "link:"+strconv.FormatInt(links[2], 10), row.Object)
	r := c.do("POST", "/api/admin/links", map[string]any{"title": "Bad", "url": "javascript:alert(1)"})
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	assert.Contains(t, obj(t, r.body["fields"]), "url")

	lp := func(id int64) string { return "/api/admin/links/" + strconv.FormatInt(id, 10) }
	r = c.do("PUT", lp(links[0]), map[string]any{"title": "Uno", "url": "https://example.org/uno"}, withUA)
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, "Uno", r.str("title"))
	assert.Equal(t, map[string]any{"from": "One", "to": "Uno"}, e.outcome(actLinkUpdate, "alice").Diff["title"])
	assert.Equal(t, http.StatusNotFound, c.do("PUT", lp(999), map[string]any{"title": "x", "url": "https://example.org/"}).code)

	r = c.do("POST", "/api/admin/links/order", map[string]any{"ids": []int64{links[2], links[0], links[1]}}, withUA)
	require.Equal(t, 200, r.code, r.raw)
	got := list(t, r.body["links"])
	require.Len(t, got, 3)
	assert.Equal(t, "Three", obj(t, got[0])["title"])
	assert.Equal(t, "Uno", obj(t, got[1])["title"])
	assert.Equal(t, "links", e.outcome(actLinkReorder, "alice").Object)
	for _, bad := range [][]int64{{links[0]}, {links[0], links[0], links[1]}, {links[0], links[1], 999}, {}} {
		r = c.do("POST", "/api/admin/links/order", map[string]any{"ids": bad})
		assert.Equal(t, http.StatusBadRequest, r.code, "%v: %s", bad, r.raw)
	}
	r = c.do("DELETE", lp(links[1]), nil, withUA)
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, map[string]any{"from": "Two", "to": nil}, e.outcome(actLinkDelete, "alice").Diff["title"])
	assert.Equal(t, http.StatusNotFound, c.do("DELETE", lp(links[1]), nil).code)
	assert.Len(t, list(t, c.do("GET", "/api/admin/links", nil).body["links"]), 2)

	// Texts.
	tp := func(id int64) string { return "/api/admin/texts/" + strconv.FormatInt(id, 10) }
	r = c.do("POST", "/api/admin/texts", map[string]any{"markdown": "# One"}, withUA)
	require.Equal(t, http.StatusCreated, r.code, r.raw)
	t1 := idOf(t, r)
	assert.Equal(t, "text:"+strconv.FormatInt(t1, 10), e.outcome(actTextCreate, "alice").Object)
	r = c.do("POST", "/api/admin/texts", map[string]any{"markdown": "Two"})
	require.Equal(t, http.StatusCreated, r.code, r.raw)
	t2 := idOf(t, r)
	r = c.do("PUT", tp(t1), map[string]any{"markdown": "# Uno"}, withUA)
	require.Equal(t, 200, r.code, r.raw)
	e.outcome(actTextUpdate, "alice")
	r = c.do("POST", "/api/admin/texts/order", map[string]any{"ids": []int64{t2, t1}}, withUA)
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, "Two", obj(t, list(t, r.body["texts"])[0])["markdown"])
	e.outcome(actTextReorder, "alice")
	r = c.do("POST", "/api/admin/texts", map[string]any{"markdown": ""})
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	// A text up to the documented limit fits the body limit; beyond it is refused.
	big := strings.Repeat("a ", 30<<10)
	r = c.do("PUT", tp(t2), map[string]any{"markdown": big})
	require.Equal(t, 200, r.code, r.raw[:min(len(r.raw), 200)])
	r = c.do("PUT", tp(t2), map[string]any{"markdown": strings.Repeat("a", 3*maxTextBody)})
	require.Equal(t, http.StatusBadRequest, r.code)
	r = c.do("DELETE", tp(t1), nil, withUA)
	require.Equal(t, 200, r.code, r.raw)
	e.outcome(actTextDelete, "alice")
	assert.Equal(t, http.StatusNotFound, c.do("DELETE", tp(t1), nil).code)

	// Preview: the public page's renderer, so no raw HTML and no unsafe links.
	audits := len(e.st.auditRows())
	r = c.do("POST", "/api/admin/texts/preview", map[string]any{
		"markdown": "**bold** <script>alert(1)</script>\n\n[x](javascript:alert(2)) <img src=x onerror=alert(3)>"})
	require.Equal(t, 200, r.code, r.raw)
	html := r.str("html")
	assert.Contains(t, html, "<strong>bold</strong>")
	assert.NotContains(t, html, "<script")
	assert.NotContains(t, html, "javascript:")
	assert.NotContains(t, html, "<img")
	assert.Len(t, e.st.auditRows(), audits, "a preview stores and audits nothing")
	assert.Equal(t, http.StatusBadRequest, c.do("POST", "/api/admin/texts/preview", map[string]any{"markdown": ""}).code)
}

func TestRetentionPreviewAndConfirm(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()
	e.st.dom.rows = 123456

	r := c.do("GET", "/api/admin/retention", nil)
	require.Equal(t, 200, r.code, r.raw)
	series := list(t, r.body["series"])
	require.Len(t, series, len(store.RetentionSeries()))
	first := obj(t, series[0])
	assert.Equal(t, "ntp_request", first["series"])
	assert.Equal(t, float64(7*86400), first["effective_s"])

	// Preview: "up to N rows", nothing stored, nothing audited.
	audits := len(e.st.auditRows())
	r = c.do("POST", "/api/admin/retention", map[string]any{"series": "ntp_request", "retention": "3d", "preview": true})
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, float64(123456), r.body["rows_up_to"])
	assert.Equal(t, true, r.body["shortening"])
	assert.Equal(t, false, r.body["applied"])
	assert.Equal(t, 7*24*time.Hour, e.st.retention(store.SeriesNTPRequest))
	assert.Len(t, e.st.auditRows(), audits)

	// Shortening without confirm: 409 with the preview, nothing stored.
	r = c.do("POST", "/api/admin/retention", map[string]any{"series": "ntp_request", "retention": "3d"}, withUA)
	require.Equal(t, http.StatusConflict, r.code, r.raw)
	assert.Equal(t, "confirm_required", r.str("code"))
	assert.Equal(t, float64(123456), obj(t, r.body["preview"])["rows_up_to"])
	assert.Equal(t, 7*24*time.Hour, e.st.retention(store.SeriesNTPRequest))
	row := e.outcome(actRetentionSet, "alice")
	assert.Equal(t, resFailure, row.Result)
	assert.Equal(t, "retention:ntp_request", row.Object)

	// Confirmed: applied and audited.
	r = c.do("POST", "/api/admin/retention", map[string]any{"series": "ntp_request", "retention": "3d", "confirm": true}, withUA)
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, true, r.body["applied"])
	assert.Equal(t, 3*24*time.Hour, e.st.retention(store.SeriesNTPRequest))
	row = e.outcome(actRetentionSet, "alice")
	assert.Equal(t, resSuccess, row.Result)
	assert.Equal(t, map[string]any{"ntp_request": map[string]any{"from": "168h0m0s", "to": "72h0m0s"}}, row.Diff)

	// Lengthening needs no confirmation and deletes nothing.
	r = c.do("POST", "/api/admin/retention", map[string]any{"series": "ntp_request", "retention": "5d"})
	require.Equal(t, 200, r.code, r.raw)
	assert.Nil(t, r.body["rows_up_to"])
	assert.Equal(t, true, r.body["applied"])
	// preview wins over confirm: a preview never applies.
	r = c.do("POST", "/api/admin/retention", map[string]any{"series": "ntp_request", "retention": "3d", "preview": true, "confirm": true})
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, false, r.body["applied"])
	assert.Equal(t, 5*24*time.Hour, e.st.retention(store.SeriesNTPRequest))

	for _, bad := range []map[string]any{
		{"series": "nope", "retention": "3d"},
		{"series": "ntp_request", "retention": "soon"},
		{"series": "ntp_request", "retention": "1h", "confirm": true}, // below the floor
		{"series": "ntp_request", "retention": "forever", "confirm": true},
		{"series": "ntp_request"},
	} {
		r = c.do("POST", "/api/admin/retention", bad)
		assert.Equal(t, http.StatusBadRequest, r.code, "%v: %s", bad, r.raw)
	}
	assert.Equal(t, 5*24*time.Hour, e.st.retention(store.SeriesNTPRequest))
}

// The row count of a preview is bounded by the handler's timeout.
func TestRetentionPreviewTimeout(t *testing.T) {
	e := newEnv(t, func(d *Deps) { d.RetentionTimeout = 40 * time.Millisecond })
	c, _ := e.admin()
	e.st.dom.rowsWait = make(chan struct{}) // the count never finishes
	start := time.Now()
	r := c.do("POST", "/api/admin/retention", map[string]any{"series": "ntp_request", "retention": "3d", "preview": true})
	require.Equal(t, http.StatusServiceUnavailable, r.code, r.raw)
	assert.Equal(t, "timeout", r.str("code"))
	assert.Less(t, time.Since(start), 5*time.Second)
	assert.Equal(t, 7*24*time.Hour, e.st.retention(store.SeriesNTPRequest))
}

func TestUsers(t *testing.T) {
	e := newEnv(t)
	c, alice := e.admin()

	r := c.do("GET", "/api/admin/users", nil)
	require.Equal(t, 200, r.code, r.raw)
	require.Len(t, list(t, r.body["users"]), 1)
	assert.NotContains(t, r.raw, "phc")
	assert.NotContains(t, r.raw, "argon2")

	r = c.do("POST", "/api/admin/users", map[string]any{"username": "bob", "password": newUserPW, "current_password": goodPW}, withUA)
	require.Equal(t, http.StatusCreated, r.code, r.raw)
	bob := idOf(t, r)
	assert.Equal(t, false, r.body["locked"])
	assert.Equal(t, true, r.body["must_change_password"])
	assert.NotContains(t, r.raw, newUserPW)
	row := e.outcome(actUserCreate, "alice")
	assert.Equal(t, "user:bob", row.Object)
	assert.Equal(t, auth.RedactedValue, row.Diff["password"])
	b, _ := json.Marshal(row.Diff)
	assert.NotContains(t, string(b), newUserPW)
	assert.NotContains(t, string(b), "argon2")

	r = c.do("POST", "/api/admin/users", map[string]any{"username": "BOB", "password": newUserPW, "current_password": goodPW})
	require.Equal(t, http.StatusConflict, r.code, r.raw)
	r = c.do("POST", "/api/admin/users", map[string]any{"username": "carl", "password": "short", "current_password": goodPW})
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	assert.Contains(t, obj(t, r.body["fields"]), "password")
	assert.NotContains(t, r.raw, `"short"`)
	r = c.do("POST", "/api/admin/users", map[string]any{"username": "carl", "current_password": goodPW})
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	// Every invalid field at once.
	r = c.do("POST", "/api/admin/users", map[string]any{"username": "no spaces!", "password": "short", "current_password": goodPW})
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	assert.Len(t, obj(t, r.body["fields"]), 2, r.raw)

	// The new user must change the password before anything else.
	bc := e.loggedIn("bob", newUserPW)
	require.Equal(t, http.StatusForbidden, bc.do("GET", "/api/admin/users", nil).code)
	r = bc.do("POST", "/api/admin/change-password", map[string]string{"current_password": newUserPW, "new_password": otherPW})
	require.Equal(t, 200, r.code, r.raw)
	require.Equal(t, 200, bc.do("GET", "/api/admin/users", nil).code)

	up := func(id int64, rest string) string { return "/api/admin/users/" + strconv.FormatInt(id, 10) + rest }
	// Not on one's own account.
	for _, p := range []endpoint{{"POST", up(alice, "/disable"), nil}, {"DELETE", up(alice, ""), nil},
		{"POST", up(alice, "/password"), map[string]any{"password": newUserPW, "current_password": goodPW}}} {
		r = c.do(p.method, p.path, p.body)
		assert.Equal(t, http.StatusConflict, r.code, "%s %s: %s", p.method, p.path, r.raw)
		assert.Equal(t, "self", r.str("code"))
	}
	assert.False(t, e.st.user(alice).Disabled)

	// Disable ends the user's sessions at once.
	require.Equal(t, 1, e.st.sessionCount(bob))
	r = c.do("POST", up(bob, "/disable"), nil, withUA)
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, true, r.body["disabled"])
	assert.Zero(t, e.st.sessionCount(bob))
	assert.Equal(t, http.StatusUnauthorized, bc.do("GET", "/api/admin/me", nil).code)
	row = e.outcome(actUserDisable, "alice")
	assert.Equal(t, "user:bob", row.Object)
	assert.Equal(t, map[string]any{"disabled": map[string]any{"from": false, "to": true}}, row.Diff)
	lc := e.client()
	lc.start()
	assert.Equal(t, http.StatusUnauthorized, lc.login("bob", otherPW).code, "a disabled account cannot log in")

	r = c.do("POST", up(bob, "/enable"), nil, withUA)
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, false, r.body["disabled"])
	e.outcome(actUserEnable, "alice")

	// Password set by an admin: must change, sessions end, lock cleared.
	e.clock.Advance(time.Minute)
	bc = e.loggedIn("bob", otherPW)
	e.st.mutate(bob, func(u *store.AdminUser) { u.Locked, u.FailedCount = true, 50 })
	r = c.do("POST", up(bob, "/password"), map[string]any{"password": newUserPW, "current_password": goodPW}, withUA)
	require.Equal(t, 200, r.code, r.raw)
	assert.NotContains(t, r.raw, newUserPW)
	assert.Equal(t, true, r.body["must_change_password"])
	assert.Zero(t, e.st.sessionCount(bob))
	assert.False(t, e.st.user(bob).Locked)
	row = e.outcome(actUserSetPassword, "alice")
	assert.Equal(t, auth.RedactedValue, row.Diff["password"])
	assert.Equal(t, map[string]any{"from": false, "to": true}, row.Diff["must_change"], "the flag itself is not redacted")
	b, _ = json.Marshal(row.Diff)
	assert.NotContains(t, string(b), newUserPW)
	bc = e.loggedIn("bob", newUserPW)
	assert.Equal(t, http.StatusForbidden, bc.do("GET", "/api/admin/users", nil).code)

	r = c.do("DELETE", up(bob, ""), nil, withUA)
	require.Equal(t, 200, r.code, r.raw)
	row = e.outcome(actUserDelete, "alice")
	assert.Equal(t, "user:bob", row.Object)
	assert.Equal(t, http.StatusUnauthorized, bc.do("GET", "/api/admin/me", nil).code)
	for _, p := range []endpoint{{"POST", up(bob, "/disable"), nil}, {"POST", up(bob, "/enable"), nil}, {"DELETE", up(bob, ""), nil},
		{"POST", up(bob, "/unlock"), nil},
		{"POST", up(bob, "/password"), map[string]any{"password": newUserPW, "current_password": goodPW}}} {
		assert.Equal(t, http.StatusNotFound, c.do(p.method, p.path, p.body).code, "%s %s", p.method, p.path)
	}
}

// The last enabled and unlocked admin cannot be disabled or deleted. Over
// HTTP the guard is only reachable in a race (the actor is an enabled,
// unlocked admin too, see TestUsersConcurrentMutualDisable), so this checks
// the rule in the store and its HTTP mapping separately.
func TestUsersLastAdminGuard(t *testing.T) {
	e := newEnv(t)
	alice := e.addUser("alice", goodPW, false)
	bob := e.addUser("bob", goodPW, false)
	carol := e.addUser("carol", goodPW, false)
	ctx := t.Context()
	e.st.mutate(bob, func(u *store.AdminUser) { u.Disabled = true })
	e.st.mutate(carol, func(u *store.AdminUser) { u.Locked = true }) // locked by the throttle: cannot log in
	require.ErrorIs(t, e.st.SetAdminUserDisabled(ctx, alice, true), store.ErrLastAdmin)
	require.ErrorIs(t, e.st.DeleteAdminUser(ctx, alice), store.ErrLastAdmin)

	users := adminsvc.NewUsers(e.st, e.h.sessions, e.h.hasher, nil)
	_, _, err := users.Disable(ctx, carol, alice)
	require.ErrorIs(t, err, adminsvc.ErrLastAdmin)
	_, err = users.Delete(ctx, carol, alice)
	require.ErrorIs(t, err, adminsvc.ErrLastAdmin)

	rec := httptest.NewRecorder()
	e.h.fail(rec, err)
	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.Contains(t, rec.Body.String(), `"code":"conflict"`)
	assert.Contains(t, rec.Body.String(), "last enabled")
	assert.Equal(t, "last enabled and unlocked admin", failureReason(err)[4:35])

	// With carol unlocked there are two again.
	e.st.mutate(carol, func(u *store.AdminUser) { u.Locked = false })
	require.NoError(t, e.st.SetAdminUserDisabled(ctx, alice, true))
	require.ErrorIs(t, e.st.DeleteAdminUser(ctx, carol), store.ErrLastAdmin)
}

// Two admins disabling each other at the same moment: at most one wins, and
// an enabled admin always remains.
func TestUsersConcurrentMutualDisable(t *testing.T) {
	for round := range 20 {
		e := newEnv(t)
		alice := e.addUser("alice", goodPW, false)
		bob := e.addUser("bob", goodPW, false)
		ca, cb := e.loggedIn("alice", goodPW), e.loggedIn("bob", goodPW)
		cb.ip = "198.51.100.11"
		gate := make(chan struct{})
		codes := make([]int, 2)
		var wg sync.WaitGroup
		for i, job := range []struct {
			c  *client
			id int64
		}{{ca, bob}, {cb, alice}} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-gate
				codes[i] = job.c.do("POST", "/api/admin/users/"+strconv.FormatInt(job.id, 10)+"/disable", nil).code
			}()
		}
		close(gate)
		wg.Wait()
		enabled := 0
		for _, id := range []int64{alice, bob} {
			if !e.st.user(id).Disabled {
				enabled++
			}
		}
		require.Equal(t, 1, enabled, "round %d: codes %v", round, codes)
		ok := 0
		for _, code := range codes {
			if code == 200 {
				ok++
			} else {
				// The loser was refused as the last admin (409), or its
				// session had already ended with its account
				// (401), which for a POST the CSRF layer notices first (403).
				require.Contains(t, []int{http.StatusConflict, http.StatusUnauthorized, http.StatusForbidden}, code, "round %d", round)
			}
		}
		require.Equal(t, 1, ok, "round %d: codes %v", round, codes)
	}
}

func TestAuditLogEndpoint(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()
	for i := range 7 {
		e.clock.Advance(time.Second)
		e.createServer(c, fmt.Sprintf("s%d.example", i), "S")
	}
	e.clock.Advance(time.Second)
	c.do("POST", "/api/admin/servers", map[string]any{"host": "bad host", "label": "x"})

	r := c.do("GET", "/api/admin/audit?limit=5", nil)
	require.Equal(t, 200, r.code, r.raw)
	entries := list(t, r.body["entries"])
	require.Len(t, entries, 5)
	next := r.str("next_cursor")
	require.NotEmpty(t, next)
	first := obj(t, entries[0])
	assert.Equal(t, actServerCreate, first["action"])
	assert.Equal(t, resFailure, first["result"])
	assert.Equal(t, "alice", first["actor_name"])
	assert.Equal(t, "198.51.100.10", first["ip"])
	_, err := time.Parse(time.RFC3339Nano, first["time"].(string))
	assert.NoError(t, err, "timestamps are RFC 3339 strings")

	// Every entry exactly once across the pages.
	seen := map[float64]bool{}
	for _, x := range entries {
		seen[obj(t, x)["id"].(float64)] = true
	}
	for next != "" {
		r = c.do("GET", "/api/admin/audit?limit=5&cursor="+next, nil)
		require.Equal(t, 200, r.code, r.raw)
		for _, x := range list(t, r.body["entries"]) {
			id := obj(t, x)["id"].(float64)
			require.False(t, seen[id], "entry %v twice", id)
			seen[id] = true
		}
		next = r.str("next_cursor")
	}
	assert.Len(t, seen, len(e.st.auditRows()))

	// Filters.
	r = c.do("GET", "/api/admin/audit?action=server.create&result=success", nil)
	require.Equal(t, 200, r.code, r.raw)
	assert.Len(t, list(t, r.body["entries"]), 7)
	// Both rows of a mutation are found by its request id.
	rid := obj(t, list(t, r.body["entries"])[0])["request_id"].(string)
	require.Len(t, rid, 16)
	pair := 0
	for _, x := range list(t, c.do("GET", "/api/admin/audit?action=server.create&limit=200", nil).body["entries"]) {
		if obj(t, x)["request_id"] == rid {
			pair++
		}
	}
	assert.Equal(t, 2, pair)
	r = c.do("GET", "/api/admin/audit?action=server.*&result=failure", nil)
	assert.Len(t, list(t, r.body["entries"]), 1)
	r = c.do("GET", "/api/admin/audit?actor=nobody", nil)
	assert.Equal(t, `{"entries":[],"next_cursor":""}`, strings.TrimSpace(r.raw))
	r = c.do("GET", "/api/admin/audit?actor=alice&action=login", nil)
	assert.Len(t, list(t, r.body["entries"]), 1)
	from := e.clock.Now().Add(-2500 * time.Millisecond).Format(time.RFC3339Nano)
	r = c.do("GET", "/api/admin/audit?result=requested&from="+from, nil)
	require.Equal(t, 200, r.code, r.raw)
	assert.Len(t, list(t, r.body["entries"]), 3)
	to := e.clock.Now().Add(-2500 * time.Millisecond).Format(time.RFC3339Nano)
	r = c.do("GET", "/api/admin/audit?result=requested&to="+to, nil)
	assert.Len(t, list(t, r.body["entries"]), 5)

	// Bad input: 400, including a forged cursor.
	for _, q := range []string{"limit=0", "limit=201", "limit=x", "result=maybe", "from=yesterday", "to=1",
		"from=1969-12-31T23:59:59Z", "to=2201-01-01T00:00:00Z", "from=9999-01-01T00:00:00Z", "actor=a%00b", "action=%ff%fe",
		"action=server.%00", "cursor=%00", "actor=a%0Ab", "actor=" + strings.Repeat("a", 300), "result=success&result=failure",
		"from=2026-11-25T00:00:00Z&to=2026-11-24T00:00:00Z", "cursor=AAAA", "cursor=%21%21", "nope=1",
		"cursor=OTIyMzM3MjAzNjg1NDc3NTgwNy45MjIzMzcyMDM2ODU0Nzc1ODA3LjE"} {
		r = c.do("GET", "/api/admin/audit?"+q, nil)
		assert.Equal(t, http.StatusBadRequest, r.code, "%s: %s", q, r.raw)
	}
	// The log cannot be changed through the API.
	for _, m := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		r = c.do(m, "/api/admin/audit", nil)
		assert.Contains(t, []int{http.StatusNotFound, http.StatusMethodNotAllowed}, r.code, m)
	}
}

func TestHealthEndpoint(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()
	e.st.dom.hc = &hostclock.Reading{AtNs: 1_800_000_000_000_000_000, Synced: true, MaxErrorUs: 1500, EstErrorUs: 20, TAI: 37}
	e.st.dom.tx, e.st.dom.rx = "kernel", "kernel"
	e.st.dom.snmpErrs = []store.SNMPErrorEvent{{ServerID: 3, Label: "A", TNs: 1_800_000_000_000_000_000, Error: "timeout"}}
	e.st.dom.kods = []store.KoDEvent{{ServerID: 3, Label: "A", T: time.Unix(1_800_000_000, 0), Epoch: 9, Kiss: "RATE"}}

	r := c.do("GET", "/api/admin/health", nil)
	require.Equal(t, 200, r.code, r.raw)
	hc := obj(t, r.body["host_clock"])
	assert.Equal(t, true, hc["available"])
	assert.Equal(t, true, hc["synced"])
	assert.Equal(t, "2027-01-15T08:00:00Z", hc["at"])
	assert.Equal(t, map[string]any{"tx": "kernel", "rx": "kernel"}, r.body["timestamping"])
	assert.Equal(t, "host", r.str("network_mode"))
	assert.Equal(t, "eth0", r.str("interface"))
	hw := obj(t, r.body["hardware_timestamping"])
	assert.Equal(t, "supported for PTP only — not usable for NTP", hw["status"])
	assert.Equal(t, "not used in this version", hw["note"])
	assert.Len(t, list(t, r.body["snmp_errors"]), 1)
	assert.Equal(t, "RATE", obj(t, list(t, r.body["kod_events"])[0])["kiss"])
	assert.Empty(t, list(t, r.body["backed_off"]))
}

func TestRecoveryCodesRegenerate(t *testing.T) {
	e := newEnv(t)
	c, alice := e.admin()

	// Without TOTP there is nothing to regenerate.
	r := c.do("POST", "/api/admin/recovery-codes/regenerate", map[string]string{"password": goodPW, "code": "000000"})
	require.Equal(t, http.StatusConflict, r.code, r.raw)

	key, old := enrolTOTP(t, e, c, goodPW)
	e.clock.Advance(time.Minute)
	me := c.do("GET", "/api/admin/me", nil)
	assert.Equal(t, float64(auth.RecoveryCodeCount), me.body["recovery_codes_left"])

	// Wrong password or code: the generic 401, charged like any failure.
	r = c.do("POST", "/api/admin/recovery-codes/regenerate", map[string]string{"password": otherPW, "code": totpCode(key, e.clock.Now())})
	require.Equal(t, http.StatusUnauthorized, r.code, r.raw)
	assert.Equal(t, errInvalid, r.str("error"))
	assert.Equal(t, 1, e.st.user(alice).FailedCount)
	e.clock.Advance(time.Minute)
	r = c.do("POST", "/api/admin/recovery-codes/regenerate", map[string]string{"password": goodPW, "code": "000000"})
	require.Equal(t, http.StatusUnauthorized, r.code, r.raw)
	assert.Equal(t, 2, e.st.user(alice).FailedCount)
	assert.Equal(t, resFailure, e.lastAudit(actRecoveryRegen).Result)
	// Inside the delay even correct credentials are refused.
	r = c.do("POST", "/api/admin/recovery-codes/regenerate", map[string]string{"password": goodPW, "code": totpCode(key, e.clock.Now())})
	require.Equal(t, http.StatusUnauthorized, r.code, r.raw)
	left, _ := e.st.UnusedRecoveryCodes(t.Context(), alice)
	require.Equal(t, auth.RecoveryCodeCount, left, "the old codes are untouched by failed attempts")

	e.clock.Advance(time.Minute)
	r = c.do("POST", "/api/admin/recovery-codes/regenerate", map[string]string{"password": goodPW, "code": totpCode(key, e.clock.Now())}, withUA)
	require.Equal(t, 200, r.code, r.raw)
	raw := list(t, r.body["recovery_codes"])
	require.Len(t, raw, auth.RecoveryCodeCount)
	fresh := map[string]bool{}
	for _, x := range raw {
		fresh[x.(string)] = true
	}
	require.Len(t, fresh, auth.RecoveryCodeCount)
	for _, o := range old {
		assert.False(t, fresh[o])
	}
	assert.Zero(t, e.st.user(alice).FailedCount, "a complete authentication clears the counter")
	row := e.outcome(actRecoveryRegen, "alice")
	assert.Equal(t, resSuccess, row.Result)
	assert.Equal(t, "user:alice", row.Object)
	audit, _ := json.Marshal(e.st.auditRows())
	for code := range fresh {
		assert.NotContains(t, string(audit), code)
		assert.NotContains(t, e.logText(), code)
	}
	// The code that authorised it cannot be replayed.
	r = c.do("POST", "/api/admin/recovery-codes/regenerate", map[string]string{"password": goodPW, "code": totpCode(key, e.clock.Now())})
	require.Equal(t, http.StatusUnauthorized, r.code, r.raw)

	// Old codes are dead, a new one logs in, and /me then shows what is left.
	e.clock.Advance(time.Hour)
	lc := e.client()
	lc.start()
	require.Equal(t, "totp", lc.login("alice", goodPW).str("stage"))
	r = lc.do("POST", "/api/admin/login/recovery", map[string]string{"code": old[0]})
	require.Equal(t, http.StatusUnauthorized, r.code, r.raw)
	e.clock.Advance(time.Hour)
	lc = e.client()
	lc.start()
	require.Equal(t, "totp", lc.login("alice", goodPW).str("stage"))
	var one string
	for code := range fresh {
		one = code
		break
	}
	r = lc.do("POST", "/api/admin/login/recovery", map[string]string{"code": one})
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, float64(auth.RecoveryCodeCount-1), r.body["recovery_codes_left"])
	me = lc.do("GET", "/api/admin/me", nil)
	require.Equal(t, 200, me.code, me.raw)
	assert.Equal(t, float64(auth.RecoveryCodeCount-1), me.body["recovery_codes_left"])
	assert.Equal(t, true, me.body["totp_enabled"])
}

// Without an audit entry nothing changes: the request row is written first.
func TestAuditFailureFailsDomainMutation(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()
	server, link, text, user := e.fixture(c)
	e.st.mutate(user, func(u *store.AdminUser) {}) // bob exists
	before := e.stateOf()
	probes := e.prober.count()
	e.st.mu.Lock()
	e.st.failErr = errFake
	e.st.mu.Unlock()
	for _, ep := range adminEndpoints(server, link, text, user) {
		if ep.method == "GET" || strings.HasSuffix(ep.path, "/preview") || strings.HasSuffix(ep.path, "/regenerate") {
			continue
		}
		body := ep.body
		if ep.path == "/api/admin/retention" {
			body = map[string]any{"series": "ntp_request", "retention": "30d"} // not a preview
		}
		r := c.do(ep.method, ep.path, body)
		assert.Equal(t, http.StatusInternalServerError, r.code, "%s %s: %s", ep.method, ep.path, r.raw)
		assert.NotEmpty(t, r.str("id"), "a correlation id for the log")
	}
	assert.Equal(t, before, e.stateOf(), "no mutation without an audit entry")
	assert.Equal(t, probes, e.prober.count())
	// Reads still work.
	assert.Equal(t, 200, c.do("GET", "/api/admin/servers", nil).code)
}

// An unexpected error is a generic 500; the detail is only in the log,
// under the id the response carries.
func TestInternalErrorHasCorrelationID(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()
	e.st.dom.failGet = fmt.Errorf("pq: connection to 10.1.2.3 refused, password=%s", "db-password-xyz")
	r := c.do("GET", srvPath(1, ""), nil)
	require.Equal(t, http.StatusInternalServerError, r.code, r.raw)
	assert.Equal(t, "internal error", r.str("error"))
	id := r.str("id")
	require.NotEmpty(t, id)
	assert.NotContains(t, r.raw, "10.1.2.3")
	assert.NotContains(t, r.raw, "db-password-xyz")
	assert.Contains(t, e.logText(), id)
	assert.Contains(t, e.logText(), "10.1.2.3")
	// A mutation hitting it is audited as a failure, generically.
	r = c.do("PATCH", srvPath(1, ""), map[string]any{"label": "x"})
	require.Equal(t, http.StatusInternalServerError, r.code, r.raw)
	row := e.lastAudit(actServerUpdate)
	assert.Equal(t, resFailure, row.Result)
	assert.NotContains(t, row.Reason, "10.1.2.3")
	assert.NotEqual(t, id, r.str("id"))
}

// Once the "requested" row is written the client has no say any more: it
// goes away at that very moment, the stores honour their contexts, and the
// change is still made in full and recorded as the success it was.
func TestMutationRunsDetachedFromClient(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()
	ctx, cancel := context.WithCancel(context.Background())
	e.st.onAudit = func(row store.AuditRow) {
		if row.Result == resRequested {
			cancel() // the client hangs up
		}
	}
	c.do("POST", "/api/admin/servers", map[string]any{"host": "ntp.example", "label": "A"},
		func(r *http.Request) { *r = *r.WithContext(ctx) })
	require.Error(t, ctx.Err())
	_, ok := e.st.server(1)
	require.True(t, ok, "the server was added although the client left")
	row := e.lastAudit(actServerCreate)
	assert.Equal(t, resSuccess, row.Result)
	assert.Equal(t, map[string]any{"from": nil, "to": "ntp.example"}, row.Diff["host"])
	assert.Equal(t, "alice", row.ActorName)
	assert.Equal(t, ip("198.51.100.10"), row.IP, "the detached context keeps the request's values")

	// A client that is gone before anything started changes nothing.
	gone, stop := context.WithCancel(context.Background())
	stop()
	e.st.onAudit = nil
	c.do("POST", "/api/admin/servers", map[string]any{"host": "late.example", "label": "B"},
		func(r *http.Request) { *r = *r.WithContext(gone) })
	_, ok = e.st.server(2)
	assert.False(t, ok)

	// Retention: the client leaves while the change is applied. It is
	// applied, stored and audited as one; nothing is left half-way.
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	e.st.dom.onSetRetention = func(context.Context) { cancel() }
	c.do("POST", "/api/admin/retention", map[string]any{"series": "ntp_request", "retention": "3d", "confirm": true},
		func(r *http.Request) { *r = *r.WithContext(ctx) })
	require.Error(t, ctx.Err())
	assert.Equal(t, 3*24*time.Hour, e.st.retention(store.SeriesNTPRequest))
	row = e.lastAudit(actRetentionSet)
	assert.Equal(t, resSuccess, row.Result)
	assert.Equal(t, map[string]any{"ntp_request": map[string]any{"from": "168h0m0s", "to": "72h0m0s"}}, row.Diff)
}

// The row count and the apply have separate budgets: a confirmed change is
// applied even when counting the rows takes too long.
func TestRetentionApplyDoesNotDependOnCount(t *testing.T) {
	e := newEnv(t, func(d *Deps) { d.RetentionTimeout = 40 * time.Millisecond })
	c, _ := e.admin()
	e.st.dom.rowsWait = make(chan struct{}) // the count never finishes
	// Unconfirmed: the count is all the request is for, so it is a 503.
	r := c.do("POST", "/api/admin/retention", map[string]any{"series": "ntp_request", "retention": "3d"})
	require.Equal(t, http.StatusServiceUnavailable, r.code, r.raw)
	assert.Equal(t, 7*24*time.Hour, e.st.retention(store.SeriesNTPRequest))
	assert.Equal(t, resFailure, e.lastAudit(actRetentionSet).Result)
	// Confirmed: applied without the count.
	r = c.do("POST", "/api/admin/retention", map[string]any{"series": "ntp_request", "retention": "3d", "confirm": true})
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, true, r.body["applied"])
	assert.Nil(t, r.body["rows_up_to"])
	assert.Equal(t, 3*24*time.Hour, e.st.retention(store.SeriesNTPRequest))
	assert.Equal(t, resSuccess, e.lastAudit(actRetentionSet).Result)
}

// TestNoSecretsInResponses drives every admin endpoint with every kind of
// secret configured (SNMP v2c and v3 credentials, passwords, a TOTP seed,
// recovery codes, session tokens, password hashes) and scans every
// response, the audit log and the server log for them. The only places a
// secret may appear are the three responses that hand one out by design,
// once: the TOTP seed at enrolment start, and the recovery codes at
// enrolment and at regeneration.
func TestNoSecretsInResponses(t *testing.T) {
	e := newEnv(t)
	c, alice := e.admin()
	v2 := e.createServer(c, "v2c.example", "v2c")
	v3 := e.createServer(c, "v3.example", "v3")
	ok := func(r resp) resp {
		t.Helper()
		require.Less(t, r.code, 300, r.raw)
		return r
	}
	ok(c.do("PUT", srvPath(v2, "/snmp"), map[string]any{"enabled": true, "version": "2c", "community": secCommunity}))
	ok(c.do("PUT", srvPath(v3, "/snmp"), map[string]any{"enabled": true, "version": "3", "v3_user": "mon",
		"v3_auth_proto": "SHA256", "v3_auth_pass": secAuthPass, "v3_priv_proto": "AES", "v3_priv_pass": secPrivPass}))
	// The same credentials sent where they do not belong, and bad ones.
	c.do("PUT", srvPath(v2, "/snmp"), map[string]any{"enabled": true, "version": "2c", "community": secCommunity, "extra": secAuthPass})
	c.do("PUT", srvPath(v2, "/snmp"), map[string]any{"enabled": true, "version": "2c", "community": 12345})
	c.do("PUT", srvPath(v2, "/snmp"), rawBody(`{"enabled":true,"version":"2c","community":"`+secCommunity+`"`)) // cut off
	c.do("PUT", srvPath(v2, "/snmp"), map[string]any{"enabled": true, "version": "9", "community": secCommunity})
	c.do("PUT", srvPath(v3, "/snmp"), map[string]any{"enabled": true, "version": "3", "v3_user": secAuthPass + strings.Repeat("x", 40),
		"v3_auth_proto": "MD5", "v3_auth_pass": secAuthPass, "v3_priv_proto": "DES", "v3_priv_pass": secPrivPass})
	c.do("PUT", srvPath(v3, "/snmp"), map[string]any{"enabled": true, "version": "3", "v3_user": "mon",
		"v3_auth_proto": "SHA256", "v3_auth_pass": "short", "v3_priv_proto": "AES", "v3_priv_pass": secPrivPass})
	ok(c.do("PATCH", srvPath(v2, ""), map[string]any{"label": "renamed"}))

	// "Test now" against a poller that echoes the credentials everywhere.
	ok(c.do("POST", srvPath(v2, "/test"), nil))
	ok(c.do("POST", srvPath(v3, "/test"), nil))
	// The device API block, its test against a poller that echoes the
	// password, and bad input carrying it.
	ok(c.do("PUT", srvPath(v2, "/api"), map[string]any{"enabled": true, "username": "mon", "password": secAPIPass}))
	ok(c.do("POST", srvPath(v2, "/api/test"), nil))
	c.do("PUT", srvPath(v2, "/api"), map[string]any{"enabled": true, "username": secAPIPass + "\n", "password": secAPIPass, "base_url": "https://x:" + secAPIPass})
	c.do("PUT", srvPath(v2, "/api"), map[string]any{"enabled": true, "username": "mon", "password": 42})

	// Users and passwords.
	bobR := ok(c.do("POST", "/api/admin/users", map[string]any{"username": "bob", "password": newUserPW, "current_password": goodPW}))
	bob := idOf(t, bobR)
	c.do("POST", "/api/admin/users", map[string]any{"username": newUserPW, "password": "bob", "current_password": goodPW}) // swapped fields
	c.do("POST", "/api/admin/users", map[string]any{"username": "bob", "password": newUserPW, "current_password": goodPW})
	bobPW := "marble-kettle-juniper-flint"
	ok(c.do("POST", fmt.Sprintf("/api/admin/users/%d/password", bob), map[string]any{"password": bobPW, "current_password": goodPW}))
	c.do("POST", fmt.Sprintf("/api/admin/users/%d/password", bob), map[string]any{"password": "bob-bob-bob-bob-bob", "current_password": goodPW})
	// A failed re-authentication, with a password that is another secret.
	c.do("POST", "/api/admin/users", map[string]any{"username": "eve", "password": newUserPW, "current_password": bobPW})
	e.clock.Advance(time.Minute)
	ok(c.do("POST", fmt.Sprintf("/api/admin/users/%d/disable", bob), nil))
	ok(c.do("POST", fmt.Sprintf("/api/admin/users/%d/enable", bob), nil))

	// TOTP seed and recovery codes.
	key, oldCodes := enrolTOTP(t, e, c, goodPW)
	seed := auth.EncodeTOTPSecret(key)
	e.clock.Advance(time.Minute)
	regen := ok(c.do("POST", "/api/admin/recovery-codes/regenerate", map[string]string{"password": goodPW, "code": totpCode(key, e.clock.Now())}))
	var newCodes []string
	for _, x := range list(t, regen.body["recovery_codes"]) {
		newCodes = append(newCodes, x.(string))
	}
	e.clock.Advance(time.Minute)
	c.do("POST", "/api/admin/recovery-codes/regenerate", map[string]string{"password": goodPW, "code": "123456"})
	e.clock.Advance(time.Minute)
	// A login with a recovery code, on a second session.
	lc := e.client()
	lc.start()
	require.Equal(t, "totp", lc.login("alice", goodPW).str("stage"))
	ok(lc.do("POST", "/api/admin/login/recovery", map[string]string{"code": newCodes[0]}))
	ok(lc.do("GET", "/api/admin/me", nil))
	// And one with a TOTP code, which then ends the other sessions.
	e.clock.Advance(time.Minute)
	tc := e.client()
	tc.start()
	require.Equal(t, "totp", tc.login("alice", goodPW).str("stage"))
	ok(tc.do("POST", "/api/admin/login/totp", map[string]string{"code": totpCode(key, e.clock.Now())}))
	ok(tc.do("POST", "/api/admin/sessions/logout-others", nil))
	c = tc // the first session has just been ended

	// Content, settings, retention.
	link := idOf(t, ok(c.do("POST", "/api/admin/links", map[string]any{"title": "Docs", "url": "https://example.org/"})))
	text := idOf(t, ok(c.do("POST", "/api/admin/texts", map[string]any{"markdown": "# Hello"})))
	ok(c.do("PUT", "/api/admin/comparison", map[string]any{"mode": "ensemble"}))
	ok(c.do("PUT", "/api/admin/dashboard", map[string]any{"values": map[string]string{dashcfg.KeySiteTitle: "Lab"}}))
	ok(c.do("POST", "/api/admin/retention", map[string]any{"series": "ntp_request", "retention": "3d", "confirm": true}))
	e.st.dom.snmpErrs = []store.SNMPErrorEvent{{ServerID: v2, Label: "v2c", TNs: 1, Error: "timeout"}}
	// A graph definition, and one whose input is refused.
	e.createGraph(c, fixtureGraph, v3)
	c.do("POST", "/api/admin/graphs", map[string]any{"slug": secCommunity, "type": secAuthPass, "server_ids": []int64{v3}})

	// Every route once more, reads and writes, in an order that keeps the
	// objects alive until their turn.
	e.clock.Advance(adminsvc.TestCooldown)
	for _, ep := range adminEndpoints(v3, link, text, bob) {
		if ep.method == "DELETE" || strings.HasSuffix(ep.path, "/regenerate") {
			continue
		}
		// alice has two-factor authentication now: re-authentication needs a code.
		if m, isMap := ep.body.(map[string]any); isMap && m["current_password"] != nil {
			e.clock.Advance(time.Minute)
			m["code"] = totpCode(key, e.clock.Now())
		}
		r := c.do(ep.method, ep.path, ep.body)
		require.Less(t, r.code, 500, "%s %s: %s", ep.method, ep.path, r.raw)
	}
	// The whole audit log, page by page.
	for cursor, pages := "", 0; ; pages++ {
		require.Less(t, pages, 100)
		r := ok(c.do("GET", "/api/admin/audit?limit=200&cursor="+cursor, nil))
		if cursor = r.str("next_cursor"); cursor == "" {
			break
		}
	}
	// An internal error.
	e.st.dom.failGet = errFake
	c.do("GET", srvPath(v2, ""), nil)
	c.do("PATCH", srvPath(v2, ""), map[string]any{"label": "x"})
	e.st.dom.failGet = nil
	for _, ep := range adminEndpoints(v3, link, text, bob) {
		if ep.method == "DELETE" {
			r := c.do(ep.method, ep.path, ep.body)
			require.Less(t, r.code, 500, "%s %s: %s", ep.method, ep.path, r.raw)
		}
	}
	// The remaining authentication routes: change the password, switch
	// two-factor authentication off, log out.
	e.clock.Advance(time.Minute)
	ok(c.do("POST", "/api/admin/change-password", map[string]string{"current_password": goodPW, "new_password": otherPW}))
	e.clock.Advance(time.Minute)
	ok(c.do("POST", "/api/admin/totp/disable", map[string]string{"password": otherPW, "code": totpCode(key, e.clock.Now())}))
	ok(c.do("POST", "/api/admin/logout", nil))

	// What must never appear anywhere.
	always := []string{secCommunity, secAuthPass, secPrivPass, secAPIPass, goodPW, otherPW, newUserPW, bobPW, "bob-bob-bob-bob-bob"}
	e.st.mu.Lock()
	for _, u := range e.st.users {
		always = append(always, u.PHC)
	}
	e.st.mu.Unlock()
	require.NotEmpty(t, e.st.user(alice).PHC)
	// Every session token ever issued.
	var tokens []string
	for _, rec := range e.responses() {
		for _, ck := range (&http.Response{Header: rec.header}).Cookies() {
			if ck.Name == auth.SessionCookie && ck.Value != "" {
				tokens = append(tokens, ck.Value)
			}
		}
	}
	require.NotEmpty(t, tokens)
	always = append(always, tokens...)
	handedOut := map[string][]string{
		"/api/admin/totp/enrol/start":          {seed},
		"/api/admin/totp/enrol/confirm":        oldCodes,
		"/api/admin/recovery-codes/regenerate": newCodes,
		"/api/admin/login/recovery":            nil,
		"/api/admin/login":                     nil,
		"/api/admin/change-password":           nil,
		"/api/admin/sessions/logout-others":    nil,
		"/api/admin/login/totp":                nil,
	}
	once := append(append([]string{seed}, oldCodes...), newCodes...)

	recs := e.responses()
	require.Greater(t, len(recs), 60, "the scan covers the whole session")
	if testing.Verbose() {
		for _, rec := range recs {
			t.Logf("%d %s %s", rec.code, rec.method, rec.path)
		}
	}
	paths := map[string]bool{}
	for _, rec := range recs {
		paths[rec.method+" "+rec.path] = true
		where := fmt.Sprintf("%s %s (%d)", rec.method, rec.path, rec.code)
		secretscan.AssertNone(t, rec.body, always...)
		for name, vals := range rec.header {
			if name == "Set-Cookie" {
				continue // the session token's only legitimate place
			}
			secretscan.AssertNone(t, strings.Join(vals, "\n"), append(always, once...)...)
		}
		// One-time secrets: only in the response that hands them out.
		for _, s := range once {
			allowed := false
			for _, a := range handedOut[rec.path] {
				allowed = allowed || a == s
			}
			if !allowed || rec.code != 200 {
				if len(secretscan.Find(rec.body, s)) > 0 {
					t.Errorf("%s: a one-time secret outside the response that issues it", where)
				}
			}
		}
		assert.Equal(t, "no-store", rec.header.Get("Cache-Control"), where)
	}
	// Every registered route was really called, the authentication routes
	// included, and every error has a code.
	called := map[string]bool{}
	for _, rec := range recs {
		called[endpoint{method: rec.method, path: strings.SplitN(rec.path, "?", 2)[0]}.pattern()] = true
		if rec.code >= 400 {
			var body map[string]any
			require.NoError(t, json.Unmarshal([]byte(rec.body), &body), "%s %s", rec.method, rec.path)
			assert.NotEmpty(t, body["code"], "%s %s (%d) has no error code: %s", rec.method, rec.path, rec.code, rec.body)
			assert.NotEmpty(t, body["error"], "%s %s (%d)", rec.method, rec.path, rec.code)
		}
	}
	for _, p := range e.h.patterns {
		if p != "/api/admin/" {
			assert.True(t, called[p], "%s was not exercised", p)
		}
	}
	_ = paths

	// The audit log and the server log: nothing at all, one-time secrets included.
	everything := append(always, once...)
	rows := e.st.auditRows()
	require.Greater(t, len(rows), 40)
	for _, row := range rows {
		secretscan.AssertNone(t, row, everything...)
		secretscan.AssertNone(t, []string{row.Action, row.Object, row.Reason, row.ActorName, row.UA}, everything...)
	}
	secretscan.AssertNone(t, e.logText(), everything...)
	// The sealed credentials themselves stay inside the store.
	for _, id := range []int64{v2, v3} {
		if tg, has := e.st.target(id); has {
			for _, blob := range [][]byte{tg.CommunityEnc, tg.V3AuthPassEnc, tg.V3PrivPassEnc} {
				if len(blob) > 0 {
					for _, rec := range recs {
						assert.NotContains(t, rec.body, base64.StdEncoding.EncodeToString(blob))
					}
				}
			}
		}
	}
}

// The scan above is only worth something if it would notice a leak.
func TestNoSecretsScanDetects(t *testing.T) {
	assert.NotEmpty(t, secretscan.Find(`{"error":"bad community comm-Secret-7f3a"}`, secCommunity))
	assert.NotEmpty(t, secretscan.Find(map[string]any{"diff": map[string]any{"snmp": map[string]any{"community": secCommunity}}}, secCommunity))
	assert.Empty(t, secretscan.Find(`{"community":"set"}`, secCommunity))
}

// A validation message that quotes input cannot bloat the audit log, and
// the audit reason of an unexpected error is generic.
func TestAuditReasonBounded(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()
	r := c.do("POST", "/api/admin/retention", map[string]any{"series": strings.Repeat("é", 4000), "retention": "3d"})
	require.Equal(t, http.StatusBadRequest, r.code, r.raw[:min(len(r.raw), 200)])
	row := e.lastAudit(actRetentionSet)
	assert.Equal(t, resFailure, row.Result)
	assert.LessOrEqual(t, len(row.Reason), maxReason+len("…"))
	assert.True(t, utf8.ValidString(row.Reason))
	assert.Equal(t, "retention", row.Object, "an unknown series is not taken into the object")
	assert.Equal(t, "internal error", failureReason(errFake))
}

// A locked account is visible as such, enabling it does not unlock it (the
// response says so), and unlocking is an audited action of its own.
func TestUserLockedAndUnlock(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()
	bob := e.addUser("bob", goodPW, false)
	up := func(rest string) string { return "/api/admin/users/" + strconv.FormatInt(bob, 10) + rest }
	e.st.mutate(bob, func(u *store.AdminUser) {
		u.Locked, u.FailedCount, u.NextAllowedNs, u.Disabled = true, 50, e.clock.Now().Add(time.Hour).UnixNano(), true
	})

	r := c.do("GET", "/api/admin/users", nil)
	require.Equal(t, 200, r.code, r.raw)
	users := list(t, r.body["users"])
	assert.Equal(t, false, obj(t, users[0])["locked"])
	assert.Equal(t, true, obj(t, users[1])["locked"])
	assert.NotContains(t, r.raw, "failed_count")

	// Enable lifts the disable only, and says that the lock remains.
	r = c.do("POST", up("/enable"), nil, withUA)
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, false, r.body["disabled"])
	assert.Equal(t, true, r.body["locked"])
	assert.Equal(t, adminsvc.NoticeStillLocked, r.str("notice"))
	assert.True(t, e.st.user(bob).Locked)
	assert.Equal(t, map[string]any{"disabled": map[string]any{"from": true, "to": false}}, e.outcome(actUserEnable, "alice").Diff)
	lc := e.client()
	lc.start()
	assert.Equal(t, http.StatusUnauthorized, lc.login("bob", goodPW).code, "still locked")

	r = c.do("POST", up("/unlock"), nil, withUA)
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, false, r.body["locked"])
	assert.NotContains(t, r.body, "notice")
	u := e.st.user(bob)
	assert.False(t, u.Locked)
	assert.Zero(t, u.FailedCount)
	assert.Zero(t, u.NextAllowedNs)
	row := e.outcome(actUserUnlock, "alice")
	assert.Equal(t, "user:bob", row.Object)
	assert.Equal(t, resSuccess, row.Result)
	assert.Equal(t, map[string]any{"locked": map[string]any{"from": true, "to": false}}, row.Diff)
	lc = e.client()
	lc.start()
	assert.Equal(t, 200, lc.login("bob", goodPW).code)

	// Unlock does not enable; an enabled, unlocked account gets no notice.
	e.st.mutate(bob, func(u *store.AdminUser) { u.Locked, u.Disabled = true, true })
	r = c.do("POST", up("/unlock"), nil)
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, true, r.body["disabled"])
	r = c.do("POST", up("/enable"), nil)
	require.Equal(t, 200, r.code, r.raw)
	assert.NotContains(t, r.body, "notice")
	assert.Equal(t, http.StatusNotFound, c.do("POST", "/api/admin/users/4242/unlock", nil).code)
	assert.Equal(t, http.StatusBadRequest, c.do("POST", up("/unlock"), map[string]any{"force": true}).code)
}

// Creating a user and setting another user's password need
// the acting admin's current password (and TOTP code). A wrong or missing
// one is the generic credential failure, counted against the actor.
func TestUserManagementNeedsReauthentication(t *testing.T) {
	e := newEnv(t)
	c, alice := e.admin()
	bob := e.addUser("bob", goodPW, false)
	bobPHC := e.st.user(bob).PHC
	create := func(extra map[string]any) resp {
		body := map[string]any{"username": "mallory", "password": newUserPW}
		for k, v := range extra {
			body[k] = v
		}
		return c.do("POST", "/api/admin/users", body, withUA)
	}
	setPW := func(extra map[string]any) resp {
		body := map[string]any{"password": newUserPW}
		for k, v := range extra {
			body[k] = v
		}
		return c.do("POST", fmt.Sprintf("/api/admin/users/%d/password", bob), body, withUA)
	}
	users := func() int {
		e.st.mu.Lock()
		defer e.st.mu.Unlock()
		return len(e.st.users)
	}

	failures := 0
	for name, try := range map[string]func() resp{
		"create without password":   func() resp { return create(nil) },
		"create with wrong one":     func() resp { return create(map[string]any{"current_password": otherPW}) },
		"create with the new one":   func() resp { return create(map[string]any{"current_password": newUserPW}) },
		"password without password": func() resp { return setPW(nil) },
		"password with wrong one":   func() resp { return setPW(map[string]any{"current_password": otherPW}) },
	} {
		e.clock.Advance(time.Hour) // past the growing delay; the session is renewed below
		c = e.loggedInKeep("alice", goodPW, alice)
		before := e.st.user(alice).FailedCount
		r := try()
		require.Equal(t, http.StatusUnauthorized, r.code, "%s: %s", name, r.raw)
		assert.Equal(t, "invalid_credentials", r.str("code"), name)
		assert.Equal(t, errInvalid, r.str("error"), name)
		assert.Equal(t, before+1, e.st.user(alice).FailedCount, "%s: counted against the actor", name)
		failures++
	}
	assert.Equal(t, 2, users(), "nobody was created")
	assert.Equal(t, bobPHC, e.st.user(bob).PHC, "no password was set")
	row := e.lastAudit(actUserSetPassword)
	assert.Equal(t, resFailure, row.Result)
	assert.Equal(t, "wrong current password", row.Reason)
	assert.Equal(t, "alice", row.ActorName)
	assert.Equal(t, failures, e.st.user(alice).FailedCount)

	// Inside the delay even the right password is refused, unverified.
	r := create(map[string]any{"current_password": goodPW})
	require.Equal(t, http.StatusUnauthorized, r.code, r.raw)
	assert.Equal(t, 2, users())

	// With the right password it works, and the counter is cleared.
	e.clock.Advance(time.Hour)
	c = e.loggedInKeep("alice", goodPW, alice)
	r = create(map[string]any{"current_password": goodPW})
	require.Equal(t, http.StatusCreated, r.code, r.raw)
	assert.Zero(t, e.st.user(alice).FailedCount)
	r = setPW(map[string]any{"current_password": goodPW})
	require.Equal(t, 200, r.code, r.raw)
	assert.NotEqual(t, bobPHC, e.st.user(bob).PHC)
	audit := jsonText(t, e.st.auditRows())
	assert.NotContains(t, audit, goodPW)
	assert.NotContains(t, audit, otherPW)
	assert.NotContains(t, e.logText(), goodPW)

	// With two-factor authentication the code is needed as well, once.
	key, _ := enrolTOTP(t, e, c, goodPW)
	e.clock.Advance(time.Minute)
	r = c.do("POST", "/api/admin/users", map[string]any{"username": "dave", "password": newUserPW, "current_password": goodPW})
	require.Equal(t, http.StatusUnauthorized, r.code, "no code: %s", r.raw)
	e.clock.Advance(time.Minute)
	r = c.do("POST", "/api/admin/users", map[string]any{"username": "dave", "password": newUserPW, "current_password": goodPW, "code": "000000"})
	require.Equal(t, http.StatusUnauthorized, r.code, r.raw)
	assert.Equal(t, "totp replay or invalid code", e.lastAudit(actUserCreate).Reason)
	e.clock.Advance(time.Minute)
	code := totpCode(key, e.clock.Now())
	r = c.do("POST", "/api/admin/users", map[string]any{"username": "dave", "password": newUserPW, "current_password": goodPW, "code": code})
	require.Equal(t, http.StatusCreated, r.code, r.raw)
	r = c.do("POST", "/api/admin/users", map[string]any{"username": "erin", "password": newUserPW, "current_password": goodPW, "code": code})
	require.Equal(t, http.StatusUnauthorized, r.code, "a code is accepted once: %s", r.raw)
}

// A server PATCH is based on a version; a stale one changes nothing.
func TestServerPatchNeedsCurrentVersion(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()
	id := e.createServer(c, "ntp.example", "A")
	get := func() resp {
		r := c.do("GET", srvPath(id, ""), nil)
		require.Equal(t, 200, r.code, r.raw)
		return r
	}
	v1 := get().str("version")
	require.Len(t, v1, 16)
	assert.Equal(t, v1, obj(t, list(t, c.do("GET", "/api/admin/servers", nil).body["servers"])[0])["version"])

	// Missing: 400. (The explicit empty version keeps the test client from adding one.)
	r := c.do("PATCH", srvPath(id, ""), map[string]any{"label": "B", "version": ""})
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	assert.Contains(t, obj(t, r.body["fields"]), "version")

	// Two administrators read the same version; the second write loses.
	r = c.do("PATCH", srvPath(id, ""), map[string]any{"label": "First", "version": v1})
	require.Equal(t, 200, r.code, r.raw)
	v2 := r.str("version")
	assert.NotEqual(t, v1, v2)
	r = c.do("PATCH", srvPath(id, ""), map[string]any{"description": "second", "version": v1}, withUA)
	require.Equal(t, http.StatusConflict, r.code, r.raw)
	assert.Equal(t, "version_mismatch", r.str("code"))
	sv, _ := e.st.server(id)
	assert.Equal(t, "First", sv.Label)
	assert.Empty(t, sv.Description)
	row := e.outcome(actServerUpdate, "alice")
	assert.Equal(t, resFailure, row.Result)
	assert.Empty(t, row.Diff)

	// If-Match works as well; the KoD state and the SNMP block do not
	// change the version, a real edit does.
	e.st.setKoD(id, 8, "active")
	ok := c.do("PUT", srvPath(id, "/snmp"), map[string]any{"enabled": true, "version": "2c", "community": secCommunity})
	require.Equal(t, 200, ok.code, ok.raw)
	assert.Equal(t, v2, get().str("version"))
	r = c.do("PATCH", srvPath(id, ""), map[string]any{"description": "second", "version": ""},
		func(r *http.Request) { r.Header.Set("If-Match", `"`+v2+`"`) })
	require.Equal(t, http.StatusBadRequest, r.code, "an explicit empty version in the body wins: %s", r.raw)
	r = c.do("PATCH", srvPath(id, ""), rawBody(`{"description":"second"}`),
		func(r *http.Request) { r.Header.Set("If-Match", `"`+v2+`"`) })
	require.Equal(t, 200, r.code, r.raw)
	assert.NotEqual(t, v2, r.str("version"))

	// The check holds under the update's own lock: a change that lands
	// between the handler's read and its write is still caught.
	v3 := r.str("version")
	once := true
	e.st.dom.beforeUpdateServer = func() {
		if once {
			once = false
			sv := e.st.dom.servers[id]
			sv.Label = "changed underneath"
			e.st.dom.servers[id] = sv
		}
	}
	r = c.do("PATCH", srvPath(id, ""), map[string]any{"description": "third", "version": v3})
	require.Equal(t, http.StatusConflict, r.code, r.raw)
	assert.Equal(t, "version_mismatch", r.str("code"))
	sv, _ = e.st.server(id)
	assert.Equal(t, "changed underneath", sv.Label)
	assert.Equal(t, "second", sv.Description)
}

// Changing the SNMP port sends the credentials to another agent, so they
// must be entered again, like after a host change.
func TestSNMPPortChangeNeedsCredentials(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()
	id := e.createServer(c, "ntp.example", "A")
	r := c.do("PUT", srvPath(id, "/snmp"), map[string]any{"enabled": true, "version": "2c", "community": secCommunity})
	require.Equal(t, 200, r.code, r.raw)
	before, _ := e.st.target(id)

	r = c.do("PUT", srvPath(id, "/snmp"), map[string]any{"enabled": true, "version": "2c", "port": 1161})
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	assert.Contains(t, obj(t, r.body["fields"])["snmp.community"], "entered again")
	after, _ := e.st.target(id)
	assert.Equal(t, before, after)

	r = c.do("PUT", srvPath(id, "/snmp"), map[string]any{"enabled": true, "version": "2c", "port": 1161, "community": secCommunity})
	require.Equal(t, 200, r.code, r.raw)
	// The same port again: kept.
	r = c.do("PUT", srvPath(id, "/snmp"), map[string]any{"enabled": true, "version": "2c", "port": 1161, "interval_s": 30})
	require.Equal(t, 200, r.code, r.raw)
}

// A form gets every invalid field back at once.
func TestValidationReportsAllFields(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()
	r := c.do("POST", "/api/admin/servers", map[string]any{"host": "http://x", "port": 70000, "label": "", "interval_s": 65,
		"limits": map[string]any{"temp_c": 9999}})
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	fields := obj(t, r.body["fields"])
	for _, f := range []string{"host", "port", "label", "interval_s"} {
		assert.Contains(t, fields, f)
	}
	assert.GreaterOrEqual(t, len(fields), 5, r.raw)
	assert.Contains(t, e.lastAudit(actServerCreate).Reason, "port")

	id := e.createServer(c, "ntp.example", "A")
	r = c.do("PUT", srvPath(id, "/snmp"), map[string]any{"enabled": true, "version": "3", "port": 70000, "interval_s": 5,
		"profile": "nope", "v3_user": "", "v3_auth_proto": "MD5", "v3_auth_pass": "short", "v3_priv_proto": "AES"})
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	fields = obj(t, r.body["fields"])
	for _, f := range []string{"snmp.port", "snmp.interval_s", "snmp.profile", "snmp.v3_user", "snmp.v3_auth_proto", "snmp.v3_auth_pass", "snmp.v3_priv_pass"} {
		assert.Contains(t, fields, f, r.raw)
	}
	assert.NotContains(t, r.raw, `"short"`)
	r = c.do("POST", "/api/admin/links", map[string]any{"title": "", "url": "javascript:x"})
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	assert.Len(t, obj(t, r.body["fields"]), 2)
}

// A long text is recorded in the audit log by length and hash, not in full.
func TestLongTextAuditedByHash(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()
	short, long := "# Short", strings.TrimSpace(strings.Repeat("lorem ipsum ", 400))
	r := c.do("POST", "/api/admin/texts", map[string]any{"markdown": short})
	require.Equal(t, http.StatusCreated, r.code, r.raw)
	id := idOf(t, r)
	assert.Equal(t, map[string]any{"from": nil, "to": short}, e.lastAudit(actTextCreate).Diff["markdown"])

	r = c.do("PUT", fmt.Sprintf("/api/admin/texts/%d", id), map[string]any{"markdown": long})
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, long, r.str("markdown"), "the response is the text itself")
	sum := sha256.Sum256([]byte(long))
	marker := fmt.Sprintf("[%d bytes, sha256 %x]", len(long), sum)
	assert.Equal(t, map[string]any{"from": short, "to": marker}, e.lastAudit(actTextUpdate).Diff["markdown"])
	assert.Less(t, len(jsonText(t, e.lastAudit(actTextUpdate).Diff)), 300)
	// Another long text is still a visible change.
	r = c.do("PUT", fmt.Sprintf("/api/admin/texts/%d", id), map[string]any{"markdown": long + "!"})
	require.Equal(t, 200, r.code, r.raw)
	d := obj(t, e.lastAudit(actTextUpdate).Diff["markdown"])
	assert.Equal(t, marker, d["from"])
	assert.NotEqual(t, marker, d["to"])
}

// A retention change whose apply and undo both failed is the one failure
// that does not mean "nothing changed"; response and audit say so in fixed
// words, with the request id.
func TestRetentionInconsistentIsReported(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()
	e.st.dom.retentionErr = fmt.Errorf("%w (series ntp_request; apply: pq: host 10.1.2.3 gone; undo: timeout)", store.ErrRetentionInconsistent)
	r := c.do("POST", "/api/admin/retention", map[string]any{"series": "ntp_request", "retention": "3d", "confirm": true}, withUA)
	require.Equal(t, http.StatusInternalServerError, r.code, r.raw)
	assert.Equal(t, "retention_inconsistent", r.str("code"))
	assert.Equal(t, "the retention change failed and could not be fully undone; policies may differ from the setting", r.str("error"))
	assert.NotContains(t, r.raw, "10.1.2.3")
	require.NotEmpty(t, r.str("id"))
	assert.Equal(t, r.hdr.Get("X-Request-ID"), r.str("id"))
	row := e.outcome(actRetentionSet, "alice")
	assert.Equal(t, resFailure, row.Result)
	assert.Equal(t, "failed and could not be fully undone; policies may differ from the setting", row.Reason)
	assert.Equal(t, r.str("id"), row.RequestID)
	assert.Contains(t, e.logText(), "10.1.2.3", "the detail is in the log, under the id")
	assert.Contains(t, e.logText(), r.str("id"))
}

// One retention change is applied at a time; a second one meanwhile is 409.
func TestRetentionAppliesOneAtATime(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	e.st.dom.onSetRetention = func(context.Context) {
		once.Do(func() { close(entered) })
		<-release
	}
	first := make(chan resp, 1)
	c1 := &client{e: e, tok: c.tok, csrf: c.csrf, ip: c.ip}
	go func() {
		first <- c1.do("POST", "/api/admin/retention", map[string]any{"series": "ntp_request", "retention": "3d", "confirm": true})
	}()
	<-entered
	r := c.do("POST", "/api/admin/retention", map[string]any{"series": "host_clock", "retention": "60d", "confirm": true}, withUA)
	require.Equal(t, http.StatusConflict, r.code, r.raw)
	assert.Equal(t, "conflict", r.str("code"))
	assert.Equal(t, "another retention change is running", r.str("error"))
	assert.Equal(t, store.DefaultRetention[store.SeriesHostClock], e.st.retention(store.SeriesHostClock))
	row := e.outcome(actRetentionSet, "alice")
	assert.Equal(t, resFailure, row.Result)
	assert.Equal(t, "another retention change is running", row.Reason)
	// A preview is not held up.
	r = c.do("POST", "/api/admin/retention", map[string]any{"series": "host_clock", "retention": "60d", "preview": true})
	require.Equal(t, 200, r.code, r.raw)
	close(release)
	require.Equal(t, 200, (<-first).code)
	r = c.do("POST", "/api/admin/retention", map[string]any{"series": "host_clock", "retention": "60d", "confirm": true})
	require.Equal(t, 200, r.code, r.raw)

	// The store's own lock (another process holds it) maps the same way.
	e.st.dom.retentionErr = store.ErrRetentionBusy
	r = c.do("POST", "/api/admin/retention", map[string]any{"series": "host_clock", "retention": "30d", "confirm": true})
	require.Equal(t, http.StatusConflict, r.code, r.raw)
	assert.Equal(t, "another retention change is running", r.str("error"))
}

// SNMP credentials are saved only against the server record the
// administrator saw: the PUT names the server's version.
func TestSNMPPutNeedsServerVersion(t *testing.T) {
	e := newEnv(t)
	c, _ := e.admin()
	id := e.createServer(c, "ntp.example", "A")
	version := func() string { return c.do("GET", srvPath(id, ""), nil).str("version") }
	body := func(v any) map[string]any {
		return map[string]any{"enabled": true, "version": "2c", "community": secCommunity, "server_version": v}
	}
	v1 := version()

	// Missing: 400. Unknown server: 404 first.
	r := c.do("PUT", srvPath(id, "/snmp"), body(""))
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	assert.Contains(t, obj(t, r.body["fields"]), "server_version")
	assert.Equal(t, http.StatusNotFound, c.do("PUT", srvPath(999, "/snmp"), body("")).code)

	// The host is changed by someone else after the form was loaded.
	r = c.do("PATCH", srvPath(id, ""), map[string]any{"host": "other.example"})
	require.Equal(t, 200, r.code, r.raw)
	r = c.do("PUT", srvPath(id, "/snmp"), body(v1), withUA)
	require.Equal(t, http.StatusConflict, r.code, r.raw)
	assert.Equal(t, "version_mismatch", r.str("code"))
	_, has := e.st.target(id)
	assert.False(t, has, "no credentials were stored for a host the administrator did not see")
	row := e.outcome(actSNMPSet, "alice")
	assert.Equal(t, resFailure, row.Result)
	assert.Empty(t, row.Diff)

	// With the current version, in the body or as If-Match, it is stored.
	v2 := version()
	r = c.do("PUT", srvPath(id, "/snmp"), body(v2))
	require.Equal(t, 200, r.code, r.raw)
	assert.Equal(t, v2, r.str("version"), "the SNMP block does not change the server's version")
	r = c.do("PUT", srvPath(id, "/snmp"), rawBody(`{"enabled":true,"version":"2c","interval_s":30}`),
		func(r *http.Request) { r.Header.Set("If-Match", `"`+v2+`"`) })
	require.Equal(t, 200, r.code, r.raw)

	// The comparison holds under the store's row lock: a host change that
	// lands between the handler's read and the write is still caught.
	stored, _ := e.st.target(id)
	once := true
	e.st.dom.beforeModifySNMP = func() {
		if once {
			once = false
			sv := e.st.dom.servers[id]
			sv.Host = "raced.example"
			e.st.dom.servers[id] = sv
		}
	}
	r = c.do("PUT", srvPath(id, "/snmp"), map[string]any{"enabled": true, "version": "3", "v3_user": "mon",
		"v3_auth_proto": "SHA256", "v3_auth_pass": secAuthPass, "v3_priv_proto": "AES", "v3_priv_pass": secPrivPass, "server_version": v2})
	require.Equal(t, http.StatusConflict, r.code, r.raw)
	assert.Equal(t, "version_mismatch", r.str("code"))
	after, _ := e.st.target(id)
	assert.Equal(t, stored, after)
}

// For an admin with two-factor authentication the form is validated after
// the password and before the code is consumed: a mistyped form does not
// cost a code, and nothing is validated for someone without the password.
func TestReauthValidatesBeforeConsumingTOTP(t *testing.T) {
	e := newEnv(t)
	c, alice := e.admin()
	bob := e.addUser("bob", goodPW, false)
	key, _ := enrolTOTP(t, e, c, goodPW)
	e.clock.Advance(time.Minute)
	code := totpCode(key, e.clock.Now())
	step := e.st.user(alice).TOTPLastStep

	// Invalid form, right password, right code: 400 with the fields; the
	// code is not consumed and the attempt is not charged.
	r := c.do("POST", "/api/admin/users", map[string]any{"username": "no spaces!", "password": "short", "current_password": goodPW, "code": code}, withUA)
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	assert.Len(t, obj(t, r.body["fields"]), 2)
	assert.Equal(t, step, e.st.user(alice).TOTPLastStep, "the code was not consumed")
	assert.Zero(t, e.st.user(alice).FailedCount)
	assert.Zero(t, e.st.user(alice).NextAllowedNs)
	row := e.outcome(actUserCreate, "alice")
	assert.Equal(t, resFailure, row.Result)
	assert.Contains(t, row.Reason, "username")
	r = c.do("POST", fmt.Sprintf("/api/admin/users/%d/password", bob), map[string]any{"password": "short", "current_password": goodPW, "code": code})
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	r = c.do("POST", "/api/admin/users/4242/password", map[string]any{"password": newUserPW, "current_password": goodPW, "code": code})
	require.Equal(t, http.StatusNotFound, r.code, r.raw)
	r = c.do("POST", fmt.Sprintf("/api/admin/users/%d/password", alice), map[string]any{"password": newUserPW, "current_password": goodPW, "code": code})
	require.Equal(t, http.StatusConflict, r.code, r.raw)
	assert.Equal(t, "self", r.str("code"))
	assert.Equal(t, step, e.st.user(alice).TOTPLastStep)

	// The same code still works for the corrected form.
	r = c.do("POST", "/api/admin/users", map[string]any{"username": "carol", "password": newUserPW, "current_password": goodPW, "code": code})
	require.Equal(t, http.StatusCreated, r.code, r.raw)
	assert.Greater(t, e.st.user(alice).TOTPLastStep, step)

	// Without the password nothing is validated: the same 401 whatever the form.
	e.clock.Advance(time.Minute)
	r = c.do("POST", "/api/admin/users", map[string]any{"username": "no spaces!", "password": "short", "current_password": otherPW, "code": totpCode(key, e.clock.Now())})
	require.Equal(t, http.StatusUnauthorized, r.code, r.raw)
	assert.Equal(t, "invalid_credentials", r.str("code"))
	assert.NotContains(t, r.raw, "fields")
	e.clock.Advance(time.Minute)
	r = c.do("POST", "/api/admin/users/4242/password", map[string]any{"password": newUserPW, "current_password": otherPW})
	require.Equal(t, http.StatusUnauthorized, r.code, "not even whether the id exists: %s", r.raw)

	// A valid form with a wrong code is still a credential failure.
	e.clock.Advance(time.Minute)
	r = c.do("POST", "/api/admin/users", map[string]any{"username": "dave", "password": newUserPW, "current_password": goodPW, "code": "000000"})
	require.Equal(t, http.StatusUnauthorized, r.code, r.raw)
	assert.Equal(t, 3, e.st.user(alice).FailedCount, "two wrong passwords and one wrong code")
}
