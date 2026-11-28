package adminsvc

import (
	"context"
	"encoding/json"
	"net"
	"strings"
	"sync"
	"time"

	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/deviceapi"
	"sixtopia.net/ticktrace/internal/secret"
	"sixtopia.net/ticktrace/internal/store"
)

// DeviceAPIStore is the repository subset of the device API service
// (implemented by *store.Store).
type DeviceAPIStore interface {
	GetServer(ctx context.Context, id int64) (store.Server, bool, error)
	GetSNMPTarget(ctx context.Context, serverID int64) (store.SNMPTarget, bool, error)
	GetDeviceAPITarget(ctx context.Context, serverID int64) (store.DeviceAPITarget, bool, error)
	ModifyDeviceAPITarget(ctx context.Context, serverID int64, fn func(sv store.Server, prev *store.DeviceAPITarget) (store.DeviceAPITarget, error)) error
	RemoveDeviceAPITarget(ctx context.Context, serverID int64) error
}

// DeviceAPIPoller reads a device once without storing anything
// (*deviceapi.Poller's Poll).
type DeviceAPIPoller interface {
	Poll(ctx context.Context, t store.DeviceAPITarget) (deviceapi.Result, error)
}

// DeviceAPIHistoryProber lists the unit's sky history files without
// reading them (*deviceapi.Poller). A poller without it reports no history
// in tests.
type DeviceAPIHistoryProber interface {
	HistoryFileCount(ctx context.Context, t store.DeviceAPITarget) (int, error)
}

// DeviceAPI manages the meinbergOS REST API source of each server: its
// settings, the sealed password, the certificate pin and "test now".
type DeviceAPI struct {
	st       DeviceAPIStore
	box      *secret.Box
	poller   DeviceAPIPoller // nil: tests report "unavailable"
	timeout  time.Duration
	cooldown time.Duration
	now      func() time.Time

	mu   sync.Mutex
	busy map[int64]bool
	last map[int64]time.Time
}

// NewDeviceAPI returns the device API service.
func NewDeviceAPI(st DeviceAPIStore, box *secret.Box, poller DeviceAPIPoller) *DeviceAPI {
	return &DeviceAPI{st: st, box: box, poller: poller, timeout: deviceapi.PollTimeout + 5*time.Second,
		cooldown: TestCooldown, now: time.Now, busy: map[int64]bool{}, last: map[int64]time.Time{}}
}

// SetClock replaces the clock of the test cooldown (tests).
func (d *DeviceAPI) SetClock(now func() time.Time) { d.now = now }

// DeviceAPIInput is the API block of a server. The password is write-only:
// left out it keeps the stored one as long as the base URL stays the same.
// BaseURL "" selects https://<server host>; IntervalS 0 selects 60. A nil
// pin keeps the stored pin (same base URL only), "" removes it. A nil
// public flag keeps the stored value (default: public).
type DeviceAPIInput struct {
	Enabled        bool    `json:"enabled"`
	BaseURL        string  `json:"base_url"`
	Username       string  `json:"username"`
	Password       Secret  `json:"password"`
	TLSPinSHA256   *string `json:"tls_pin_sha256"`
	IntervalS      int     `json:"interval_s"`
	PublicReceiver *bool   `json:"public_receiver"`
	PublicAntenna  *bool   `json:"public_antenna"`
	PublicSystem   *bool   `json:"public_system"`
	PublicSkyplot  *bool   `json:"public_skyplot"`
	// PublicSignalEnv is the signal environment analysis (gnss-env).
	PublicSignalEnv *bool `json:"public_signal_env"`
}

// DeviceAPIView is the API block as the admin API shows it. The password
// appears only as CredSet or CredNotSet.
type DeviceAPIView struct {
	Enabled        bool   `json:"enabled"`
	BaseURL        string `json:"base_url"`
	Username       string `json:"username"`
	Password       string `json:"password"`
	TLSPinSHA256   string `json:"tls_pin_sha256"`
	IntervalS      int    `json:"interval_s"`
	PublicReceiver bool   `json:"public_receiver"`
	PublicAntenna  bool   `json:"public_antenna"`
	PublicSystem   bool   `json:"public_system"`
	PublicSkyplot  bool   `json:"public_skyplot"`
	// PublicSignalEnv is the signal environment analysis (gnss-env).
	PublicSignalEnv bool `json:"public_signal_env"`
	// PublicPosition and PublicIdentifiers follow the server's SNMP flags
	// (both hidden without an SNMP block); shown here for reference.
	PublicPosition    bool `json:"public_position"`
	PublicIdentifiers bool `json:"public_identifiers"`
	// Status is "ok", "never", or the kind of the last error
	// ("unauthorized", "unreachable", "tls", "error").
	Status        string `json:"status"`
	LastOK        string `json:"last_ok"`
	LastError     string `json:"last_error"`
	LastErrorKind string `json:"last_error_kind"`
	LastErrorAt   string `json:"last_error_at"`
}

func deviceAPIViewOf(t store.DeviceAPITarget, snmp *store.SNMPTarget) DeviceAPIView {
	v := DeviceAPIView{
		Enabled: t.Enabled, BaseURL: t.BaseURL, Username: t.Username, Password: credState(t.PasswordEnc),
		TLSPinSHA256: t.TLSPinSHA256, IntervalS: t.PollIntervalS, PublicReceiver: t.PublicReceiver,
		PublicAntenna: t.PublicAntenna, PublicSystem: t.PublicSystem, PublicSkyplot: t.PublicSkyplot,
		PublicSignalEnv: t.PublicSignalEnv,
		LastOK:          timeString(t.LastOKNs), LastError: t.LastError, LastErrorKind: t.LastErrorKind,
		LastErrorAt: timeString(t.LastErrorNs),
	}
	if snmp != nil {
		v.PublicPosition, v.PublicIdentifiers = !snmp.HidePosition, !snmp.HideIdentifiers
	}
	switch {
	case t.LastError != "" && t.LastErrorNs >= t.LastOKNs && t.LastErrorKind != "":
		v.Status = t.LastErrorKind
	case t.LastOKNs > 0:
		v.Status = "ok"
	default:
		v.Status = "never"
	}
	return v
}

// auditMap is the API block for the audit diff, nested under "api". The
// password is a marker; replaced marks one written by this change.
func (v *DeviceAPIView) auditMap(replaced bool) map[string]any {
	if v == nil {
		return map[string]any{"api": nil}
	}
	pw := v.Password
	if replaced {
		pw = credReplaced
	}
	return map[string]any{"api": map[string]any{
		"enabled": v.Enabled, "base_url": v.BaseURL, "username": v.Username, "password": pw,
		"tls_pin_sha256": v.TLSPinSHA256, "interval_s": v.IntervalS, "public_receiver": v.PublicReceiver,
		"public_antenna": v.PublicAntenna, "public_system": v.PublicSystem, "public_skyplot": v.PublicSkyplot,
		"public_signal_env": v.PublicSignalEnv,
	}}
}

// Get returns the API block of server id (nil when it has none), or
// ErrNotFound for an unknown server.
func (d *DeviceAPI) Get(ctx context.Context, id int64) (*DeviceAPIView, error) {
	if _, ok, err := d.st.GetServer(ctx, id); err != nil {
		return nil, err
	} else if !ok {
		return nil, ErrNotFound
	}
	t, ok, err := d.st.GetDeviceAPITarget(ctx, id)
	if err != nil || !ok {
		return nil, err
	}
	var sp *store.SNMPTarget
	if s, has, err := d.st.GetSNMPTarget(ctx, id); err != nil {
		return nil, err
	} else if has {
		sp = &s
	}
	v := deviceAPIViewOf(t, sp)
	return &v, nil
}

// DefaultBaseURL is the base URL of a server's API when none is given.
func DefaultBaseURL(host string) string {
	h := host
	if ip := net.ParseIP(host); ip != nil && ip.To4() == nil {
		h = "[" + host + "]"
	}
	return "https://" + h
}

// validDeviceAPI checks in against prev and returns the target to store
// and the new password to seal ("" when the stored one is kept).
func validDeviceAPI(sv store.Server, in DeviceAPIInput, prev *store.DeviceAPITarget) (store.DeviceAPITarget, string, error) {
	t := store.DeviceAPITarget{ServerID: sv.ID, Enabled: in.Enabled, Username: in.Username,
		PublicReceiver: true, PublicAntenna: true, PublicSystem: true, PublicSkyplot: true, PublicSignalEnv: true}
	if prev != nil {
		t.PublicReceiver, t.PublicAntenna, t.PublicSystem, t.PublicSkyplot, t.PublicSignalEnv =
			prev.PublicReceiver, prev.PublicAntenna, prev.PublicSystem, prev.PublicSkyplot, prev.PublicSignalEnv
		t.LastOKNs, t.LastError, t.LastErrorKind, t.LastErrorNs = prev.LastOKNs, prev.LastError, prev.LastErrorKind, prev.LastErrorNs
	}
	for _, f := range []struct {
		in  *bool
		dst *bool
	}{{in.PublicReceiver, &t.PublicReceiver}, {in.PublicAntenna, &t.PublicAntenna}, {in.PublicSystem, &t.PublicSystem},
		{in.PublicSkyplot, &t.PublicSkyplot}, {in.PublicSignalEnv, &t.PublicSignalEnv}} {
		if f.in != nil {
			*f.dst = *f.in
		}
	}
	var errs []error
	raw := in.BaseURL
	if raw == "" {
		raw = DefaultBaseURL(sv.Host)
	}
	base, err := adminval.DeviceAPIBaseURL(raw)
	errs = append(errs, err)
	t.BaseURL = base
	errs = append(errs, adminval.DeviceAPIUser(in.Username))
	iv := in.IntervalS
	if iv == 0 {
		iv = 60
	}
	errs = append(errs, adminval.DeviceAPIInterval(iv))
	t.PollIntervalS = iv
	sameURL := prev != nil && prev.BaseURL == base
	switch {
	case in.TLSPinSHA256 != nil:
		pin, err := adminval.DeviceAPIPin(*in.TLSPinSHA256)
		errs = append(errs, err)
		t.TLSPinSHA256 = pin
	case sameURL:
		t.TLSPinSHA256 = prev.TLSPinSHA256
	}
	var plain string
	v, given, err := checkSecret("api.password", in.Password, adminval.DeviceAPIPassword)
	switch {
	case err != nil:
		errs = append(errs, err)
	case given:
		plain = v
	case sameURL && len(prev.PasswordEnc) > 0:
		t.PasswordEnc = prev.PasswordEnc
	case prev != nil && len(prev.PasswordEnc) > 0:
		errs = append(errs, adminval.Invalid("api.password", "the password must be entered again: the base URL changed"))
	default:
		errs = append(errs, adminval.Invalid("api.password", "the password is required"))
	}
	if err := adminval.Join(errs...); err != nil {
		return t, "", err
	}
	return t, plain, nil
}

// Set creates or replaces the API block of server id. The password is
// sealed (bound to server and field) before it reaches the store. The
// block is read, checked and replaced in one transaction that holds the
// server's row lock. serverVersion, when not "", must be the server's
// current ServerView.Version (ErrVersion otherwise).
func (d *DeviceAPI) Set(ctx context.Context, id int64, in DeviceAPIInput, serverVersion string) (*DeviceAPIView, Change, error) {
	before, err := d.Get(ctx, id)
	if err != nil {
		return nil, Change{}, err
	}
	var replaced bool
	err = d.st.ModifyDeviceAPITarget(ctx, id, func(sv store.Server, prev *store.DeviceAPITarget) (store.DeviceAPITarget, error) {
		replaced = false
		if serverVersion != "" && versionOf(sv) != serverVersion {
			return store.DeviceAPITarget{}, ErrVersion
		}
		t, plain, err := validDeviceAPI(sv, in, prev)
		if err != nil {
			return t, err
		}
		if plain != "" {
			if d.box == nil {
				return t, ErrNoSecretKey
			}
			t.PasswordEnc = d.box.Seal([]byte(plain), secret.AADFor(deviceapi.SecretTable, id, deviceapi.FieldPassword))
			replaced = true
		}
		return t, nil
	})
	if err != nil {
		return nil, Change{}, notFound(err)
	}
	after, err := d.Get(ctx, id)
	if err != nil {
		return nil, Change{}, err
	}
	return after, Change{Before: before.auditMap(false), After: after.auditMap(replaced)}, nil
}

// Remove deletes the API block of server id (its data is kept).
func (d *DeviceAPI) Remove(ctx context.Context, id int64) (Change, error) {
	before, err := d.Get(ctx, id)
	if err != nil {
		return Change{}, err
	}
	if before == nil {
		return Change{}, ErrNotFound
	}
	if err := d.st.RemoveDeviceAPITarget(ctx, id); err != nil {
		return Change{}, notFound(err)
	}
	return Change{Before: before.auditMap(false), After: map[string]any{"api": nil}}, nil
}

// DeviceAPITest is the outcome of one API test: the certificate the device
// presented (for pinning), the decoded snapshot, or why it failed.
type DeviceAPITest struct {
	OK         bool              `json:"ok"`
	At         string            `json:"at"`
	DurationNs int64             `json:"duration_ns"`
	Error      string            `json:"error"`
	ErrorKind  string            `json:"error_kind"`
	Partial    []string          `json:"partial"`
	TLS        deviceapi.TLSInfo `json:"tls"`
	Snapshot   json.RawMessage   `json:"snapshot"`
	// History tells whether the unit's sky history can be read (it fills
	// the gaps between polls for the signal environment). Its absence
	// never fails the test.
	History *DeviceAPIHistory `json:"history"`
}

// DeviceAPIHistory is the outcome of listing the sky history files.
type DeviceAPIHistory struct {
	Available bool   `json:"available"`
	Files     int    `json:"files"`
	Note      string `json:"note"`
}

// Test reads server id's device once with the stored settings, without
// storing anything. One test per server at a time and TestCooldown between
// tests, as for "test now". ErrNotFound when the server has no API block.
func (d *DeviceAPI) Test(ctx context.Context, id int64) (DeviceAPITest, error) {
	t, ok, err := d.st.GetDeviceAPITarget(ctx, id)
	if err != nil {
		return DeviceAPITest{}, err
	}
	if !ok {
		return DeviceAPITest{}, ErrNotFound
	}
	if d.poller == nil {
		return DeviceAPITest{Error: "this process has no device API poller", ErrorKind: string(deviceapi.KindError)}, nil
	}
	if err := d.acquire(id); err != nil {
		return DeviceAPITest{}, err
	}
	defer d.release(id)
	ctx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()
	res, perr := d.poller.Poll(ctx, t)
	// The poller keeps the password out of its texts; scrub once more, as
	// "test now" does for SNMP, in case a device or library echoes it.
	scrub := d.scrubber(t)
	out := DeviceAPITest{OK: perr == nil, At: timeString(res.AtNs), DurationNs: res.DurationNs, TLS: res.TLS, Partial: []string{}}
	out.TLS.ChainError = scrub(out.TLS.ChainError)
	for _, p := range res.Partial {
		out.Partial = append(out.Partial, scrub(p))
	}
	if perr != nil {
		out.Error, out.ErrorKind = scrub(perr.Error()), string(deviceapi.KindOf(perr))
		return out, nil
	}
	if hp, ok := d.poller.(DeviceAPIHistoryProber); ok {
		n, herr := hp.HistoryFileCount(ctx, t)
		out.History = &DeviceAPIHistory{Available: herr == nil && n > 0, Files: n}
		if herr != nil {
			out.History.Note = scrub(herr.Error())
		}
	}
	b, err := json.Marshal(res.Snapshot)
	if err != nil {
		return DeviceAPITest{}, err
	}
	if s := scrub(string(b)); s != string(b) {
		// A text field held the password: drop the snapshot rather than
		// rewrite JSON by hand.
		out.Snapshot = json.RawMessage(`null`)
		out.Partial = append(out.Partial, "snapshot withheld: it contained the password")
		return out, nil
	}
	out.Snapshot = b
	return out, nil
}

// scrubber returns a function that blanks t's password out of a text.
func (d *DeviceAPI) scrubber(t store.DeviceAPITarget) func(string) string {
	pw := ""
	if d.box != nil && len(t.PasswordEnc) > 0 {
		if pt, err := d.box.Open(t.PasswordEnc, secret.AADFor(deviceapi.SecretTable, t.ServerID, deviceapi.FieldPassword)); err == nil {
			pw = string(pt)
		}
	}
	return func(s string) string {
		if pw == "" {
			return s
		}
		return strings.ReplaceAll(s, pw, "***")
	}
}

func (d *DeviceAPI) acquire(id int64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.busy[id] {
		return ErrBusy
	}
	if last, ok := d.last[id]; ok {
		if left := d.cooldown - d.now().Sub(last); left > 0 {
			return &CooldownError{RetryAfter: left}
		}
		delete(d.last, id)
	}
	d.busy[id] = true
	return nil
}

func (d *DeviceAPI) release(id int64) {
	d.mu.Lock()
	defer d.mu.Unlock()
	delete(d.busy, id)
	d.last[id] = d.now()
}
