package deviceapi

import (
	"bytes"
	"context"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testUser = "apiuser"
	testPass = "s3cret-pass-canary"
)

// device is a fake meinbergOS API that records every request.
type device struct {
	mu       sync.Mutex
	requests []string // "METHOD /path"
	auth     []string
	bodies   []string
	status   map[string]int // path -> status override
	delay    time.Duration
	huge     bool
	// history: the sky history files served (oldest first) and their bytes.
	histFiles []string
	hist      map[string][]byte
}

func (d *device) log() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]string(nil), d.requests...)
}

func (d *device) handler(t *testing.T) http.Handler {
	files := map[string]string{
		"GET /api/v5/state/modules":                                      "state_modules.json",
		"GET /api/v5/state/references":                                   "state_references.json",
		"GET /api/v5/state/system":                                       "state_system.json",
		"POST /api/v5/commands/modules/clk1/receiver/satellitePositions": "satellite_positions.json",
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.Path
		b, _ := io.ReadAll(r.Body)
		d.mu.Lock()
		d.requests = append(d.requests, key)
		d.auth = append(d.auth, r.Header.Get("Authorization"))
		d.bodies = append(d.bodies, string(b))
		st, delay, huge := d.status[r.URL.Path], d.delay, d.huge
		d.mu.Unlock()
		if delay > 0 {
			time.Sleep(delay)
		}
		if st == http.StatusFound {
			http.Redirect(w, r, "/api/v5/configuration", http.StatusFound)
			return
		}
		if st != 0 {
			w.WriteHeader(st)
			return
		}
		if huge {
			_, _ = w.Write(bytes.Repeat([]byte(" "), 4096))
			return
		}
		if key == "POST /api/v5/commands/modules/clk1/receiver/satelliteHistoryFiles" && d.hist != nil {
			d.mu.Lock()
			out, _ := json.Marshal(map[string]any{"output": map[string]any{"files": d.histFiles}})
			d.mu.Unlock()
			_, _ = w.Write(out)
			return
		}
		if key == "POST /api/v5/commands/modules/clk1/receiver/satelliteHistory" && d.hist != nil {
			var req struct{ ID string }
			_ = json.Unmarshal(b, &req)
			d.mu.Lock()
			data, ok := d.hist[req.ID]
			d.mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			out, _ := json.Marshal(map[string]any{"output": map[string]string{"data": base64.StdEncoding.EncodeToString(data)}})
			_, _ = w.Write(out)
			return
		}
		f, ok := files[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		data, err := os.ReadFile(filepath.Join("testdata", f))
		require.NoError(t, err)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
	})
}

func newDevice(t *testing.T) (*device, *httptest.Server) {
	d := &device{status: map[string]int{}}
	srv := httptest.NewTLSServer(d.handler(t))
	t.Cleanup(srv.Close)
	return d, srv
}

func serverPin(srv *httptest.Server) string { return Fingerprint(srv.Certificate().Raw) }

func rootsOf(srv *httptest.Server) *x509.CertPool {
	p := x509.NewCertPool()
	p.AddCert(srv.Certificate())
	return p
}

func TestClientPinnedReadsStateWithBasicAuth(t *testing.T) {
	d, srv := newDevice(t)
	c, err := NewClient(Config{BaseURL: srv.URL, Username: testUser, Password: testPass, PinSHA256: serverPin(srv)})
	require.NoError(t, err)
	ctx := context.Background()
	for _, p := range []string{PathModules, PathReferences, PathSystem} {
		raw, err := c.Get(ctx, p)
		require.NoError(t, err, p)
		assert.NotContains(t, string(raw), `"data"`, "the data member is unwrapped")
	}
	raw, err := c.SatellitePositions(ctx, "clk1")
	require.NoError(t, err)
	assert.Contains(t, string(raw), `"satellites"`)
	want := "Basic " + base64.StdEncoding.EncodeToString([]byte(testUser+":"+testPass))
	for _, a := range d.auth {
		assert.Equal(t, want, a)
	}
	assert.Equal(t, []string{"GET /api/v5/state/modules", "GET /api/v5/state/references", "GET /api/v5/state/system",
		"POST /api/v5/commands/modules/clk1/receiver/satellitePositions"}, d.log())
	assert.Equal(t, "{}", d.bodies[3])
	ti := c.LastTLS()
	assert.True(t, ti.Pinned)
	assert.True(t, ti.PinMatches)
	assert.False(t, ti.ChainVerified, "the test certificate is not in the system roots")
	assert.Equal(t, serverPin(srv), ti.FingerprintSHA256)
}

func TestClientRefusesOtherPaths(t *testing.T) {
	d, srv := newDevice(t)
	c, err := NewClient(Config{BaseURL: srv.URL, Username: testUser, Password: testPass, PinSHA256: serverPin(srv)})
	require.NoError(t, err)
	for _, p := range []string{"", "configuration", "users", "features", "state", "state/ntp", "../state/modules", "state/modules/../../configuration"} {
		_, err := c.Get(context.Background(), p)
		require.Error(t, err, p)
	}
	for _, m := range []string{"", "../x", "clk1/../../users", strings.Repeat("a", 40)} {
		_, err := c.SatellitePositions(context.Background(), m)
		require.Error(t, err, m)
	}
	assert.Empty(t, d.log(), "nothing was sent")
}

func TestClientUnpinnedSelfSignedFailsAndRecordsFingerprint(t *testing.T) {
	d, srv := newDevice(t)
	c, err := NewClient(Config{BaseURL: srv.URL, Username: testUser, Password: testPass})
	require.NoError(t, err)
	_, err = c.Get(context.Background(), PathModules)
	require.Error(t, err)
	assert.Equal(t, KindTLS, KindOf(err))
	assert.NotContains(t, err.Error(), testPass)
	ti := c.LastTLS()
	assert.Equal(t, serverPin(srv), ti.FingerprintSHA256, "the presented certificate is shown for pinning")
	assert.False(t, ti.ChainVerified)
	assert.NotEmpty(t, ti.ChainError)
	assert.Empty(t, d.log(), "no request reached the handler: credentials were never sent")
}

func TestClientUnpinnedTrustedChain(t *testing.T) {
	_, srv := newDevice(t)
	c, err := NewClient(Config{BaseURL: srv.URL, Username: testUser, Password: testPass, RootCAs: rootsOf(srv)})
	require.NoError(t, err)
	_, err = c.Get(context.Background(), PathModules)
	require.NoError(t, err)
	assert.True(t, c.LastTLS().ChainVerified)
	assert.False(t, c.LastTLS().Pinned)
}

func TestClientPinMismatch(t *testing.T) {
	d, srv := newDevice(t)
	wrong := strings.Repeat("ab", 32)
	// Even a certificate that verifies against the roots is refused when it
	// is not the pinned one.
	c, err := NewClient(Config{BaseURL: srv.URL, Username: testUser, Password: testPass, PinSHA256: wrong, RootCAs: rootsOf(srv)})
	require.NoError(t, err)
	_, err = c.Get(context.Background(), PathModules)
	require.Error(t, err)
	assert.Equal(t, KindTLS, KindOf(err))
	assert.Contains(t, err.Error(), "pinned")
	assert.Equal(t, serverPin(srv), c.LastTLS().FingerprintSHA256)
	assert.False(t, c.LastTLS().PinMatches)
	assert.Empty(t, d.log())
}

func TestClientStatusErrors(t *testing.T) {
	d, srv := newDevice(t)
	c, err := NewClient(Config{BaseURL: srv.URL, Username: testUser, Password: testPass, PinSHA256: serverPin(srv)})
	require.NoError(t, err)
	d.status["/api/v5/state/modules"] = http.StatusUnauthorized
	_, err = c.Get(context.Background(), PathModules)
	assert.Equal(t, KindUnauthorized, KindOf(err))
	d.status["/api/v5/state/modules"] = http.StatusForbidden
	_, err = c.Get(context.Background(), PathModules)
	assert.Equal(t, KindUnauthorized, KindOf(err))
	d.status["/api/v5/state/modules"] = http.StatusInternalServerError
	_, err = c.Get(context.Background(), PathModules)
	assert.Equal(t, KindError, KindOf(err))
	assert.NotContains(t, err.Error(), testPass)
}

func TestClientDoesNotFollowRedirects(t *testing.T) {
	d, srv := newDevice(t)
	d.status["/api/v5/state/system"] = http.StatusFound
	c, err := NewClient(Config{BaseURL: srv.URL, Username: testUser, Password: testPass, PinSHA256: serverPin(srv)})
	require.NoError(t, err)
	_, err = c.Get(context.Background(), PathSystem)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "redirect")
	assert.Equal(t, []string{"GET /api/v5/state/system"}, d.log(), "the redirect target was not requested")
}

func TestClientSizeCap(t *testing.T) {
	d, srv := newDevice(t)
	d.huge = true
	c, err := NewClient(Config{BaseURL: srv.URL, Username: testUser, Password: testPass, PinSHA256: serverPin(srv), MaxBody: 1024})
	require.NoError(t, err)
	_, err = c.Get(context.Background(), PathSystem)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "larger than 1024 bytes")
}

func TestClientTimeout(t *testing.T) {
	d, srv := newDevice(t)
	d.delay = 500 * time.Millisecond
	c, err := NewClient(Config{BaseURL: srv.URL, Username: testUser, Password: testPass, PinSHA256: serverPin(srv),
		RequestTimeout: 100 * time.Millisecond})
	require.NoError(t, err)
	start := time.Now()
	_, err = c.Get(context.Background(), PathSystem)
	require.Error(t, err)
	assert.Equal(t, KindUnreachable, KindOf(err))
	assert.Less(t, time.Since(start), 400*time.Millisecond)
}

func TestClientPlainHTTPOnlyWhenConfigured(t *testing.T) {
	d := &device{status: map[string]int{}}
	srv := httptest.NewServer(d.handler(t))
	defer srv.Close()
	c, err := NewClient(Config{BaseURL: srv.URL, Username: testUser, Password: testPass})
	require.NoError(t, err)
	_, err = c.Get(context.Background(), PathSystem)
	require.NoError(t, err)
	// https:// against a plain server fails; it never falls back.
	c, err = NewClient(Config{BaseURL: strings.Replace(srv.URL, "http://", "https://", 1), Username: testUser, Password: testPass})
	require.NoError(t, err)
	_, err = c.Get(context.Background(), PathSystem)
	require.Error(t, err)
}

func TestParseBaseURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://Device.Example":      "https://device.example",
		"https://10.0.0.1/":           "https://10.0.0.1",
		"http://device.example:8080":  "http://device.example:8080",
		"  https://[2001:db8::1]:443": "https://[2001:db8::1]:443",
	} {
		u, err := ParseBaseURL(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, u.String(), in)
	}
	for _, in := range []string{"", "device.example", "ftp://x", "https://user:pw@x", "https://x/api/v5", "https://x?a=1",
		"https://x#f", "https://x:0", "https://x:70000", "https://", "javascript:alert(1)"} {
		_, err := ParseBaseURL(in)
		assert.Error(t, err, in)
	}
	_, err := NewClient(Config{BaseURL: "https://x", PinSHA256: "ABC"})
	assert.Error(t, err)
}
