package adminsvc

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/auth"
	"sixtopia.net/ticktrace/internal/deviceapi"
	"sixtopia.net/ticktrace/internal/secret"
	"sixtopia.net/ticktrace/internal/secretscan"
	"sixtopia.net/ticktrace/internal/store"
)

const apiPW = "dev-API-pass-9k2"

type fakeAPIPoller struct {
	res   deviceapi.Result
	err   error
	calls int
	got   store.DeviceAPITarget
}

func (p *fakeAPIPoller) Poll(_ context.Context, t store.DeviceAPITarget) (deviceapi.Result, error) {
	p.calls++
	p.got = t
	return p.res, p.err
}

func newAPI(t *testing.T) (*DeviceAPI, *fakeStore, int64, *fakeAPIPoller) {
	f := newFakeStore()
	id := f.id()
	f.servers[id] = store.Server{ID: id, Host: "2001:db8::5", Port: 123, Label: "dev", Enabled: true, IntervalS: 64}
	p := &fakeAPIPoller{}
	return NewDeviceAPI(f, testBox(t), p), f, id, p
}

func ptr[T any](v T) *T { return &v }

func TestDeviceAPISetDefaultsSealsAndAudits(t *testing.T) {
	ctx := context.Background()
	d, f, id, _ := newAPI(t)
	v, err := d.Get(ctx, id)
	require.NoError(t, err)
	require.Nil(t, v)

	v, ch, err := d.Set(ctx, id, DeviceAPIInput{Enabled: true, Username: "monitor", Password: NewSecret(apiPW)}, "")
	require.NoError(t, err)
	assert.Equal(t, "https://[2001:db8::5]", v.BaseURL, "default: https to the server host")
	assert.Equal(t, 60, v.IntervalS)
	assert.Equal(t, CredSet, v.Password)
	assert.True(t, v.PublicReceiver && v.PublicAntenna && v.PublicSystem && v.PublicSkyplot, "groups public by default")
	assert.False(t, v.PublicPosition || v.PublicIdentifiers, "no SNMP block: position and identifiers hidden")
	assert.Equal(t, "never", v.Status)
	stored := f.apis[id]
	pt, err := testBox(t).Open(stored.PasswordEnc, secret.AADFor(deviceapi.SecretTable, id, deviceapi.FieldPassword))
	require.NoError(t, err)
	assert.Equal(t, apiPW, string(pt))
	diff, err := ch.Diff()
	require.NoError(t, err)
	secretscan.AssertNone(t, jsonOf(t, diff), apiPW)
	secretscan.AssertNone(t, jsonOf(t, v), apiPW)
	assert.Contains(t, jsonOf(t, diff), "api")

	// SNMP flags show through.
	f.targets[id] = store.SNMPTarget{ServerID: id, HidePosition: false, HideIdentifiers: true}
	v, err = d.Get(ctx, id)
	require.NoError(t, err)
	assert.True(t, v.PublicPosition)
	assert.False(t, v.PublicIdentifiers)
}

func TestDeviceAPIPasswordAndPinKeptOnlyForTheSameURL(t *testing.T) {
	ctx := context.Background()
	d, f, id, _ := newAPI(t)
	pin := strings.Repeat("ab", 32)
	_, _, err := d.Set(ctx, id, DeviceAPIInput{Enabled: true, BaseURL: "https://dev.example", Username: "m",
		Password: NewSecret(apiPW), TLSPinSHA256: ptr(strings.ToUpper(pin))}, "")
	require.NoError(t, err)
	assert.Equal(t, pin, f.apis[id].TLSPinSHA256, "normalised")
	enc := f.apis[id].PasswordEnc

	// Same URL, no password, no pin: both kept; flags changed.
	v, ch, err := d.Set(ctx, id, DeviceAPIInput{Enabled: false, BaseURL: "https://DEV.example/", Username: "m2",
		PublicAntenna: ptr(false), IntervalS: 120}, "")
	require.NoError(t, err)
	assert.Equal(t, enc, f.apis[id].PasswordEnc)
	assert.Equal(t, pin, v.TLSPinSHA256)
	assert.False(t, v.PublicAntenna)
	assert.True(t, v.PublicReceiver, "unset flags keep their value")
	diff, _ := ch.Diff()
	assert.NotContains(t, jsonOf(t, diff), "password", "an unchanged password is not in the diff")

	// Pin removed explicitly.
	v, _, err = d.Set(ctx, id, DeviceAPIInput{Enabled: true, BaseURL: "https://dev.example", Username: "m", TLSPinSHA256: ptr("")}, "")
	require.NoError(t, err)
	assert.Empty(t, v.TLSPinSHA256)

	// Another URL: the password must be entered again, the pin is dropped.
	_, _, err = d.Set(ctx, id, DeviceAPIInput{Enabled: true, BaseURL: "https://other.example", Username: "m"}, "")
	var ae *adminval.Error
	require.ErrorAs(t, err, &ae)
	assert.Equal(t, "api.password", ae.Field)
	assert.Contains(t, ae.Msg, "base URL changed")
	_, _, err = d.Set(ctx, id, DeviceAPIInput{Enabled: true, BaseURL: "https://dev.example", Username: "m", TLSPinSHA256: ptr(pin)}, "")
	require.NoError(t, err)
	v, ch, err = d.Set(ctx, id, DeviceAPIInput{Enabled: true, BaseURL: "https://other.example", Username: "m", Password: NewSecret(apiPW + "2")}, "")
	require.NoError(t, err)
	assert.Empty(t, v.TLSPinSHA256, "a pin is bound to its URL")
	diff, _ = ch.Diff()
	assert.Equal(t, auth.RedactedValue, jsonPath(diff, "api", "password"))
}

func TestDeviceAPIValidation(t *testing.T) {
	ctx := context.Background()
	d, _, id, _ := newAPI(t)
	_, _, err := d.Set(ctx, id, DeviceAPIInput{BaseURL: "ftp://x", Username: "", IntervalS: 5, Password: NewSecret("ab"),
		TLSPinSHA256: ptr("zz")}, "")
	var many adminval.Errors
	require.ErrorAs(t, err, &many)
	var fields []string
	for _, e := range many {
		fields = append(fields, e.Field)
	}
	assert.ElementsMatch(t, []string{"api.base_url", "api.username", "api.interval_s", "api.tls_pin_sha256", "api.password"}, fields)
	_, _, err = d.Set(ctx, id, DeviceAPIInput{Username: "m"}, "")
	require.ErrorAs(t, err, new(*adminval.Error))
	_, _, err = d.Set(ctx, id, DeviceAPIInput{Username: "m", Password: NewSecret("")}, "")
	require.Error(t, err)
	_, _, err = d.Set(ctx, id, DeviceAPIInput{Username: "m", Password: NewSecret(apiPW)}, "stale")
	require.ErrorIs(t, err, ErrVersion)
	_, _, err = d.Set(ctx, 999, DeviceAPIInput{Username: "m", Password: NewSecret(apiPW)}, "")
	require.ErrorIs(t, err, ErrNotFound)
	nobox := NewDeviceAPI(d.st, nil, nil)
	_, _, err = nobox.Set(ctx, id, DeviceAPIInput{Username: "m", Password: NewSecret(apiPW)}, "")
	require.ErrorIs(t, err, ErrNoSecretKey)
}

func TestDeviceAPIRemove(t *testing.T) {
	ctx := context.Background()
	d, f, id, _ := newAPI(t)
	_, err := d.Remove(ctx, id)
	require.ErrorIs(t, err, ErrNotFound)
	_, _, err = d.Set(ctx, id, DeviceAPIInput{Username: "m", Password: NewSecret(apiPW)}, "")
	require.NoError(t, err)
	ch, err := d.Remove(ctx, id)
	require.NoError(t, err)
	assert.Empty(t, f.apis)
	diff, err := ch.Diff()
	require.NoError(t, err)
	secretscan.AssertNone(t, jsonOf(t, diff), apiPW)
}

func TestDeviceAPITestScrubsAndCoolsDown(t *testing.T) {
	ctx := context.Background()
	d, _, id, p := newAPI(t)
	now := time.Unix(1_800_000_000, 0)
	d.SetClock(func() time.Time { return now })
	_, err := d.Test(ctx, id)
	require.ErrorIs(t, err, ErrNotFound)
	_, _, err = d.Set(ctx, id, DeviceAPIInput{Username: "m", Password: NewSecret(apiPW)}, "")
	require.NoError(t, err)

	p.res = deviceapi.Result{AtNs: 5, TLS: deviceapi.TLSInfo{FingerprintSHA256: strings.Repeat("cd", 32), ChainError: "bad " + apiPW},
		Partial: []string{"x " + apiPW}}
	p.err = &deviceapi.Error{Kind: deviceapi.KindTLS, Msg: "untrusted " + apiPW}
	r, err := d.Test(ctx, id)
	require.NoError(t, err)
	assert.False(t, r.OK)
	assert.Equal(t, "tls", r.ErrorKind)
	assert.Equal(t, strings.Repeat("cd", 32), r.TLS.FingerprintSHA256)
	secretscan.AssertNone(t, jsonOf(t, r), apiPW)

	_, err = d.Test(ctx, id)
	require.ErrorIs(t, err, ErrCooldown)
	now = now.Add(TestCooldown)
	p.err = nil
	p.res = deviceapi.Result{AtNs: 6, Snapshot: deviceapi.Snapshot{Module: "clk1"}}
	r, err = d.Test(ctx, id)
	require.NoError(t, err)
	assert.True(t, r.OK)
	assert.JSONEq(t, `{"module":"clk1"}`, string(r.Snapshot))
	assert.Equal(t, 2, p.calls)

	now = now.Add(TestCooldown)
	p.res = deviceapi.Result{AtNs: 7, Snapshot: deviceapi.Snapshot{Module: "clk1", Receiver: &deviceapi.Receiver{Model: apiPW}}}
	r, err = d.Test(ctx, id)
	require.NoError(t, err)
	secretscan.AssertNone(t, jsonOf(t, r), apiPW)
}

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

// jsonPath reads a nested diff entry; a redacted change is a plain string.
func jsonPath(m map[string]any, keys ...string) any {
	var cur any = m
	for _, k := range keys {
		mm, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur = mm[k]
	}
	return cur
}

// historyPoller also lists the sky history.
type historyPoller struct {
	fakeAPIPoller
	files int
	herr  error
}

func (p *historyPoller) HistoryFileCount(context.Context, store.DeviceAPITarget) (int, error) {
	return p.files, p.herr
}

func TestDeviceAPITestReportsHistory(t *testing.T) {
	ctx := context.Background()
	f := newFakeStore()
	id := f.id()
	f.servers[id] = store.Server{ID: id, Host: "dev.example", Port: 123, Label: "dev", Enabled: true, IntervalS: 64}
	p := &historyPoller{files: 2}
	d := NewDeviceAPI(f, testBox(t), p)
	now := time.Unix(1_800_000_000, 0)
	d.SetClock(func() time.Time { return now })
	_, _, err := d.Set(ctx, id, DeviceAPIInput{Username: "m", Password: NewSecret(apiPW)}, "")
	require.NoError(t, err)
	r, err := d.Test(ctx, id)
	require.NoError(t, err)
	require.True(t, r.OK)
	assert.Equal(t, &DeviceAPIHistory{Available: true, Files: 2}, r.History)

	// No history: the test still passes and says why.
	now = now.Add(TestCooldown)
	p.files, p.herr = 0, &deviceapi.Error{Kind: deviceapi.KindError, Msg: "HTTP 404 " + apiPW}
	r, err = d.Test(ctx, id)
	require.NoError(t, err)
	assert.True(t, r.OK)
	require.NotNil(t, r.History)
	assert.False(t, r.History.Available)
	assert.Contains(t, r.History.Note, "HTTP 404")
	secretscan.AssertNone(t, jsonOf(t, r), apiPW)

	// A poller without history support reports none.
	d2, _, id2, _ := newAPI(t)
	_, _, err = d2.Set(ctx, id2, DeviceAPIInput{Username: "m", Password: NewSecret(apiPW)}, "")
	require.NoError(t, err)
	r, err = d2.Test(ctx, id2)
	require.NoError(t, err)
	assert.Nil(t, r.History)
}
