package store

import (
	"context"
	"os"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
)

func sessRow(id string, user int64, created int64, preAuth bool) SessionRow {
	return SessionRow{ID: id, UserID: user, VerifierSHA256: codeHash("v-" + id),
		CreatedNs: created, LastSeenNs: created, CSRF: "csrf-" + id, PreAuth: preAuth}
}

func TestSessionInsertGetTouchDelete(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	u := addTestAdmin(t, s, "alice")

	require.NoError(t, s.InsertSession(ctx, sessRow("s1", u, 100, false)))
	// A pre-auth session for the login form has no user.
	require.NoError(t, s.InsertSession(ctx, sessRow("p1", 0, 100, true)))
	// A full session must name a user (schema CHECK).
	require.Error(t, s.InsertSession(ctx, sessRow("bad", 0, 100, false)))
	require.Error(t, s.InsertSession(ctx, SessionRow{ID: "short", UserID: u, VerifierSHA256: []byte("x"), CSRF: "c"}))

	got, ok, err := s.GetSession(ctx, "s1")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, sessRow("s1", u, 100, false), got)
	got, ok, err = s.GetSession(ctx, "p1")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, int64(0), got.UserID)
	require.True(t, got.PreAuth)
	_, ok, err = s.GetSession(ctx, "nope")
	require.NoError(t, err)
	require.False(t, ok)

	// Touch inside both limits moves last_seen forward, never backwards.
	ok, err = s.TouchSession(ctx, "s1", 200, 50, 50)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = s.TouchSession(ctx, "s1", 150, 50, 50)
	require.NoError(t, err)
	require.True(t, ok)
	got, _, _ = s.GetSession(ctx, "s1")
	require.Equal(t, int64(200), got.LastSeenNs)
	// Idle cutoff after last_seen: refused, row unchanged.
	ok, err = s.TouchSession(ctx, "s1", 900, 201, 0)
	require.NoError(t, err)
	require.False(t, ok)
	// Absolute cutoff after created: refused.
	ok, err = s.TouchSession(ctx, "s1", 900, 0, 101)
	require.NoError(t, err)
	require.False(t, ok)
	got, _, _ = s.GetSession(ctx, "s1")
	require.Equal(t, int64(200), got.LastSeenNs)

	ok, err = s.DeleteSession(ctx, "s1")
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = s.DeleteSession(ctx, "s1")
	require.NoError(t, err)
	require.False(t, ok)
	ok, err = s.TouchSession(ctx, "s1", 300, 0, 0)
	require.NoError(t, err)
	require.False(t, ok)
}

func TestSessionRotateAtomic(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	u := addTestAdmin(t, s, "bob")
	require.NoError(t, s.InsertSession(ctx, sessRow("old", 0, 100, true)))

	ok, err := s.RotateSession(ctx, "old", sessRow("new", u, 200, false))
	require.NoError(t, err)
	require.True(t, ok)
	_, ok, _ = s.GetSession(ctx, "old")
	require.False(t, ok)
	_, ok, _ = s.GetSession(ctx, "new")
	require.True(t, ok)
	// Rotating a session that no longer exists inserts nothing.
	ok, err = s.RotateSession(ctx, "old", sessRow("again", u, 300, false))
	require.NoError(t, err)
	require.False(t, ok)
	_, ok, _ = s.GetSession(ctx, "again")
	require.False(t, ok)

	// Concurrent rotations of one session: exactly one wins.
	require.NoError(t, s.InsertSession(ctx, sessRow("race", u, 100, false)))
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := s.RotateSession(ctx, "race", sessRow("race-"+string(rune('a'+i)), u, 400, false))
			require.NoError(t, err)
			if ok {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	require.Equal(t, 1, wins)
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM admin_session WHERE id LIKE 'race-%'`))
}

func TestSessionDeleteUserAndExpired(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	u := addTestAdmin(t, s, "carol")
	v := addTestAdmin(t, s, "dave")
	require.NoError(t, s.InsertSession(ctx, sessRow("u1", u, 100, false)))
	require.NoError(t, s.InsertSession(ctx, sessRow("u2", u, 100, false)))
	require.NoError(t, s.InsertSession(ctx, sessRow("u3", u, 100, true)))
	require.NoError(t, s.InsertSession(ctx, sessRow("v1", v, 100, false)))

	n, err := s.DeleteUserSessions(ctx, u, "u1")
	require.NoError(t, err)
	require.Equal(t, int64(2), n)
	_, ok, _ := s.GetSession(ctx, "u1")
	require.True(t, ok)
	_, ok, _ = s.GetSession(ctx, "v1")
	require.True(t, ok)
	n, err = s.DeleteUserSessions(ctx, u, "")
	require.NoError(t, err)
	require.Equal(t, int64(1), n)

	// Expiry sweep: idle (last_seen before cutoff), absolute (created
	// before cutoff), pre-auth (created before its own cutoff).
	require.NoError(t, s.InsertSession(ctx, SessionRow{ID: "idle", UserID: v, VerifierSHA256: codeHash("i"), CreatedNs: 500, LastSeenNs: 500, CSRF: "c"}))
	require.NoError(t, s.InsertSession(ctx, SessionRow{ID: "abs", UserID: v, VerifierSHA256: codeHash("a"), CreatedNs: 10, LastSeenNs: 900, CSRF: "c"}))
	require.NoError(t, s.InsertSession(ctx, SessionRow{ID: "pre", VerifierSHA256: codeHash("p"), CreatedNs: 700, LastSeenNs: 900, CSRF: "c", PreAuth: true}))
	require.NoError(t, s.InsertSession(ctx, SessionRow{ID: "live", UserID: v, VerifierSHA256: codeHash("l"), CreatedNs: 800, LastSeenNs: 900, CSRF: "c"}))
	require.NoError(t, s.InsertSession(ctx, SessionRow{ID: "livepre", VerifierSHA256: codeHash("lp"), CreatedNs: 850, LastSeenNs: 900, CSRF: "c", PreAuth: true}))
	_, err = s.pool.Exec(ctx, `DELETE FROM admin_session WHERE id = 'v1'`)
	require.NoError(t, err)
	n, err = s.DeleteExpiredSessions(ctx, 600, 50, 800)
	require.NoError(t, err)
	require.Equal(t, int64(3), n)
	require.Equal(t, 2, count(t, s, `SELECT count(*) FROM admin_session`))
}

// The pool size is set explicitly.
func TestOpenMaxConns(t *testing.T) {
	url := os.Getenv("TICKTRACE_TEST_DB_URL")
	if url == "" {
		t.Skip("TICKTRACE_TEST_DB_URL not set")
	}
	s, err := Open(context.Background(), url, WithMaxConns(3))
	require.NoError(t, err)
	defer s.Close()
	require.Equal(t, int32(3), s.pool.Config().MaxConns)
	_, err = Open(context.Background(), url, WithMaxConns(0))
	require.Error(t, err)
}
