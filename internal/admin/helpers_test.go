package admin

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/auth"
	"sixtopia.net/ticktrace/internal/httpsec"
	"sixtopia.net/ticktrace/internal/hwts"
	"sixtopia.net/ticktrace/internal/secret"
	"sixtopia.net/ticktrace/internal/store"
)

const (
	testOrigin = "https://admin.example"
	goodPW     = "violet-anchor-quartz-meadow"
	otherPW    = "copper-lantern-orbit-thistle"
)

// testParams keep argon2id cheap but real; both the login and the dummy
// path use them, so timing comparisons stay meaningful.
var testParams = auth.Params{Memory: 2 * 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}

var errFake = errors.New("fake failure")

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type env struct {
	t      *testing.T
	st     *memStore
	clock  *fakeClock
	h      *Handler
	box    *secret.Box
	log    *bytes.Buffer
	logMu  *sync.Mutex
	prober *fakeProber
	poller *leakyPoller

	recMu sync.Mutex
	rec   []recorded // every response of every client, for the secret scan
}

// recorded is one response as a client received it.
type recorded struct {
	method, path string
	code         int
	body         string
	header       http.Header
}

func (e *env) responses() []recorded {
	e.recMu.Lock()
	defer e.recMu.Unlock()
	return append([]recorded(nil), e.rec...)
}

type envOpt func(*Deps)

func withLimits(authL, sessL auth.RateLimit) envOpt {
	return func(d *Deps) { d.AuthLimit, d.SessionLimit = authL, sessL }
}

func withParams(p auth.Params) envOpt {
	return func(d *Deps) { d.Hasher = auth.NewHasher(p, auth.MaxConcurrentHashes) }
}

// lockedWriter serialises writes to the log buffer.
type lockedWriter struct {
	mu *sync.Mutex
	b  *bytes.Buffer
}

func (w lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func newEnv(t *testing.T, opts ...envOpt) *env {
	t.Helper()
	st := newMemStore()
	clk := &fakeClock{t: time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)}
	box, err := secret.New(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	csrf, err := httpsec.NewCSRF(testOrigin)
	require.NoError(t, err)
	buf := &bytes.Buffer{}
	mu := &sync.Mutex{}
	prober := &fakeProber{}
	poller := &leakyPoller{box: box}
	d := Deps{
		Prober:      prober,
		Poller:      poller,
		APIPoller:   leakyAPIPoller{box: box},
		NetworkMode: "host",
		Interface:   "eth0",
		HWTS: func(string) hwts.Capability {
			return hwts.Capability{Status: hwts.PTPOnly, Detail: "test NIC", Note: hwts.NotUsedNote}
		},
		Store:        st,
		Sessions:     auth.NewSessions(st, clk.Now),
		Hasher:       auth.NewHasher(testParams, auth.MaxConcurrentHashes),
		Box:          box,
		CSRF:         csrf,
		ClientIP:     auth.NewProxyTrust(nil).ClientIP,
		Now:          clk.Now,
		Log:          slog.New(slog.NewJSONHandler(lockedWriter{mu, buf}, nil)),
		PublicOrigin: testOrigin,
		GraphPreview: &fakePreview{png: []byte("\x89PNG\r\n\x1a\n")},
		// Generous per-client limits unless a test checks them.
		AuthLimit:    auth.RateLimit{Burst: 100000, Every: time.Millisecond, MaxClients: 100},
		SessionLimit: auth.RateLimit{Burst: 100000, Every: time.Millisecond, MaxClients: 100},
	}
	for _, o := range opts {
		o(&d)
	}
	h, err := New(d)
	require.NoError(t, err)
	return &env{t: t, st: st, clock: clk, h: h, box: box, log: buf, logMu: mu, prober: prober, poller: poller}
}

func (e *env) logText() string {
	e.logMu.Lock()
	defer e.logMu.Unlock()
	return e.log.String()
}

// addUser stores an account with password pw.
func (e *env) addUser(name, pw string, mustChange bool) int64 {
	e.t.Helper()
	phc, err := auth.NewHasher(testParams, 1).Hash(context.Background(), pw)
	require.NoError(e.t, err)
	return e.st.addUser(store.AdminUser{Username: name, PHC: phc, MustChangePassword: mustChange, CreatedNs: 1})
}

// client is a browser stand-in: it keeps the session cookie and the CSRF
// token and sends same-origin Fetch Metadata.
type client struct {
	e    *env
	tok  string
	csrf string
	ip   string
}

func (e *env) client() *client { return &client{e: e, ip: "198.51.100.10"} }

// rawBody is a request body sent as it is (for malformed JSON).
type rawBody string

type resp struct {
	code int
	body map[string]any
	raw  string
	hdr  http.Header
}

func (r resp) str(k string) string { s, _ := r.body[k].(string); return s }

// withVersion adds the server version a server PATCH ("version") or SNMP
// PUT ("server_version") must carry, read with a GET of the server as a
// browser would have, unless the body names one itself.
func (c *client) withVersion(serverPath, _ string, field string, body any) any {
	var fields map[string]any
	switch b := body.(type) {
	case map[string]any:
		fields = b
	case json.RawMessage:
		if json.Unmarshal(b, &fields) != nil {
			return body
		}
	default:
		return body
	}
	if _, has := fields[field]; has {
		return body
	}
	cur := c.do("GET", serverPath, nil)
	if cur.code != 200 {
		return body
	}
	out := map[string]any{field: cur.str("version")}
	for k, v := range fields {
		out[k] = v
	}
	return out
}

func (c *client) do(method, path string, body any, mods ...func(*http.Request)) resp {
	c.e.t.Helper()
	if method == "PATCH" && strings.HasPrefix(path, "/api/admin/servers/") {
		body = c.withVersion(path, path, "version", body)
	}
	// A graph PATCH and a rename carry the graph's version the same way.
	if method == "PATCH" && strings.HasPrefix(path, "/api/admin/graphs/") {
		body = c.withVersion(path, path, "version", body)
	}
	if method == "POST" && strings.HasPrefix(path, "/api/admin/graphs/") && strings.HasSuffix(path, "/rename") {
		body = c.withVersion(strings.TrimSuffix(path, "/rename"), path, "version", body)
	}
	if method == "PUT" && strings.HasPrefix(path, "/api/admin/servers/") && strings.HasSuffix(path, "/snmp") {
		body = c.withVersion(strings.TrimSuffix(path, "/snmp"), path, "server_version", body)
	}
	if method == "PUT" && strings.HasPrefix(path, "/api/admin/servers/") && strings.HasSuffix(path, "/api") {
		body = c.withVersion(strings.TrimSuffix(path, "/api"), path, "server_version", body)
	}
	var rd *bytes.Reader
	if raw, ok := body.(rawBody); ok {
		rd = bytes.NewReader([]byte(raw))
	} else if body != nil {
		b, err := json.Marshal(body)
		require.NoError(c.e.t, err)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, testOrigin+path, rd)
	req.RemoteAddr = c.ip + ":40000"
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.tok != "" {
		req.AddCookie(&http.Cookie{Name: auth.SessionCookie, Value: c.tok})
	}
	if c.csrf != "" {
		req.Header.Set(httpsec.CSRFHeader, c.csrf)
	}
	for _, m := range mods {
		m(req)
	}
	rec := httptest.NewRecorder()
	c.e.h.ServeHTTP(rec, req)
	for _, ck := range rec.Result().Cookies() {
		if ck.Name == auth.SessionCookie {
			if ck.MaxAge < 0 || ck.Value == "" {
				c.tok = ""
			} else {
				c.tok = ck.Value
			}
		}
	}
	out := resp{code: rec.Code, raw: rec.Body.String(), hdr: rec.Header()}
	c.e.recMu.Lock()
	c.e.rec = append(c.e.rec, recorded{method: method, path: path, code: rec.Code, body: out.raw, header: rec.Header().Clone()})
	c.e.recMu.Unlock()
	_ = json.Unmarshal(rec.Body.Bytes(), &out.body)
	if t := out.str("csrf"); t != "" {
		c.csrf = t
	}
	return out
}

// start fetches the login pre-session and its CSRF token.
func (c *client) start() {
	c.e.t.Helper()
	r := c.do("GET", "/api/admin/csrf", nil)
	require.Equal(c.e.t, 200, r.code, r.raw)
	require.NotEmpty(c.e.t, c.csrf)
	require.NotEmpty(c.e.t, c.tok)
}

func (c *client) login(user, pw string) resp {
	return c.do("POST", "/api/admin/login", map[string]string{"username": user, "password": pw})
}

// loggedIn returns a client with a full session for user/pw (no TOTP).
func (e *env) loggedIn(user, pw string) *client {
	e.t.Helper()
	c := e.client()
	c.start()
	r := c.login(user, pw)
	require.Equal(e.t, 200, r.code, r.raw)
	require.Equal(e.t, "full", r.str("stage"))
	return c
}

// loggedInKeep is loggedIn for an account whose failure counter the test
// is watching: a login success would reset it, so it is put back.
func (e *env) loggedInKeep(user, pw string, id int64) *client {
	e.t.Helper()
	u := e.st.user(id)
	c := e.loggedIn(user, pw)
	e.st.mutate(id, func(x *store.AdminUser) { x.FailedCount, x.NextAllowedNs = u.FailedCount, 0 })
	return c
}

// totpCode computes the RFC 6238 code for t (independently of package auth).
func totpCode(key []byte, t time.Time) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(t.Unix()/30))
	m := hmac.New(sha1.New, key)
	m.Write(msg[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	v := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", v%1000000)
}

func (e *env) lastAudit(action string) store.AuditRow {
	e.t.Helper()
	rows := e.st.auditRows()
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i].Action == action {
			return rows[i]
		}
	}
	e.t.Fatalf("no audit row %q in %v", action, actions(rows))
	return store.AuditRow{}
}

func actions(rows []store.AuditRow) []string {
	var out []string
	for _, r := range rows {
		out = append(out, r.Action+"/"+r.Result+"/"+r.Reason)
	}
	return out
}

func ip(s string) netip.Addr { return netip.MustParseAddr(s) }

func contains(hay string, needles ...string) string {
	for _, n := range needles {
		if n != "" && strings.Contains(hay, n) {
			return n
		}
	}
	return ""
}
