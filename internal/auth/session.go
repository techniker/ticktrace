package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"sixtopia.net/ticktrace/internal/store"
)

// Session lifetimes, enforced on the server (the cookie itself is
// non-persistent and carries no expiry).
//
//   - IdleTimeout and AbsoluteTimeout sit inside NIST SP 800-63B-4 AAL2
//     (inactivity <= 1 h, overall <= 24 h) and OWASP's 15-30 min idle range
//     for low-risk applications. The absolute lifetime counts from full
//     authentication; a rotation on password or TOTP change keeps it.
//   - PreAuthTimeout bounds the pre-session that carries the CSRF token for
//     the login form and the TOTP step. Activity does not extend it: a login
//     has to be completed within 5 minutes of opening the form.
const (
	IdleTimeout     = 30 * time.Minute
	AbsoluteTimeout = 12 * time.Hour
	PreAuthTimeout  = 5 * time.Minute
)

// SessionCookie is the session cookie's name. The __Host- prefix makes
// browsers accept it only with Secure, Path=/ and no Domain.
const SessionCookie = "__Host-tt_session"

const (
	idBytes       = 16 // 128-bit id: the lookup key, not a secret by itself
	verifierBytes = 32 // 256-bit verifier (>= 160 bits, OWASP)
	csrfBytes     = 32
	// maxTokenLen bounds the work done on a presented token.
	maxTokenLen = 128
)

var tokenB64 = base64.RawURLEncoding

var (
	encIDLen       = tokenB64.EncodedLen(idBytes)
	encVerifierLen = tokenB64.EncodedLen(verifierBytes)
)

// ErrNoSession is returned for a missing, malformed, unknown, expired or
// otherwise invalid session token. Callers learn nothing more on purpose.
var ErrNoSession = errors.New("auth: no valid session")

// ErrNotFull is returned when a fully authenticated session is required
// and the session is a pre-session (login form or pending TOTP step).
var ErrNotFull = errors.New("auth: session is not fully authenticated")

// RequireFull returns ErrNotFull unless s is a fully authenticated session
// with a user. Every admin read and mutation must pass it.
func RequireFull(s Session) error {
	if s.PreAuth || s.UserID == 0 {
		return ErrNotFull
	}
	return nil
}

// SessionStore is the persistence the session manager needs
// (implemented by *store.Store).
type SessionStore interface {
	InsertSession(ctx context.Context, r store.SessionRow) error
	GetSession(ctx context.Context, id string) (store.SessionRow, bool, error)
	TouchSession(ctx context.Context, id string, nowNs, idleCutNs, absCutNs int64) (bool, error)
	DeleteSession(ctx context.Context, id string) (bool, error)
	RotateSession(ctx context.Context, oldID string, r store.SessionRow) (bool, error)
	DeleteUserSessions(ctx context.Context, userID int64, exceptID string) (int64, error)
	DeleteExpiredSessions(ctx context.Context, idleCutNs, absCutNs, preCutNs int64) (int64, error)
}

// Session is a verified session. UserID is 0 for the pre-session of the
// login form. CSRF is the synchronizer token the client must send back in
// the X-CSRF-Token header; it is a secret like the token itself.
type Session struct {
	ID         string
	UserID     int64
	PreAuth    bool
	CSRF       string
	CreatedNs  int64
	LastSeenNs int64
}

// String hides the id and the CSRF token, so a session printed or logged
// by mistake leaks neither.
func (s Session) String() string {
	return fmt.Sprintf("Session{user:%d pre_auth:%t}", s.UserID, s.PreAuth)
}

// GoString is String, for %#v.
func (s Session) GoString() string { return s.String() }

// LogValue keeps the secrets out of structured logs.
func (s Session) LogValue() slog.Value {
	return slog.GroupValue(slog.Int64("user", s.UserID), slog.Bool("pre_auth", s.PreAuth))
}

// Sessions creates, verifies, rotates and destroys server-side sessions.
// The token handed to the client is "<id>.<verifier>"; the store keeps the
// id and SHA-256(verifier) only, so read access to the database does not
// yield usable tokens. Nothing in here logs a token, verifier or CSRF token.
type Sessions struct {
	st  SessionStore
	now func() time.Time
}

// NewSessions returns a session manager over st; now is the clock (time.Now
// in production, injectable for tests).
func NewSessions(st SessionStore, now func() time.Time) *Sessions {
	return &Sessions{st: st, now: now}
}

func randB64(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b) // never returns an error (crypto/rand docs)
	return tokenB64.EncodeToString(b)
}

func verifierHash(verifier string) []byte {
	h := sha256.Sum256([]byte(verifier))
	return h[:]
}

// newRow returns a fresh token and its row; the caller sets the times.
func newRow(userID int64, preAuth bool) (string, store.SessionRow) {
	id := randB64(idBytes)
	verifier := randB64(verifierBytes)
	return id + "." + verifier, store.SessionRow{
		ID: id, UserID: userID, VerifierSHA256: verifierHash(verifier),
		CSRF: randB64(csrfBytes), PreAuth: preAuth,
	}
}

func toSession(r store.SessionRow) Session {
	return Session{ID: r.ID, UserID: r.UserID, PreAuth: r.PreAuth, CSRF: r.CSRF, CreatedNs: r.CreatedNs, LastSeenNs: r.LastSeenNs}
}

// Create starts a session and returns its token. userID 0 is allowed only
// for a pre-auth session (the login form).
func (m *Sessions) Create(ctx context.Context, userID int64, preAuth bool) (string, Session, error) {
	if userID == 0 && !preAuth {
		return "", Session{}, errors.New("auth: a full session needs a user")
	}
	tok, row := newRow(userID, preAuth)
	now := m.now().UnixNano()
	row.CreatedNs, row.LastSeenNs = now, now
	if err := m.st.InsertSession(ctx, row); err != nil {
		return "", Session{}, err
	}
	return tok, toSession(row), nil
}

// parseToken splits and validates the token's shape: exactly an id and a
// verifier of the expected lengths in unpadded base64url.
func parseToken(tok string) (id, verifier string, ok bool) {
	if len(tok) > maxTokenLen {
		return "", "", false
	}
	id, verifier, found := strings.Cut(tok, ".")
	if !found || len(id) != encIDLen || len(verifier) != encVerifierLen {
		return "", "", false
	}
	if _, err := tokenB64.Strict().DecodeString(id); err != nil {
		return "", "", false
	}
	if _, err := tokenB64.Strict().DecodeString(verifier); err != nil {
		return "", "", false
	}
	return id, verifier, true
}

// cutoffs returns the idle and absolute cutoffs for a session kind: a
// session last seen before idleCut or created before absCut has expired.
func (m *Sessions) cutoffs(now int64, preAuth bool) (idleCut, absCut int64) {
	if preAuth {
		cut := now - int64(PreAuthTimeout)
		return cut, cut
	}
	return now - int64(IdleTimeout), now - int64(AbsoluteTimeout)
}

// Verify checks a presented token and records the activity. It returns
// ErrNoSession for anything but a live session; an expired session is
// deleted.
func (m *Sessions) Verify(ctx context.Context, tok string) (Session, error) {
	id, verifier, ok := parseToken(tok)
	if !ok {
		return Session{}, ErrNoSession
	}
	row, found, err := m.st.GetSession(ctx, id)
	if err != nil {
		return Session{}, err
	}
	if !found {
		return Session{}, ErrNoSession
	}
	if subtle.ConstantTimeCompare(verifierHash(verifier), row.VerifierSHA256) != 1 {
		return Session{}, ErrNoSession
	}
	now := m.now().UnixNano()
	idleCut, absCut := m.cutoffs(now, row.PreAuth)
	alive, err := m.st.TouchSession(ctx, id, now, idleCut, absCut)
	if err != nil {
		return Session{}, err
	}
	if !alive {
		// Expired (or destroyed meanwhile): make sure it is gone.
		if _, err := m.st.DeleteSession(ctx, id); err != nil {
			return Session{}, err
		}
		return Session{}, ErrNoSession
	}
	row.LastSeenNs = max(row.LastSeenNs, now)
	return toSession(row), nil
}

// FromRequest verifies the session cookie of r.
func (m *Sessions) FromRequest(ctx context.Context, r *http.Request) (Session, error) {
	c, err := r.Cookie(SessionCookie)
	if err != nil {
		return Session{}, ErrNoSession
	}
	return m.Verify(ctx, c.Value)
}

// Rotate replaces old by a new session with a new token, id and CSRF
// token, and destroys old. Use it at login, when the TOTP step completes
// and on password or TOTP change. Only a session without a user (the login
// pre-session) may take a user; any other rotation keeps its user. The absolute lifetime restarts when the
// new session is the first full one (login), and is kept on a rotation of a
// full session (password or TOTP change). If old no longer exists (a stale
// copy, already rotated or destroyed), ErrNoSession is returned and nothing
// is created.
func (m *Sessions) Rotate(ctx context.Context, old Session, userID int64, preAuth bool) (string, Session, error) {
	if userID == 0 && !preAuth {
		return "", Session{}, errors.New("auth: a full session needs a user")
	}
	if old.UserID != 0 && old.UserID != userID {
		return "", Session{}, errors.New("auth: rotation cannot change the session's user")
	}
	tok, row := newRow(userID, preAuth)
	now := m.now().UnixNano()
	row.CreatedNs, row.LastSeenNs = now, now
	if !old.PreAuth && !preAuth {
		row.CreatedNs = old.CreatedNs
	}
	ok, err := m.st.RotateSession(ctx, old.ID, row)
	if err != nil {
		return "", Session{}, err
	}
	if !ok {
		return "", Session{}, ErrNoSession
	}
	return tok, toSession(row), nil
}

// Destroy ends a session (logout).
func (m *Sessions) Destroy(ctx context.Context, s Session) error {
	_, err := m.st.DeleteSession(ctx, s.ID)
	return err
}

// DestroyOthers ends every other session of s's user ("log out other
// sessions") and returns how many it ended. s must be a full session.
func (m *Sessions) DestroyOthers(ctx context.Context, s Session) (int64, error) {
	if err := RequireFull(s); err != nil {
		return 0, err
	}
	return m.st.DeleteUserSessions(ctx, s.UserID, s.ID)
}

// DestroyUser ends every session of a user (account disabled or deleted).
func (m *Sessions) DestroyUser(ctx context.Context, userID int64) (int64, error) {
	return m.st.DeleteUserSessions(ctx, userID, "")
}

// Sweep deletes expired sessions and returns how many. Expiry is enforced
// by Verify regardless; Sweep only keeps the table small.
func (m *Sessions) Sweep(ctx context.Context) (int64, error) {
	now := m.now().UnixNano()
	idleCut, absCut := m.cutoffs(now, false)
	preCut, _ := m.cutoffs(now, true)
	return m.st.DeleteExpiredSessions(ctx, idleCut, absCut, preCut)
}

// SetSessionCookie sends the session token: host-only, Secure, HttpOnly,
// SameSite=Strict and non-persistent (no Max-Age or Expires).
func SetSessionCookie(w http.ResponseWriter, tok string) {
	http.SetCookie(w, &http.Cookie{Name: SessionCookie, Value: tok, Path: "/",
		Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
}

// ClearSessionCookie tells the browser to drop the session cookie. The
// attributes must match for the browser to accept it (__Host- rules).
func ClearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: SessionCookie, Value: "", Path: "/", MaxAge: -1,
		Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode})
}

// ClearSiteDataValue is sent on logout. It clears the HTTP cache and the
// cookies of the origin. "storage" is left out on purpose: the admin area
// keeps nothing in web storage (tokens never go there), and clearing it
// would also wipe the public dashboard's stored theme choice.
const ClearSiteDataValue = `"cache", "cookies"`

// WriteLogoutHeaders drops the session cookie and sends Clear-Site-Data.
// The server-side session must be destroyed separately (Destroy).
func WriteLogoutHeaders(w http.ResponseWriter) {
	ClearSessionCookie(w)
	w.Header().Set("Clear-Site-Data", ClearSiteDataValue)
	w.Header().Set("Cache-Control", "no-store")
}

type sessionKey struct{}

// WithSession returns ctx carrying the verified session.
func WithSession(ctx context.Context, s Session) context.Context {
	return context.WithValue(ctx, sessionKey{}, s)
}

// SessionFrom returns the session stored by WithSession.
func SessionFrom(ctx context.Context) (Session, bool) {
	s, ok := ctx.Value(sessionKey{}).(Session)
	return s, ok
}
