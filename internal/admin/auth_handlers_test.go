package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/auth"
	"sixtopia.net/ticktrace/internal/store"
)

func TestLoginWithoutTOTP(t *testing.T) {
	e := newEnv(t)
	id := e.addUser("alice", goodPW, false)
	c := e.client()
	c.start()
	pre := c.tok
	r := c.login("alice", goodPW)
	require.Equal(t, 200, r.code, r.raw)
	require.Equal(t, "full", r.str("stage"))
	require.Equal(t, false, r.body["must_change_password"])
	require.NotEqual(t, pre, c.tok, "the session token rotates at login")
	require.Equal(t, "no-store", r.hdr.Get("Cache-Control"))

	// The pre-session token is dead.
	old := e.client()
	old.tok = pre
	require.Equal(t, http.StatusUnauthorized, old.do("GET", "/api/admin/me", nil).code)

	me := c.do("GET", "/api/admin/me", nil)
	require.Equal(t, 200, me.code, me.raw)
	require.Equal(t, "alice", me.str("username"))
	require.Equal(t, false, me.body["totp_enabled"])
	require.Equal(t, "success", e.lastAudit("login").Result)
	require.Equal(t, id, e.lastAudit("login").ActorID)

	// GET /csrf on a full session returns its token, not a new session.
	tok := c.tok
	r = c.do("GET", "/api/admin/csrf", nil)
	require.Equal(t, "full", r.str("stage"))
	require.Equal(t, tok, c.tok)

	r = c.do("POST", "/api/admin/logout", nil)
	require.Equal(t, 200, r.code, r.raw)
	require.Equal(t, auth.ClearSiteDataValue, r.hdr.Get("Clear-Site-Data"))
	require.Empty(t, c.tok)
	c.tok = tok
	require.Equal(t, http.StatusUnauthorized, c.do("GET", "/api/admin/me", nil).code)
	require.Equal(t, "success", e.lastAudit("logout").Result)
}

// Login needs the pre-session's CSRF token and a same-origin request; a
// rejection is audited.
func TestLoginCSRF(t *testing.T) {
	e := newEnv(t)
	e.addUser("alice", goodPW, false)

	c := e.client()
	r := c.login("alice", goodPW) // no pre-session at all
	require.Equal(t, http.StatusForbidden, r.code)
	require.Equal(t, "no session", e.lastAudit("csrf_reject").Reason)

	c.start()
	good := c.csrf
	c.csrf = ""
	require.Equal(t, http.StatusForbidden, c.login("alice", goodPW).code)
	require.Equal(t, "missing csrf token", e.lastAudit("csrf_reject").Reason)
	c.csrf = strings.Repeat("A", len(good))
	require.Equal(t, http.StatusForbidden, c.login("alice", goodPW).code)
	require.Equal(t, "invalid csrf token", e.lastAudit("csrf_reject").Reason)
	c.csrf = good
	r = c.do("POST", "/api/admin/login", map[string]string{"username": "alice", "password": goodPW},
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") })
	require.Equal(t, http.StatusForbidden, r.code)
	require.Equal(t, "cross-origin request", e.lastAudit("csrf_reject").Reason)
	require.Equal(t, "198.51.100.10", e.lastAudit("csrf_reject").IP.String())

	// A cross-site page cannot mint a pre-session either.
	x := e.client()
	r = x.do("GET", "/api/admin/csrf", nil, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") })
	require.Equal(t, http.StatusForbidden, r.code)

	// A non-JSON body is refused before any credential check.
	r = c.do("POST", "/api/admin/login", map[string]string{"username": "alice", "password": goodPW},
		func(r *http.Request) { r.Header.Set("Content-Type", "application/x-www-form-urlencoded") })
	require.Equal(t, http.StatusUnsupportedMediaType, r.code)

	require.Equal(t, 200, c.login("alice", goodPW).code)
}

// Every failure looks the same to the client: unknown user, wrong password,
// disabled account, locked account, throttled account, malformed stored
// hash. The audit log keeps the real reason.
func TestLoginFailuresIndistinguishable(t *testing.T) {
	e := newEnv(t)
	e.addUser("known", goodPW, false)
	dis := e.addUser("disabled", goodPW, false)
	e.st.mutate(dis, func(u *store.AdminUser) { u.Disabled = true })
	lck := e.addUser("locked", goodPW, false)
	e.st.mutate(lck, func(u *store.AdminUser) { u.Locked = true; u.FailedCount = 50 })
	thr := e.addUser("throttled", goodPW, false)
	e.st.mutate(thr, func(u *store.AdminUser) {
		u.FailedCount = 3
		u.NextAllowedNs = e.clock.Now().Add(1000 * time.Hour).UnixNano()
	})
	bad := e.addUser("corrupt", goodPW, false)
	e.st.mutate(bad, func(u *store.AdminUser) { u.PHC = "not-a-phc" })

	cases := []struct{ user, pw, reason string }{
		{"nobody", goodPW, "unknown user"},
		{"in valid", goodPW, "unknown user"},
		{"known", otherPW, "wrong password"},
		{"disabled", goodPW, "account disabled"},
		{"locked", goodPW, "account locked"},
		{"throttled", goodPW, "throttled"},
		{"corrupt", goodPW, "stored hash unusable"},
		{"known", strings.Repeat("x", auth.MaxPasswordBytes+1), "wrong password"},
	}
	var first resp
	for i, tc := range cases {
		e.clock.Advance(time.Hour) // past any delay from the previous case
		c := e.client()
		c.start()
		r := c.login(tc.user, tc.pw)
		require.Equal(t, http.StatusUnauthorized, r.code, tc.user)
		if i == 0 {
			first = r
		}
		require.Equal(t, first.raw, r.raw, tc.user)
		require.Equal(t, first.hdr, r.hdr, tc.user)
		a := e.lastAudit("login")
		require.Equal(t, "failure", a.Result)
		require.Equal(t, tc.reason, a.Reason, tc.user)
		// The pre-session stays usable for another attempt.
		require.NotEmpty(t, c.tok)
	}
	require.Equal(t, `{"code":"invalid_credentials","error":"invalid credentials"}`, strings.TrimSpace(first.raw))
	// A throttled or locked attempt does not verify the password and does
	// not count: the counters are unchanged.
	require.Equal(t, 3, e.st.user(thr).FailedCount)
	require.Equal(t, 50, e.st.user(lck).FailedCount)
	require.Equal(t, 0, e.st.user(dis).FailedCount)
	// Unknown usernames are not written to the audit log (people type
	// passwords into the username field).
	for _, a := range e.st.auditRows() {
		require.NotContains(t, a.ActorName+a.Object, "nobody")
	}
}

// TestLockoutAt50 checks the exponential per-account delay (1 s doubling,
// capped at 15 min) and the lockout at the 50th consecutive failure, with
// the injectable clock.
func TestLockoutAt50(t *testing.T) {
	e := newEnv(t)
	id := e.addUser("alice", goodPW, false)
	c := e.client()
	c.start()
	for i := 1; i <= 50; i++ {
		r := c.login("alice", otherPW)
		require.Equal(t, http.StatusUnauthorized, r.code, "failure %d", i)
		u := e.st.user(id)
		require.Equal(t, i, u.FailedCount)
		want := min(time.Second<<(i-1), 15*time.Minute)
		if i > 20 {
			want = 15 * time.Minute
		}
		require.Equal(t, e.clock.Now().Add(want).UnixNano(), u.NextAllowedNs, "delay after failure %d", i)
		if i < 50 {
			require.False(t, u.Locked)
			// Just before the delay ends even the right password fails and
			// the attempt is not counted. (start keeps the 5-minute
			// pre-session alive.)
			e.clock.Advance(want - time.Millisecond)
			c.start()
			require.Equal(t, http.StatusUnauthorized, c.login("alice", goodPW).code)
			require.Equal(t, "throttled", e.lastAudit("login").Reason)
			require.Equal(t, i, e.st.user(id).FailedCount)
			e.clock.Advance(time.Millisecond)
		}
	}
	u := e.st.user(id)
	require.True(t, u.Locked)
	require.False(t, u.Disabled)
	lock := e.lastAudit("lockout")
	require.Equal(t, id, lock.ActorID)
	require.Equal(t, "failure", lock.Result)

	// Locked: the right password fails, however long one waits.
	e.clock.Advance(24 * time.Hour)
	c.start()
	r := c.login("alice", goodPW)
	require.Equal(t, http.StatusUnauthorized, r.code)
	require.Equal(t, "account locked", e.lastAudit("login").Reason)
}

// A success resets the counter (NIST: disregard earlier failures).
func TestLoginSuccessResetsFailures(t *testing.T) {
	e := newEnv(t)
	id := e.addUser("alice", goodPW, false)
	c := e.client()
	c.start()
	for range 3 {
		c.login("alice", otherPW)
		e.clock.Advance(time.Hour)
		c.start()
	}
	require.Equal(t, 3, e.st.user(id).FailedCount)
	require.Equal(t, 200, c.login("alice", goodPW).code)
	require.Zero(t, e.st.user(id).FailedCount)
	require.Zero(t, e.st.user(id).NextAllowedNs)
}

func TestPerClientRateLimit(t *testing.T) {
	e := newEnv(t, withLimits(auth.RateLimit{Burst: 3, Every: time.Minute, MaxClients: 100},
		auth.RateLimit{Burst: 5, Every: time.Minute, MaxClients: 100}))
	e.addUser("alice", goodPW, false)
	c := e.client()
	c.start()
	for range 3 {
		require.Equal(t, http.StatusUnauthorized, c.login("nobody", otherPW).code)
	}
	r := c.login("alice", goodPW)
	require.Equal(t, http.StatusTooManyRequests, r.code)
	require.Equal(t, "60", r.hdr.Get("Retry-After"))
	require.Equal(t, "rate_limited", e.lastAudit("rate_limited").Action)
	n := len(e.st.auditRows())
	c.login("alice", goodPW)
	require.Len(t, e.st.auditRows(), n, "one audit entry per episode")

	// Another client is unaffected.
	d := e.client()
	d.ip = "203.0.113.5"
	d.start()
	require.Equal(t, 200, d.login("alice", goodPW).code)

	// Pre-session creation has its own bucket.
	x := e.client()
	x.ip = "203.0.113.99"
	for range 5 {
		x.tok = ""
		require.Equal(t, 200, x.do("GET", "/api/admin/csrf", nil).code)
	}
	x.tok = ""
	require.Equal(t, http.StatusTooManyRequests, x.do("GET", "/api/admin/csrf", nil).code)
}

// The bootstrap account (must_change_password) can only change its
// password or log out; every other admin endpoint is 403.
func TestMustChangeGating(t *testing.T) {
	e := newEnv(t)
	e.st.settings["site_title"] = "Orbital Clockworks"
	id := e.addUser("root", "weak-bootstrap-pw", true)
	other := e.loggedIn("root", "weak-bootstrap-pw")
	c := e.client()
	c.start()
	r := c.login("root", "weak-bootstrap-pw")
	require.Equal(t, 200, r.code)
	require.Equal(t, true, r.body["must_change_password"])

	// Who am I works, so the client can route to the forced change.
	me := c.do("GET", "/api/admin/me", nil)
	require.Equal(t, 200, me.code, me.raw)
	require.Equal(t, true, me.body["must_change_password"])
	for _, p := range []struct{ method, path string }{
		{"POST", "/api/admin/sessions/logout-others"},
		{"POST", "/api/admin/totp/enrol/start"},
		{"POST", "/api/admin/totp/disable"},
		{"GET", "/api/admin/nonexistent"},
	} {
		r := c.do(p.method, p.path, map[string]string{})
		require.Equal(t, http.StatusForbidden, r.code, p.path)
		require.Equal(t, "password change required", r.str("error"), p.path)
	}

	change := func(cur, nw string) resp {
		return c.do("POST", "/api/admin/change-password", map[string]string{"current_password": cur, "new_password": nw})
	}
	// Policy with context words, including the site title.
	r = change("weak-bootstrap-pw", "short")
	require.Equal(t, http.StatusBadRequest, r.code)
	require.Equal(t, "too_short", r.str("code"))
	r = change("weak-bootstrap-pw", "Orbital Clockworks 2026")
	require.Equal(t, http.StatusBadRequest, r.code)
	require.Equal(t, "context", r.str("code"))
	r = change("weak-bootstrap-pw", "weak-bootstrap-pw")
	require.Equal(t, http.StatusBadRequest, r.code, "the initial password cannot become the long-term one")
	// Wrong current password: generic failure, counted.
	r = change("nope-nope-nope-nope", goodPW)
	require.Equal(t, http.StatusUnauthorized, r.code)
	require.Equal(t, 1, e.st.user(id).FailedCount)
	e.clock.Advance(2 * time.Second)

	tok := c.tok
	r = change("weak-bootstrap-pw", goodPW)
	require.Equal(t, 200, r.code, r.raw)
	require.NotEqual(t, tok, c.tok, "the session rotates on a password change")
	require.False(t, e.st.user(id).MustChangePassword)
	require.Zero(t, e.st.user(id).FailedCount)
	ok, _, err := auth.NewHasher(testParams, 1).Verify(t.Context(), e.st.user(id).PHC, goodPW)
	require.NoError(t, err)
	require.True(t, ok)
	// Other sessions of the user end.
	require.Equal(t, http.StatusUnauthorized, other.do("GET", "/api/admin/me", nil).code)
	require.Equal(t, 1, e.st.sessionCount(id))
	a := e.lastAudit("password.change")
	require.Equal(t, "success", a.Result)
	require.Equal(t, auth.RedactedValue, a.Diff["phc"])

	require.Equal(t, 200, c.do("GET", "/api/admin/me", nil).code)
}

// enrolTOTP runs the enrolment for a logged-in client and returns the seed
// and the recovery codes.
func enrolTOTP(t *testing.T, e *env, c *client, pw string) ([]byte, []string) {
	t.Helper()
	r := c.do("POST", "/api/admin/totp/enrol/start", map[string]string{"password": otherPW})
	require.Equal(t, http.StatusUnauthorized, r.code, "enrolment needs the current password")
	e.clock.Advance(2 * time.Second)
	r = c.do("POST", "/api/admin/totp/enrol/start", map[string]string{"password": pw})
	require.Equal(t, 200, r.code, r.raw)
	key, err := auth.DecodeTOTPSecret(r.str("secret"))
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(r.str("otpauth_uri"), "otpauth://totp/TickTrace:"), r.str("otpauth_uri"))
	require.Contains(t, r.str("otpauth_uri"), "secret="+r.str("secret"))

	r = c.do("POST", "/api/admin/totp/enrol/confirm", map[string]string{"password": pw, "code": "000000"})
	require.Equal(t, http.StatusUnauthorized, r.code)
	e.clock.Advance(4 * time.Second)
	tok := c.tok
	r = c.do("POST", "/api/admin/totp/enrol/confirm", map[string]string{"password": pw, "code": totpCode(key, e.clock.Now())})
	require.Equal(t, 200, r.code, r.raw)
	require.NotEqual(t, tok, c.tok, "the session rotates on a TOTP change")
	raw, _ := r.body["recovery_codes"].([]any)
	require.Len(t, raw, auth.RecoveryCodeCount)
	var codes []string
	for _, x := range raw {
		codes = append(codes, x.(string))
	}
	return key, codes
}

func TestTOTPEnrolLoginAndReplay(t *testing.T) {
	e := newEnv(t)
	id := e.addUser("alice", goodPW, false)
	c := e.loggedIn("alice", goodPW)
	key, codes := enrolTOTP(t, e, c, goodPW)
	u := e.st.user(id)
	require.NotNil(t, u.TOTPEnc)
	require.Nil(t, u.TOTPPendingEnc)
	require.Equal(t, "success", e.lastAudit("totp.enable").Result)
	me := c.do("GET", "/api/admin/me", nil)
	require.Equal(t, true, me.body["totp_enabled"])
	require.EqualValues(t, 10, me.body["recovery_codes_left"])
	// Enrolling again while enabled is refused.
	require.Equal(t, http.StatusConflict, c.do("POST", "/api/admin/totp/enrol/start", map[string]string{"password": goodPW}).code)

	// Next step: log in with password, then the code.
	e.clock.Advance(30 * time.Second)
	a := e.client()
	a.start()
	r := a.login("alice", goodPW)
	require.Equal(t, 200, r.code)
	require.Equal(t, "totp", r.str("stage"))
	require.Nil(t, r.body["must_change_password"])
	// A pre-session with a user is not a full session: 403 with the stage,
	// so the client knows the login is to be finished, not started.
	half := a.do("GET", "/api/admin/me", nil)
	require.Equal(t, http.StatusForbidden, half.code)
	require.Equal(t, "pre_auth", half.str("code"))
	require.Equal(t, "totp", half.str("stage"))

	b := e.client()
	b.start()
	require.Equal(t, "totp", b.login("alice", goodPW).str("stage"))

	code := totpCode(key, e.clock.Now())
	pre := a.tok
	r = a.do("POST", "/api/admin/login/totp", map[string]string{"code": code})
	require.Equal(t, 200, r.code, r.raw)
	require.Equal(t, "full", r.str("stage"))
	require.NotEqual(t, pre, a.tok)
	require.Equal(t, 200, a.do("GET", "/api/admin/me", nil).code)
	// A full session cannot use the second-factor step.
	require.Equal(t, http.StatusUnauthorized, a.do("POST", "/api/admin/login/totp", map[string]string{"code": code}).code)

	// The same code from another session is a replay.
	r = b.do("POST", "/api/admin/login/totp", map[string]string{"code": code})
	require.Equal(t, http.StatusUnauthorized, r.code)
	require.Equal(t, `{"code":"invalid_credentials","error":"invalid credentials"}`, strings.TrimSpace(r.raw))
	require.Equal(t, "totp replay or invalid code", e.lastAudit("login.totp").Reason)
	require.Equal(t, 1, e.st.user(id).FailedCount, "a TOTP failure counts like a password failure")

	// Recovery code: single use.
	e.clock.Advance(time.Hour)
	b.start()
	require.Equal(t, "totp", b.login("alice", goodPW).str("stage"))
	r = b.do("POST", "/api/admin/login/recovery", map[string]string{"code": strings.ToLower(codes[3])})
	require.Equal(t, 200, r.code, r.raw)
	require.EqualValues(t, 9, r.body["recovery_codes_left"])
	d := e.client()
	d.start()
	require.Equal(t, "totp", d.login("alice", goodPW).str("stage"))
	require.Equal(t, http.StatusUnauthorized, d.do("POST", "/api/admin/login/recovery", map[string]string{"code": codes[3]}).code)
	require.Equal(t, "failure", e.lastAudit("login.recovery").Result)

	// The TOTP and recovery steps need a pre-session with a user.
	x := e.client()
	x.start()
	require.Equal(t, http.StatusUnauthorized, x.do("POST", "/api/admin/login/totp", map[string]string{"code": code}).code)

	// The seed never appears again: not in /me, not in audit or logs.
	for _, row := range e.st.auditRows() {
		require.Empty(t, contains(row.Reason+row.Object+row.ActorName, auth.EncodeTOTPSecret(key), codes[0], goodPW, code))
		for k, v := range row.Diff {
			if s, ok := v.(string); ok {
				require.Empty(t, contains(s, auth.EncodeTOTPSecret(key), codes[0], goodPW), k)
			}
		}
	}
	require.Empty(t, contains(e.logText(), auth.EncodeTOTPSecret(key), codes[0], codes[3], goodPW, otherPW, code, a.tok, a.csrf))
}

// Two sessions submitting the same code at the same time: exactly one wins.
func TestTOTPReplayConcurrent(t *testing.T) {
	e := newEnv(t)
	e.addUser("alice", goodPW, false)
	c := e.loggedIn("alice", goodPW)
	key, _ := enrolTOTP(t, e, c, goodPW)
	e.clock.Advance(60 * time.Second)

	const n = 8
	clients := make([]*client, n)
	for i := range clients {
		clients[i] = e.client()
		clients[i].start()
		require.Equal(t, "totp", clients[i].login("alice", goodPW).str("stage"))
		e.st.mutate(1, func(u *store.AdminUser) { u.FailedCount, u.NextAllowedNs = 0, 0 })
	}
	code := totpCode(key, e.clock.Now())
	codes := make(chan int, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for _, cl := range clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			codes <- cl.do("POST", "/api/admin/login/totp", map[string]string{"code": code}).code
		}()
	}
	close(start)
	wg.Wait()
	close(codes)
	ok := 0
	for c := range codes {
		if c == 200 {
			ok++
		}
	}
	require.Equal(t, 1, ok)
}

func TestTOTPDisable(t *testing.T) {
	e := newEnv(t)
	id := e.addUser("alice", goodPW, false)
	c := e.loggedIn("alice", goodPW)
	key, _ := enrolTOTP(t, e, c, goodPW)
	e.clock.Advance(30 * time.Second)
	r := c.do("POST", "/api/admin/totp/disable", map[string]string{"password": goodPW, "code": "123456"})
	require.Equal(t, http.StatusUnauthorized, r.code)
	e.clock.Advance(2 * time.Second)
	r = c.do("POST", "/api/admin/totp/disable", map[string]string{"password": otherPW, "code": totpCode(key, e.clock.Now())})
	require.Equal(t, http.StatusUnauthorized, r.code)
	e.clock.Advance(4 * time.Second)
	r = c.do("POST", "/api/admin/totp/disable", map[string]string{"password": goodPW, "code": totpCode(key, e.clock.Now())})
	require.Equal(t, 200, r.code, r.raw)
	require.Nil(t, e.st.user(id).TOTPEnc)
	require.Equal(t, "success", e.lastAudit("totp.disable").Result)
	e.clock.Advance(time.Minute)
	d := e.client()
	d.start()
	require.Equal(t, "full", d.login("alice", goodPW).str("stage"))
}

func TestLogoutOthers(t *testing.T) {
	e := newEnv(t)
	id := e.addUser("alice", goodPW, false)
	a := e.loggedIn("alice", goodPW)
	b := e.loggedIn("alice", goodPW)
	c := e.loggedIn("alice", goodPW)
	r := a.do("POST", "/api/admin/sessions/logout-others", nil)
	require.Equal(t, 200, r.code, r.raw)
	require.EqualValues(t, 2, r.body["ended"])
	require.Equal(t, http.StatusUnauthorized, b.do("GET", "/api/admin/me", nil).code)
	require.Equal(t, http.StatusUnauthorized, c.do("GET", "/api/admin/me", nil).code)
	require.Equal(t, 200, a.do("GET", "/api/admin/me", nil).code)
	require.Equal(t, 1, e.st.sessionCount(id))
	require.Equal(t, "success", e.lastAudit("logout_others").Result)
}

// A full session whose account was disabled or locked meanwhile stops
// working at the next request.
func TestSessionOfDisabledAccountEnds(t *testing.T) {
	e := newEnv(t)
	id := e.addUser("alice", goodPW, false)
	c := e.loggedIn("alice", goodPW)
	e.st.mutate(id, func(u *store.AdminUser) { u.Disabled = true })
	require.Equal(t, http.StatusUnauthorized, c.do("GET", "/api/admin/me", nil).code)
	require.Zero(t, e.st.sessionCount(id))
}

// A stored hash with weaker parameters is replaced at login.
func TestRehashOnLogin(t *testing.T) {
	weak := auth.Params{Memory: 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	e := newEnv(t)
	phc, err := auth.NewHasher(weak, 1).Hash(t.Context(), goodPW)
	require.NoError(t, err)
	id := e.st.addUser(store.AdminUser{Username: "alice", PHC: phc, CreatedNs: 1})
	e.loggedIn("alice", goodPW)
	require.NotEqual(t, phc, e.st.user(id).PHC)
	require.False(t, auth.NewHasher(testParams, 1).NeedsRehash(e.st.user(id).PHC))
}

// When the audit row cannot be written for a state change, the request
// fails instead of going unrecorded.
func TestAuditFailureFailsMutation(t *testing.T) {
	e := newEnv(t)
	id := e.addUser("alice", goodPW, false)
	c := e.loggedIn("alice", goodPW)
	e.st.mu.Lock()
	e.st.failErr = errFake
	e.st.mu.Unlock()
	r := c.do("POST", "/api/admin/change-password", map[string]string{"current_password": goodPW, "new_password": otherPW})
	require.Equal(t, http.StatusInternalServerError, r.code)
	ok, _, _ := auth.NewHasher(testParams, 1).Verify(t.Context(), e.st.user(id).PHC, goodPW)
	require.True(t, ok, "the password must not change without an audit entry")
}

func TestUnknownAdminPath(t *testing.T) {
	e := newEnv(t)
	c := e.client()
	r := c.do("GET", "/api/admin/nope", nil)
	require.Equal(t, http.StatusUnauthorized, r.code, "every admin path needs a session first")
	e.addUser("alice", goodPW, false)
	c = e.loggedIn("alice", goodPW)
	r = c.do("GET", "/api/admin/nope", nil)
	require.Equal(t, http.StatusNotFound, r.code)
	require.Equal(t, "application/json", r.hdr.Get("Content-Type"))
}

func TestSweepRemovesExpired(t *testing.T) {
	e := newEnv(t)
	c := e.client()
	c.start()
	e.clock.Advance(auth.PreAuthTimeout + time.Second)
	n, err := e.h.Sweep(t.Context())
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
}

// Forged requests cannot flood the audit log: rejections are audited at
// most 20 at once per client.
func TestCSRFRejectAuditBounded(t *testing.T) {
	e := newEnv(t)
	c := e.client()
	for range 100 {
		r := c.do("POST", "/api/admin/logout", nil, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") })
		require.Equal(t, http.StatusForbidden, r.code)
	}
	require.Len(t, e.st.auditRows(), 20)
	require.Contains(t, e.logText(), "not audited for now")
}

// Parallel wrong attempts cannot outrun the throttle: the attempt is
// claimed (and pre-charged) atomically before the password is verified,
// so of N simultaneous attempts exactly one is verified; the rest are
// refused like any throttled attempt, uncounted.
func TestParallelAttemptsClaimOnce(t *testing.T) {
	e := newEnv(t)
	id := e.addUser("alice", goodPW, false)
	const n = 16
	clients := make([]*client, n)
	for i := range clients {
		clients[i] = e.client()
		clients[i].start()
	}
	run := func(pw string) []int {
		codes := make(chan int, n)
		var wg sync.WaitGroup
		gate := make(chan struct{})
		for _, c := range clients {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-gate
				codes <- c.login("alice", pw).code
			}()
		}
		close(gate)
		wg.Wait()
		close(codes)
		var out []int
		for c := range codes {
			out = append(out, c)
		}
		return out
	}
	verified := func() int {
		k := 0
		for _, a := range e.st.auditRows() {
			if a.Action == actLogin && a.Reason == "wrong password" {
				k++
			}
		}
		return k
	}
	for _, c := range run(otherPW) {
		require.Equal(t, http.StatusUnauthorized, c)
	}
	require.Equal(t, 1, verified(), "exactly one of the parallel attempts is verified")
	require.Equal(t, 1, e.st.user(id).FailedCount)
	require.Equal(t, e.clock.Now().Add(time.Second).UnixNano(), e.st.user(id).NextAllowedNs)

	// At 49 failures, a parallel burst locks the account exactly once; no
	// attempt in flight gets past the lock.
	e.st.mutate(id, func(u *store.AdminUser) { u.FailedCount, u.NextAllowedNs = 49, 0 })
	before := verified()
	for _, c := range run(otherPW) {
		require.Equal(t, http.StatusUnauthorized, c)
	}
	require.Equal(t, before+1, verified())
	require.True(t, e.st.user(id).Locked)
	require.Equal(t, 50, e.st.user(id).FailedCount)
	lockouts := 0
	for _, a := range e.st.auditRows() {
		if a.Action == actLockout {
			lockouts++
		}
	}
	require.Equal(t, 1, lockouts)

	// Even the right password, in parallel, after the lock: nothing.
	for _, c := range run(goodPW) {
		require.Equal(t, http.StatusUnauthorized, c)
	}
}

// The 50th attempt is pre-charged with the lock; if its password is right
// the lock it set is lifted and the counter reset.
func TestCorrectPasswordAtLimitUnlocks(t *testing.T) {
	e := newEnv(t)
	id := e.addUser("alice", goodPW, false)
	e.st.mutate(id, func(u *store.AdminUser) { u.FailedCount = 49 })
	e.loggedIn("alice", goodPW)
	u := e.st.user(id)
	require.False(t, u.Locked)
	require.Zero(t, u.FailedCount)
	require.Zero(t, u.NextAllowedNs)
}

// A correct password with TOTP pending takes back only its own charge:
// earlier failures still count on the code step, and the unknown-user path
// spends the same claim statement as a known account.
func TestPasswordStepKeepsEarlierFailures(t *testing.T) {
	e := newEnv(t)
	id := e.addUser("alice", goodPW, false)
	c := e.loggedIn("alice", goodPW)
	key, _ := enrolTOTP(t, e, c, goodPW)
	_ = key
	e.st.mutate(id, func(u *store.AdminUser) { u.FailedCount, u.NextAllowedNs = 3, 0 })
	e.clock.Advance(time.Minute)
	d := e.client()
	d.start()
	require.Equal(t, "totp", d.login("alice", goodPW).str("stage"))
	require.Equal(t, 3, e.st.user(id).FailedCount)
	require.Zero(t, e.st.user(id).NextAllowedNs, "the code step can follow at once")
	require.Equal(t, http.StatusUnauthorized, d.do("POST", "/api/admin/login/totp", map[string]string{"code": "000000"}).code)
	require.Equal(t, 4, e.st.user(id).FailedCount)

	before := e.st.claims
	x := e.client()
	x.start()
	x.login("nobody", goodPW)
	require.Equal(t, before+1, e.st.claims, "the unknown-user path issues the claim statement too")
}

// Ending an anonymous pre-session writes no audit row.
func TestAnonymousLogoutNotAudited(t *testing.T) {
	e := newEnv(t)
	c := e.client()
	c.start()
	require.Equal(t, 200, c.do("POST", "/api/admin/logout", nil).code)
	require.Empty(t, e.st.auditRows())
}

// A login whose pre-session was consumed by a concurrent request writes a
// failure row, never a success row without a session.
func TestLostSessionRaceAuditsFailure(t *testing.T) {
	e := newEnv(t)
	e.addUser("alice", goodPW, false)
	c := e.client()
	c.start()
	// Simulate the race: the pre-session vanishes after it was loaded.
	tok := c.tok
	e.h.root = e.h.withClientIP(e.h.withSession(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s, _ := auth.SessionFrom(r.Context())
		_ = e.h.sessions.Destroy(r.Context(), s)
		e.h.login(w, r)
	})))
	r := c.login("alice", goodPW)
	require.Equal(t, http.StatusUnauthorized, r.code)
	a := e.lastAudit("login")
	require.Equal(t, "failure", a.Result)
	require.Contains(t, a.Reason, "concurrent")
	for _, row := range e.st.auditRows() {
		require.NotEqual(t, "success", row.Result)
	}
	_ = tok
}

// The sweeper runs once at start, not only after the first interval.
func TestSweeperRunsAtStart(t *testing.T) {
	e := newEnv(t)
	c := e.client()
	c.start()
	e.clock.Advance(auth.PreAuthTimeout + time.Second)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); e.h.RunSweeper(ctx, time.Hour) }()
	require.Eventually(t, func() bool {
		e.st.mu.Lock()
		defer e.st.mu.Unlock()
		return len(e.st.sessions) == 0
	}, 2*time.Second, 5*time.Millisecond)
	cancel()
	<-done
}

// The audit object is bounded: a CSRF reject carries the request path, which
// anyone can make huge.
func TestAuditObjectClipped(t *testing.T) {
	e := newEnv(t)
	c := e.client()
	r := c.do("POST", "/api/admin/"+strings.Repeat("é", 50000), nil)
	require.Equal(t, http.StatusForbidden, r.code)
	row := e.lastAudit("csrf_reject")
	require.LessOrEqual(t, len(row.Object), 256)
	require.True(t, utf8.ValidString(row.Object))
	require.True(t, strings.HasPrefix(row.Object, "POST /api/admin/"))
	var longest int
	for _, ln := range strings.Split(e.log.String(), "\n") {
		if !strings.Contains(ln, `"audit"`) {
			continue
		}
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(ln), &m))
		if o, ok := m["object"].(string); ok && len(o) > longest {
			longest = len(o)
		}
	}
	require.NotZero(t, longest)
	require.LessOrEqual(t, longest, 256)
}

// The same-as-current check compares the NFC forms, which are what is hashed:
// a differently composed spelling of the current password is the same one.
func TestChangePasswordSameAfterNormalisation(t *testing.T) {
	e := newEnv(t)
	pre := "caf\u00e9-violet-anchor-quartz"
	dec := "cafe\u0301-violet-anchor-quartz"
	e.addUser("alice", pre, false)
	c := e.client()
	c.start()
	require.Equal(t, 200, c.login("alice", pre).code)
	r := c.do("POST", "/api/admin/change-password", map[string]string{"current_password": pre, "new_password": dec})
	require.Equal(t, http.StatusBadRequest, r.code, r.raw)
	require.Equal(t, "same_as_current", r.str("code"))
}
