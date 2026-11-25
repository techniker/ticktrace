package cli

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/auth"
	"sixtopia.net/ticktrace/internal/secret"
	"sixtopia.net/ticktrace/internal/snmppoll"
	"sixtopia.net/ticktrace/internal/store"
)

type fakeSNMPStore struct {
	servers []store.Server
	targets map[int64]store.SNMPTarget
	enabled map[int64]bool
	removed []int64
}

func (f *fakeSNMPStore) UpsertSNMPTarget(_ context.Context, t store.SNMPTarget) error {
	if f.targets == nil {
		f.targets = map[int64]store.SNMPTarget{}
	}
	f.targets[t.ServerID] = t
	return nil
}
func (f *fakeSNMPStore) GetSNMPTarget(_ context.Context, id int64) (store.SNMPTarget, bool, error) {
	t, ok := f.targets[id]
	return t, ok, nil
}
func (f *fakeSNMPStore) ListSNMPTargets(context.Context) ([]store.SNMPTarget, error) {
	var out []store.SNMPTarget
	for _, t := range f.targets {
		out = append(out, t)
	}
	return out, nil
}
func (f *fakeSNMPStore) SetSNMPEnabled(_ context.Context, id int64, e bool) error {
	if f.enabled == nil {
		f.enabled = map[int64]bool{}
	}
	f.enabled[id] = e
	if t, ok := f.targets[id]; ok {
		t.Enabled = e
		f.targets[id] = t
	}
	return nil
}
func (f *fakeSNMPStore) RemoveSNMPTarget(_ context.Context, id int64) error {
	f.removed = append(f.removed, id)
	delete(f.targets, id)
	return nil
}
func (f *fakeSNMPStore) ListServers(context.Context) ([]store.Server, error) { return f.servers, nil }

type fakePoll struct {
	rec store.SNMPPollRecord
	err error
}

func (f fakePoll) Poll(context.Context, store.Server, store.SNMPTarget) (store.SNMPPollRecord, error) {
	return f.rec, f.err
}

func newSNMPDeps(t *testing.T) (SNMPDeps, *fakeSNMPStore) {
	box, err := secret.New(bytes.Repeat([]byte{7}, 32))
	require.NoError(t, err)
	st := &fakeSNMPStore{servers: []store.Server{{ID: 1, Label: "L"}}}
	return SNMPDeps{Store: st, Box: box, Poller: fakePoll{}, Audit: testAudit()}, st
}

func runSNMP(d SNMPDeps, stdin string, args ...string) (string, error) {
	var out bytes.Buffer
	err := RunSNMP(context.Background(), d, args, strings.NewReader(stdin), &out)
	return out.String(), err
}

func TestSNMPSetV2cReadsCommunityFromStdin(t *testing.T) {
	d, st := newSNMPDeps(t)
	_, err := runSNMP(d, "s3cret\r\n", "set", "1", "--version", "2c")
	require.NoError(t, err)
	tg := st.targets[1]
	pt, err := d.Box.Open(tg.CommunityEnc, secret.AAD(1, snmppoll.FieldCommunity))
	require.NoError(t, err)
	assert.Equal(t, "s3cret", string(pt))
	assert.Equal(t, 161, tg.Port)
	assert.Equal(t, 60, tg.PollIntervalS)
	assert.True(t, tg.HidePosition)
	assert.True(t, tg.HideIdentifiers)
	assert.True(t, tg.Enabled)
	assert.Equal(t, "", tg.ProfileOverride)
}

func TestSNMPSetRejectsFlagSecret(t *testing.T) {
	d, st := newSNMPDeps(t)
	_, err := runSNMP(d, "x\n", "set", "1", "--version", "2c", "--community", "x")
	require.Error(t, err)
	assert.Empty(t, st.targets)
}

func TestSNMPSetV3(t *testing.T) {
	d, st := newSNMPDeps(t)
	_, err := runSNMP(d, "authpw-long\nprivpw-long\n", "set", "1", "--version", "3", "--user", "u",
		"--auth", "SHA256", "--priv", "AES256", "--show-position", "--show-identifiers", "--profile", "mbgos")
	require.NoError(t, err)
	tg := st.targets[1]
	a, err := d.Box.Open(tg.V3AuthPassEnc, secret.AAD(1, snmppoll.FieldV3AuthPass))
	require.NoError(t, err)
	p, err := d.Box.Open(tg.V3PrivPassEnc, secret.AAD(1, snmppoll.FieldV3PrivPass))
	require.NoError(t, err)
	assert.Equal(t, "authpw-long", string(a))
	assert.Equal(t, "privpw-long", string(p))
	assert.False(t, tg.HidePosition)
	assert.False(t, tg.HideIdentifiers)
	assert.Equal(t, "mbgos", tg.ProfileOverride)
	assert.Equal(t, "u", tg.V3User)
}

// RFC 3414 §11.2: a USM passphrase has at least 8 octets (adminval, the
// same rule as the admin API). The message never echoes it.
func TestSNMPSetV3RejectsShortPassphrase(t *testing.T) {
	d, st := newSNMPDeps(t)
	_, err := runSNMP(d, "short\nprivpw-long\n", "set", "1", "--version", "3", "--user", "u", "--auth", "SHA256", "--priv", "AES")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "short")
	assert.Contains(t, err.Error(), "v3_auth_pass")
	assert.Empty(t, st.targets)
}

func TestSNMPSetV3RejectsMD5(t *testing.T) {
	d, st := newSNMPDeps(t)
	_, err := runSNMP(d, "a\nb\n", "set", "1", "--version", "3", "--user", "u", "--auth", "MD5", "--priv", "AES")
	require.Error(t, err)
	assert.Empty(t, st.targets)
}

func TestSNMPSetMissingSecretLine(t *testing.T) {
	d, _ := newSNMPDeps(t)
	_, err := runSNMP(d, "authpw\n", "set", "1", "--version", "3", "--user", "u", "--auth", "SHA256", "--priv", "AES")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "privacy")
	assert.NotContains(t, err.Error(), "authpw")
	_, err = runSNMP(d, "", "set", "1", "--version", "2c")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "community")
}

func TestSNMPIntervalRange(t *testing.T) {
	d, st := newSNMPDeps(t)
	for _, iv := range []string{"9", "601"} {
		_, err := runSNMP(d, "comm\n", "set", "1", "--version", "2c", "--interval", iv)
		require.Error(t, err, iv)
	}
	for _, iv := range []string{"10", "600"} {
		_, err := runSNMP(d, "comm\n", "set", "1", "--version", "2c", "--interval", iv)
		require.NoError(t, err, iv)
	}
	assert.Equal(t, 600, st.targets[1].PollIntervalS)
}

func TestSNMPSetValidation(t *testing.T) {
	d, _ := newSNMPDeps(t)
	_, err := runSNMP(d, "comm\n", "set", "2", "--version", "2c")
	require.Error(t, err, "unknown server")
	_, err = runSNMP(d, "comm\n", "set", "1", "--version", "2c", "--port", "0")
	require.Error(t, err)
	_, err = runSNMP(d, "comm\n", "set", "1", "--version", "2c", "--port", "65536")
	require.Error(t, err)
	_, err = runSNMP(d, "comm\n", "set", "1", "--version", "2c", "--profile", "bogus")
	require.Error(t, err)
	_, err = runSNMP(d, "comm\n", "set", "1", "--version", "2c", "--profile", "auto")
	require.NoError(t, err)
}

func TestSNMPShowNeverPrintsSecrets(t *testing.T) {
	d, st := newSNMPDeps(t)
	_, err := runSNMP(d, "topsecretcommunity\n", "set", "1", "--version", "2c")
	require.NoError(t, err)
	st.targets[1] = withStatus(st.targets[1])
	for _, args := range [][]string{{"show"}, {"show", "1"}} {
		out, err := runSNMP(d, "", args...)
		require.NoError(t, err)
		assert.NotContains(t, out, "topsecretcommunity")
		assert.Contains(t, out, "auto (not yet detected)")
		assert.Contains(t, out, "2c")
		assert.Contains(t, out, "boom")
		assert.Contains(t, out, "1970-01-01T00:00:01Z")
	}
}

func withStatus(t store.SNMPTarget) store.SNMPTarget {
	t.LastOKNs = 1_000_000_000
	t.LastError = "boom"
	return t
}

func TestSNMPEnableDisableRemove(t *testing.T) {
	d, st := newSNMPDeps(t)
	_, err := runSNMP(d, "", "disable", "1")
	require.ErrorContains(t, err, "no snmp target")
	st.targets = map[int64]store.SNMPTarget{1: {ServerID: 1, Enabled: true, Version: "2c", CommunityEnc: []byte("x")}}
	_, err = runSNMP(d, "", "disable", "1")
	require.NoError(t, err)
	assert.False(t, st.enabled[1])
	_, err = runSNMP(d, "", "enable", "1")
	require.NoError(t, err)
	assert.True(t, st.enabled[1])
	_, err = runSNMP(d, "", "remove", "1")
	require.NoError(t, err)
	assert.Equal(t, []int64{1}, st.removed)
}

// snmp set is audited as server.snmp.set without the community or the
// passphrases: a written credential shows only as the redaction marker.
// enable/disable and remove are audited too; show is not.
func TestSNMPAudit(t *testing.T) {
	d, _ := newSNMPDeps(t)
	au, rec := newTestAudit()
	d.Audit = au
	const community = "s3cret-community-xyz"
	_, err := runSNMP(d, community+"\n", "set", "1", "--version", "2c")
	require.NoError(t, err)
	row := requirePair(t, rec, "server.snmp.set", "server:1", "success")
	snmpDiff, ok := row.Diff["snmp"].(map[string]any)
	require.True(t, ok, "%v", row.Diff)
	require.Equal(t, auth.RedactedValue, snmpDiff["to"].(map[string]any)["community"])
	require.NotContains(t, jsonOf(t, rec.rows), community)

	// Replacing it is recorded as a change, still without the value.
	_, err = runSNMP(d, "other-community\n", "set", "1", "--version", "2c")
	require.NoError(t, err)
	last := rec.outcomes("server.snmp.set")
	require.Len(t, last, 2)
	require.Equal(t, auth.RedactedValue, last[1].Diff["snmp"].(map[string]any)["community"])
	require.NotContains(t, jsonOf(t, rec.rows), "other-community")

	// v3 passphrases likewise.
	_, err = runSNMP(d, "auth-pass-123456\npriv-pass-654321\n", "set", "1", "--version", "3", "--user", "u", "--auth", "SHA256", "--priv", "AES")
	require.NoError(t, err)
	text := jsonOf(t, rec.rows)
	require.NotContains(t, text, "auth-pass-123456")
	require.NotContains(t, text, "priv-pass-654321")

	_, err = runSNMP(d, "", "disable", "1")
	require.NoError(t, err)
	require.Len(t, rec.outcomes("server.snmp.set"), 4)
	_, err = runSNMP(d, "", "remove", "1")
	require.NoError(t, err)
	row = requirePair(t, rec, "server.snmp.remove", "server:1", "success")
	require.NotContains(t, jsonOf(t, row.Diff), "replaced")

	n := len(rec.rows)
	_, _ = runSNMP(d, "", "show")
	require.Len(t, rec.rows, n)
}

func TestSNMPTest(t *testing.T) {
	d, st := newSNMPDeps(t)
	_, err := runSNMP(d, "comm\n", "set", "1", "--version", "2c")
	require.NoError(t, err)
	i, u, s := int64(-3), uint64(18446744073709551615), "txt"
	d.Poller = fakePoll{rec: store.SNMPPollRecord{
		OK: true, Snapshot: []byte(`{"a":1}`),
		Metrics: []store.SNMPMetricRow{{Key: "temp", Idx: "2", Int: &i}, {Key: "cnt", Uint: &u}, {Key: "name", Text: &s}},
		States:  []store.SNMPStateRow{{Key: "sync", Value: 1, Label: "synchronized"}},
	}}
	out, err := runSNMP(d, "", "test", "1")
	require.NoError(t, err)
	assert.Contains(t, out, "temp.2 = -3")
	assert.Contains(t, out, "cnt = 18446744073709551615")
	assert.Contains(t, out, "name = txt")
	assert.Contains(t, out, "sync = synchronized")
	assert.Contains(t, out, `{"a":1}`)
	_ = st

	d.Poller = fakePoll{rec: store.SNMPPollRecord{Err: "timeout"}, err: assert.AnError}
	out, err = runSNMP(d, "", "test", "1")
	require.Error(t, err)
	assert.Contains(t, err.Error(), assert.AnError.Error())
	_ = out

	_, err = runSNMP(d, "", "test", "9")
	require.Error(t, err)
}

func TestSNMPShowIdentifiersFlagIsIndependentOfPosition(t *testing.T) {
	d, st := newSNMPDeps(t)
	_, err := runSNMP(d, "comm\n", "set", "1", "--version", "2c", "--show-identifiers")
	require.NoError(t, err)
	assert.False(t, st.targets[1].HideIdentifiers)
	assert.True(t, st.targets[1].HidePosition)
	out, err := runSNMP(d, "", "show", "1")
	require.NoError(t, err)
	assert.Contains(t, out, "hide_identifiers: no")
	assert.Contains(t, out, "hide_position: yes")

	_, err = runSNMP(d, "comm\n", "set", "1", "--version", "2c")
	require.NoError(t, err)
	out, err = runSNMP(d, "", "show", "1")
	require.NoError(t, err)
	assert.Contains(t, out, "hide_identifiers: yes")
}
