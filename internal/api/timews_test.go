package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// tickClock returns a clock that advances 1000 ns per reading, so the
// readings a handler takes can be counted and ordered.
func tickClock() (func() time.Time, *atomic.Int64) {
	var n atomic.Int64
	base := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC).UnixNano() // realistic ns
	return func() time.Time { return time.Unix(0, base+n.Add(1000)) }, &n
}

func wsServer(t *testing.T, opts ...Option) (*httptest.Server, string) {
	t.Helper()
	srv := httptest.NewServer(New(fixture(), "host", "", opts...))
	t.Cleanup(srv.Close)
	return srv, "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/v1/time/ws"
}

func exchange(t *testing.T, c *websocket.Conn, seq int) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	require.NoError(t, c.Write(ctx, websocket.MessageText, []byte(`{"i":`+strconv.Itoa(seq)+`}`)))
	_, b, err := c.Read(ctx)
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal(b, &m))
	return m
}

func TestTimeWSExchange(t *testing.T) {
	_, url := wsServer(t)
	ctx := context.Background()
	c, _, err := websocket.Dial(ctx, url, nil)
	require.NoError(t, err)
	defer c.CloseNow()
	for i := 1; i <= 3; i++ {
		before := time.Now().UnixNano()
		m := exchange(t, c, i)
		after := time.Now().UnixNano()
		assert.EqualValues(t, i, m["i"])
		t2, err := strconv.ParseInt(m["t2"].(string), 10, 64)
		require.NoError(t, err, "t2 is a decimal string")
		t3, err := strconv.ParseInt(m["t3"].(string), 10, 64)
		require.NoError(t, err)
		assert.LessOrEqual(t, t2, t3)
		assert.GreaterOrEqual(t, t2, before)
		assert.LessOrEqual(t, t3, after)
	}
}

// Stamping order: with a clock that ticks on every reading, t2 is the first
// reading after the read and t3 the very next-but-bookkeeping one; nothing
// else reads the clock between them (t3 - t2 is exactly one tick).
func TestTimeWSStampingOrder(t *testing.T) {
	clock, _ := tickClock()
	h := &handler{st: fixture(), now: clock}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /t", h.timeWS)
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http")+"/t", nil)
	require.NoError(t, err)
	defer c.CloseNow()

	var prevT3 int64
	for i := 0; i < 3; i++ {
		m := exchange(t, c, i)
		t2, _ := strconv.ParseInt(m["t2"].(string), 10, 64)
		t3, _ := strconv.ParseInt(m["t3"].(string), 10, 64)
		// The rate limiter reuses t2, so t3 is the very next clock reading.
		assert.Equal(t, int64(1000), t3-t2, "no clock reading between t2 and t3")
		assert.Greater(t, t2, prevT3)
		prevT3 = t3
	}
}

func TestTimeWSCompressionDisabled(t *testing.T) {
	_, url := wsServer(t)
	c, resp, err := websocket.Dial(context.Background(), url, &websocket.DialOptions{CompressionMode: websocket.CompressionContextTakeover})
	require.NoError(t, err)
	defer c.CloseNow()
	assert.NotContains(t, resp.Header.Get("Sec-WebSocket-Extensions"), "permessage-deflate")
}

func TestTimeWSRateLimit(t *testing.T) {
	_, url := wsServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, url, nil)
	require.NoError(t, err)
	defer c.CloseNow()
	// 20-token bucket: the burst passes, a flood is closed with a policy code.
	for i := 0; i < 20; i++ {
		exchange(t, c, i)
	}
	var closeErr error
	for i := 20; i < 200 && closeErr == nil; i++ {
		if err := c.Write(ctx, websocket.MessageText, []byte(`{"i":1}`)); err != nil {
			closeErr = err
			break
		}
		if _, _, err := c.Read(ctx); err != nil {
			closeErr = err
		}
	}
	require.Error(t, closeErr)
	assert.Equal(t, websocket.StatusPolicyViolation, websocket.CloseStatus(closeErr))
}

func TestTimeWSBadRequestClosed(t *testing.T) {
	_, url := wsServer(t)
	ctx := context.Background()
	c, _, err := websocket.Dial(ctx, url, nil)
	require.NoError(t, err)
	defer c.CloseNow()
	require.NoError(t, c.Write(ctx, websocket.MessageText, []byte(`{"x":1}`)))
	_, _, err = c.Read(ctx)
	assert.Equal(t, websocket.StatusInvalidFramePayloadData, websocket.CloseStatus(err))
}

func TestTimeWSOrigin(t *testing.T) {
	dial := func(url, origin string) error {
		hdr := http.Header{}
		if origin != "" {
			hdr.Set("Origin", origin)
		}
		c, _, err := websocket.Dial(context.Background(), url, &websocket.DialOptions{HTTPHeader: hdr})
		if err == nil {
			c.CloseNow()
		}
		return err
	}
	srv, url := wsServer(t, WithOrigins("clock.example.org"))
	host := strings.TrimPrefix(srv.URL, "http://")
	assert.NoError(t, dial(url, ""), "no Origin (non-browser client)")
	assert.NoError(t, dial(url, "http://"+host), "same origin")
	assert.NoError(t, dial(url, "https://clock.example.org"), "configured origin")
	assert.Error(t, dial(url, "https://evil.example"), "foreign origin rejected")

	_, url2 := wsServer(t)
	assert.Error(t, dial(url2, "https://clock.example.org"), "not configured here")
}

// The hijacked connection must not inherit the server's WriteTimeout.
func TestTimeWSSurvivesServerWriteTimeout(t *testing.T) {
	srv := httptest.NewUnstartedServer(New(fixture(), "host", ""))
	srv.Config.WriteTimeout = 300 * time.Millisecond
	srv.Start()
	defer srv.Close()
	c, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http")+"/api/v1/time/ws", nil)
	require.NoError(t, err)
	defer c.CloseNow()
	exchange(t, c, 1)
	time.Sleep(600 * time.Millisecond)
	exchange(t, c, 2)
}
