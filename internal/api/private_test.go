package api

import (
	"net/http"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/store"
)

// A server's NTP address is private: no unauthenticated response may name
// its host or port, whatever the endpoint and whether it succeeds or fails.
func TestPublicResponsesNeverNameTheServerAddress(t *testing.T) {
	const (
		host1 = "addr-canary-one.ntp.invalid"
		host2 = "10.222.55.50"
		port  = 54321
	)
	fs := snmpFixture(t, false)
	fs.servers[0].Host, fs.servers[0].Port = host1, port
	fs.servers[1].Host, fs.servers[1].Port = host2, port
	fs.servers[1].Public = true
	fs.servers[0].Enabled, fs.servers[1].Enabled = true, true
	fs.rows = []store.SampleRow{{TNs: 1_000_000_000, OffsetNs: 5, DelayNs: 9, Stratum: 1, RefID: "GPS"}}
	// The device API source is configured with the address too (its base
	// URL), every group public.
	withDeviceAPI(t, fs, allGroups)
	fs.apis[0].BaseURL = "https://" + host1 + ":54321"
	h := newHandler(fs, "host", "eth0", fixedNow,
		WithStats(&fakeStats{ser: statsSeries(300, false)}),
		WithGraphs(stubGraphs{}),
		WithSPA(fstest.MapFS{"index.html": {Data: []byte("<!doctype html><title>app</title>")}}))

	const q = "?from=1970-01-01T00:00:00Z&to=1970-01-01T00:10:00Z"
	paths := []string{
		"/healthz",
		"/api/v1/servers",
		"/api/v1/config",
		"/api/v1/dashboard",
		"/api/v1/health/measurement",
		"/api/v1/comparison/matrix",
		"/api/v1/time/ws",
		"/api/v1/graphs",
		"/api/v1/nope",
		"/",
		"/server/1",
		"/compare",
	}
	for _, id := range []string{"1", "2", "999", "x"} {
		for _, sub := range []string{"/samples", "/samples/agg", "/snmp", "/reqrate", "/snmp/metrics", "/device-api",
			"/device-api/metrics", "/device-api/metrics?key=sats_used", "/device-api/metrics?key=antenna_temp_c",
			"/comparison", "/comparison/agg", "/stats", "/status", ""} {
			paths = append(paths, "/api/v1/servers/"+id+sub, "/api/v1/servers/"+id+sub+q)
		}
		paths = append(paths, "/api/v1/servers/"+id+"/snmp/metrics?key=mbgLtNgNtpStratum",
			"/api/v1/servers/"+id+"/stats?series=offset&stat=oadev",
			"/api/v1/servers/"+id+"/samples/agg?bucket=1m")
	}
	served := 0
	for _, p := range paths {
		rec := get(t, h, p)
		if rec.Code == http.StatusOK {
			served++
		}
		body := rec.Body.String()
		for k, v := range rec.Header() {
			body += "\n" + k + ": " + strings.Join(v, ",")
		}
		for _, s := range []string{host1, host2, "54321", "addr-canary"} {
			assert.NotContains(t, body, s, "%s (%d) names the server address", p, rec.Code)
		}
	}
	require.Greater(t, served, 20, "the walk must reach the real handlers")

	// The server list still carries everything the public UI needs.
	rec := get(t, h, "/api/v1/servers")
	assert.Contains(t, rec.Body.String(), `"label":"A"`)
	assert.NotContains(t, rec.Body.String(), `"host"`)
	assert.NotContains(t, rec.Body.String(), `"port"`)
}
