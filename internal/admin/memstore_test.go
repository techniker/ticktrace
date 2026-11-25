package admin

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"sixtopia.net/ticktrace/internal/auth"
	"sixtopia.net/ticktrace/internal/store"
)

// The SQL implementation satisfies both interfaces.
var (
	_ Store             = (*store.Store)(nil)
	_ auth.SessionStore = (*store.Store)(nil)
)

// memStore is an in-memory Store and SessionStore with the semantics of
// the SQL implementation (internal/store, tested against the database):
// every method is atomic under one mutex, as the single statements and
// transactions there are.
type memStore struct {
	mu       sync.Mutex
	users    map[int64]*store.AdminUser
	nextID   int64
	codes    map[int64]map[string]bool // user -> sha256 -> used
	sessions map[string]store.SessionRow
	audit    []store.AuditRow
	settings map[string]string
	failErr  error                // returned by InsertAudit when set
	claims   int                  // ClaimAuthAttempt calls
	onAudit  func(store.AuditRow) // runs after a row was written
	dom      domState
}

func newMemStore() *memStore {
	return &memStore{users: map[int64]*store.AdminUser{}, codes: map[int64]map[string]bool{},
		sessions: map[string]store.SessionRow{}, settings: map[string]string{}, dom: newDomState()}
}

func (m *memStore) addUser(u store.AdminUser) int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	u.ID = m.nextID
	m.users[u.ID] = &u
	return u.ID
}

func (m *memStore) user(id int64) store.AdminUser {
	m.mu.Lock()
	defer m.mu.Unlock()
	return *m.users[id]
}

func (m *memStore) mutate(id int64, f func(u *store.AdminUser)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	f(m.users[id])
}

func (m *memStore) auditRows() []store.AuditRow {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]store.AuditRow(nil), m.audit...)
}

func (m *memStore) AdminUserByName(_ context.Context, name string) (store.AdminUser, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, u := range m.users {
		if strings.EqualFold(u.Username, name) {
			return *u, true, nil
		}
	}
	return store.AdminUser{}, false, nil
}

func (m *memStore) AdminUserByID(_ context.Context, id int64) (store.AdminUser, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[id]
	if !ok {
		return store.AdminUser{}, false, nil
	}
	return *u, true, nil
}

func (m *memStore) ClaimAuthAttempt(_ context.Context, id, nowNs int64, p store.FailurePolicy) (store.AuthFailure, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.claims++
	u, ok := m.users[id]
	if !ok || u.Locked || u.Disabled || u.NextAllowedNs > nowNs {
		return store.AuthFailure{}, false, nil
	}
	shift := min(u.FailedCount, 20)
	u.NextAllowedNs = nowNs + min(int64(p.BaseDelay)<<shift, int64(p.MaxDelay))
	u.FailedCount++
	u.Locked = u.FailedCount >= p.LockAfter
	return store.AuthFailure{Count: u.FailedCount, NextAllowedNs: u.NextAllowedNs, Locked: u.Locked, LockedNow: u.Locked}, true, nil
}

func (m *memStore) RefundAuthAttempt(_ context.Context, id int64, count int, nextAllowedNs int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[id]
	if ok && count > 0 && u.FailedCount == count && u.NextAllowedNs == nextAllowedNs {
		u.FailedCount, u.NextAllowedNs, u.Locked = count-1, 0, false
	}
	return nil
}

func (m *memStore) UnlockClaimedAttempt(_ context.Context, id int64, count int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if u, ok := m.users[id]; ok && u.Locked && u.FailedCount == count {
		u.Locked, u.FailedCount, u.NextAllowedNs = false, 0, 0
	}
	return nil
}

func (m *memStore) RegenerateRecoveryCodes(_ context.Context, id int64, hashes [][]byte) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[id]
	if !ok || u.TOTPEnc == nil {
		return false, nil
	}
	set := map[string]bool{}
	for _, h := range hashes {
		set[string(h)] = false
	}
	m.codes[id] = set
	return true, nil
}

func (m *memStore) UnlockAdminUser(_ context.Context, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[id]
	if !ok {
		return fmt.Errorf("store: unlock admin user: %w", store.ErrUserNotFound)
	}
	u.Locked, u.FailedCount, u.NextAllowedNs = false, 0, 0
	return nil
}

func (m *memStore) ResetAuthFailures(_ context.Context, id int64) error {
	m.mutate(id, func(u *store.AdminUser) { u.FailedCount, u.NextAllowedNs = 0, 0 })
	return nil
}

func (m *memStore) AdvanceTOTPStep(_ context.Context, id, step int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.users[id]
	if u.TOTPLastStep >= step {
		return false, nil
	}
	u.TOTPLastStep = step
	return true, nil
}

func (m *memStore) UpdateAdminPHC(_ context.Context, id int64, phc string) error {
	m.mutate(id, func(u *store.AdminUser) { u.PHC = phc })
	return nil
}

func (m *memStore) SetAdminPassword(_ context.Context, id int64, phc string, mustChange bool) error {
	m.mutate(id, func(u *store.AdminUser) { u.PHC, u.MustChangePassword = phc, mustChange })
	return nil
}

func (m *memStore) SetTOTPPending(_ context.Context, id int64, enc []byte, nowNs int64) error {
	m.mutate(id, func(u *store.AdminUser) { u.TOTPPendingEnc, u.TOTPPendingNs = bytes.Clone(enc), nowNs })
	return nil
}

func (m *memStore) EnableTOTP(_ context.Context, id int64, pending, enc []byte, step int64, hashes [][]byte) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.users[id]
	if u.TOTPEnc != nil || u.TOTPPendingEnc == nil || !bytes.Equal(u.TOTPPendingEnc, pending) {
		return false, nil
	}
	u.TOTPEnc, u.TOTPLastStep, u.TOTPPendingEnc, u.TOTPPendingNs = bytes.Clone(enc), step, nil, 0
	set := map[string]bool{}
	for _, h := range hashes {
		set[string(h)] = false
	}
	m.codes[id] = set
	return true, nil
}

func (m *memStore) DisableTOTP(_ context.Context, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u := m.users[id]
	u.TOTPEnc, u.TOTPPendingEnc, u.TOTPPendingNs = nil, nil, 0
	delete(m.codes, id)
	return nil
}

func (m *memStore) UseRecoveryCode(_ context.Context, id int64, hash []byte, _ int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	used, ok := m.codes[id][string(hash)]
	if !ok || used {
		return false, nil
	}
	m.codes[id][string(hash)] = true
	return true, nil
}

func (m *memStore) UnusedRecoveryCodes(_ context.Context, id int64) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, used := range m.codes[id] {
		if !used {
			n++
		}
	}
	return n, nil
}

// InsertAudit, like the real store, writes nothing on a context that has
// ended.
func (m *memStore) InsertAudit(ctx context.Context, r store.AuditRow) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	if m.failErr != nil {
		m.mu.Unlock()
		return m.failErr
	}
	m.audit = append(m.audit, r)
	hook := m.onAudit
	m.mu.Unlock()
	if hook != nil {
		hook(r)
	}
	return nil
}

func (m *memStore) Setting(_ context.Context, k string) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.settings[k]
	return v, ok, nil
}

// Sessions: the same semantics as internal/auth's memSessions.

func (m *memStore) InsertSession(_ context.Context, r store.SessionRow) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, dup := m.sessions[r.ID]; dup {
		return errors.New("duplicate")
	}
	m.sessions[r.ID] = r
	return nil
}

func (m *memStore) GetSession(_ context.Context, id string) (store.SessionRow, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.sessions[id]
	return r, ok, nil
}

func (m *memStore) TouchSession(_ context.Context, id string, nowNs, idleCutNs, absCutNs int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.sessions[id]
	if !ok || r.LastSeenNs < idleCutNs || r.CreatedNs < absCutNs {
		return false, nil
	}
	r.LastSeenNs = max(r.LastSeenNs, nowNs)
	m.sessions[id] = r
	return true, nil
}

func (m *memStore) DeleteSession(_ context.Context, id string) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.sessions[id]
	delete(m.sessions, id)
	return ok, nil
}

func (m *memStore) RotateSession(_ context.Context, oldID string, r store.SessionRow) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.sessions[oldID]; !ok {
		return false, nil
	}
	delete(m.sessions, oldID)
	m.sessions[r.ID] = r
	return true, nil
}

func (m *memStore) DeleteUserSessions(_ context.Context, userID int64, exceptID string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for id, r := range m.sessions {
		if r.UserID == userID && id != exceptID {
			delete(m.sessions, id)
			n++
		}
	}
	return n, nil
}

func (m *memStore) DeleteExpiredSessions(_ context.Context, idleCut, absCut, preCut int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for id, r := range m.sessions {
		if r.LastSeenNs < idleCut || r.CreatedNs < absCut || (r.PreAuth && r.CreatedNs < preCut) {
			delete(m.sessions, id)
			n++
		}
	}
	return n, nil
}

func (m *memStore) sessionCount(userID int64) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, r := range m.sessions {
		if r.UserID == userID {
			n++
		}
	}
	return n
}
