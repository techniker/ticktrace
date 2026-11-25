package httpsec

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/require"
)

const goodToken = "tok-0123456789abcdef0123456789abcdef"

func TestCSRFLayers(t *testing.T) {
	c, err := NewCSRF("https://clock.example.org")
	require.NoError(t, err)
	var reasons []Reason
	c.OnReject(func(_ *http.Request, r Reason) { reasons = append(reasons, r) })
	called := 0
	h := c.Protect(func(r *http.Request) (string, bool) {
		if r.Header.Get("X-Test-No-Session") != "" {
			return "", false
		}
		return goodToken, true
	}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called++
		w.WriteHeader(http.StatusNoContent)
	}))

	type tc struct {
		name    string
		method  string
		hdr     map[string]string
		host    string
		want    int
		reason  Reason
		handled bool
	}
	same := map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "https://clock.example.org", "X-CSRF-Token": goodToken}
	with := func(base map[string]string, kv ...string) map[string]string {
		m := map[string]string{}
		for k, v := range base {
			m[k] = v
		}
		for i := 0; i < len(kv); i += 2 {
			if kv[i+1] == "" {
				delete(m, kv[i])
			} else {
				m[kv[i]] = kv[i+1]
			}
		}
		return m
	}
	cases := []tc{
		{"cross-site POST with a valid token", "POST", with(same, "Sec-Fetch-Site", "cross-site", "Origin", "https://evil.example"), "", 403, ReasonCrossOrigin, false},
		{"same-site sibling POST", "POST", with(same, "Sec-Fetch-Site", "same-site", "Origin", "https://other.example.org"), "", 403, ReasonCrossOrigin, false},
		{"old browser, foreign Origin", "POST", with(same, "Sec-Fetch-Site", "", "Origin", "https://evil.example"), "", 403, ReasonCrossOrigin, false},
		{"Origin null", "POST", with(same, "Sec-Fetch-Site", "", "Origin", "null"), "", 403, ReasonCrossOrigin, false},
		{"cross-site DELETE", "DELETE", with(same, "Sec-Fetch-Site", "cross-site", "Origin", "https://evil.example"), "", 403, ReasonCrossOrigin, false},
		{"missing token", "POST", with(same, "X-CSRF-Token", ""), "", 403, ReasonMissingToken, false},
		{"wrong token", "POST", with(same, "X-CSRF-Token", "tok-0123456789abcdef0123456789abcdeX"), "", 403, ReasonBadToken, false},
		{"wrong-length token", "PUT", with(same, "X-CSRF-Token", "tok"), "", 403, ReasonBadToken, false},
		{"token prefix", "PATCH", with(same, "X-CSRF-Token", goodToken[:len(goodToken)-1]), "", 403, ReasonBadToken, false},
		{"no session", "POST", with(same, "X-Test-No-Session", "1"), "", 403, ReasonNoSession, false},
		{"valid same-origin POST", "POST", same, "", 204, 0, true},
		{"valid PUT/PATCH/DELETE", "DELETE", same, "", 204, 0, true},
		// The proxy rewrote Host: the configured public origin still passes.
		{"trusted public origin behind a Host-rewriting proxy", "POST", with(same, "Sec-Fetch-Site", ""), "ticktrace:8080", 204, 0, true},
		// A non-browser client sends neither header; the token layer gates it.
		{"non-browser with token", "POST", with(same, "Sec-Fetch-Site", "", "Origin", ""), "", 204, 0, true},
		{"non-browser without token", "POST", with(same, "Sec-Fetch-Site", "", "Origin", "", "X-CSRF-Token", ""), "", 403, ReasonMissingToken, false},
		{"GET needs no token", "GET", map[string]string{"Sec-Fetch-Site": "cross-site"}, "", 204, 0, true},
		{"HEAD needs no token", "HEAD", nil, "", 204, 0, true},
	}
	for _, c := range cases {
		reasons = nil
		before := called
		r := httptest.NewRequest(c.method, "https://clock.example.org/api/admin/x", nil)
		if c.host != "" {
			r.Host = c.host
		}
		for k, v := range c.hdr {
			r.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		require.Equal(t, c.want, rec.Code, c.name)
		require.Equal(t, c.handled, called > before, c.name)
		if c.want == 403 {
			require.Equal(t, []Reason{c.reason}, reasons, c.name)
			// One response for every reason: no oracle for the attacker,
			// and no token in it.
			require.JSONEq(t, `{"error":"forbidden","code":"csrf"}`, rec.Body.String(), c.name)
			require.Equal(t, "no-store", rec.Header().Get("Cache-Control"), c.name)
			require.NotContains(t, rec.Body.String(), goodToken)
		} else {
			require.Empty(t, reasons, c.name)
		}
	}
}

func TestCSRFRejectsBadOrigin(t *testing.T) {
	for _, o := range []string{"clock.example.org", "https://clock.example.org/path", "https://"} {
		_, err := NewCSRF(o)
		require.Error(t, err, o)
	}
	c, err := NewCSRF() // no public origin configured: same-host checks only
	require.NoError(t, err)
	require.NotNil(t, c)
}

func TestReasonString(t *testing.T) {
	for _, r := range []Reason{ReasonCrossOrigin, ReasonNoSession, ReasonMissingToken, ReasonBadToken} {
		require.NotEmpty(t, r.String())
	}
}
