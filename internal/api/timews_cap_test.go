package api

import (
	"context"
	"net/http"
	"net/netip"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/stretchr/testify/require"
)

// Concurrent time connections are capped per derived client IP; over
// the cap the request is refused with 429 before the upgrade.
func TestTimeWSPerClientCap(t *testing.T) {
	clientIP := func(r *http.Request) netip.Addr {
		a, _ := netip.ParseAddr(r.Header.Get("X-Test-Client"))
		return a
	}
	_, url := wsServer(t, WithClientIP(clientIP), WithTimePerClient(2))
	ctx := context.Background()
	dial := func(ip string) (*websocket.Conn, *http.Response, error) {
		h := http.Header{}
		h.Set("X-Test-Client", ip)
		return websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: h})
	}
	a1, _, err := dial("198.51.100.1")
	require.NoError(t, err)
	defer a1.CloseNow()
	a2, _, err := dial("198.51.100.1")
	require.NoError(t, err)
	defer a2.CloseNow()
	exchange(t, a2, 1)

	_, resp, err := dial("198.51.100.1")
	require.Error(t, err)
	require.NotNil(t, resp)
	require.Equal(t, http.StatusTooManyRequests, resp.StatusCode)

	// Another client is unaffected.
	b1, _, err := dial("198.51.100.2")
	require.NoError(t, err)
	defer b1.CloseNow()

	// IPv6 clients are grouped by /64: one host owns the whole prefix.
	c1, _, err := dial("2001:db8:1:2::1")
	require.NoError(t, err)
	defer c1.CloseNow()
	c2, _, err := dial("2001:db8:1:2::ffff")
	require.NoError(t, err)
	defer c2.CloseNow()
	_, resp, err = dial("2001:db8:1:2:aaaa::3")
	require.Error(t, err)
	require.Equal(t, http.StatusTooManyRequests, resp.StatusCode)

	// Closing a connection frees its slot.
	a1.Close(websocket.StatusNormalClosure, "")
	require.Eventually(t, func() bool {
		c, _, err := dial("198.51.100.1")
		if err != nil {
			return false
		}
		c.CloseNow()
		return true
	}, 5*time.Second, 20*time.Millisecond)
}

// Without WithTimePerClient, or with n <= 0, there is no per-client
// cap (the global cap still applies).
func TestTimeWSPerClientOff(t *testing.T) {
	for _, opts := range [][]Option{nil, {WithTimePerClient(0)}} {
		clientIP := func(*http.Request) netip.Addr { return netip.MustParseAddr("198.51.100.1") }
		_, url := wsServer(t, append(opts, WithClientIP(clientIP))...)
		for range 12 {
			c, _, err := websocket.Dial(context.Background(), url, nil)
			require.NoError(t, err)
			defer c.CloseNow()
		}
	}
}

func TestTimeWSClientKey(t *testing.T) {
	require.Equal(t, netip.MustParseAddr("198.51.100.1"), clientKey(netip.MustParseAddr("198.51.100.1")))
	require.Equal(t, netip.MustParseAddr("2001:db8:1:2::"), clientKey(netip.MustParseAddr("2001:db8:1:2:3:4:5:6")))
	require.Equal(t, netip.Addr{}, clientKey(netip.Addr{}))
}
