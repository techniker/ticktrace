package adminsvc

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/auth"
	"sixtopia.net/ticktrace/internal/secretscan"
	"sixtopia.net/ticktrace/internal/store"
)

func newUsers() (*Users, *fakeStore, *fakeSessions) {
	f := newFakeStore()
	ss := &fakeSessions{}
	u := NewUsers(f, ss, fakeHasher{}, func(context.Context) string { return "Lab Clock" })
	u.now = func() time.Time { return time.Unix(1_700_000_000, 0) }
	return u, f, ss
}

func TestUsersCreateAndList(t *testing.T) {
	ctx := context.Background()
	u, f, _ := newUsers()
	v, ch, err := u.Create(ctx, 0, "alice", NewSecret(secPassword))
	require.NoError(t, err)
	assert.Equal(t, "alice", v.Username)
	assert.True(t, v.MustChangePassword, "an admin-set password must be changed")
	assert.Equal(t, "2023-11-14T22:13:20Z", v.CreatedAt)
	assert.Equal(t, "$fake$31", f.phc[v.ID], "the hash is stored, not the password")
	d, err := ch.Diff()
	require.NoError(t, err)
	assert.Equal(t, auth.RedactedValue, d["password"])
	secretscan.AssertNone(t, v, allSecrets...)
	secretscan.AssertNone(t, d, allSecrets...)
	secretscan.AssertNone(t, ch, allSecrets...)

	_, _, err = u.Create(ctx, 0, "ALICE", NewSecret(secPassword))
	require.ErrorIs(t, err, ErrConflict)

	var ve *adminval.Error
	_, _, err = u.Create(ctx, 0, "bob", NewSecret("short"))
	require.ErrorAs(t, err, &ve, "password policy")
	secretscan.AssertNone(t, err, "short")
	_, _, err = u.Create(ctx, 0, "bob", NewSecret("lab clock lab clock"))
	require.ErrorAs(t, err, &ve, "site title is a context word")
	_, _, err = u.Create(ctx, 0, "bad name", NewSecret(secPassword))
	require.ErrorAs(t, err, &ve)
	_, _, err = u.Create(ctx, 0, "bob", Secret{})
	require.ErrorAs(t, err, &ve, "password required")

	list, err := u.List(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	b, _ := json.Marshal(list)
	for _, k := range []string{"phc", "totp_enc", "hash", "seed"} {
		assert.NotContains(t, string(b), k)
	}
}

func TestUsersDisableTerminatesSessions(t *testing.T) {
	ctx := context.Background()
	u, _, ss := newUsers()
	a, _, _ := u.Create(ctx, 0, "alice", NewSecret(secPassword))
	b, _, _ := u.Create(ctx, 0, "bob", NewSecret(secPassword))

	v, ch, err := u.Disable(ctx, a.ID, b.ID)
	require.NoError(t, err)
	assert.True(t, v.Disabled)
	assert.Equal(t, []int64{b.ID}, ss.destroyed)
	d, _ := ch.Diff()
	assert.Contains(t, d, "disabled")

	_, _, err = u.Disable(ctx, a.ID, a.ID)
	require.ErrorIs(t, err, ErrSelf, "an admin cannot disable their own account")
	_, _, err = u.Disable(ctx, 0, a.ID)
	require.ErrorIs(t, err, ErrConflict, "the last enabled admin")
	require.ErrorIs(t, err, ErrLastAdmin)

	v, _, err = u.Enable(ctx, a.ID, b.ID)
	require.NoError(t, err)
	assert.False(t, v.Disabled)
	_, _, err = u.Disable(ctx, a.ID, 999)
	require.ErrorIs(t, err, ErrNotFound)
}

func TestUsersDisableSessionFailureReported(t *testing.T) {
	ctx := context.Background()
	u, f, ss := newUsers()
	a, _, _ := u.Create(ctx, 0, "alice", NewSecret(secPassword))
	b, _, _ := u.Create(ctx, 0, "bob", NewSecret(secPassword))
	ss.err = errors.New("db down")
	_, _, err := u.Disable(ctx, a.ID, b.ID)
	require.Error(t, err)
	assert.True(t, f.users[b.ID].Disabled, "the account stays disabled")
}

func TestUsersDelete(t *testing.T) {
	ctx := context.Background()
	u, f, _ := newUsers()
	a, _, _ := u.Create(ctx, 0, "alice", NewSecret(secPassword))
	b, _, _ := u.Create(ctx, 0, "bob", NewSecret(secPassword))
	_, err := u.Delete(ctx, a.ID, a.ID)
	require.ErrorIs(t, err, ErrSelf)
	ch, err := u.Delete(ctx, a.ID, b.ID)
	require.NoError(t, err)
	assert.NotContains(t, f.users, b.ID)
	d, _ := ch.Diff()
	assert.Contains(t, d, "username")
	_, err = u.Delete(ctx, 0, a.ID)
	require.ErrorIs(t, err, ErrLastAdmin)
	_, err = u.Delete(ctx, a.ID, 999)
	require.ErrorIs(t, err, ErrNotFound)
}

func TestUsersSetPassword(t *testing.T) {
	ctx := context.Background()
	u, f, ss := newUsers()
	a, _, _ := u.Create(ctx, 0, "alice", NewSecret(secPassword))
	b, _, _ := u.Create(ctx, 0, "bob", NewSecret(secPassword))
	f.users[b.ID] = store.AdminUserSummary{ID: b.ID, Username: "bob"}
	v, ch, err := u.SetPassword(ctx, a.ID, b.ID, NewSecret(secPassword+" again"))
	require.NoError(t, err)
	assert.True(t, v.MustChangePassword)
	assert.Equal(t, []int64{b.ID}, f.resets, "the store's reset ends the old sessions with the old password")
	assert.Empty(t, ss.destroyed, "no second, separate session sweep")
	// The must-change flag is no secret: its audit key is not redacted.
	assert.Equal(t, map[string]any{"from": false, "to": true}, d0(t, ch)["must_change"])
	_, _, err = u.SetPassword(ctx, a.ID, 4242, NewSecret(secPassword+" again"))
	require.ErrorIs(t, err, ErrNotFound)
	d, _ := ch.Diff()
	assert.Equal(t, auth.RedactedValue, d["password"])
	secretscan.AssertNone(t, d, secPassword+" again")
	var ve *adminval.Error
	_, _, err = u.SetPassword(ctx, a.ID, b.ID, NewSecret("bob bob bob bob bob"))
	require.ErrorAs(t, err, &ve, "username is a context word")
	_, _, err = u.SetPassword(ctx, a.ID, 999, NewSecret(secPassword))
	require.ErrorIs(t, err, ErrNotFound)
}

func d0(t *testing.T, ch Change) map[string]any {
	t.Helper()
	d, err := ch.Diff()
	require.NoError(t, err)
	return d
}
