package admin

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"sixtopia.net/ticktrace/internal/hostclock"
	"sixtopia.net/ticktrace/internal/store"
)

// domState is the domain data of memStore (servers, SNMP targets, content,
// retention, health), with the semantics of the SQL implementation.
type domState struct {
	nextID   int64
	servers  map[int64]store.Server
	targets  map[int64]store.SNMPTarget
	apis     map[int64]store.DeviceAPITarget
	links    []store.Link
	graphs   map[string]store.Graph // by slug
	texts    []store.Text
	ret      map[store.Series]store.RetentionSetting
	rows     int64         // RowsOlderThan result
	rowsWait chan struct{} // when set, RowsOlderThan blocks until closed or ctx ends
	hc       *hostclock.Reading
	tx, rx   string
	snmpErrs []store.SNMPErrorEvent
	kods     []store.KoDEvent
	failGet  error // returned by GetServer when set
	// onAddServer runs after a server was added (still inside AddServer).
	onAddServer func()
	// beforeUpdateServer runs inside UpdateServer under the lock, before
	// the stored row is read and checked: a concurrent change that got in
	// first.
	beforeUpdateServer func()
	// onSetRetention runs at the start of SetRetention, with its context.
	onSetRetention func(context.Context)
	// retentionErr is returned by SetRetention when set.
	retentionErr error
	// beforeModifySNMP runs inside ModifySNMPTarget under the lock, before
	// the server is read: a concurrent change that got in first.
	beforeModifySNMP func()
	// beforeModifyGraph runs inside ModifyGraph, RenameGraphIf and
	// RemoveGraph under the lock, before the stored definition is read: a
	// concurrent change that got in first.
	beforeModifyGraph func()
}

func newDomState() domState {
	d := domState{servers: map[int64]store.Server{}, targets: map[int64]store.SNMPTarget{}, apis: map[int64]store.DeviceAPITarget{},
		graphs: map[string]store.Graph{},
		ret:    map[store.Series]store.RetentionSetting{}}
	for k, v := range store.DefaultRetention {
		d.ret[k] = store.RetentionSetting{Effective: v}
	}
	return d
}

func (m *memStore) newID() int64 { m.dom.nextID++; return m.dom.nextID }

// --- servers ---

func (m *memStore) ListServers(context.Context) ([]store.Server, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []store.Server{}
	for _, id := range slices.Sorted(maps.Keys(m.dom.servers)) {
		out = append(out, m.dom.servers[id])
	}
	return out, nil
}

func (m *memStore) GetServer(_ context.Context, id int64) (store.Server, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.dom.failGet != nil {
		return store.Server{}, false, m.dom.failGet
	}
	s, ok := m.dom.servers[id]
	return s, ok, nil
}

func (m *memStore) uniqueServer(sv store.Server) error {
	for _, o := range m.dom.servers {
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

func (m *memStore) GetServerWithSNMP(_ context.Context, id int64) (store.Server, *store.SNMPTarget, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.dom.failGet != nil {
		return store.Server{}, nil, false, m.dom.failGet
	}
	s, ok := m.dom.servers[id]
	if !ok {
		return store.Server{}, nil, false, nil
	}
	if t, has := m.dom.targets[id]; has {
		return s, &t, true, nil
	}
	return s, nil, true, nil
}

// AddServer, like the real store, does nothing on a context that has ended.
func (m *memStore) AddServer(ctx context.Context, sv store.Server) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.uniqueServer(sv); err != nil {
		return 0, err
	}
	sv.ID = m.newID()
	sv.BackoffMult, sv.State = 1, "active"
	m.dom.servers[sv.ID] = sv
	if m.dom.onAddServer != nil {
		m.dom.onAddServer()
	}
	return sv.ID, nil
}

func (m *memStore) UpdateServer(ctx context.Context, sv store.Server, check func(store.Server) error) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.dom.beforeUpdateServer != nil {
		m.dom.beforeUpdateServer()
	}
	old, ok := m.dom.servers[sv.ID]
	if !ok {
		return false, pgx.ErrNoRows
	}
	if check != nil {
		if err := check(old); err != nil {
			return false, err
		}
	}
	if err := m.uniqueServer(sv); err != nil {
		return false, err
	}
	sv.BackoffMult, sv.State = old.BackoffMult, old.State
	moved := !strings.EqualFold(old.Host, sv.Host) || old.Port != sv.Port
	if moved {
		sv.BackoffMult, sv.State = 1, "active"
	} else if sv.Enabled && !old.Enabled && old.State == "refused" {
		sv.State = "active"
	}
	m.dom.servers[sv.ID] = sv
	cleared := false
	if t, has := m.dom.targets[sv.ID]; moved && has && len(t.CommunityEnc)+len(t.V3AuthPassEnc)+len(t.V3PrivPassEnc) > 0 {
		t.Enabled, t.CommunityEnc, t.V3AuthPassEnc, t.V3PrivPassEnc = false, nil, nil, nil
		m.dom.targets[sv.ID] = t
		cleared = true
	}
	return cleared, nil
}

func (m *memStore) RemoveServer(_ context.Context, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.dom.servers[id]; !ok {
		return pgx.ErrNoRows
	}
	delete(m.dom.servers, id)
	delete(m.dom.targets, id)
	delete(m.dom.apis, id)
	return nil
}

func (m *memStore) SetEnabled(_ context.Context, id int64, en bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.dom.servers[id]
	if !ok {
		return pgx.ErrNoRows
	}
	s.Enabled = en
	if en && s.State == "refused" {
		s.State = "active"
	}
	m.dom.servers[id] = s
	return nil
}

func (m *memStore) ResetBackoff(_ context.Context, id int64) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.dom.servers[id]
	if !ok {
		return 0, pgx.ErrNoRows
	}
	old := s.BackoffMult
	s.BackoffMult = 1
	m.dom.servers[id] = s
	return old, nil
}

func (m *memStore) setKoD(id int64, mult int, state string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.dom.servers[id]
	s.BackoffMult, s.State = mult, state
	m.dom.servers[id] = s
}

func (m *memStore) server(id int64) (store.Server, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.dom.servers[id]
	return s, ok
}

func (m *memStore) target(id int64) (store.SNMPTarget, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.dom.targets[id]
	return t, ok
}

// --- snmp ---

func (m *memStore) ListSNMPTargets(context.Context) ([]store.SNMPTarget, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []store.SNMPTarget
	for _, id := range slices.Sorted(maps.Keys(m.dom.targets)) {
		out = append(out, m.dom.targets[id])
	}
	return out, nil
}

func (m *memStore) GetSNMPTarget(_ context.Context, id int64) (store.SNMPTarget, bool, error) {
	t, ok := m.target(id)
	return t, ok, nil
}

func (m *memStore) ModifySNMPTarget(_ context.Context, id int64, fn func(store.Server, *store.SNMPTarget) (store.SNMPTarget, error)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.dom.beforeModifySNMP != nil {
		m.dom.beforeModifySNMP()
	}
	if _, ok := m.dom.servers[id]; !ok {
		return pgx.ErrNoRows
	}
	var prev *store.SNMPTarget
	if old, ok := m.dom.targets[id]; ok {
		prev = &old
	}
	t, err := fn(m.dom.servers[id], prev)
	if err != nil {
		return err
	}
	t.ServerID = id
	m.dom.targets[id] = t
	return nil
}

func (m *memStore) RemoveSNMPTarget(_ context.Context, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.dom.targets[id]; !ok {
		return pgx.ErrNoRows
	}
	delete(m.dom.targets, id)
	return nil
}

// --- device API ---

func (m *memStore) GetDeviceAPITarget(_ context.Context, id int64) (store.DeviceAPITarget, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.dom.apis[id]
	return t, ok, nil
}

func (m *memStore) ModifyDeviceAPITarget(_ context.Context, id int64, fn func(store.Server, *store.DeviceAPITarget) (store.DeviceAPITarget, error)) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.dom.servers[id]; !ok {
		return pgx.ErrNoRows
	}
	var prev *store.DeviceAPITarget
	if old, ok := m.dom.apis[id]; ok {
		prev = &old
	}
	t, err := fn(m.dom.servers[id], prev)
	if err != nil {
		return err
	}
	t.ServerID = id
	m.dom.apis[id] = t
	return nil
}

func (m *memStore) RemoveDeviceAPITarget(_ context.Context, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.dom.apis[id]; !ok {
		return pgx.ErrNoRows
	}
	delete(m.dom.apis, id)
	return nil
}

// --- settings ---

func (m *memStore) SetSetting(_ context.Context, k, v string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.settings[k] = v
	return nil
}

func (m *memStore) SetSettings(_ context.Context, vals map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	maps.Copy(m.settings, vals)
	return nil
}

func (m *memStore) setting(k string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.settings[k]
}

// --- content ---

func (m *memStore) AddLink(_ context.Context, title, url string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := m.newID()
	m.dom.links = append(m.dom.links, store.Link{ID: id, Position: len(m.dom.links) + 1, Title: title, URL: url})
	return id, nil
}

func (m *memStore) ListLinks(context.Context) ([]store.Link, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := slices.Clone(m.dom.links)
	slices.SortStableFunc(out, func(a, b store.Link) int { return a.Position - b.Position })
	return out, nil
}

func (m *memStore) GetLink(_ context.Context, id int64) (store.Link, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, l := range m.dom.links {
		if l.ID == id {
			return l, true, nil
		}
	}
	return store.Link{}, false, nil
}

func (m *memStore) UpdateLink(_ context.Context, id int64, title, url string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, l := range m.dom.links {
		if l.ID == id {
			m.dom.links[i].Title, m.dom.links[i].URL = title, url
			return nil
		}
	}
	return pgx.ErrNoRows
}

func (m *memStore) RemoveLink(_ context.Context, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, l := range m.dom.links {
		if l.ID == id {
			m.dom.links = slices.Delete(m.dom.links, i, i+1)
			return nil
		}
	}
	return pgx.ErrNoRows
}

// order checks that ids lists every one of have exactly once.
func order(ids, have []int64) bool {
	if len(ids) != len(have) || len(ids) == 0 {
		return false
	}
	a, b := slices.Clone(ids), slices.Clone(have)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

func (m *memStore) ReorderLinks(_ context.Context, ids []int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var have []int64
	for _, l := range m.dom.links {
		have = append(have, l.ID)
	}
	if !order(ids, have) {
		return store.ErrOrderMismatch
	}
	for i := range m.dom.links {
		m.dom.links[i].Position = slices.Index(ids, m.dom.links[i].ID) + 1
	}
	return nil
}

func (m *memStore) AddText(_ context.Context, md string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := m.newID()
	m.dom.texts = append(m.dom.texts, store.Text{ID: id, Position: len(m.dom.texts) + 1, Markdown: md})
	return id, nil
}

func (m *memStore) ListTexts(context.Context) ([]store.Text, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := slices.Clone(m.dom.texts)
	slices.SortStableFunc(out, func(a, b store.Text) int { return a.Position - b.Position })
	return out, nil
}

func (m *memStore) GetText(_ context.Context, id int64) (store.Text, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.dom.texts {
		if x.ID == id {
			return x, true, nil
		}
	}
	return store.Text{}, false, nil
}

func (m *memStore) UpdateText(_ context.Context, id int64, md string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, x := range m.dom.texts {
		if x.ID == id {
			m.dom.texts[i].Markdown = md
			return nil
		}
	}
	return pgx.ErrNoRows
}

func (m *memStore) RemoveText(_ context.Context, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, x := range m.dom.texts {
		if x.ID == id {
			m.dom.texts = slices.Delete(m.dom.texts, i, i+1)
			return nil
		}
	}
	return pgx.ErrNoRows
}

func (m *memStore) ReorderTexts(_ context.Context, ids []int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var have []int64
	for _, x := range m.dom.texts {
		have = append(have, x.ID)
	}
	if !order(ids, have) {
		return store.ErrOrderMismatch
	}
	for i := range m.dom.texts {
		m.dom.texts[i].Position = slices.Index(ids, m.dom.texts[i].ID) + 1
	}
	return nil
}

// --- retention ---

func (m *memStore) RetentionSettings(context.Context) (map[store.Series]store.RetentionSetting, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return maps.Clone(m.dom.ret), nil
}

func (m *memStore) RowsOlderThan(ctx context.Context, _ store.Series, _ time.Duration) (int64, error) {
	m.mu.Lock()
	wait, n := m.dom.rowsWait, m.dom.rows
	m.mu.Unlock()
	if wait != nil {
		select {
		case <-wait:
		case <-ctx.Done():
			return 0, fmt.Errorf("store: count rows: %w", ctx.Err())
		}
	}
	return n, nil
}

func (m *memStore) SetRetention(ctx context.Context, ser store.Series, d time.Duration) error {
	if m.dom.onSetRetention != nil {
		m.dom.onSetRetention(ctx)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.dom.retentionErr != nil {
		return m.dom.retentionErr
	}
	m.dom.ret[ser] = store.RetentionSetting{Effective: d, Stored: true, Raw: d.String()}
	return nil
}

func (m *memStore) retention(ser store.Series) time.Duration {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.dom.ret[ser].Effective
}

// --- users ---

func summary(u *store.AdminUser) store.AdminUserSummary {
	return store.AdminUserSummary{ID: u.ID, Username: u.Username, MustChangePassword: u.MustChangePassword,
		Disabled: u.Disabled, Locked: u.Locked, TOTPEnabled: u.TOTPEnc != nil, CreatedNs: u.CreatedNs}
}

func (m *memStore) ListAdminUserSummaries(context.Context) ([]store.AdminUserSummary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []store.AdminUserSummary
	for _, id := range slices.Sorted(maps.Keys(m.users)) {
		out = append(out, summary(m.users[id]))
	}
	return out, nil
}

func (m *memStore) AdminUserSummaryByID(_ context.Context, id int64) (store.AdminUserSummary, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[id]
	if !ok {
		return store.AdminUserSummary{}, false, nil
	}
	return summary(u), true, nil
}

func (m *memStore) CreateAdminUser(_ context.Context, name, phc string, mustChange bool, nowNs int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, u := range m.users {
		if strings.EqualFold(u.Username, name) {
			return 0, store.ErrUserExists
		}
	}
	m.nextID++
	m.users[m.nextID] = &store.AdminUser{ID: m.nextID, Username: name, PHC: phc, MustChangePassword: mustChange, CreatedNs: nowNs}
	return m.nextID, nil
}

// lastUsable reports whether id is the only enabled and unlocked account.
func (m *memStore) lastUsable(id int64) bool {
	var usable []int64
	for _, u := range m.users {
		if !u.Disabled && !u.Locked {
			usable = append(usable, u.ID)
		}
	}
	return len(usable) == 1 && usable[0] == id
}

func (m *memStore) SetAdminUserDisabled(_ context.Context, id int64, d bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[id]
	if !ok {
		return pgx.ErrNoRows
	}
	if d && m.lastUsable(id) {
		return store.ErrLastAdmin
	}
	u.Disabled = d
	return nil
}

func (m *memStore) dropSessions(userID int64) int64 {
	var n int64
	for id, r := range m.sessions {
		if r.UserID == userID {
			delete(m.sessions, id)
			n++
		}
	}
	return n
}

func (m *memStore) DeleteAdminUser(_ context.Context, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.users[id]; !ok {
		return pgx.ErrNoRows
	}
	if m.lastUsable(id) {
		return store.ErrLastAdmin
	}
	delete(m.users, id)
	delete(m.codes, id)
	m.dropSessions(id)
	return nil
}

func (m *memStore) ResetAdminPassword(_ context.Context, id int64, phc string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	u, ok := m.users[id]
	if !ok {
		return 0, fmt.Errorf("store: reset password: %w", store.ErrUserNotFound)
	}
	u.PHC, u.MustChangePassword, u.Locked, u.FailedCount, u.NextAllowedNs = phc, true, false, 0, 0
	return m.dropSessions(id), nil
}

// --- audit ---

func (m *memStore) AuditLogPage(_ context.Context, f store.AuditFilter) ([]store.AuditEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	limit := f.Limit
	if limit == 0 {
		limit = store.DefaultAuditPage
	}
	prefix, isPrefix := strings.CutSuffix(f.Action, "*")
	out := []store.AuditEntry{}
	for i := len(m.audit) - 1; i >= 0 && len(out) < limit; i-- {
		r := m.audit[i]
		e := store.AuditEntry{ID: int64(i + 1), T: time.UnixMicro(r.TimeNs / 1000).UTC(), TNs: r.TimeNs, ActorID: r.ActorID,
			ActorName: r.ActorName, UA: r.UA, Action: r.Action, Object: r.Object, Result: r.Result, Reason: r.Reason,
			RequestID: r.RequestID}
		if r.IP.IsValid() {
			e.IP = r.IP.String()
		}
		if r.Diff != nil {
			e.Diff, _ = json.Marshal(r.Diff)
		}
		switch {
		case f.ActorName != "" && r.ActorName != f.ActorName,
			isPrefix && !strings.HasPrefix(r.Action, prefix),
			!isPrefix && f.Action != "" && r.Action != f.Action,
			f.Result != "" && r.Result != f.Result,
			f.FromNs != 0 && r.TimeNs < f.FromNs,
			f.ToNs != 0 && r.TimeNs >= f.ToNs:
			continue
		}
		if c := f.After; c != nil && !(e.TNs < c.TNs || e.TNs == c.TNs && e.ID < c.ID) {
			continue
		}
		out = append(out, e)
	}
	return out, nil
}

// --- health ---

func (m *memStore) LatestHostClock(context.Context) (hostclock.Reading, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.dom.hc == nil {
		return hostclock.Reading{}, false, nil
	}
	return *m.dom.hc, true, nil
}

func (m *memStore) LatestTimestampSources(context.Context) (string, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.dom.tx, m.dom.rx, nil
}

func (m *memStore) RecentSNMPErrors(context.Context, int64, int) ([]store.SNMPErrorEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.dom.snmpErrs), nil
}

func (m *memStore) RecentKoDEvents(context.Context, int64, int) ([]store.KoDEvent, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.Clone(m.dom.kods), nil
}

// --- graphs (the rules of store.validateGraph) ---

func (m *memStore) validGraph(in *store.GraphInput) error {
	if !slices.Contains(store.GraphTypes, in.Type) {
		return store.ErrInvalidType
	}
	if in.DefaultRange == "" {
		in.DefaultRange = store.DefaultGraphRange
	}
	if !slices.Contains(store.GraphRanges, in.DefaultRange) {
		return store.ErrInvalidRange
	}
	if len([]rune(in.Title)) > store.MaxGraphTitle {
		return store.ErrInvalidTitle
	}
	ids := slices.Compact(slices.Sorted(slices.Values(in.ServerIDs)))
	if len(ids) != len(in.ServerIDs) {
		return fmt.Errorf("%w: duplicate server id", store.ErrServerCount)
	}
	if len(ids) == 0 || len(ids) > store.MaxGraphServers {
		return fmt.Errorf("%w: want 1-%d", store.ErrServerCount, store.MaxGraphServers)
	}
	if in.Type == store.GraphStability && len(ids) != 1 {
		return fmt.Errorf("%w: stability needs exactly one", store.ErrServerCount)
	}
	nonRef, withSNMP := 0, 0
	for _, id := range ids {
		sv, ok := m.dom.servers[id]
		if !ok {
			return store.ErrUnknownServer
		}
		if !sv.IsReference {
			nonRef++
		}
		if _, ok := m.dom.targets[id]; ok {
			withSNMP++
		}
	}
	switch in.Type {
	case store.GraphComparison:
		if nonRef < 1 {
			return store.ErrNeedNonRefComp
		}
	case store.GraphReqRate, store.GraphRefclockOffset, store.GraphTemperature, store.GraphSatellites:
		if withSNMP != len(ids) {
			return store.ErrNoSNMPServer
		}
	}
	return nil
}

func (m *memStore) CreateGraph(_ context.Context, in store.GraphInput) (store.Graph, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !store.ValidSlug(in.Slug) {
		return store.Graph{}, store.ErrInvalidSlug
	}
	if err := m.validGraph(&in); err != nil {
		return store.Graph{}, err
	}
	if _, ok := m.dom.graphs[in.Slug]; ok {
		return store.Graph{}, store.ErrSlugExists
	}
	g := store.Graph{ID: m.newID(), Slug: in.Slug, Type: in.Type, ServerIDs: slices.Clone(in.ServerIDs),
		DefaultRange: in.DefaultRange, Title: in.Title, Public: in.Public, CreatedNs: 1}
	m.dom.graphs[g.Slug] = g
	return g, nil
}

func (m *memStore) GetGraph(_ context.Context, slug string) (store.Graph, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.dom.failGet != nil {
		return store.Graph{}, m.dom.failGet
	}
	g, ok := m.dom.graphs[slug]
	if !ok {
		return store.Graph{}, store.ErrGraphNotFound
	}
	return g, nil
}

func (m *memStore) ListGraphs(context.Context) ([]store.Graph, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []store.Graph{}
	for _, slug := range slices.Sorted(maps.Keys(m.dom.graphs)) {
		out = append(out, m.dom.graphs[slug])
	}
	return out, nil
}

func (m *memStore) ModifyGraph(_ context.Context, slug string, fn func(store.Graph) (store.GraphInput, error)) (store.Graph, store.Graph, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.dom.beforeModifyGraph != nil {
		m.dom.beforeModifyGraph()
	}
	if m.dom.failGet != nil {
		return store.Graph{}, store.Graph{}, m.dom.failGet
	}
	before, ok := m.dom.graphs[slug]
	if !ok {
		return store.Graph{}, store.Graph{}, store.ErrGraphNotFound
	}
	in, err := fn(before)
	if err != nil {
		return store.Graph{}, store.Graph{}, err
	}
	if err := m.validGraph(&in); err != nil {
		return store.Graph{}, store.Graph{}, err
	}
	g := before
	g.Type, g.ServerIDs, g.DefaultRange, g.Title, g.Public = in.Type, slices.Clone(in.ServerIDs), in.DefaultRange, in.Title, in.Public
	m.dom.graphs[slug] = g
	return before, g, nil
}

func (m *memStore) RenameGraphIf(_ context.Context, slug, newSlug string, check func(store.Graph) error) (store.Graph, store.Graph, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !store.ValidSlug(newSlug) {
		return store.Graph{}, store.Graph{}, store.ErrInvalidSlug
	}
	if m.dom.beforeModifyGraph != nil {
		m.dom.beforeModifyGraph()
	}
	before, ok := m.dom.graphs[slug]
	if !ok {
		return store.Graph{}, store.Graph{}, store.ErrGraphNotFound
	}
	if check != nil {
		if err := check(before); err != nil {
			return store.Graph{}, store.Graph{}, err
		}
	}
	if newSlug == slug {
		return before, before, nil
	}
	if _, taken := m.dom.graphs[newSlug]; taken {
		return store.Graph{}, store.Graph{}, store.ErrSlugExists
	}
	delete(m.dom.graphs, slug)
	g := before
	g.Slug = newSlug
	m.dom.graphs[newSlug] = g
	return before, g, nil
}

func (m *memStore) RemoveGraph(_ context.Context, slug string) (store.Graph, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.dom.beforeModifyGraph != nil {
		m.dom.beforeModifyGraph()
	}
	g, ok := m.dom.graphs[slug]
	if !ok {
		return store.Graph{}, store.ErrGraphNotFound
	}
	delete(m.dom.graphs, slug)
	return g, nil
}
