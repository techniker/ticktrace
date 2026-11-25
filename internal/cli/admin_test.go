package cli

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/admin"
	"sixtopia.net/ticktrace/internal/auth"
	"sixtopia.net/ticktrace/internal/store"
)

var _ AdminStore = (*store.Store)(nil)

type fakeAdminStore struct {
	users    map[string]*store.AdminUser
	sessions map[int64]int
	codes    map[int64]int
	audit    []store.AuditRow
	settings map[string]string
}

func (f *fakeAdminStore) AdminUserByName(_ context.Context, n string) (store.AdminUser, bool, error) {
	for _, u := range f.users {
		if strings.EqualFold(u.Username, n) {
			return *u, true, nil
		}
	}
	return store.AdminUser{}, false, nil
}

func (f *fakeAdminStore) byID(id int64) *store.AdminUser {
	for _, u := range f.users {
		if u.ID == id {
			return u
		}
	}
	return nil
}

func (f *fakeAdminStore) ResetAdminPassword(_ context.Context, id int64, phc string) (int64, error) {
	u := f.byID(id)
	u.PHC, u.MustChangePassword, u.Locked, u.FailedCount, u.NextAllowedNs = phc, true, false, 0, 0
	n := f.sessions[id]
	f.sessions[id] = 0
	return int64(n), nil
}

func (f *fakeAdminStore) UnlockAdminUser(_ context.Context, id int64) error {
	u := f.byID(id)
	u.Locked, u.FailedCount, u.NextAllowedNs = false, 0, 0
	return nil
}

func (f *fakeAdminStore) ResetAdminTOTP(_ context.Context, id int64) (int64, error) {
	u := f.byID(id)
	u.TOTPEnc, u.TOTPPendingEnc, u.TOTPPendingNs = nil, nil, 0
	f.codes[id] = 0
	n := f.sessions[id]
	f.sessions[id] = 0
	return int64(n), nil
}

func (f *fakeAdminStore) InsertAudit(_ context.Context, r store.AuditRow) error {
	f.audit = append(f.audit, r)
	return nil
}

func (f *fakeAdminStore) Setting(_ context.Context, k string) (string, bool, error) {
	v, ok := f.settings[k]
	return v, ok, nil
}

var cliParams = auth.Params{Memory: 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}

func newAdminFixture() (*fakeAdminStore, AdminDeps, *bytes.Buffer) {
	f := &fakeAdminStore{
		users: map[string]*store.AdminUser{
			"alice": {ID: 1, Username: "alice", PHC: "old", Locked: true, FailedCount: 50, NextAllowedNs: 99, TOTPEnc: []byte("sealed")},
			"bob":   {ID: 2, Username: "bob", PHC: "old", Disabled: true, FailedCount: 3},
		},
		sessions: map[int64]int{1: 2, 2: 1},
		codes:    map[int64]int{1: 10},
		settings: map[string]string{"site_title": "Harbour Time"},
	}
	logBuf := &bytes.Buffer{}
	d := AdminDeps{Store: f, Hasher: auth.NewHasher(cliParams, 1),
		Now: func() time.Time { return time.Unix(1_800_000_000, 0) },
		Log: slog.New(slog.NewJSONHandler(logBuf, nil))}
	return f, d, logBuf
}

func TestAdminResetPassword(t *testing.T) {
	f, d, logBuf := newAdminFixture()
	var out bytes.Buffer
	pw := "plum-glacier-violin-sunrise"
	err := RunAdmin(context.Background(), d, []string{"reset-password", "alice"}, strings.NewReader(pw+"\n"), &out)
	require.NoError(t, err)
	u := f.users["alice"]
	require.True(t, u.MustChangePassword, "a reset password must be changed at the next login")
	require.False(t, u.Locked)
	require.Zero(t, u.FailedCount)
	ok, _, err := auth.NewHasher(cliParams, 1).Verify(context.Background(), u.PHC, pw)
	require.NoError(t, err)
	require.True(t, ok)
	require.Zero(t, f.sessions[1], "the user's sessions end")
	require.Len(t, f.audit, 1)
	a := f.audit[0]
	require.Equal(t, admin.ActionCLIResetPassword, a.Action)
	require.Equal(t, "cli", a.ActorName)
	require.Equal(t, "user:alice", a.Object)
	require.Equal(t, "success", a.Result)
	require.Equal(t, auth.RedactedValue, a.Diff["phc"])
	require.NotContains(t, out.String()+logBuf.String(), pw)
	require.NotContains(t, logBuf.String(), u.PHC)
	require.Contains(t, out.String(), "must be changed")
}

func TestAdminResetPasswordPolicy(t *testing.T) {
	f, d, _ := newAdminFixture()
	for _, pw := range []string{"short", "Harbour Time 2026!", "alice alice alice alice", strings.Repeat("y", auth.MaxPasswordBytes+1)} {
		var out bytes.Buffer
		err := RunAdmin(context.Background(), d, []string{"reset-password", "alice"}, strings.NewReader(pw+"\n"), &out)
		require.Error(t, err, pw)
		require.NotContains(t, err.Error(), pw)
	}
	require.Equal(t, "old", f.users["alice"].PHC)
	require.Empty(t, f.audit)

	err := RunAdmin(context.Background(), d, []string{"reset-password", "nobody"}, strings.NewReader("plum-glacier-violin-sunrise\n"), &bytes.Buffer{})
	require.ErrorContains(t, err, "no such user")
	err = RunAdmin(context.Background(), d, []string{"reset-password"}, strings.NewReader(""), &bytes.Buffer{})
	require.Error(t, err)
	err = RunAdmin(context.Background(), d, []string{"reset-password", "alice"}, strings.NewReader(""), &bytes.Buffer{})
	require.Error(t, err, "an empty stdin is no password")
}

func TestAdminUnlock(t *testing.T) {
	f, d, _ := newAdminFixture()
	var out bytes.Buffer
	require.NoError(t, RunAdmin(context.Background(), d, []string{"unlock", "alice"}, nil, &out))
	u := f.users["alice"]
	require.False(t, u.Locked)
	require.Zero(t, u.FailedCount)
	require.Zero(t, u.NextAllowedNs)
	require.Equal(t, "old", u.PHC)
	require.Equal(t, admin.ActionCLIUnlock, f.audit[0].Action)
	require.Equal(t, "cli", f.audit[0].ActorName)

	// An administrator's disable is not undone by unlock, and says so.
	out.Reset()
	require.NoError(t, RunAdmin(context.Background(), d, []string{"unlock", "bob"}, nil, &out))
	require.True(t, f.users["bob"].Disabled)
	require.Zero(t, f.users["bob"].FailedCount)
	require.Contains(t, out.String(), "disabled by an administrator")

	require.Error(t, RunAdmin(context.Background(), d, []string{"unlock", "nobody"}, nil, &out))
	require.Error(t, RunAdmin(context.Background(), d, []string{"frobnicate"}, nil, &out))
}

func TestAdminReset2FA(t *testing.T) {
	f, d, logBuf := newAdminFixture()
	var out bytes.Buffer
	require.NoError(t, RunAdmin(context.Background(), d, []string{"reset-2fa", "alice"}, nil, &out))
	u := f.users["alice"]
	require.Nil(t, u.TOTPEnc)
	require.Zero(t, f.codes[1], "recovery codes deleted")
	require.Zero(t, f.sessions[1], "the user's sessions end")
	require.Equal(t, "old", u.PHC, "the password stays")
	require.True(t, u.Locked, "the lockout is unlock's business")
	require.Len(t, f.audit, 1)
	a := f.audit[0]
	require.Equal(t, admin.ActionCLIReset2FA, a.Action)
	require.Equal(t, "cli", a.ActorName)
	require.Equal(t, "user:alice", a.Object)
	require.Equal(t, "success", a.Result)
	require.NotContains(t, logBuf.String(), "sealed")
	require.Contains(t, out.String(), "two-factor authentication of \"alice\" removed")
	require.Contains(t, out.String(), "2 session(s) ended")

	// Without 2FA it says so; a disabled account stays disabled.
	out.Reset()
	require.NoError(t, RunAdmin(context.Background(), d, []string{"reset-2fa", "bob"}, nil, &out))
	require.Contains(t, out.String(), "had no two-factor authentication")
	require.Contains(t, out.String(), "stays disabled")
	require.Len(t, f.audit, 2)

	require.ErrorContains(t, RunAdmin(context.Background(), d, []string{"reset-2fa", "nobody"}, nil, &out), "no such user")
	require.Len(t, f.audit, 2, "an unknown user writes no audit entry")
	require.Error(t, RunAdmin(context.Background(), d, []string{"reset-2fa"}, nil, &out))
}
