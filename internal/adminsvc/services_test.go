package adminsvc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/auth"
	"sixtopia.net/ticktrace/internal/secretscan"
	"sixtopia.net/ticktrace/internal/store"
)

// A new host or port clears the stored SNMP credentials and
// disables the block; the view says so and the audit diff carries only
// markers.
func TestUpdateHostOrPortClearsSNMPCredentials(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name   string
		move   func(*ServerInput)
		notice string
	}{
		{"host", func(in *ServerInput) { in.Host = "other.example" }, NoticeSNMPClearedHost},
		{"port", func(in *ServerInput) { in.Port = 1123 }, NoticeSNMPClearedPort},
		{"both", func(in *ServerInput) { in.Host, in.Port = "other.example", 1123 }, NoticeSNMPClearedBoth},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeStore()
			srv := NewServers(f, testBox(t))
			in := ServerInput{Host: "ntp.example", Label: "A", Enabled: true}
			v, _, err := srv.Create(ctx, in)
			require.NoError(t, err)
			_, _, err = srv.SetSNMP(ctx, v.ID, SNMPInput{Enabled: true, Version: "3", V3User: "mon", V3AuthProto: "SHA256",
				V3AuthPass: NewSecret(secAuthPass), V3PrivProto: "AES", V3PrivPass: NewSecret(secPrivPass)}, "")
			require.NoError(t, err)

			// An edit that keeps the address keeps the credentials.
			in.Label = "renamed"
			kept, _, err := srv.Update(ctx, v.ID, in, "")
			require.NoError(t, err)
			assert.Empty(t, kept.Notice)
			assert.Equal(t, CredSet, kept.SNMP.V3AuthPass)
			assert.True(t, kept.SNMP.Enabled)

			c.move(&in)
			got, ch, err := srv.Update(ctx, v.ID, in, "")
			require.NoError(t, err)
			assert.Equal(t, c.notice, got.Notice)
			require.NotNil(t, got.SNMP, "the block stays, without credentials")
			assert.False(t, got.SNMP.Enabled)
			assert.Equal(t, CredNotSet, got.SNMP.V3AuthPass)
			assert.Equal(t, CredNotSet, got.SNMP.V3PrivPass)
			assert.Empty(t, f.targets[v.ID].V3AuthPassEnc)
			assert.Empty(t, f.targets[v.ID].V3PrivPassEnc)

			d := d0(t, ch)
			snmp, _ := d["snmp"].(map[string]any)
			require.NotNil(t, snmp, "%v", d)
			assert.Equal(t, auth.RedactedValue, snmp["v3_auth_pass"])
			assert.Equal(t, auth.RedactedValue, snmp["v3_priv_pass"])
			assert.Equal(t, map[string]any{"from": true, "to": false}, snmp["enabled"])
			assert.NotContains(t, snmp, "community", "never set, so not changed")
			secretscan.AssertNone(t, []any{got, ch, d}, allSecrets...)

			// The block cannot be switched on again without credentials.
			_, _, err = srv.SetSNMP(ctx, v.ID, SNMPInput{Enabled: true, Version: "3", V3User: "mon", V3AuthProto: "SHA256", V3PrivProto: "AES"}, "")
			var ve *adminval.Error
			require.ErrorAs(t, err, &ve)
			assert.Equal(t, "snmp.v3_auth_pass", ve.Field)
			again, _, err := srv.SetSNMP(ctx, v.ID, SNMPInput{Enabled: true, Version: "3", V3User: "mon", V3AuthProto: "SHA256",
				V3AuthPass: NewSecret(secAuthPass), V3PrivProto: "AES", V3PrivPass: NewSecret(secPrivPass)}, "")
			require.NoError(t, err)
			assert.True(t, again.SNMP.Enabled)
		})
	}
}

// A server without stored credentials moves without a notice.
func TestUpdateHostWithoutSNMPHasNoNotice(t *testing.T) {
	ctx := context.Background()
	srv := NewServers(newFakeStore(), testBox(t))
	v, _, err := srv.Create(ctx, ServerInput{Host: "ntp.example", Label: "A"})
	require.NoError(t, err)
	got, _, err := srv.Update(ctx, v.ID, ServerInput{Host: "other.example", Label: "A"}, "")
	require.NoError(t, err)
	assert.Empty(t, got.Notice)
}

func TestHostIsStoredNormalised(t *testing.T) {
	ctx := context.Background()
	srv := NewServers(newFakeStore(), testBox(t))
	v, _, err := srv.Create(ctx, ServerInput{Host: "NTP.Example.", Label: "A"})
	require.NoError(t, err)
	assert.Equal(t, "ntp.example", v.Host)
	_, _, err = srv.Create(ctx, ServerInput{Host: "ntp.EXAMPLE", Label: "B"})
	require.ErrorIs(t, err, ErrConflict, "the same host in another spelling")
	_, _, err = srv.Create(ctx, ServerInput{Host: "10.0.0.256", Label: "C"})
	var ve *adminval.Error
	require.ErrorAs(t, err, &ve)
}

func TestShortCommunityRefused(t *testing.T) {
	ctx := context.Background()
	srv := NewServers(newFakeStore(), testBox(t))
	v, _, err := srv.Create(ctx, ServerInput{Host: "ntp.example", Label: "A"})
	require.NoError(t, err)
	_, _, err = srv.SetSNMP(ctx, v.ID, SNMPInput{Version: "2c", Community: NewSecret("abc")}, "")
	var ve *adminval.Error
	require.ErrorAs(t, err, &ve)
	assert.Equal(t, "snmp.community", ve.Field)
	assert.Contains(t, ve.Msg, "at least 4 bytes")
	assert.NotContains(t, ve.Msg, "abc")
}

// Counter64 values keep every digit through the snapshot scrubber.
func TestScrubJSONKeepsLargeNumbers(t *testing.T) {
	doc := []byte(`{"ifHCInOctets":18446744073709551615,"n":9007199254740993,"f":1.5,"s":"keep comm-Secret-7f3a"}`)
	out := scrubJSON(doc, func(s string) string {
		if s == "keep "+secCommunity {
			return "keep ***"
		}
		return s
	})
	assert.Contains(t, string(out), `"ifHCInOctets":18446744073709551615`)
	assert.Contains(t, string(out), `"n":9007199254740993`)
	assert.Contains(t, string(out), `"f":1.5`)
	assert.NotContains(t, string(out), secCommunity)
	// Trailing data is not a snapshot.
	assert.Contains(t, string(scrubJSON([]byte(`{} {}`), func(s string) string { return s })), "not valid JSON")
}

type stepClock struct{ t time.Time }

func (c *stepClock) Now() time.Time { return c.t }

func TestTestNowCooldown(t *testing.T) {
	ctx := context.Background()
	f := newFakeStore()
	box := testBox(t)
	v, _, err := NewServers(f, box).Create(ctx, ServerInput{Host: "ntp.example", Label: "A"})
	require.NoError(t, err)
	other, _, err := NewServers(f, box).Create(ctx, ServerInput{Host: "ntp2.example", Label: "B"})
	require.NoError(t, err)
	clk := &stepClock{t: time.Unix(1_800_000_000, 0)}
	tester := NewTester(f, &fakeProber{}, nil, box)
	tester.SetClock(clk.Now)

	_, err = tester.TestNow(ctx, v.ID)
	require.NoError(t, err)
	clk.t = clk.t.Add(3 * time.Second)
	_, err = tester.TestNow(ctx, v.ID)
	require.ErrorIs(t, err, ErrCooldown)
	var ce *CooldownError
	require.ErrorAs(t, err, &ce)
	assert.Equal(t, 7*time.Second, ce.RetryAfter)
	_, err = tester.TestNow(ctx, other.ID)
	require.NoError(t, err, "the cooldown is per server")
	clk.t = clk.t.Add(7 * time.Second)
	_, err = tester.TestNow(ctx, v.ID)
	require.NoError(t, err)
}

func TestTestNowWarningAndSNMPStatus(t *testing.T) {
	ctx := context.Background()
	f := newFakeStore()
	box := testBox(t)
	srv := NewServers(f, box)
	v, _, err := srv.Create(ctx, ServerInput{Host: "ntp.example", Label: "A"})
	require.NoError(t, err)

	res, err := NewTester(f, &fakeProber{}, nil, box).TestNow(ctx, v.ID)
	require.NoError(t, err)
	assert.Empty(t, res.Warning)
	assert.Equal(t, SNMPNotConfigured, res.SNMPStatus)
	assert.Nil(t, res.SNMP)

	_, _, err = srv.SetSNMP(ctx, v.ID, SNMPInput{Enabled: true, Version: "2c", Community: NewSecret(secCommunity)}, "")
	require.NoError(t, err)
	res, err = NewTester(f, &fakeProber{}, nil, box).TestNow(ctx, v.ID)
	require.NoError(t, err)
	assert.Equal(t, SNMPUnavailable, res.SNMPStatus, "a block, but no poller in this process")
	assert.Nil(t, res.SNMP)
	res, err = NewTester(f, &fakeProber{}, &leakyPoller{box: box}, box).TestNow(ctx, v.ID)
	require.NoError(t, err)
	assert.Equal(t, SNMPPolled, res.SNMPStatus)
	assert.NotNil(t, res.SNMP)

	sv := f.servers[v.ID]
	sv.BackoffMult = 4
	f.servers[v.ID] = sv
	res, err = NewTester(f, &fakeProber{}, nil, box).TestNow(ctx, v.ID)
	require.NoError(t, err)
	assert.Equal(t, WarnBackoff, res.Warning)
	sv.State = "refused"
	f.servers[v.ID] = sv
	res, err = NewTester(f, &fakeProber{}, nil, box).TestNow(ctx, v.ID)
	require.NoError(t, err)
	assert.Equal(t, WarnRefused, res.Warning)
	b, err := json.Marshal(res)
	require.NoError(t, err)
	assert.Contains(t, string(b), `"snmp_status":"unavailable"`)
}

// A cursor this package did not issue is a validation error (HTTP 400),
// whatever numbers it carries; none reaches the store.
func TestAuditCursorForged(t *testing.T) {
	f := newFakeStore()
	a := NewAudit(f)
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	for _, c := range []string{
		"!!", enc("1.2"), enc("a.b.c"), enc("-1.0.0"), enc("1.-1000.0"), enc("1.1000.-5"),
		enc("9223372036854775807.9223372036854775807.1"), // far beyond timestamptz
		enc("99999999999999999999.1.1"),                  // not an int64
		enc("1700000000000000.1.1"),                      // t_ns does not belong to t
		enc(fmt.Sprintf("%d.%d.1", int64(253402300800000000), int64(0))),
		enc("1.1000.1") + "====", string(make([]byte, 200)),
	} {
		f.lastAF = store.AuditFilter{}
		_, err := a.Page(context.Background(), AuditQuery{Cursor: c})
		var ve *adminval.Error
		require.ErrorAs(t, err, &ve, "%q", c)
		assert.Equal(t, "cursor", ve.Field)
		assert.Nil(t, f.lastAF.After, "a forged cursor never reaches the store")
	}
	// A genuine one round-trips.
	want := store.AuditCursor{T: time.UnixMicro(1_700_000_000_123_456).UTC(), TNs: 1_700_000_000_123_456_789, ID: 42}
	got, err := decodeCursor(encodeCursor(want))
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

// An update names the version it is based on; a stale one changes nothing.
func TestUpdateVersion(t *testing.T) {
	ctx := context.Background()
	f := newFakeStore()
	srv := NewServers(f, testBox(t))
	in := ServerInput{Host: "ntp.example", Label: "A", Enabled: true}
	v, _, err := srv.Create(ctx, in)
	require.NoError(t, err)
	require.Len(t, v.Version, 16)

	in.Label = "B"
	got, _, err := srv.Update(ctx, v.ID, in, v.Version)
	require.NoError(t, err)
	assert.NotEqual(t, v.Version, got.Version)
	in.Label = "C"
	_, ch, err := srv.Update(ctx, v.ID, in, v.Version)
	require.ErrorIs(t, err, ErrVersion)
	require.ErrorIs(t, err, ErrConflict)
	assert.Nil(t, ch.After)
	assert.Equal(t, "B", f.servers[v.ID].Label)

	// The KoD state is not part of the version; every admin field is.
	sv := f.servers[v.ID]
	sv.BackoffMult, sv.State = 8, "refused"
	assert.Equal(t, got.Version, versionOf(sv))
	seen := map[string]bool{got.Version: true}
	n := int64(5)
	for _, change := range []func(*store.Server){
		func(s *store.Server) { s.Host = "x.example" }, func(s *store.Server) { s.Port = 1123 },
		func(s *store.Server) { s.Label = "x" }, func(s *store.Server) { s.Description = "x" },
		func(s *store.Server) { s.Enabled = !s.Enabled }, func(s *store.Server) { s.Public = !s.Public },
		func(s *store.Server) { s.IsReference = !s.IsReference }, func(s *store.Server) { s.IntervalS = 256 },
		func(s *store.Server) { s.Limits.OffsetNs = &n }, func(s *store.Server) { s.Limits.RootDistNs = &n },
		func(s *store.Server) { s.Limits.DelayNs = &n }, func(s *store.Server) { s.Limits.TempC = &n },
	} {
		c := f.servers[v.ID]
		change(&c)
		ver := versionOf(c)
		assert.False(t, seen[ver], "a changed field gives a new version")
		seen[ver] = true
	}
	// Field boundaries are unambiguous.
	assert.NotEqual(t, versionOf(store.Server{Label: "a b", Description: "c"}), versionOf(store.Server{Label: "a", Description: "b c"}))
}

func TestUsersUnlockAndEnableNotice(t *testing.T) {
	ctx := context.Background()
	u, f, _ := newUsers()
	a, _, err := u.Create(ctx, 0, "alice", NewSecret(secPassword))
	require.NoError(t, err)
	x := f.users[a.ID]
	x.Locked, x.Disabled = true, true
	f.users[a.ID] = x

	v, ch, err := u.Enable(ctx, 0, a.ID)
	require.NoError(t, err)
	assert.True(t, v.Locked)
	assert.Equal(t, NoticeStillLocked, v.Notice)
	assert.Equal(t, map[string]any{"disabled": map[string]any{"from": true, "to": false}}, d0(t, ch))

	v, ch, err = u.Unlock(ctx, 0, a.ID)
	require.NoError(t, err)
	assert.False(t, v.Locked)
	assert.Empty(t, v.Notice)
	assert.Equal(t, map[string]any{"locked": map[string]any{"from": true, "to": false}}, d0(t, ch))
	_, _, err = u.Unlock(ctx, 0, 4242)
	require.ErrorIs(t, err, ErrNotFound)
}
