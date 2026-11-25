package adminsvc

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/hwts"
	"sixtopia.net/ticktrace/internal/secretscan"
	"sixtopia.net/ticktrace/internal/store"
)

// *store.Store implements every repository interface.
var (
	_ UserStore      = (*store.Store)(nil)
	_ ServerStore    = (*store.Store)(nil)
	_ SettingsStore  = (*store.Store)(nil)
	_ ContentStore   = (*store.Store)(nil)
	_ RetentionStore = (*store.Store)(nil)
	_ AuditStore     = (*store.Store)(nil)
	_ HealthStore    = (*store.Store)(nil)
)

// TestNoSecretsInServiceViews configures every kind of secret and scans
// everything the services hand to the HTTP layer: views, changes, diffs
// and errors. The admin package's TestNoSecretsInResponses scans the HTTP bodies the
// same way (secretscan.AssertNone).
func TestNoSecretsInServiceViews(t *testing.T) {
	ctx := context.Background()
	f := newFakeStore()
	box := testBox(t)
	srv := NewServers(f, box)
	var outputs []any
	keep := func(v any, ch Change, err error) {
		t.Helper()
		require.NoError(t, err)
		d, derr := ch.Diff()
		require.NoError(t, derr)
		outputs = append(outputs, v, ch, d)
	}

	a, ch, err := srv.Create(ctx, baseInput())
	keep(a, ch, err)
	in := baseInput()
	in.Host = "b.example"
	b, ch, err := srv.Create(ctx, in)
	keep(b, ch, err)
	v, ch, err := srv.SetSNMP(ctx, a.ID, v2c(secCommunity), "")
	keep(v, ch, err)
	v, ch, err = srv.SetSNMP(ctx, b.ID, v3in(), "")
	keep(v, ch, err)
	v, ch, err = srv.SetSNMP(ctx, b.ID, v2c(secCommunity+"-2"), "")
	keep(v, ch, err)
	v, ch, err = srv.SetSNMP(ctx, b.ID, v3in(), "")
	keep(v, ch, err)
	v, ch, err = srv.ResetRate(ctx, a.ID)
	keep(v, ch, err)
	list, err := srv.List(ctx)
	keep(list, Change{}, err)
	_, _, verr := srv.SetSNMP(ctx, a.ID, SNMPInput{Version: "3", V3User: "u", V3AuthProto: "MD5", V3AuthPass: NewSecret(secAuthPass)}, "")
	outputs = append(outputs, verr)

	tn := NewTester(f, &fakeProber{cr: sampleCycle()}, &leakyPoller{box: box}, box)
	res, err := tn.TestNow(ctx, a.ID)
	keep(res, Change{}, err)

	users := NewUsers(f, &fakeSessions{}, fakeHasher{}, nil)
	u, ch, err := users.Create(ctx, 0, "alice", NewSecret(secPassword))
	keep(u, ch, err)
	u2, ch, err := users.Create(ctx, 0, "bob", NewSecret(secPassword))
	keep(u2, ch, err)
	u2, ch, err = users.SetPassword(ctx, u.ID, u2.ID, NewSecret(secPassword+"!"))
	keep(u2, ch, err)
	ul, err := users.List(ctx)
	keep(ul, Change{}, err)
	_, _, perr := users.Create(ctx, 0, "carol", NewSecret("tiny"))
	outputs = append(outputs, perr)

	h := NewHealth(HealthDeps{Store: f, Interface: "eth0", HWTS: func(string) hwts.Capability { return hwts.Capability{} }})
	hv, err := h.Get(ctx)
	keep(hv, Change{}, err)

	for i, o := range outputs {
		if o == nil {
			continue
		}
		before := len(secretscan.Find(o, allSecrets...))
		if before > 0 {
			t.Errorf("output %d (%T) holds a secret", i, o)
		}
		secretscan.AssertNone(t, o, secCommunity+"-2", secPassword+"!", "tiny")
		// Sealed blobs never leave the store either.
		for _, tg := range f.targets {
			secretscan.AssertNone(t, o, string(tg.CommunityEnc), string(tg.V3AuthPassEnc), string(tg.V3PrivPassEnc))
		}
	}
}
