// Package deviceapi reads the meinbergOS REST API of a Meinberg device
// (microSync and other units with firmware 2026.07 or newer, versioned
// URIs under /api/v5) as a second, optional data source next to SNMP.
//
// The client is deliberately narrow. It sends GET requests to a fixed set
// of state paths and three POSTs, the read-only satellite position and sky
// history queries the device's own web interface sends (an explicit
// allowlist, see the methods); it never requests the configuration,
// the users, the features or the API root. Requests carry HTTP Basic
// authentication, follow no redirects, use no proxy, are bounded in time
// and response size, and go over HTTPS unless the administrator configured
// a plain http:// base URL. Errors never contain the password.
//
// TLS: without a pin the standard verification applies (system roots and
// host name). With a pin (the SHA-256 fingerprint of the device's leaf
// certificate, confirmed by the administrator after "test now": trust on
// first use) exactly that certificate is accepted and every other one is
// refused, which is how a device with a self-signed certificate is reached
// without turning verification off.
package deviceapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"sixtopia.net/ticktrace/internal/adminval"
)

const (
	// apiPrefix is the versioned API root (meinbergOS 2026.07 and newer).
	apiPrefix = "/api/v5/"
	// DefaultRequestTimeout bounds one request (connect, TLS, response).
	DefaultRequestTimeout = 10 * time.Second
	// DefaultMaxBody caps a response body; a longer one is an error.
	DefaultMaxBody = 2 << 20
)

// The state paths the client may GET, relative to /api/v5/.
const (
	PathModules    = "state/modules"
	PathReferences = "state/references"
	PathSystem     = "state/system"
)

var (
	getPaths = map[string]bool{PathModules: true, PathReferences: true, PathSystem: true}
	// modName is a module key of state/modules (for example "clk1").
	modName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,32}$`)
)

// SatellitePositionsPath is the POST path of the satellite position query
// of a module's receiver. The query changes nothing on the device (its web
// interface polls it every 60 s); it is a command only in the API's naming.
func SatellitePositionsPath(module string) (string, bool) {
	if !modName.MatchString(module) {
		return "", false
	}
	return "commands/modules/" + module + "/receiver/satellitePositions", true
}

// ErrorKind classifies a failed request for the admin status line.
type ErrorKind string

// Error kinds.
const (
	KindUnauthorized ErrorKind = "unauthorized" // HTTP 401 or 403
	KindUnreachable  ErrorKind = "unreachable"  // DNS, connect, timeout
	KindTLS          ErrorKind = "tls"          // certificate not trusted or not the pinned one
	KindError        ErrorKind = "error"        // anything else (status, size, decoding)
)

// Error is a failed request: a kind and a text without credentials.
type Error struct {
	Kind ErrorKind
	Msg  string
}

func (e *Error) Error() string { return e.Msg }

// KindOf returns the kind of err (KindError when it is not an *Error).
func KindOf(err error) ErrorKind {
	var e *Error
	if errors.As(err, &e) {
		return e.Kind
	}
	return KindError
}

// Config is what the client needs to reach one device.
type Config struct {
	BaseURL  string // https://host[:port] (or http:// when explicitly configured)
	Username string
	Password string
	// PinSHA256 is the lower-case hex SHA-256 of the device's leaf
	// certificate (DER); "" verifies the chain and host name instead.
	PinSHA256 string
	// RequestTimeout and MaxBody: zero selects the defaults.
	RequestTimeout time.Duration
	MaxBody        int64
	// RootCAs replaces the system roots for chain verification (tests).
	RootCAs *x509.CertPool
}

// Client talks to one device.
type Client struct {
	cfg  Config
	base *url.URL
	http *http.Client

	mu sync.Mutex
	tl TLSInfo
}

// TLSInfo describes the certificate the device presented on the last
// connection: its fingerprint, whether it verified against the roots and
// the host name, and whether it matched the pin.
type TLSInfo struct {
	FingerprintSHA256 string `json:"fingerprint_sha256"`
	ChainVerified     bool   `json:"chain_verified"`
	ChainError        string `json:"chain_error,omitempty"`
	Pinned            bool   `json:"pinned"`
	PinMatches        bool   `json:"pin_matches"`
	Subject           string `json:"subject,omitempty"`
	NotAfter          string `json:"not_after,omitempty"`
}

// ParseBaseURL validates a base URL with the admin rules
// (adminval.DeviceAPIBaseURL) and returns it as scheme://host[:port].
func ParseBaseURL(raw string) (*url.URL, error) {
	s, err := adminval.DeviceAPIBaseURL(raw)
	if err != nil {
		var ae *adminval.Error
		if errors.As(err, &ae) {
			return nil, errors.New(ae.Msg)
		}
		return nil, err
	}
	return url.Parse(s)
}

// ValidPin reports whether p is a SHA-256 fingerprint in lower-case hex.
func ValidPin(p string) bool {
	if len(p) != 64 {
		return false
	}
	for i := 0; i < len(p); i++ {
		if !(p[i] >= '0' && p[i] <= '9' || p[i] >= 'a' && p[i] <= 'f') {
			return false
		}
	}
	return true
}

// Fingerprint returns the lower-case hex SHA-256 of a certificate's DER.
func Fingerprint(der []byte) string {
	h := sha256.Sum256(der)
	return hex.EncodeToString(h[:])
}

// NewClient returns a client for cfg.
func NewClient(cfg Config) (*Client, error) {
	base, err := ParseBaseURL(cfg.BaseURL)
	if err != nil {
		return nil, &Error{Kind: KindError, Msg: "base URL " + err.Error()}
	}
	if cfg.PinSHA256 != "" && !ValidPin(cfg.PinSHA256) {
		return nil, &Error{Kind: KindError, Msg: "certificate pin must be 64 lower-case hex digits"}
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = DefaultRequestTimeout
	}
	if cfg.MaxBody <= 0 {
		cfg.MaxBody = DefaultMaxBody
	}
	c := &Client{cfg: cfg, base: base}
	tc := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: base.Hostname(), RootCAs: cfg.RootCAs}
	if cfg.PinSHA256 != "" {
		// Pinned: the chain is not judged by the roots; the presented leaf
		// must be the pinned certificate, checked in verifyPinned. Every
		// other certificate fails the handshake.
		tc.InsecureSkipVerify = true
		tc.VerifyConnection = c.verifyPinned
	} else {
		// Standard verification by crypto/tls; this only records what was
		// presented once it has passed.
		tc.VerifyConnection = c.recordVerified
	}
	tr := &http.Transport{
		Proxy:               nil, // credentials go to the device only
		DialContext:         (&net.Dialer{Timeout: cfg.RequestTimeout, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout: cfg.RequestTimeout,
		// Each request is bounded by its context (RequestTimeout, or
		// HistoryTimeout for a history file); this is only a backstop.
		ResponseHeaderTimeout: max(cfg.RequestTimeout, HistoryTimeout),
		MaxIdleConns:          2,
		IdleConnTimeout:       90 * time.Second,
		ForceAttemptHTTP2:     true,
		TLSClientConfig:       tc,
	}
	c.http = &http.Client{
		Transport: tr,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse // never follow; a 3xx is an error
		},
	}
	return c, nil
}

func (c *Client) info(leaf *x509.Certificate) TLSInfo {
	return TLSInfo{FingerprintSHA256: Fingerprint(leaf.Raw), Pinned: c.cfg.PinSHA256 != "",
		Subject: leaf.Subject.String(), NotAfter: leaf.NotAfter.UTC().Format(time.RFC3339)}
}

func (c *Client) setTLS(i TLSInfo) {
	c.mu.Lock()
	c.tl = i
	c.mu.Unlock()
}

// recordVerified runs after crypto/tls verified the chain and host name.
func (c *Client) recordVerified(cs tls.ConnectionState) error {
	if len(cs.PeerCertificates) == 0 {
		return errors.New("no certificate presented")
	}
	i := c.info(cs.PeerCertificates[0])
	i.ChainVerified = true
	c.setTLS(i)
	return nil
}

var errPinMismatch = errors.New("the device certificate does not match the pinned fingerprint")

// verifyPinned accepts exactly the pinned leaf certificate. Whether the
// chain would also verify is recorded for the admin page only.
func (c *Client) verifyPinned(cs tls.ConnectionState) error {
	if len(cs.PeerCertificates) == 0 {
		return errors.New("no certificate presented")
	}
	leaf := cs.PeerCertificates[0]
	i := c.info(leaf)
	inter := x509.NewCertPool()
	for _, ic := range cs.PeerCertificates[1:] {
		inter.AddCert(ic)
	}
	_, verr := leaf.Verify(x509.VerifyOptions{Roots: c.cfg.RootCAs, Intermediates: inter, DNSName: c.base.Hostname()})
	i.ChainVerified = verr == nil
	if verr != nil {
		i.ChainError = verr.Error()
	}
	i.PinMatches = i.FingerprintSHA256 == c.cfg.PinSHA256
	c.setTLS(i)
	if !i.PinMatches {
		return errPinMismatch
	}
	return nil
}

// LastTLS returns the certificate seen on the last TLS connection, also
// one that failed verification; the zero value before any (and for http).
func (c *Client) LastTLS() TLSInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.tl
}

// Get requests one of the allowed state paths and returns its "data"
// member (or the whole body when it has none).
func (c *Client) Get(ctx context.Context, path string) (json.RawMessage, error) {
	if !getPaths[path] {
		return nil, &Error{Kind: KindError, Msg: "path not allowed: " + path}
	}
	return c.do(ctx, http.MethodGet, path, nil, c.cfg.RequestTimeout, c.cfg.MaxBody)
}

// SatellitePositions sends the satellite position query of module's
// receiver and returns the body's "data" member (or the whole body).
func (c *Client) SatellitePositions(ctx context.Context, module string) (json.RawMessage, error) {
	p, ok := SatellitePositionsPath(module)
	if !ok {
		return nil, &Error{Kind: KindError, Msg: "invalid module name"}
	}
	return c.do(ctx, http.MethodPost, p, []byte("{}"), c.cfg.RequestTimeout, c.cfg.MaxBody)
}

// SatelliteHistoryFiles lists the sky history files of module's receiver,
// oldest first (the last one is the file being written). The query is
// read-only, like the satellite positions.
func (c *Client) SatelliteHistoryFiles(ctx context.Context, module string) ([]string, error) {
	p, ok := SatelliteHistoryFilesPath(module)
	if !ok {
		return nil, &Error{Kind: KindError, Msg: "invalid module name"}
	}
	raw, err := c.do(ctx, http.MethodPost, p, []byte("{}"), c.cfg.RequestTimeout, c.cfg.MaxBody)
	if err != nil {
		return nil, err
	}
	files, ok := parseHistoryFiles(raw)
	if !ok {
		return nil, &Error{Kind: KindError, Msg: p + ": no file list in the response"}
	}
	return files, nil
}

// SatelliteHistory returns one sky history file (SKY1, decoded from the
// response's base64), bounded by HistoryTimeout and MaxHistoryBody.
func (c *Client) SatelliteHistory(ctx context.Context, module, id string) ([]byte, error) {
	p, ok := SatelliteHistoryPath(module)
	if !ok {
		return nil, &Error{Kind: KindError, Msg: "invalid module name"}
	}
	if !historyFileID.MatchString(id) {
		return nil, &Error{Kind: KindError, Msg: "invalid history file id"}
	}
	body, err := json.Marshal(map[string]string{"id": id})
	if err != nil {
		return nil, &Error{Kind: KindError, Msg: "encode request: " + err.Error()}
	}
	raw, err := c.do(ctx, http.MethodPost, p, body, HistoryTimeout, MaxHistoryBody)
	if err != nil {
		return nil, err
	}
	b, ok := parseHistoryData(raw)
	if !ok {
		return nil, &Error{Kind: KindError, Msg: p + ": no file data in the response"}
	}
	return b, nil
}

func (c *Client) do(ctx context.Context, method, path string, body []byte, timeout time.Duration, maxBody int64) (json.RawMessage, error) {
	u := *c.base
	u.Path = apiPrefix + path
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return nil, &Error{Kind: KindError, Msg: "build request: " + c.scrub(err.Error())}
	}
	req.SetBasicAuth(c.cfg.Username, c.cfg.Password)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, c.transportError(path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, c.transportError(path, err)
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return nil, &Error{Kind: KindUnauthorized, Msg: fmt.Sprintf("%s: HTTP %d (check the user name, the password and the account's permissions)", path, resp.StatusCode)}
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return nil, &Error{Kind: KindError, Msg: fmt.Sprintf("%s: HTTP %d redirect, not followed", path, resp.StatusCode)}
	case resp.StatusCode != http.StatusOK:
		return nil, &Error{Kind: KindError, Msg: fmt.Sprintf("%s: HTTP %d", path, resp.StatusCode)}
	}
	if int64(len(data)) > maxBody {
		return nil, &Error{Kind: KindError, Msg: fmt.Sprintf("%s: response larger than %d bytes", path, maxBody)}
	}
	var env struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, &Error{Kind: KindError, Msg: path + ": response is not JSON"}
	}
	if len(env.Data) > 0 && string(env.Data) != "null" {
		return env.Data, nil
	}
	return data, nil
}

// transportError classifies a failed round trip. A certificate that failed
// the standard verification is recorded (LastTLS), so "test now" can show
// its fingerprint for pinning.
func (c *Client) transportError(path string, err error) error {
	msg := c.scrub(err.Error())
	var cv *tls.CertificateVerificationError
	if errors.As(err, &cv) && len(cv.UnverifiedCertificates) > 0 {
		i := c.info(cv.UnverifiedCertificates[0])
		i.ChainError = c.scrub(cv.Err.Error())
		c.setTLS(i)
	}
	switch {
	case errors.Is(err, errPinMismatch):
		return &Error{Kind: KindTLS, Msg: path + ": " + errPinMismatch.Error()}
	case cv != nil:
		return &Error{Kind: KindTLS, Msg: path + ": certificate not trusted (" + c.scrub(cv.Err.Error()) + "); check its fingerprint and pin it"}
	case strings.Contains(msg, "tls:") || strings.Contains(msg, "x509:"):
		return &Error{Kind: KindTLS, Msg: path + ": " + msg}
	}
	return &Error{Kind: KindUnreachable, Msg: path + ": " + msg}
}

// scrub removes the password from a text (a library might echo it).
func (c *Client) scrub(s string) string {
	if c.cfg.Password != "" {
		s = strings.ReplaceAll(s, c.cfg.Password, "***")
	}
	return s
}

// CloseIdle closes idle connections (after a one-off test).
func (c *Client) CloseIdle() { c.http.CloseIdleConnections() }
