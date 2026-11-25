package main

import (
	"bytes"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestWriteVersion(t *testing.T) {
	old := version
	t.Cleanup(func() { version = old })
	version = "1.2.3-test"
	var buf bytes.Buffer
	writeVersion(&buf)
	if got, want := buf.String(), "1.2.3-test\n"; got != want {
		t.Fatalf("version output %q, want %q", got, want)
	}
}

func TestHealthURL(t *testing.T) {
	for in, want := range map[string]string{
		"0.0.0.0:8080":   "http://127.0.0.1:8080/healthz",
		":9000":          "http://127.0.0.1:9000/healthz",
		"[::]:8080":      "http://127.0.0.1:8080/healthz",
		"192.0.2.7:8081": "http://192.0.2.7:8081/healthz",
	} {
		if got := healthURL(in); got != want {
			t.Errorf("healthURL(%q) = %q, want %q", in, got, want)
		}
	}
}

// healthcheck needs only TICKTRACE_LISTEN: without the database URL and
// the secret key it still probes /healthz.
func TestHealthcheckBare(t *testing.T) {
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(status)
	}))
	defer srv.Close()
	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"TICKTRACE_LISTEN": "0.0.0.0:" + port}
	getenv := func(k string) string { return env[k] }
	var stderr bytes.Buffer
	if code := healthcheck(getenv, &stderr); code != 0 {
		t.Fatalf("healthy: exit %d, stderr %q", code, stderr.String())
	}
	status = http.StatusServiceUnavailable
	stderr.Reset()
	if code := healthcheck(getenv, &stderr); code != 1 || !strings.Contains(stderr.String(), "503") {
		t.Fatalf("unhealthy: exit %d, stderr %q", code, stderr.String())
	}
	srv.Close()
	stderr.Reset()
	if code := healthcheck(getenv, &stderr); code != 1 || strings.Contains(stderr.String(), "TICKTRACE_DB_URL") {
		t.Fatalf("no server: exit %d, stderr %q", code, stderr.String())
	}
}
