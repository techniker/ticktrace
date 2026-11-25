package main

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"strings"
	"testing"
	"time"

	"sixtopia.net/ticktrace/internal/auth"
	"sixtopia.net/ticktrace/internal/store"
)

var _ bootstrapStore = (*store.Store)(nil)

type fakeBootStore struct {
	users    []store.AdminUser
	audit    []store.AuditRow
	settings map[string]string
}

func (f *fakeBootStore) CountAdminUsers(context.Context) (int, error) { return len(f.users), nil }

func (f *fakeBootStore) BootstrapAdminUser(_ context.Context, name, phc string, now int64) (int64, bool, error) {
	if len(f.users) > 0 {
		return 0, false, nil
	}
	f.users = append(f.users, store.AdminUser{ID: 1, Username: name, PHC: phc, MustChangePassword: true, CreatedNs: now})
	return 1, true, nil
}

func (f *fakeBootStore) InsertAudit(_ context.Context, r store.AuditRow) error {
	f.audit = append(f.audit, r)
	return nil
}

func (f *fakeBootStore) Setting(_ context.Context, k string) (string, bool, error) {
	v, ok := f.settings[k]
	return v, ok, nil
}

var bootParams = auth.Params{Memory: 1024, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}

const strongPW = "harbor-quilt-ember-falcon"

type bootCase struct {
	env   map[string]string
	files map[string]string
	modes map[string]fs.FileMode // default 0600
	read  []string               // files actually read
}

type fakeInfo struct {
	fs.FileInfo
	mode fs.FileMode
}

func (f fakeInfo) Mode() fs.FileMode { return f.mode }

func (c *bootCase) stat(p string) (fs.FileInfo, error) {
	if _, ok := c.files[p]; !ok {
		return nil, fs.ErrNotExist
	}
	m, ok := c.modes[p]
	if !ok {
		m = 0o600
	}
	return fakeInfo{mode: m}, nil
}

func (c *bootCase) getenv(k string) string { return c.env[k] }

func (c *bootCase) readFile(p string) ([]byte, error) {
	c.read = append(c.read, p)
	v, ok := c.files[p]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return []byte(v), nil
}

func runBoot(t *testing.T, st *fakeBootStore, c *bootCase) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	err := bootstrapAdmin(context.Background(), log, st, auth.NewHasher(bootParams, 1), c.getenv, c.readFile, c.stat,
		func() time.Time { return time.Unix(1_800_000_000, 0) })
	return buf.String(), err
}

func TestBootstrapFromEnv(t *testing.T) {
	st := &fakeBootStore{}
	c := &bootCase{env: map[string]string{"TICKTRACE_ADMIN_USER": "root", "TICKTRACE_ADMIN_PASSWORD": strongPW}}
	logs, err := runBoot(t, st, c)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.users) != 1 || st.users[0].Username != "root" || !st.users[0].MustChangePassword {
		t.Fatalf("users %v", st.users)
	}
	ok, _, err := auth.NewHasher(bootParams, 1).Verify(context.Background(), st.users[0].PHC, strongPW)
	if err != nil || !ok {
		t.Fatalf("stored hash does not verify: %v", err)
	}
	if len(st.audit) != 1 || st.audit[0].Action != "bootstrap" || st.audit[0].Object != "user:root" {
		t.Fatalf("audit %v", st.audit)
	}
	if strings.Contains(logs, strongPW) || strings.Contains(logs, st.users[0].PHC) {
		t.Fatal("secret in the log")
	}
}

func TestBootstrapFromFile(t *testing.T) {
	st := &fakeBootStore{}
	c := &bootCase{
		env:   map[string]string{"TICKTRACE_ADMIN_USER": "root", "TICKTRACE_ADMIN_PASSWORD_FILE": "/run/secrets/pw"},
		files: map[string]string{"/run/secrets/pw": strongPW + "\n"},
	}
	if _, err := runBoot(t, st, c); err != nil {
		t.Fatal(err)
	}
	ok, _, _ := auth.NewHasher(bootParams, 1).Verify(context.Background(), st.users[0].PHC, strongPW)
	if !ok {
		t.Fatal("the trailing newline of the file must not be part of the password")
	}
}

// Later starts: the table is not empty, the env password is ignored (the
// file is not even read) and a warning says so.
func TestBootstrapIgnoredLater(t *testing.T) {
	st := &fakeBootStore{users: []store.AdminUser{{ID: 1, Username: "root", PHC: "existing"}}}
	for _, env := range []map[string]string{
		{"TICKTRACE_ADMIN_USER": "other", "TICKTRACE_ADMIN_PASSWORD": strongPW},
		{"TICKTRACE_ADMIN_USER": "other", "TICKTRACE_ADMIN_PASSWORD_FILE": "/run/secrets/pw"},
	} {
		c := &bootCase{env: env, files: map[string]string{"/run/secrets/pw": strongPW}}
		logs, err := runBoot(t, st, c)
		if err != nil {
			t.Fatal(err)
		}
		if len(st.users) != 1 || st.users[0].PHC != "existing" {
			t.Fatalf("users changed: %v", st.users)
		}
		if len(c.read) != 0 {
			t.Fatal("the password file was read although bootstrap is over")
		}
		if !strings.Contains(logs, "level=WARN") || !strings.Contains(logs, "ignored") {
			t.Fatalf("no warning: %s", logs)
		}
	}
	if len(st.audit) != 0 {
		t.Fatalf("audit %v", st.audit)
	}
}

// A bootstrap password that fails the policy is refused unless
// TICKTRACE_ALLOW_WEAK_BOOTSTRAP=1, which warns at every start.
func TestBootstrapWeakPassword(t *testing.T) {
	st := &fakeBootStore{settings: map[string]string{"site_title": "Harbour Time"}}
	for _, pw := range []string{"hunter2", "root-root-root-root", "Harbour Time 2026"} {
		c := &bootCase{env: map[string]string{"TICKTRACE_ADMIN_USER": "root", "TICKTRACE_ADMIN_PASSWORD": pw}}
		_, err := runBoot(t, st, c)
		if err == nil {
			t.Fatalf("weak bootstrap password %q accepted", pw)
		}
		if strings.Contains(err.Error(), pw) || !strings.Contains(err.Error(), "TICKTRACE_ALLOW_WEAK_BOOTSTRAP") {
			t.Fatalf("error %q", err)
		}
		if len(st.users) != 0 {
			t.Fatal("user created")
		}
	}
	c := &bootCase{env: map[string]string{"TICKTRACE_ADMIN_USER": "root", "TICKTRACE_ADMIN_PASSWORD": "admin", "TICKTRACE_ALLOW_WEAK_BOOTSTRAP": "1"}}
	logs, err := runBoot(t, st, c)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.users) != 1 || !st.users[0].MustChangePassword {
		t.Fatalf("users %v", st.users)
	}
	if !strings.Contains(logs, "TICKTRACE_ALLOW_WEAK_BOOTSTRAP") || !strings.Contains(logs, "never") {
		t.Fatalf("no dev-switch warning: %s", logs)
	}
	// The switch warns at every start, also after bootstrap.
	c = &bootCase{env: map[string]string{"TICKTRACE_ALLOW_WEAK_BOOTSTRAP": "1"}}
	logs, err = runBoot(t, st, c)
	if err != nil || !strings.Contains(logs, "TICKTRACE_ALLOW_WEAK_BOOTSTRAP") {
		t.Fatalf("%v %s", err, logs)
	}
}

func TestBootstrapConfigErrors(t *testing.T) {
	for name, c := range map[string]*bootCase{
		"user only":     {env: map[string]string{"TICKTRACE_ADMIN_USER": "root"}},
		"password only": {env: map[string]string{"TICKTRACE_ADMIN_PASSWORD": strongPW}},
		"both sources": {env: map[string]string{"TICKTRACE_ADMIN_USER": "root", "TICKTRACE_ADMIN_PASSWORD": strongPW,
			"TICKTRACE_ADMIN_PASSWORD_FILE": "/x"}, files: map[string]string{"/x": strongPW}},
		"missing file":  {env: map[string]string{"TICKTRACE_ADMIN_USER": "root", "TICKTRACE_ADMIN_PASSWORD_FILE": "/nope"}},
		"bad username":  {env: map[string]string{"TICKTRACE_ADMIN_USER": "ro ot", "TICKTRACE_ADMIN_PASSWORD": strongPW}},
		"bad weak flag": {env: map[string]string{"TICKTRACE_ALLOW_WEAK_BOOTSTRAP": "yes"}},
	} {
		st := &fakeBootStore{}
		if _, err := runBoot(t, st, c); err == nil {
			t.Errorf("%s: accepted", name)
		} else if strings.Contains(err.Error(), strongPW) {
			t.Errorf("%s: password in error", name)
		}
		if len(st.users) != 0 {
			t.Errorf("%s: user created", name)
		}
	}
	// No env at all with an empty table: a warning, no error.
	st := &fakeBootStore{}
	logs, err := runBoot(t, st, &bootCase{})
	if err != nil || !strings.Contains(logs, "no admin account") {
		t.Fatalf("%v %s", err, logs)
	}
}

func TestBootstrapStoreError(t *testing.T) {
	st := &errBootStore{}
	err := bootstrapAdmin(context.Background(), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)), st,
		auth.NewHasher(bootParams, 1), (&bootCase{env: map[string]string{"TICKTRACE_ADMIN_USER": "root", "TICKTRACE_ADMIN_PASSWORD": strongPW}}).getenv,
		nil, nil, time.Now)
	if err == nil {
		t.Fatal("store error swallowed")
	}
}

type errBootStore struct{ fakeBootStore }

func (e *errBootStore) CountAdminUsers(context.Context) (int, error) { return 0, errors.New("db down") }

// A password file other users can read is warned about, except under
// /run/secrets (container secrets).
func TestBootstrapWorldReadableFile(t *testing.T) {
	for path, warn := range map[string]bool{"/etc/ticktrace/pw": true, "/run/secrets/admin_pw": false} {
		st := &fakeBootStore{}
		c := &bootCase{
			env:   map[string]string{"TICKTRACE_ADMIN_USER": "root", "TICKTRACE_ADMIN_PASSWORD_FILE": path},
			files: map[string]string{path: strongPW},
			modes: map[string]fs.FileMode{path: 0o644},
		}
		logs, err := runBoot(t, st, c)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(logs, "readable by every user"); got != warn {
			t.Errorf("%s: warning %v, want %v: %s", path, got, warn, logs)
		}
	}
	st := &fakeBootStore{}
	c := &bootCase{env: map[string]string{"TICKTRACE_ADMIN_USER": "root", "TICKTRACE_ADMIN_PASSWORD_FILE": "/etc/pw"},
		files: map[string]string{"/etc/pw": strongPW}}
	if logs, _ := runBoot(t, st, c); strings.Contains(logs, "readable by every user") {
		t.Error("a 0600 file was warned about")
	}
}
