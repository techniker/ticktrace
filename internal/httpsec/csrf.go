// Package httpsec holds the HTTP security layers: route-specific security
// headers and the layered CSRF protection of the admin area.
package httpsec

import (
	"crypto/subtle"
	"net/http"
)

// CSRFHeader carries the synchronizer token on unsafe requests.
const CSRFHeader = "X-CSRF-Token"

// Reason says which CSRF layer rejected a request (for the audit log; the
// client always gets the same response).
type Reason int

const (
	// ReasonCrossOrigin: Fetch Metadata or Origin marked the request as
	// cross-origin (http.CrossOriginProtection).
	ReasonCrossOrigin Reason = iota + 1
	// ReasonNoSession: no valid session (or pre-session) holds a token.
	ReasonNoSession
	// ReasonMissingToken: the X-CSRF-Token header is absent.
	ReasonMissingToken
	// ReasonBadToken: the header does not match the session's token.
	ReasonBadToken
)

func (r Reason) String() string {
	switch r {
	case ReasonCrossOrigin:
		return "cross-origin request"
	case ReasonNoSession:
		return "no session"
	case ReasonMissingToken:
		return "missing csrf token"
	case ReasonBadToken:
		return "invalid csrf token"
	}
	return "unknown"
}

// CSRF is the layered CSRF defence for the admin routes:
//
//  1. Go's http.CrossOriginProtection (Fetch Metadata, with an Origin
//     versus Host fallback) with the configured public origin trusted, so
//     the check does not depend on the proxy preserving Host;
//  2. a synchronizer token held in the server-side session (or the
//     pre-session of the login form) and sent back in X-CSRF-Token,
//     compared in constant time;
//  3. SameSite=Strict on the session cookie (set by auth).
//
// Safe methods (GET, HEAD, OPTIONS) pass both layers, so no admin route may
// change state on them.
type CSRF struct {
	cop      *http.CrossOriginProtection
	onReject func(*http.Request, Reason)
}

// NewCSRF returns the CSRF layers. trustedOrigins (normally just
// TICKTRACE_PUBLIC_ORIGIN, "scheme://host[:port]") are allowed as Origin in
// addition to the request's own host.
func NewCSRF(trustedOrigins ...string) (*CSRF, error) {
	cop := http.NewCrossOriginProtection()
	for _, o := range trustedOrigins {
		if err := cop.AddTrustedOrigin(o); err != nil {
			return nil, err
		}
	}
	return &CSRF{cop: cop}, nil
}

// OnReject sets a hook called for every rejected request (audit). It must
// not log the presented token.
func (c *CSRF) OnReject(f func(*http.Request, Reason)) { c.onReject = f }

func (c *CSRF) reject(w http.ResponseWriter, r *http.Request, reason Reason) {
	if c.onReject != nil {
		c.onReject(r, reason)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusForbidden)
	_, _ = w.Write([]byte(`{"error":"forbidden","code":"csrf"}` + "\n"))
}

func safeMethod(m string) bool {
	return m == http.MethodGet || m == http.MethodHead || m == http.MethodOptions
}

// Protect wraps next with both request layers. expected returns the CSRF
// token of the request's verified session (or pre-session) and false when
// there is none.
func (c *CSRF) Protect(expected func(*http.Request) (string, bool), next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if safeMethod(r.Method) {
			next.ServeHTTP(w, r)
			return
		}
		if err := c.cop.Check(r); err != nil {
			c.reject(w, r, ReasonCrossOrigin)
			return
		}
		want, ok := expected(r)
		if !ok || want == "" {
			c.reject(w, r, ReasonNoSession)
			return
		}
		got := r.Header.Get(CSRFHeader)
		if got == "" {
			c.reject(w, r, ReasonMissingToken)
			return
		}
		if subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
			c.reject(w, r, ReasonBadToken)
			return
		}
		next.ServeHTTP(w, r)
	})
}
