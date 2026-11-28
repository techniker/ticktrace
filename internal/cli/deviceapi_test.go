package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/adminsvc"
	"sixtopia.net/ticktrace/internal/deviceapi"
	"sixtopia.net/ticktrace/internal/secret"
	"sixtopia.net/ticktrace/internal/store"
)

const cliAPIPass = "cli-api-Pass-77"

type fakeAPIStore struct {
	servers map[int64]store.Server
	apis    map[int64]store.DeviceAPITarget
}

func (f *fakeAPIStore) GetServer(_ context.Context, id int64) (store.Server, bool, error) {
	s, ok := f.servers[id]
	return s, ok, nil
}
func (f *fakeAPIStore) GetSNMPTarget(context.Context, int64) (store.SNMPTarget, bool, error) {
	return store.SNMPTarget{}, false, nil
}
func (f *fakeAPIStore) GetDeviceAPITarget(_ context.Context, id int64) (store.DeviceAPITarget, bool, error) {
	t, ok := f.apis[id]
	return t, ok, nil
}
func (f *fakeAPIStore) ModifyDeviceAPITarget(_ context.Context, id int64, fn func(store.Server, *store.DeviceAPITarget) (store.DeviceAPITarget, error)) error {
	sv, ok := f.servers[id]
	if !ok {
		return pgx.ErrNoRows
	}
	var prev *store.DeviceAPITarget
	if t, ok := f.apis[id]; ok {
		prev = &t
	}
	t, err := fn(sv, prev)
	if err != nil {
		return err
	}
	t.ServerID = id
	f.apis[id] = t
	return nil
}
func (f *fakeAPIStore) RemoveDeviceAPITarget(_ context.Context, id int64) error {
	if _, ok := f.apis[id]; !ok {
		return pgx.ErrNoRows
	}
	delete(f.apis, id)
	return nil
}
func (f *fakeAPIStore) ListDeviceAPITargets(context.Context) ([]store.DeviceAPITarget, error) {
	var out []store.DeviceAPITarget
	for _, t := range f.apis {
		out = append(out, t)
	}
	return out, nil
}
func (f *fakeAPIStore) SetDeviceAPIEnabled(_ context.Context, id int64, e bool) error {
	t, ok := f.apis[id]
	if !ok {
		return pgx.ErrNoRows
	}
	t.Enabled = e
	f.apis[id] = t
	return nil
}

type cliAPIPoller struct{ res deviceapi.Result }

func (p cliAPIPoller) Poll(context.Context, store.DeviceAPITarget) (deviceapi.Result, error) {
	return p.res, &deviceapi.Error{Kind: deviceapi.KindTLS, Msg: "certificate not trusted"}
}

func newAPIDeps(t *testing.T) (APIDeps, *fakeAPIStore, *auditRec, *secret.Box) {
	box, err := secret.New(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	st := &fakeAPIStore{servers: map[int64]store.Server{1: {ID: 1, Host: "dev.example"}}, apis: map[int64]store.DeviceAPITarget{}}
	au, rec := newTestAudit()
	poller := cliAPIPoller{res: deviceapi.Result{TLS: deviceapi.TLSInfo{FingerprintSHA256: strings.Repeat("ef", 32), Subject: "CN=dev"}}}
	return APIDeps{Store: st, Service: adminsvc.NewDeviceAPI(st, box, poller), Audit: au}, st, rec, box
}

func runAPI(d APIDeps, stdin string, args ...string) (string, error) {
	var out bytes.Buffer
	err := RunAPI(context.Background(), d, args, strings.NewReader(stdin), &out)
	return out.String(), err
}

func TestAPISetReadsPasswordFromStdinAndAudits(t *testing.T) {
	d, st, rec, box := newAPIDeps(t)
	out, err := runAPI(d, cliAPIPass+"\n", "set", "1", "--user", "monitor", "--private", "skyplot,antenna", "--interval", "120")
	require.NoError(t, err, out)
	tg := st.apis[1]
	assert.Equal(t, "https://dev.example", tg.BaseURL)
	assert.Equal(t, 120, tg.PollIntervalS)
	assert.False(t, tg.PublicSkyplot)
	assert.False(t, tg.PublicAntenna)
	assert.True(t, tg.PublicReceiver)
	pt, err := box.Open(tg.PasswordEnc, secret.AADFor(deviceapi.SecretTable, 1, deviceapi.FieldPassword))
	require.NoError(t, err)
	assert.Equal(t, cliAPIPass, string(pt))
	row := requirePair(t, rec, "server.api.set", "server:1", "success")
	assert.NotContains(t, jsonOf(t, row.Diff), cliAPIPass)
	assert.NotContains(t, out, cliAPIPass)

	// Pin with the stored password kept.
	pin := strings.Repeat("AB:", 31) + "AB"
	_, err = runAPI(d, "", "set", "1", "--user", "monitor", "--keep-password", "--pin", pin)
	require.NoError(t, err)
	assert.Equal(t, strings.Repeat("ab", 32), st.apis[1].TLSPinSHA256)
	assert.Equal(t, tg.PasswordEnc, st.apis[1].PasswordEnc)
	_, err = runAPI(d, "", "set", "1", "--user", "monitor", "--keep-password", "--pin", "none")
	require.NoError(t, err)
	assert.Empty(t, st.apis[1].TLSPinSHA256)

	out, err = runAPI(d, "", "show", "1")
	require.NoError(t, err)
	assert.Contains(t, out, "password: set")
	assert.Contains(t, out, "private groups: none")
	assert.NotContains(t, out, cliAPIPass)

	// The signal environment group, audited like the others.
	_, err = runAPI(d, "", "set", "1", "--user", "monitor", "--keep-password", "--private", "signal-env")
	require.NoError(t, err)
	assert.False(t, st.apis[1].PublicSignalEnv)
	assert.True(t, st.apis[1].PublicSkyplot)
	row = requirePair(t, rec, "server.api.set", "server:1", "success")
	assert.Contains(t, jsonOf(t, row.Diff), "public_signal_env")
	out, err = runAPI(d, "", "show", "1")
	require.NoError(t, err)
	assert.Contains(t, out, "private groups: signal-env")
}

func TestAPISetRefusals(t *testing.T) {
	d, st, _, _ := newAPIDeps(t)
	_, err := runAPI(d, cliAPIPass+"\n", "set", "1")
	require.ErrorContains(t, err, "--user")
	_, err = runAPI(d, cliAPIPass+"\n", "set", "1", "--user", "u", "--password", cliAPIPass)
	require.Error(t, err, "no password flag")
	_, err = runAPI(d, cliAPIPass+"\n", "set", "1", "--user", "u", "--private", "nope")
	require.ErrorContains(t, err, "unknown group")
	_, err = runAPI(d, "", "set", "1", "--user", "u")
	require.ErrorContains(t, err, "password")
	_, err = runAPI(d, "ab\n", "set", "1", "--user", "u")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), `"ab"`)
	_, err = runAPI(d, cliAPIPass+"\n", "set", "1", "--user", "u", "--url", "ftp://x")
	require.ErrorContains(t, err, "base_url")
	_, err = runAPI(d, cliAPIPass+"\n", "set", "9", "--user", "u")
	require.Error(t, err)
	assert.Empty(t, st.apis)
}

func TestAPIEnableDisableRemoveTest(t *testing.T) {
	d, st, rec, _ := newAPIDeps(t)
	_, err := runAPI(d, "", "disable", "1")
	require.Error(t, err)
	_, err = runAPI(d, cliAPIPass+"\n", "set", "1", "--user", "u")
	require.NoError(t, err)
	_, err = runAPI(d, "", "disable", "1")
	require.NoError(t, err)
	assert.False(t, st.apis[1].Enabled)
	_, err = runAPI(d, "", "enable", "1")
	require.NoError(t, err)
	assert.True(t, st.apis[1].Enabled)

	out, err := runAPI(d, "", "test", "1")
	require.Error(t, err)
	assert.Contains(t, out, strings.Repeat("ef", 32))
	assert.Contains(t, out, "--pin "+strings.Repeat("ef", 32))
	assert.Contains(t, err.Error(), "tls")

	_, err = runAPI(d, "", "remove", "1")
	require.NoError(t, err)
	assert.Empty(t, st.apis)
	requirePair(t, rec, "server.api.remove", "server:1", "success")
	_, err = runAPI(d, "", "frobnicate")
	require.Error(t, err)
}
