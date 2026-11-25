package api

import (
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	// timeRatePerSec is the sustained exchange rate allowed per connection;
	// the bucket holds one second's worth, so a burst of 8 at page load
	// passes. Beyond it the connection is closed with a policy code.
	timeRatePerSec = 20
	// timeMaxConns bounds concurrent time connections.
	timeMaxConns = 512
	// timeIdle closes a connection that sends nothing for this long (clients
	// exchange every 60 s).
	timeIdle     = 3 * time.Minute
	timeWriteMax = 5 * time.Second
	timeReadMax  = 256 // bytes; a request is {"i":<seq>}
)

// WithOrigins lists host patterns (path.Match syntax, e.g. "clock.example.org"
// or "*.example.org") whose pages may open the time WebSocket in addition to
// the page's own origin.
func WithOrigins(patterns ...string) Option {
	return func(h *handler) { h.origins = patterns }
}

// WithClientIP sets how the client address of a request is derived (the
// trusted-proxy logic of auth.ProxyTrust). Without it the TCP peer is used.
func WithClientIP(f func(*http.Request) netip.Addr) Option {
	return func(h *handler) { h.clientIP = f }
}

// WithTimePerClient caps concurrent time connections per client address;
// n <= 0 (and the default, without this option) means no per-client cap.
// The global cap applies either way.
func WithTimePerClient(n int) Option {
	return func(h *handler) { h.timePerClientN = n }
}

// clientKey is the unit the per-client cap counts: the address for IPv4,
// the /64 for IPv6 (one host commonly holds a whole /64).
func clientKey(a netip.Addr) netip.Addr {
	if !a.IsValid() {
		return netip.Addr{}
	}
	a = a.Unmap()
	if a.Is6() {
		return netip.PrefixFrom(a, 64).Masked().Addr()
	}
	return a
}

func peerAddr(r *http.Request) netip.Addr {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}
	return a.WithZone("")
}

// clientConns counts open time connections per client key.
type clientConns struct {
	mu sync.Mutex
	n  map[netip.Addr]int
}

// acquire takes a slot for key unless it already holds limit.
func (c *clientConns) acquire(key netip.Addr, limit int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.n == nil {
		c.n = map[netip.Addr]int{}
	}
	if c.n[key] >= limit {
		return false
	}
	c.n[key]++
	return true
}

func (c *clientConns) release(key netip.Addr) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.n[key]--; c.n[key] <= 0 {
		delete(c.n, key)
	}
}

// timeBucket is a token bucket of rate tokens per second, capacity rate.
type timeBucket struct {
	tokens float64
	last   time.Time
}

func (b *timeBucket) allow(now time.Time) bool {
	b.tokens += now.Sub(b.last).Seconds() * timeRatePerSec
	b.last = now
	if b.tokens > timeRatePerSec {
		b.tokens = timeRatePerSec
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// timeWS answers NTP-style time exchanges. The client sends {"i":<seq>}; the
// server replies {"i":<seq>,"t2":"<ns>","t3":"<ns>"} with Unix nanoseconds
// as decimal strings. t2 is read right after the frame is read; t3 right
// before the reply is written, with only formatting in between. Compression
// is disabled so no deflate work sits between the stamps and the wire.
func (h *handler) timeWS(w http.ResponseWriter, r *http.Request) {
	ip := peerAddr(r)
	if h.clientIP != nil {
		ip = h.clientIP(r)
	}
	if limit := h.timePerClientN; limit > 0 {
		key := clientKey(ip)
		if !h.perClient.acquire(key, limit) {
			w.Header().Set("Retry-After", "60")
			writeErr(w, http.StatusTooManyRequests, "too many time connections from this client")
			return
		}
		defer h.perClient.release(key)
	}
	if h.timeConns.Add(1) > timeMaxConns {
		h.timeConns.Add(-1)
		writeErr(w, http.StatusServiceUnavailable, "too many time connections")
		return
	}
	defer h.timeConns.Add(-1)

	// The server's WriteTimeout would otherwise cut the hijacked connection.
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})

	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		OriginPatterns:  h.origins,
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		return // Accept has written the error response
	}
	defer c.CloseNow()
	c.SetReadLimit(timeReadMax)

	bucket := timeBucket{tokens: timeRatePerSec, last: h.now()}
	buf := make([]byte, 0, 96)
	for {
		rctx, cancel := context.WithTimeout(r.Context(), timeIdle)
		typ, data, err := c.Read(rctx)
		t2 := h.now().UnixNano()
		cancel()
		if err != nil {
			if websocket.CloseStatus(err) == -1 && r.Context().Err() == nil {
				c.Close(websocket.StatusGoingAway, "idle or read error")
			}
			return
		}
		if !bucket.allow(time.Unix(0, t2)) {
			c.Close(websocket.StatusPolicyViolation, "rate limit: 20 exchanges per second")
			return
		}
		var req struct {
			I *int64 `json:"i"`
		}
		if typ != websocket.MessageText || json.Unmarshal(data, &req) != nil || req.I == nil {
			c.Close(websocket.StatusInvalidFramePayloadData, `want {"i":<seq>}`)
			return
		}
		buf = append(buf[:0], `{"i":`...)
		buf = strconv.AppendInt(buf, *req.I, 10)
		buf = append(buf, `,"t2":"`...)
		buf = strconv.AppendInt(buf, t2, 10)
		buf = append(buf, `","t3":"`...)
		wctx, wcancel := context.WithTimeout(r.Context(), timeWriteMax)
		t3 := h.now().UnixNano()
		buf = strconv.AppendInt(buf, t3, 10)
		buf = append(buf, `"}`...)
		err = c.Write(wctx, websocket.MessageText, buf)
		wcancel()
		if err != nil {
			slog.Debug("api: time ws write", "err", err)
			return
		}
	}
}
