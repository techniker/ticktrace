package adminsvc

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/auth"
	"sixtopia.net/ticktrace/internal/secret"
	"sixtopia.net/ticktrace/internal/secretscan"
	"sixtopia.net/ticktrace/internal/snmppoll"
	"sixtopia.net/ticktrace/internal/store"
)

func i64(v int64) *int64 { return &v }

func newServers(t *testing.T) (*Servers, *fakeStore) {
	f := newFakeStore()
	return NewServers(f, testBox(t)), f
}

func baseInput() ServerInput {
	return ServerInput{Host: "ntp1.example.org", Label: "NTP 1", Enabled: true, IntervalS: 128}
}

func TestServerCreateDefaultsAndView(t *testing.T) {
	ctx := context.Background()
	s, f := newServers(t)
	in := baseInput()
	in.Limits = LimitsInput{OffsetNs: i64(1_000_000), TempC: i64(65)}
	v, ch, err := s.Create(ctx, in)
	require.NoError(t, err)
	assert.Equal(t, uint16(123), v.Port, "port defaults to 123")
	assert.Equal(t, 128, v.IntervalS)
	assert.Equal(t, 128, v.EffectiveIntervalS)
	assert.Equal(t, "active", v.State)
	assert.Equal(t, i64(65), v.Limits.TempC)
	assert.Nil(t, v.SNMP)
	assert.Equal(t, 128, f.servers[v.ID].IntervalS)

	d, err := ch.Diff()
	require.NoError(t, err)
	assert.Contains(t, d, "host")
	assert.Contains(t, d, "limits")

	in2 := baseInput()
	in2.Host = "ntp2.example.org"
	in2.IntervalS = 0
	v2, _, err := s.Create(ctx, in2)
	require.NoError(t, err)
	assert.Equal(t, 64, v2.IntervalS, "interval defaults to 64 s")
}

func TestServerCreateValidation(t *testing.T) {
	ctx := context.Background()
	s, f := newServers(t)
	cases := map[string]func(*ServerInput){
		"host":      func(in *ServerInput) { in.Host = "bad host" },
		"label":     func(in *ServerInput) { in.Label = "" },
		"port":      func(in *ServerInput) { in.Port = 70000 },
		"interval":  func(in *ServerInput) { in.IntervalS = 100 },
		"limit":     func(in *ServerInput) { in.Limits.DelayNs = i64(-1) },
		"temp":      func(in *ServerInput) { in.Limits.TempC = i64(math.MaxInt32 + 1) },
		"desc":      func(in *ServerInput) { in.Description = "a\x00b" },
		"temp cold": func(in *ServerInput) { in.Limits.TempC = i64(-1000) },
	}
	for name, mut := range cases {
		in := baseInput()
		mut(&in)
		_, _, err := s.Create(ctx, in)
		var ve *adminval.Error
		require.ErrorAs(t, err, &ve, name)
	}
	assert.Empty(t, f.servers, "nothing stored")
}

func TestServerConflicts(t *testing.T) {
	ctx := context.Background()
	s, _ := newServers(t)
	in := baseInput()
	in.Reference = true
	_, _, err := s.Create(ctx, in)
	require.NoError(t, err)
	_, _, err = s.Create(ctx, in)
	require.ErrorIs(t, err, ErrConflict, "duplicate host and port")
	in.Host = "other.example"
	_, _, err = s.Create(ctx, in)
	require.ErrorIs(t, err, ErrConflict, "second reference")
	var ce *ConflictError
	require.ErrorAs(t, err, &ce)
	assert.Contains(t, ce.Error(), "reference")
}

func TestServerUpdateAndDelete(t *testing.T) {
	ctx := context.Background()
	s, f := newServers(t)
	v, _, err := s.Create(ctx, baseInput())
	require.NoError(t, err)

	in := baseInput()
	in.Label = "Renamed"
	in.Public = true
	in.Limits = LimitsInput{RootDistNs: i64(5_000_000)}
	nv, ch, err := s.Update(ctx, v.ID, in, "")
	require.NoError(t, err)
	assert.Equal(t, "Renamed", nv.Label)
	assert.True(t, nv.Public)
	d, err := ch.Diff()
	require.NoError(t, err)
	assert.Equal(t, map[string]any{"from": "NTP 1", "to": "Renamed"}, toPlain(t, d["label"]))
	assert.NotContains(t, d, "host", "unchanged fields are omitted")

	_, _, err = s.Update(ctx, 999, in, "")
	require.ErrorIs(t, err, ErrNotFound)

	ch, err = s.Delete(ctx, v.ID)
	require.NoError(t, err)
	assert.Empty(t, f.servers)
	d, _ = ch.Diff()
	assert.Contains(t, d, "label")
	_, err = s.Delete(ctx, v.ID)
	require.ErrorIs(t, err, ErrNotFound)
}

func TestServerSetEnabledClearsRefusal(t *testing.T) {
	ctx := context.Background()
	s, f := newServers(t)
	v, _, _ := s.Create(ctx, baseInput())
	sv := f.servers[v.ID]
	sv.State = "refused"
	f.servers[v.ID] = sv
	nv, ch, err := s.SetEnabled(ctx, v.ID, true)
	require.NoError(t, err)
	assert.Equal(t, "active", nv.State)
	d, _ := ch.Diff()
	assert.Contains(t, d, "state")
}

func TestServerResetRate(t *testing.T) {
	ctx := context.Background()
	s, f := newServers(t)
	v, _, _ := s.Create(ctx, baseInput())
	sv := f.servers[v.ID]
	sv.BackoffMult = 8
	f.servers[v.ID] = sv
	got, err := s.Get(ctx, v.ID)
	require.NoError(t, err)
	assert.Equal(t, 8*128, got.EffectiveIntervalS)

	nv, ch, err := s.ResetRate(ctx, v.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, nv.BackoffMult)
	assert.Equal(t, 128, nv.EffectiveIntervalS)
	d, _ := ch.Diff()
	assert.Equal(t, map[string]any{"from": json.Number("8"), "to": json.Number("1")}, d["backoff_mult"])
	_, _, err = s.ResetRate(ctx, 999)
	require.ErrorIs(t, err, ErrNotFound)
}

func TestServerStoreErrorPassesThrough(t *testing.T) {
	s, f := newServers(t)
	boom := errors.New("db down")
	f.failGet = boom
	_, err := s.Get(context.Background(), 1)
	require.ErrorIs(t, err, boom)
	require.NotErrorIs(t, err, ErrNotFound)
}

// --- SNMP block ---

func v2c(comm string) SNMPInput {
	return SNMPInput{Enabled: true, Version: "2c", Community: NewSecret(comm), Profile: "auto", IntervalS: 60}
}

func v3in() SNMPInput {
	return SNMPInput{Enabled: true, Version: "3", V3User: "monitor", V3AuthProto: "SHA256", V3PrivProto: "AES256",
		V3AuthPass: NewSecret(secAuthPass), V3PrivPass: NewSecret(secPrivPass), Profile: "ltng", IntervalS: 30,
		ShowPosition: true}
}

func TestSNMPSetV2cSealsAndHides(t *testing.T) {
	ctx := context.Background()
	s, f := newServers(t)
	v, _, _ := s.Create(ctx, baseInput())
	nv, ch, err := s.SetSNMP(ctx, v.ID, v2c(secCommunity), "")
	require.NoError(t, err)
	require.NotNil(t, nv.SNMP)
	assert.Equal(t, CredSet, nv.SNMP.Community)
	assert.Equal(t, CredNotSet, nv.SNMP.V3AuthPass)
	assert.Equal(t, 161, nv.SNMP.Port, "SNMP port defaults to 161")
	assert.Equal(t, "auto", nv.SNMP.Profile)
	assert.False(t, nv.SNMP.ShowPosition)
	assert.False(t, nv.SNMP.ShowIdentifiers)

	tg := f.targets[v.ID]
	assert.True(t, tg.HidePosition, "show_position false is stored as hide_position true")
	assert.True(t, tg.HideIdentifiers)
	assert.NotContains(t, string(tg.CommunityEnc), secCommunity, "stored sealed")
	pt, err := testBox(t).Open(tg.CommunityEnc, secret.AAD(v.ID, snmppoll.FieldCommunity))
	require.NoError(t, err, "sealed with the poller's AAD")
	assert.Equal(t, secCommunity, string(pt))

	d, err := ch.Diff()
	require.NoError(t, err)
	snmp := d["snmp"].(map[string]any)
	assert.Nil(t, snmp["from"])
	assert.Equal(t, auth.RedactedValue, snmp["to"].(map[string]any)["community"], "added block: secret shown as <changed>")
	secretscan.AssertNone(t, nv, allSecrets...)
	secretscan.AssertNone(t, d, allSecrets...)
	secretscan.AssertNone(t, ch, allSecrets...)
}

func TestSNMPKeepAndReplaceSecrets(t *testing.T) {
	ctx := context.Background()
	s, f := newServers(t)
	v, _, _ := s.Create(ctx, baseInput())
	_, _, err := s.SetSNMP(ctx, v.ID, v2c(secCommunity), "")
	require.NoError(t, err)
	sealed := f.targets[v.ID].CommunityEnc

	// No community in the body: the stored one is kept.
	in := v2c("")
	in.Community = Secret{}
	in.IntervalS = 120
	_, ch, err := s.SetSNMP(ctx, v.ID, in, "")
	require.NoError(t, err)
	assert.Equal(t, sealed, f.targets[v.ID].CommunityEnc)
	d, _ := ch.Diff()
	assert.NotContains(t, d["snmp"], "community", "kept secret is no change")

	// A new community replaces it; the diff says only <changed>.
	_, ch, err = s.SetSNMP(ctx, v.ID, v2c("another-community"), "")
	require.NoError(t, err)
	assert.NotEqual(t, sealed, f.targets[v.ID].CommunityEnc)
	d, _ = ch.Diff()
	assert.Equal(t, auth.RedactedValue, d["snmp"].(map[string]any)["community"])
	secretscan.AssertNone(t, d, "another-community")

	// An explicitly empty community is refused.
	_, _, err = s.SetSNMP(ctx, v.ID, v2c(""), "")
	var ve *adminval.Error
	require.ErrorAs(t, err, &ve)
}

func TestSNMPVersionSwitchNeedsNewSecretsAndClearsOld(t *testing.T) {
	ctx := context.Background()
	s, f := newServers(t)
	v, _, _ := s.Create(ctx, baseInput())
	_, _, err := s.SetSNMP(ctx, v.ID, v2c(secCommunity), "")
	require.NoError(t, err)

	in := v3in()
	in.V3AuthPass = Secret{}
	_, _, err = s.SetSNMP(ctx, v.ID, in, "")
	var ve *adminval.Error
	require.ErrorAs(t, err, &ve, "switching to v3 requires both passphrases")

	nv, ch, err := s.SetSNMP(ctx, v.ID, v3in(), "")
	require.NoError(t, err)
	tg := f.targets[v.ID]
	assert.Nil(t, tg.CommunityEnc, "the v2c community is not kept after switching")
	assert.Equal(t, CredNotSet, nv.SNMP.Community)
	assert.Equal(t, CredSet, nv.SNMP.V3AuthPass)
	assert.Equal(t, CredSet, nv.SNMP.V3PrivPass)
	assert.Equal(t, "monitor", nv.SNMP.V3User)
	assert.True(t, nv.SNMP.ShowPosition)
	assert.False(t, tg.HidePosition)
	pt, err := testBox(t).Open(tg.V3PrivPassEnc, secret.AAD(v.ID, snmppoll.FieldV3PrivPass))
	require.NoError(t, err)
	assert.Equal(t, secPrivPass, string(pt))

	d, err := ch.Diff()
	require.NoError(t, err)
	sn := d["snmp"].(map[string]any)
	for _, k := range []string{"community", "v3_auth_pass", "v3_priv_pass"} {
		assert.Equal(t, auth.RedactedValue, sn[k], k)
	}
	secretscan.AssertNone(t, nv, allSecrets...)
	secretscan.AssertNone(t, d, allSecrets...)

	// v3 again without passphrases keeps them.
	in = v3in()
	in.V3AuthPass, in.V3PrivPass = Secret{}, Secret{}
	_, _, err = s.SetSNMP(ctx, v.ID, in, "")
	require.NoError(t, err)
	assert.Equal(t, tg.V3AuthPassEnc, f.targets[v.ID].V3AuthPassEnc)
}

func TestSNMPValidation(t *testing.T) {
	ctx := context.Background()
	s, _ := newServers(t)
	v, _, _ := s.Create(ctx, baseInput())
	cases := map[string]func(*SNMPInput){
		"version":     func(in *SNMPInput) { in.Version = "1" },
		"md5":         func(in *SNMPInput) { in.V3AuthProto = "MD5" },
		"sha1":        func(in *SNMPInput) { in.V3AuthProto = "SHA" },
		"des":         func(in *SNMPInput) { in.V3PrivProto = "DES" },
		"no user":     func(in *SNMPInput) { in.V3User = "" },
		"short pass":  func(in *SNMPInput) { in.V3AuthPass = NewSecret("short") },
		"interval":    func(in *SNMPInput) { in.IntervalS = 5 },
		"profile":     func(in *SNMPInput) { in.Profile = "cisco" },
		"port":        func(in *SNMPInput) { in.Port = -1 },
		"long user":   func(in *SNMPInput) { in.V3User = string(make([]byte, 33)) },
		"ctrl in pwd": func(in *SNMPInput) { in.V3PrivPass = NewSecret("abcdefgh\n") },
	}
	for name, mut := range cases {
		in := v3in()
		mut(&in)
		_, _, err := s.SetSNMP(ctx, v.ID, in, "")
		var ve *adminval.Error
		require.ErrorAs(t, err, &ve, name)
		// Validation messages never echo a secret.
		secretscan.AssertNone(t, err, allSecrets...)
		secretscan.AssertNone(t, err, "short", "abcdefgh")
	}
	_, _, err := s.SetSNMP(ctx, 999, v2c(secCommunity), "")
	require.ErrorIs(t, err, ErrNotFound)
}

func TestSNMPNeedsBox(t *testing.T) {
	ctx := context.Background()
	f := newFakeStore()
	s := NewServers(f, nil)
	v, _, err := s.Create(ctx, baseInput())
	require.NoError(t, err)
	_, _, err = s.SetSNMP(ctx, v.ID, v2c(secCommunity), "")
	require.ErrorIs(t, err, ErrNoSecretKey)
}

func TestSNMPRemove(t *testing.T) {
	ctx := context.Background()
	s, f := newServers(t)
	v, _, _ := s.Create(ctx, baseInput())
	_, _, _ = s.SetSNMP(ctx, v.ID, v2c(secCommunity), "")
	nv, ch, err := s.RemoveSNMP(ctx, v.ID)
	require.NoError(t, err)
	assert.Nil(t, nv.SNMP)
	assert.Empty(t, f.targets)
	d, _ := ch.Diff()
	secretscan.AssertNone(t, d, allSecrets...)
	_, _, err = s.RemoveSNMP(ctx, v.ID)
	require.ErrorIs(t, err, ErrNotFound)
}

func TestServerListIncludesSNMPWithoutSecrets(t *testing.T) {
	ctx := context.Background()
	s, f := newServers(t)
	a, _, _ := s.Create(ctx, baseInput())
	in := baseInput()
	in.Host = "b.example"
	b, _, _ := s.Create(ctx, in)
	_, _, _ = s.SetSNMP(ctx, a.ID, v2c(secCommunity), "")
	_, _, _ = s.SetSNMP(ctx, b.ID, v3in(), "")
	tg := f.targets[a.ID]
	tg.LastError, tg.LastErrorNs, tg.DetectedProfile = "timeout", 1_700_000_000_000_000_000, "ltng"
	f.targets[a.ID] = tg

	list, err := s.List(ctx)
	require.NoError(t, err)
	require.Len(t, list, 2)
	require.NotNil(t, list[0].SNMP)
	assert.Equal(t, "timeout", list[0].SNMP.LastError)
	assert.Equal(t, "2023-11-14T22:13:20Z", list[0].SNMP.LastErrorAt)
	assert.Equal(t, "ltng", list[0].SNMP.DetectedProfile)
	secretscan.AssertNone(t, list, allSecrets...)
	// The sealed blobs never reach a view either.
	secretscan.AssertNone(t, list, string(tg.CommunityEnc))
}

func TestSecretTypeNeverMarshals(t *testing.T) {
	in := v3in()
	b, err := json.Marshal(in)
	require.NoError(t, err)
	secretscan.AssertNone(t, b, allSecrets...)
	assert.NotContains(t, in.V3AuthPass.String(), secAuthPass)
	var back SNMPInput
	require.NoError(t, json.Unmarshal([]byte(`{"version":"2c","community":"`+secCommunity+`"}`), &back))
	got, ok := back.Community.Value()
	require.True(t, ok)
	assert.Equal(t, secCommunity, got)
	require.NoError(t, json.Unmarshal([]byte(`{"version":"2c","community":null}`), &back))
	_, ok = back.Community.Value()
	assert.False(t, ok, "null means not provided")
}

func toPlain(t *testing.T, v any) any {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	var out any
	require.NoError(t, json.Unmarshal(b, &out))
	return out
}

var _ = store.Server{}
