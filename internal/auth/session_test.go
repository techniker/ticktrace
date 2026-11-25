package auth

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/store"
)

// The SQL implementation satisfies the interface.
var _ SessionStore = (*store.Store)(nil)

// memSessions is an in-memory SessionStore with the same semantics as the
// SQL implementation (internal/store/sessions.go, tested against the DB).
type memSessions struct {
	mu   sync.Mutex
	rows map[string]store.SessionRow
}

func newMem() *memSessions { return &memSessions{rows: map[string]store.SessionRow{}} }

func (m *memSessions) InsertSession(_ context.Context, r store.SessionRow) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, dup := m.rows[r.ID]; dup {
		return errors.New("duplicate")
	}
	r.VerifierSHA256 = bytes.Clone(r.VerifierSHA256)
	m.rows[r.ID] = r
	return nil
}

func (m *memSessions) GetSession(_ context.Context, id string) (store.SessionRow, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rows[id]
	return r, ok, nil
}

func (m *memSessions) TouchSession(_ context.Context, id string, nowNs, idleCutNs, absCutNs int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rows[id]
	if !ok || r.LastSeenNs < idleCutNs || r.CreatedNs < absCutNs {
		return false, nil
	}
	r.LastSeenNs = max(r.LastSeenNs, nowNs)
	m.rows[id] = r
	return true, nil
}

func (m *memSessions) DeleteSession(_ context.Context, id string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.rows[id]
	delete(m.rows, id)
	return ok, nil
}

func (m *memSessions) RotateSession(_ context.Context, oldID string, r store.SessionRow) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.rows[oldID]; !ok {
		return false, nil
	}
	delete(m.rows, oldID)
	m.rows[r.ID] = r
	return true, nil
}

func (m *memSessions) DeleteUserSessions(_ context.Context, userID int64, exceptID string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for id, r := range m.rows {
		if r.UserID == userID && id != exceptID {
			delete(m.rows, id)
			n++
		}
	}
	return n, nil
}

func (m *memSessions) DeleteExpiredSessions(_ context.Context, idleCut, absCut, preCut int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for id, r := range m.rows {
		if r.LastSeenNs < idleCut || r.CreatedNs < absCut || (r.PreAuth && r.CreatedNs < preCut) {
			delete(m.rows, id)
			n++
		}
	}
	return n, nil
}

type fakeClock struct{ t time.Time }

func (c *fakeClock) now() time.Time      { return c.t }
func (c *fakeClock) add(d time.Duration) { c.t = c.t.Add(d) }
func newSess() (*Sessions, *memSessions, *fakeClock) {
	st := newMem()
	clk := &fakeClock{t: time.Unix(1_800_000_000, 0)}
	return NewSessions(st, clk.now), st, clk
}

func TestSessionCreateVerify(t *testing.T) {
	ctx := context.Background()
	m, st, _ := newSess()
	tok, s, err := m.Create(ctx, 7, false)
	require.NoError(t, err)
	require.Equal(t, int64(7), s.UserID)
	require.False(t, s.PreAuth)
	require.NotEmpty(t, s.CSRF)

	id, verifier, ok := strings.Cut(tok, ".")
	require.True(t, ok)
	require.Equal(t, s.ID, id)
	raw, err := base64.RawURLEncoding.DecodeString(verifier)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(raw)*8, 160, "verifier must carry >= 160 bits")
	csrf, err := base64.RawURLEncoding.DecodeString(s.CSRF)
	require.NoError(t, err)
	require.GreaterOrEqual(t, len(csrf)*8, 128)

	// Only SHA-256(verifier) is stored; neither the token nor the verifier.
	row := st.rows[id]
	want := sha256.Sum256([]byte(verifier))
	require.Equal(t, want[:], row.VerifierSHA256)
	require.NotContains(t, string(row.VerifierSHA256), verifier)

	got, err := m.Verify(ctx, tok)
	require.NoError(t, err)
	require.Equal(t, s.ID, got.ID)
	require.Equal(t, s.CSRF, got.CSRF)

	// Two tokens never collide.
	tok2, _, err := m.Create(ctx, 7, false)
	require.NoError(t, err)
	require.NotEqual(t, tok, tok2)
}

func TestSessionVerifyRejectsForgedTokens(t *testing.T) {
	ctx := context.Background()
	m, _, _ := newSess()
	tok, s, err := m.Create(ctx, 7, false)
	require.NoError(t, err)
	_, verifier, _ := strings.Cut(tok, ".")
	other := base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{1}, 32))
	for name, bad := range map[string]string{
		"empty":            "",
		"no dot":           s.ID,
		"wrong verifier":   s.ID + "." + other,
		"unknown id":       "AAAAAAAAAAAAAAAAAAAAAA." + verifier,
		"truncated":        tok[:len(tok)-1],
		"extra part":       tok + ".x",
		"padding":          tok + "=",
		"bad chars":        s.ID + "." + strings.Replace(verifier, verifier[:1], "*", 1),
		"verifier only":    "." + verifier,
		"huge":             strings.Repeat("A", 5000) + "." + verifier,
		"id from verifier": verifier + "." + verifier,
	} {
		_, err := m.Verify(ctx, bad)
		require.ErrorIs(t, err, ErrNoSession, name)
	}
}

func TestSessionIdleExpiry(t *testing.T) {
	ctx := context.Background()
	m, st, clk := newSess()
	tok, _, err := m.Create(ctx, 7, false)
	require.NoError(t, err)
	// Activity inside the idle window keeps the session alive well past
	// one idle period.
	for range 5 {
		clk.add(IdleTimeout - time.Second)
		_, err := m.Verify(ctx, tok)
		require.NoError(t, err)
	}
	clk.add(IdleTimeout + time.Nanosecond)
	_, err = m.Verify(ctx, tok)
	require.ErrorIs(t, err, ErrNoSession)
	require.Empty(t, st.rows, "an expired session is deleted on the server")
}

func TestSessionAbsoluteExpiry(t *testing.T) {
	ctx := context.Background()
	m, st, clk := newSess()
	tok, _, err := m.Create(ctx, 7, false)
	require.NoError(t, err)
	for elapsed := time.Duration(0); elapsed < AbsoluteTimeout-20*time.Minute; elapsed += 20 * time.Minute {
		clk.add(20 * time.Minute)
		_, err := m.Verify(ctx, tok)
		require.NoError(t, err)
	}
	clk.t = time.Unix(1_800_000_000, 0).Add(AbsoluteTimeout + time.Nanosecond)
	// Keep the idle timer fresh so only the absolute limit applies.
	id, _, _ := strings.Cut(tok, ".")
	r := st.rows[id]
	r.LastSeenNs = clk.t.UnixNano() - int64(time.Minute)
	st.rows[id] = r
	_, err = m.Verify(ctx, tok)
	require.ErrorIs(t, err, ErrNoSession)
	require.Empty(t, st.rows)
}

func TestSessionPreAuthShortLived(t *testing.T) {
	ctx := context.Background()
	m, _, clk := newSess()
	require.LessOrEqual(t, PreAuthTimeout, 5*time.Minute)
	tok, s, err := m.Create(ctx, 0, true)
	require.NoError(t, err)
	require.True(t, s.PreAuth)
	require.Equal(t, int64(0), s.UserID)
	// Activity does not extend a pre-auth session past its lifetime.
	clk.add(PreAuthTimeout / 2)
	_, err = m.Verify(ctx, tok)
	require.NoError(t, err)
	clk.add(PreAuthTimeout/2 + time.Nanosecond)
	_, err = m.Verify(ctx, tok)
	require.ErrorIs(t, err, ErrNoSession)

	// A full session needs a user.
	_, _, err = m.Create(ctx, 0, false)
	require.Error(t, err)
}

func TestSessionRotate(t *testing.T) {
	ctx := context.Background()
	m, st, clk := newSess()
	// Login: pre-session -> TOTP pending -> full session.
	preTok, pre, err := m.Create(ctx, 0, true)
	require.NoError(t, err)
	clk.add(time.Minute)
	totpTok, totp, err := m.Rotate(ctx, pre, 7, true)
	require.NoError(t, err)
	require.NotEqual(t, pre.ID, totp.ID)
	require.NotEqual(t, pre.CSRF, totp.CSRF)
	_, err = m.Verify(ctx, preTok)
	require.ErrorIs(t, err, ErrNoSession, "the old token dies at rotation")
	clk.add(time.Minute)
	fullTok, full, err := m.Rotate(ctx, totp, 7, false)
	require.NoError(t, err)
	require.False(t, full.PreAuth)
	require.Equal(t, clk.t.UnixNano(), full.CreatedNs, "absolute lifetime starts at full authentication")
	_, err = m.Verify(ctx, totpTok)
	require.ErrorIs(t, err, ErrNoSession)
	_, err = m.Verify(ctx, fullTok)
	require.NoError(t, err)

	// Rotating a stale copy (already rotated) fails and creates nothing.
	_, _, err = m.Rotate(ctx, totp, 7, false)
	require.ErrorIs(t, err, ErrNoSession)
	require.Len(t, st.rows, 1)

	// Password change: a new token, but the absolute lifetime still counts
	// from login.
	clk.add(time.Hour)
	newTok, again, err := m.Rotate(ctx, full, 7, false)
	require.NoError(t, err)
	require.Equal(t, full.CreatedNs, again.CreatedNs)
	_, err = m.Verify(ctx, fullTok)
	require.ErrorIs(t, err, ErrNoSession)
	_, err = m.Verify(ctx, newTok)
	require.NoError(t, err)
}

func TestSessionLogoutAndOthers(t *testing.T) {
	ctx := context.Background()
	m, st, _ := newSess()
	a, sa, _ := m.Create(ctx, 7, false)
	b, _, _ := m.Create(ctx, 7, false)
	c, sc, _ := m.Create(ctx, 8, false)

	n, err := m.DestroyOthers(ctx, sa)
	require.NoError(t, err)
	require.Equal(t, int64(1), n)
	_, err = m.Verify(ctx, b)
	require.ErrorIs(t, err, ErrNoSession)
	_, err = m.Verify(ctx, a)
	require.NoError(t, err)
	_, err = m.Verify(ctx, c)
	require.NoError(t, err)

	require.NoError(t, m.Destroy(ctx, sa))
	_, err = m.Verify(ctx, a)
	require.ErrorIs(t, err, ErrNoSession)

	n, err = m.DestroyUser(ctx, sc.UserID)
	require.NoError(t, err)
	require.Equal(t, int64(1), n)
	require.Empty(t, st.rows)
}

func TestSessionDestroyOthersRefusesPreAuth(t *testing.T) {
	ctx := context.Background()
	m, st, _ := newSess()
	_, _, _ = m.Create(ctx, 7, false)
	_, pre, _ := m.Create(ctx, 0, true)
	_, err := m.DestroyOthers(ctx, pre)
	require.ErrorIs(t, err, ErrNotFull)
	// A pre-auth session that already names a user (TOTP pending) cannot
	// log out that user's full sessions either.
	pre.UserID = 7
	_, err = m.DestroyOthers(ctx, pre)
	require.ErrorIs(t, err, ErrNotFull)
	require.Len(t, st.rows, 2)
}

func TestRequireFull(t *testing.T) {
	require.NoError(t, RequireFull(Session{UserID: 7}))
	require.ErrorIs(t, RequireFull(Session{UserID: 7, PreAuth: true}), ErrNotFull)
	require.ErrorIs(t, RequireFull(Session{PreAuth: true}), ErrNotFull)
	require.ErrorIs(t, RequireFull(Session{}), ErrNotFull)
}

func TestSessionRotateRefusesUserChange(t *testing.T) {
	ctx := context.Background()
	m, st, _ := newSess()
	_, s, _ := m.Create(ctx, 7, false)
	_, _, err := m.Rotate(ctx, s, 8, false)
	require.Error(t, err)
	// The old session is untouched.
	_, ok := st.rows[s.ID]
	require.True(t, ok)
	// A pre-session without a user may become any user's (login).
	_, pre, _ := m.Create(ctx, 0, true)
	_, _, err = m.Rotate(ctx, pre, 8, true)
	require.NoError(t, err)
}

func TestSessionSweep(t *testing.T) {
	ctx := context.Background()
	m, st, clk := newSess()
	_, _, _ = m.Create(ctx, 0, true)
	_, _, _ = m.Create(ctx, 7, false)
	clk.add(PreAuthTimeout + time.Second)
	keep, _, _ := m.Create(ctx, 7, false)
	n, err := m.Sweep(ctx)
	require.NoError(t, err)
	require.Equal(t, int64(1), n, "only the pre-auth session is past its lifetime")
	clk.add(IdleTimeout)
	n, err = m.Sweep(ctx)
	require.NoError(t, err)
	require.Equal(t, int64(1), n)
	_, err = m.Verify(ctx, keep)
	require.NoError(t, err)
	require.Len(t, st.rows, 1)
}

func TestSessionCookie(t *testing.T) {
	ctx := context.Background()
	m, _, _ := newSess()
	tok, _, err := m.Create(ctx, 7, false)
	require.NoError(t, err)
	rec := httptest.NewRecorder()
	SetSessionCookie(rec, tok)
	h := rec.Header().Values("Set-Cookie")
	require.Len(t, h, 1)
	c := h[0]
	require.True(t, strings.HasPrefix(c, "__Host-tt_session="+tok+";"), c)
	for _, attr := range []string{"Path=/", "Secure", "HttpOnly", "SameSite=Strict"} {
		require.Contains(t, c, attr)
	}
	for _, attr := range []string{"Domain", "Max-Age", "Expires"} {
		require.NotContains(t, c, attr, "the session cookie is non-persistent and host-only")
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: SessionCookie, Value: tok})
	got, err := m.FromRequest(ctx, req)
	require.NoError(t, err)
	require.Equal(t, int64(7), got.UserID)
	_, err = m.FromRequest(ctx, httptest.NewRequest(http.MethodGet, "/", nil))
	require.ErrorIs(t, err, ErrNoSession)

	rec = httptest.NewRecorder()
	ClearSessionCookie(rec)
	c = rec.Header().Get("Set-Cookie")
	require.True(t, strings.HasPrefix(c, "__Host-tt_session=;"), c)
	for _, attr := range []string{"Path=/", "Secure", "HttpOnly", "SameSite=Strict", "Max-Age=0"} {
		require.Contains(t, c, attr)
	}
}

func TestSessionContext(t *testing.T) {
	_, ok := SessionFrom(context.Background())
	require.False(t, ok)
	s := Session{ID: "x", UserID: 3}
	got, ok := SessionFrom(WithSession(context.Background(), s))
	require.True(t, ok)
	require.Equal(t, s, got)
}

func TestSessionStringHidesSecrets(t *testing.T) {
	s := Session{ID: "id1", UserID: 3, CSRF: "csrf-secret-value"}
	require.NotContains(t, s.String(), "csrf-secret-value")
	require.NotContains(t, s.String(), "id1")
	require.NotContains(t, fmt.Sprintf("%#v %+v", s, s), "csrf-secret-value")
}

func TestLogoutHeaders(t *testing.T) {
	rec := httptest.NewRecorder()
	WriteLogoutHeaders(rec)
	require.Equal(t, `"cache", "cookies"`, rec.Header().Get("Clear-Site-Data"))
	require.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	require.Contains(t, rec.Header().Get("Set-Cookie"), "__Host-tt_session=;")
}
