package adminsvc

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/hostclock"
	"sixtopia.net/ticktrace/internal/secret"
	"sixtopia.net/ticktrace/internal/store"
)

// Secret values used across the tests. Every test that builds a view scans
// it for all of them.
const (
	secCommunity = "comm-Secret-7f3a"
	secAuthPass  = "auth-Passphrase-91c2"
	secPrivPass  = "priv-Passphrase-44d8"
	secPassword  = "correct horse battery staple 42"
)

var allSecrets = []string{secCommunity, secAuthPass, secPrivPass, secPassword}

func testBox(t *testing.T) *secret.Box {
	t.Helper()
	b, err := secret.New([]byte("0123456789abcdef0123456789abcdef"))
	require.NoError(t, err)
	return b
}

// fakeStore is an in-memory stand-in for *store.Store covering every
// interface of this package.
type fakeStore struct {
	mu       sync.Mutex
	nextID   int64
	servers  map[int64]store.Server
	targets  map[int64]store.SNMPTarget
	apis     map[int64]store.DeviceAPITarget
	settings map[string]string
	links    []store.Link
	texts    []store.Text
	users    map[int64]store.AdminUserSummary
	phc      map[int64]string
	retSet   map[store.Series]store.RetentionSetting
	rows     int64
	applied  map[store.Series]time.Duration
	audit    []store.AuditEntry
	lastAF   store.AuditFilter
	hc       *hostclock.Reading
	tx, rx   string
	snmpErrs []store.SNMPErrorEvent
	kods     []store.KoDEvent
	failGet  error
	resets   []int64 // ResetAdminPassword calls (which end the sessions)
}

func newFakeStore() *fakeStore {
	f := &fakeStore{
		servers: map[int64]store.Server{}, targets: map[int64]store.SNMPTarget{}, settings: map[string]string{},
		apis:  map[int64]store.DeviceAPITarget{},
		users: map[int64]store.AdminUserSummary{}, phc: map[int64]string{}, applied: map[store.Series]time.Duration{},
		retSet: map[store.Series]store.RetentionSetting{},
	}
	for k, v := range store.DefaultRetention {
		f.retSet[k] = store.RetentionSetting{Effective: v}
	}
	return f
}

func (f *fakeStore) id() int64 { f.nextID++; return f.nextID }

// --- device API ---

func (f *fakeStore) GetDeviceAPITarget(_ context.Context, id int64) (store.DeviceAPITarget, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.apis[id]
	return t, ok, nil
}

func (f *fakeStore) ModifyDeviceAPITarget(_ context.Context, id int64, fn func(store.Server, *store.DeviceAPITarget) (store.DeviceAPITarget, error)) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	sv, ok := f.servers[id]
	if !ok {
		return pgx.ErrNoRows
	}
	var prev *store.DeviceAPITarget
	if old, ok := f.apis[id]; ok {
		prev = &old
	}
	t, err := fn(sv, prev)
	if err != nil {
		return err
	}
	t.ServerID = id
	f.apis[id] = t
	return nil
}

func (f *fakeStore) RemoveDeviceAPITarget(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.apis[id]; !ok {
		return pgx.ErrNoRows
	}
	delete(f.apis, id)
	return nil
}

// --- servers ---

func (f *fakeStore) ListServers(context.Context) ([]store.Server, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := slices.Sorted(maps.Keys(f.servers))
	out := make([]store.Server, 0, len(ids))
	for _, id := range ids {
		out = append(out, f.servers[id])
	}
	return out, nil
}

func (f *fakeStore) GetServer(_ context.Context, id int64) (store.Server, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failGet != nil {
		return store.Server{}, false, f.failGet
	}
	s, ok := f.servers[id]
	return s, ok, nil
}

func (f *fakeStore) checkUnique(sv store.Server) error {
	for _, o := range f.servers {
		if o.ID == sv.ID {
			continue
		}
		if o.Host == sv.Host && o.Port == sv.Port {
			return store.ErrServerExists
		}
		if o.IsReference && sv.IsReference {
			return store.ErrReferenceExists
		}
	}
	return nil
}

func (f *fakeStore) AddServer(_ context.Context, sv store.Server) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.checkUnique(sv); err != nil {
		return 0, err
	}
	sv.ID = f.id()
	if sv.BackoffMult == 0 {
		sv.BackoffMult = 1
	}
	if sv.State == "" {
		sv.State = "active"
	}
	f.servers[sv.ID] = sv
	return sv.ID, nil
}

func (f *fakeStore) GetServerWithSNMP(_ context.Context, id int64) (store.Server, *store.SNMPTarget, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failGet != nil {
		return store.Server{}, nil, false, f.failGet
	}
	s, ok := f.servers[id]
	if !ok {
		return store.Server{}, nil, false, nil
	}
	if t, has := f.targets[id]; has {
		return s, &t, true, nil
	}
	return s, nil, true, nil
}

func (f *fakeStore) UpdateServer(_ context.Context, sv store.Server, check func(store.Server) error) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	old, ok := f.servers[sv.ID]
	if !ok {
		return false, pgx.ErrNoRows
	}
	if check != nil {
		if err := check(old); err != nil {
			return false, err
		}
	}
	if err := f.checkUnique(sv); err != nil {
		return false, err
	}
	sv.BackoffMult, sv.State = old.BackoffMult, old.State
	f.servers[sv.ID] = sv
	cleared := false
	if !strings.EqualFold(old.Host, sv.Host) || old.Port != sv.Port {
		if t, ok := f.targets[sv.ID]; ok && len(t.CommunityEnc)+len(t.V3AuthPassEnc)+len(t.V3PrivPassEnc) > 0 {
			t.Enabled, t.CommunityEnc, t.V3AuthPassEnc, t.V3PrivPassEnc = false, nil, nil, nil
			f.targets[sv.ID] = t
			cleared = true
		}
	}
	return cleared, nil
}

func (f *fakeStore) RemoveServer(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.servers[id]; !ok {
		return pgx.ErrNoRows
	}
	delete(f.servers, id)
	delete(f.targets, id)
	return nil
}

func (f *fakeStore) SetEnabled(_ context.Context, id int64, en bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.servers[id]
	if !ok {
		return pgx.ErrNoRows
	}
	s.Enabled = en
	if en && s.State == "refused" {
		s.State = "active"
	}
	f.servers[id] = s
	return nil
}

func (f *fakeStore) ResetBackoff(_ context.Context, id int64) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.servers[id]
	if !ok {
		return 0, pgx.ErrNoRows
	}
	old := s.BackoffMult
	s.BackoffMult = 1
	f.servers[id] = s
	return old, nil
}

// --- snmp ---

func (f *fakeStore) ListSNMPTargets(context.Context) ([]store.SNMPTarget, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ids := slices.Sorted(maps.Keys(f.targets))
	var out []store.SNMPTarget
	for _, id := range ids {
		out = append(out, f.targets[id])
	}
	return out, nil
}

func (f *fakeStore) GetSNMPTarget(_ context.Context, id int64) (store.SNMPTarget, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	t, ok := f.targets[id]
	return t, ok, nil
}

func (f *fakeStore) UpsertSNMPTarget(_ context.Context, t store.SNMPTarget) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.targets[t.ServerID] = t
	return nil
}

func (f *fakeStore) ModifySNMPTarget(_ context.Context, id int64, fn func(store.Server, *store.SNMPTarget) (store.SNMPTarget, error)) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.servers[id]; !ok {
		return pgx.ErrNoRows
	}
	var prev *store.SNMPTarget
	if old, ok := f.targets[id]; ok {
		prev = &old
	}
	t, err := fn(f.servers[id], prev)
	if err != nil {
		return err
	}
	if prev != nil {
		t.DetectedProfile, t.LastOKNs, t.LastError, t.LastErrorNs = prev.DetectedProfile, prev.LastOKNs, prev.LastError, prev.LastErrorNs
	}
	t.ServerID = id
	f.targets[id] = t
	return nil
}

func (f *fakeStore) RemoveSNMPTarget(_ context.Context, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.targets[id]; !ok {
		return pgx.ErrNoRows
	}
	delete(f.targets, id)
	return nil
}

// --- settings ---

func (f *fakeStore) Setting(_ context.Context, k string) (string, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	v, ok := f.settings[k]
	return v, ok, nil
}

func (f *fakeStore) SetSetting(_ context.Context, k, v string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.settings[k] = v
	return nil
}

func (f *fakeStore) SetSettings(_ context.Context, m map[string]string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	maps.Copy(f.settings, m)
	return nil
}

// --- content ---

func (f *fakeStore) AddLink(_ context.Context, title, url string) (int64, error) {
	id := f.id()
	f.links = append(f.links, store.Link{ID: id, Position: len(f.links) + 1, Title: title, URL: url})
	return id, nil
}
func (f *fakeStore) ListLinks(context.Context) ([]store.Link, error) {
	out := slices.Clone(f.links)
	slices.SortStableFunc(out, func(a, b store.Link) int { return a.Position - b.Position })
	return out, nil
}
func (f *fakeStore) GetLink(_ context.Context, id int64) (store.Link, bool, error) {
	for _, l := range f.links {
		if l.ID == id {
			return l, true, nil
		}
	}
	return store.Link{}, false, nil
}
func (f *fakeStore) UpdateLink(_ context.Context, id int64, title, url string) error {
	for i, l := range f.links {
		if l.ID == id {
			f.links[i].Title, f.links[i].URL = title, url
			return nil
		}
	}
	return pgx.ErrNoRows
}
func (f *fakeStore) RemoveLink(_ context.Context, id int64) error {
	for i, l := range f.links {
		if l.ID == id {
			f.links = slices.Delete(f.links, i, i+1)
			return nil
		}
	}
	return pgx.ErrNoRows
}
func (f *fakeStore) ReorderLinks(_ context.Context, ids []int64) error {
	if len(ids) != len(f.links) {
		return store.ErrOrderMismatch
	}
	for i, id := range ids {
		found := false
		for j := range f.links {
			if f.links[j].ID == id {
				f.links[j].Position, found = i+1, true
			}
		}
		if !found {
			return store.ErrOrderMismatch
		}
	}
	return nil
}
func (f *fakeStore) AddText(_ context.Context, md string) (int64, error) {
	id := f.id()
	f.texts = append(f.texts, store.Text{ID: id, Position: len(f.texts) + 1, Markdown: md})
	return id, nil
}
func (f *fakeStore) ListTexts(context.Context) ([]store.Text, error) {
	out := slices.Clone(f.texts)
	slices.SortStableFunc(out, func(a, b store.Text) int { return a.Position - b.Position })
	return out, nil
}
func (f *fakeStore) GetText(_ context.Context, id int64) (store.Text, bool, error) {
	for _, x := range f.texts {
		if x.ID == id {
			return x, true, nil
		}
	}
	return store.Text{}, false, nil
}
func (f *fakeStore) UpdateText(_ context.Context, id int64, md string) error {
	for i, x := range f.texts {
		if x.ID == id {
			f.texts[i].Markdown = md
			return nil
		}
	}
	return pgx.ErrNoRows
}
func (f *fakeStore) RemoveText(_ context.Context, id int64) error {
	for i, x := range f.texts {
		if x.ID == id {
			f.texts = slices.Delete(f.texts, i, i+1)
			return nil
		}
	}
	return pgx.ErrNoRows
}
func (f *fakeStore) ReorderTexts(_ context.Context, ids []int64) error {
	if len(ids) != len(f.texts) {
		return store.ErrOrderMismatch
	}
	for i, id := range ids {
		found := false
		for j := range f.texts {
			if f.texts[j].ID == id {
				f.texts[j].Position, found = i+1, true
			}
		}
		if !found {
			return store.ErrOrderMismatch
		}
	}
	return nil
}

// --- retention ---

func (f *fakeStore) RetentionSettings(context.Context) (map[store.Series]store.RetentionSetting, error) {
	return maps.Clone(f.retSet), nil
}
func (f *fakeStore) RowsOlderThan(context.Context, store.Series, time.Duration) (int64, error) {
	return f.rows, nil
}
func (f *fakeStore) SetRetention(_ context.Context, ser store.Series, d time.Duration) error {
	f.applied[ser] = d
	f.retSet[ser] = store.RetentionSetting{Effective: d, Stored: true, Raw: d.String()}
	return nil
}

// --- users ---

func (f *fakeStore) ListAdminUserSummaries(context.Context) ([]store.AdminUserSummary, error) {
	ids := slices.Sorted(maps.Keys(f.users))
	var out []store.AdminUserSummary
	for _, id := range ids {
		out = append(out, f.users[id])
	}
	return out, nil
}
func (f *fakeStore) AdminUserSummaryByID(_ context.Context, id int64) (store.AdminUserSummary, bool, error) {
	u, ok := f.users[id]
	return u, ok, nil
}
func (f *fakeStore) CreateAdminUser(_ context.Context, name, phc string, mustChange bool, nowNs int64) (int64, error) {
	for _, u := range f.users {
		if strings.EqualFold(u.Username, name) {
			return 0, store.ErrUserExists
		}
	}
	id := f.id()
	f.users[id] = store.AdminUserSummary{ID: id, Username: name, MustChangePassword: mustChange, CreatedNs: nowNs}
	f.phc[id] = phc
	return id, nil
}
func (f *fakeStore) enabledOthers(id int64) int {
	n := 0
	for _, u := range f.users {
		if u.ID != id && !u.Disabled {
			n++
		}
	}
	return n
}
func (f *fakeStore) SetAdminUserDisabled(_ context.Context, id int64, d bool) error {
	u, ok := f.users[id]
	if !ok {
		return pgx.ErrNoRows
	}
	if d && !u.Disabled && f.enabledOthers(id) == 0 {
		return store.ErrLastAdmin
	}
	u.Disabled = d
	f.users[id] = u
	return nil
}
func (f *fakeStore) DeleteAdminUser(_ context.Context, id int64) error {
	u, ok := f.users[id]
	if !ok {
		return pgx.ErrNoRows
	}
	if !u.Disabled && f.enabledOthers(id) == 0 {
		return store.ErrLastAdmin
	}
	delete(f.users, id)
	return nil
}
func (f *fakeStore) ResetAdminPassword(_ context.Context, id int64, phc string) (int64, error) {
	u, ok := f.users[id]
	if !ok {
		return 0, fmt.Errorf("store: reset password: %w", store.ErrUserNotFound)
	}
	u.MustChangePassword = true
	f.users[id] = u
	f.phc[id] = phc
	f.resets = append(f.resets, id)
	return 2, nil
}

func (f *fakeStore) UnlockAdminUser(_ context.Context, id int64) error {
	u, ok := f.users[id]
	if !ok {
		return fmt.Errorf("store: unlock admin user: %w", store.ErrUserNotFound)
	}
	u.Locked = false
	f.users[id] = u
	return nil
}

// --- audit ---

func (f *fakeStore) AuditLogPage(_ context.Context, af store.AuditFilter) ([]store.AuditEntry, error) {
	f.lastAF = af
	var out []store.AuditEntry
	for _, e := range f.audit {
		if af.After != nil && !(e.TNs < af.After.TNs || e.TNs == af.After.TNs && e.ID < af.After.ID) {
			continue
		}
		out = append(out, e)
		if len(out) == af.Limit {
			break
		}
	}
	return out, nil
}

// --- health ---

func (f *fakeStore) LatestHostClock(context.Context) (hostclock.Reading, bool, error) {
	if f.hc == nil {
		return hostclock.Reading{}, false, nil
	}
	return *f.hc, true, nil
}
func (f *fakeStore) LatestTimestampSources(context.Context) (string, string, error) {
	return f.tx, f.rx, nil
}
func (f *fakeStore) RecentSNMPErrors(_ context.Context, sinceNs int64, limit int) ([]store.SNMPErrorEvent, error) {
	return f.snmpErrs, nil
}
func (f *fakeStore) RecentKoDEvents(_ context.Context, sinceNs int64, limit int) ([]store.KoDEvent, error) {
	return f.kods, nil
}

// fakeSessions records DestroyUser calls.
type fakeSessions struct {
	destroyed []int64
	err       error
}

func (s *fakeSessions) DestroyUser(_ context.Context, id int64) (int64, error) {
	s.destroyed = append(s.destroyed, id)
	return 2, s.err
}

// fakeHasher "hashes" by prefixing, so tests can see what was stored
// without a real argon2id run.
type fakeHasher struct{}

func (fakeHasher) Hash(_ context.Context, pw string) (string, error) {
	return fmt.Sprintf("$fake$%d", len(pw)), nil
}
