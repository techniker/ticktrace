package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/ntp"
)

func p64(v int64) *int64 { return &v }

func TestAddServerStoresLimits(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	lim := Limits{OffsetNs: p64(1000), RootDistNs: p64(2000), DelayNs: p64(3000), TempC: p64(-5)}
	id, err := s.AddServer(ctx, Server{Host: "a.example", Label: "A", Enabled: true, Limits: lim})
	require.NoError(t, err)
	got, ok, err := s.GetServer(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, lim, got.Limits)
	assert.Equal(t, uint16(123), got.Port)
	assert.Equal(t, 64, got.IntervalS)
}

func TestGetServerMissing(t *testing.T) {
	s := newTestStore(t)
	_, ok, err := s.GetServer(context.Background(), 4242)
	require.NoError(t, err)
	assert.False(t, ok)
}

func TestUpdateServer(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	sv, _, err := s.GetServer(ctx, id)
	require.NoError(t, err)

	sv.Label, sv.Description, sv.Public, sv.IntervalS = "Lab A", "rack 3", true, 256
	sv.Limits = Limits{OffsetNs: p64(5), TempC: p64(70)}
	require.NoError(t, updateServer(ctx, s, sv))
	got, _, err := s.GetServer(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, sv, got)

	// Clearing limits stores NULL.
	sv.Limits = Limits{}
	require.NoError(t, updateServer(ctx, s, sv))
	got, _, _ = s.GetServer(ctx, id)
	assert.Equal(t, Limits{}, got.Limits)

	sv.ID = 9999
	require.ErrorIs(t, updateServer(ctx, s, sv), pgx.ErrNoRows)
}

func TestUpdateServerConstraints(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	addTestServer(t, s, "ref.example", true)
	id := addTestServer(t, s, "b.example", false)
	sv, _, _ := s.GetServer(ctx, id)

	sv.IsReference = true
	require.ErrorIs(t, updateServer(ctx, s, sv), ErrReferenceExists)
	sv.IsReference = false
	sv.Host = "ref.example"
	require.ErrorIs(t, updateServer(ctx, s, sv), ErrServerExists)
}

func TestUpdateServerKoDState(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	require.NoError(t, s.UpdateKoD(ctx, id, ntp.KoDState{BackoffMult: 8, Refused: true}))

	// An edit that keeps host and port keeps the KoD state.
	sv, _, _ := s.GetServer(ctx, id)
	sv.Label = "renamed"
	require.NoError(t, updateServer(ctx, s, sv))
	got, _, _ := s.GetServer(ctx, id)
	assert.Equal(t, 8, got.BackoffMult)
	assert.Equal(t, "refused", got.State)

	// Disable then enable through updates: the refusal is cleared (the
	// admin re-enable), the RATE back-off is kept.
	sv = got
	sv.Enabled = false
	require.NoError(t, updateServer(ctx, s, sv))
	sv.Enabled = true
	require.NoError(t, updateServer(ctx, s, sv))
	got, _, _ = s.GetServer(ctx, id)
	assert.Equal(t, "active", got.State)
	assert.Equal(t, 8, got.BackoffMult)

	// A new host or port is a different server: KoD state starts afresh.
	require.NoError(t, s.UpdateKoD(ctx, id, ntp.KoDState{BackoffMult: 4, Refused: true}))
	sv, _, _ = s.GetServer(ctx, id)
	sv.Port = 1123
	require.NoError(t, updateServer(ctx, s, sv))
	got, _, _ = s.GetServer(ctx, id)
	assert.Equal(t, 1, got.BackoffMult)
	assert.Equal(t, "active", got.State)
}

func TestResetBackoff(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	require.NoError(t, s.UpdateKoD(ctx, id, ntp.KoDState{BackoffMult: 16, Refused: true}))
	old, err := s.ResetBackoff(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, 16, old)
	got, _, _ := s.GetServer(ctx, id)
	assert.Equal(t, 1, got.BackoffMult)
	assert.Equal(t, "refused", got.State, "RATE reset does not lift a DENY/RSTR refusal")
	_, err = s.ResetBackoff(ctx, 4242)
	require.ErrorIs(t, err, pgx.ErrNoRows)
}

func newContentStore(t *testing.T) *Store {
	t.Helper()
	s := newTestStore(t)
	_, err := s.pool.Exec(context.Background(), `TRUNCATE dashboard_link, dashboard_text RESTART IDENTITY`)
	require.NoError(t, err)
	return s
}

func TestUpdateAndGetLinkText(t *testing.T) {
	ctx := context.Background()
	s := newContentStore(t)
	id, err := s.AddLink(ctx, "a", "https://a.example/")
	require.NoError(t, err)
	require.NoError(t, s.UpdateLink(ctx, id, "b", "https://b.example/"))
	l, ok, err := s.GetLink(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, Link{ID: id, Position: 1, Title: "b", URL: "https://b.example/"}, l)
	require.ErrorIs(t, s.UpdateLink(ctx, 999, "x", "https://x/"), pgx.ErrNoRows)
	_, ok, err = s.GetLink(ctx, 999)
	require.NoError(t, err)
	assert.False(t, ok)

	tid, err := s.AddText(ctx, "one")
	require.NoError(t, err)
	require.NoError(t, s.UpdateText(ctx, tid, "two"))
	tx, ok, err := s.GetText(ctx, tid)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "two", tx.Markdown)
	require.ErrorIs(t, s.UpdateText(ctx, 999, "x"), pgx.ErrNoRows)
}

func TestReorderLinksAndTexts(t *testing.T) {
	ctx := context.Background()
	s := newContentStore(t)
	a, _ := s.AddLink(ctx, "a", "https://a/")
	b, _ := s.AddLink(ctx, "b", "https://b/")
	c, _ := s.AddLink(ctx, "c", "https://c/")
	require.NoError(t, s.ReorderLinks(ctx, []int64{c, a, b}))
	ls, err := s.ListLinks(ctx)
	require.NoError(t, err)
	require.Len(t, ls, 3)
	assert.Equal(t, []int64{c, a, b}, []int64{ls[0].ID, ls[1].ID, ls[2].ID})
	assert.Equal(t, []int{1, 2, 3}, []int{ls[0].Position, ls[1].Position, ls[2].Position})

	for _, bad := range [][]int64{{c, a}, {c, a, b, b}, {c, a, 999}, {}} {
		require.ErrorIs(t, s.ReorderLinks(ctx, bad), ErrOrderMismatch, "%v", bad)
	}
	ls2, _ := s.ListLinks(ctx)
	assert.Equal(t, ls, ls2, "a refused reorder changes nothing")

	x, _ := s.AddText(ctx, "x")
	y, _ := s.AddText(ctx, "y")
	require.NoError(t, s.ReorderTexts(ctx, []int64{y, x}))
	ts, _ := s.ListTexts(ctx)
	assert.Equal(t, []int64{y, x}, []int64{ts[0].ID, ts[1].ID})
	require.ErrorIs(t, s.ReorderTexts(ctx, []int64{y}), ErrOrderMismatch)
}

func TestSetSettingsAtomic(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	_, err := s.pool.Exec(ctx, `TRUNCATE setting`)
	require.NoError(t, err)
	require.NoError(t, s.SetSettings(ctx, map[string]string{"a": "1", "b": "2"}))
	v, ok, err := s.Setting(ctx, "b")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "2", v)
	require.NoError(t, s.SetSettings(ctx, map[string]string{"a": "3"}))
	v, _, _ = s.Setting(ctx, "a")
	assert.Equal(t, "3", v)
	require.NoError(t, s.SetSettings(ctx, nil))
}

func TestAdminUsers(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	a, err := s.CreateAdminUser(ctx, "alice", "phc-a", false, 100)
	require.NoError(t, err)
	b, err := s.CreateAdminUser(ctx, "bob", "phc-b", true, 200)
	require.NoError(t, err)
	_, err = s.CreateAdminUser(ctx, "ALICE", "phc", false, 1)
	require.ErrorIs(t, err, ErrUserExists, "names are case-insensitive")

	_, err = s.pool.Exec(ctx, `UPDATE admin_user SET totp_enc = '\x01'::bytea WHERE id = $1`, a)
	require.NoError(t, err)
	list, err := s.ListAdminUserSummaries(ctx)
	require.NoError(t, err)
	require.Len(t, list, 2)
	assert.Equal(t, AdminUserSummary{ID: a, Username: "alice", TOTPEnabled: true, CreatedNs: 100}, list[0])
	assert.Equal(t, AdminUserSummary{ID: b, Username: "bob", MustChangePassword: true, CreatedNs: 200}, list[1])
	one, ok, err := s.AdminUserSummaryByID(ctx, b)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, list[1], one)
	_, ok, err = s.AdminUserSummaryByID(ctx, 999)
	require.NoError(t, err)
	assert.False(t, ok)

	require.NoError(t, s.SetAdminUserDisabled(ctx, b, true))
	require.ErrorIs(t, s.SetAdminUserDisabled(ctx, a, true), ErrLastAdmin, "alice is the last enabled admin")
	require.ErrorIs(t, s.DeleteAdminUser(ctx, a), ErrLastAdmin)
	require.NoError(t, s.DeleteAdminUser(ctx, b), "a disabled admin can always be deleted")
	require.ErrorIs(t, s.DeleteAdminUser(ctx, b), pgx.ErrNoRows)
	require.ErrorIs(t, s.SetAdminUserDisabled(ctx, 999, true), pgx.ErrNoRows)
	require.NoError(t, s.SetAdminUserDisabled(ctx, a, false), "enabling is always allowed")
}

// Two admins disabling each other at the same time must not leave the
// system without an enabled admin.
func TestAdminUsersLastAdminRace(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	for range 20 {
		_, err := s.pool.Exec(ctx, `DELETE FROM admin_user`)
		require.NoError(t, err)
		a, _ := s.CreateAdminUser(ctx, "a", "x", false, 1)
		b, _ := s.CreateAdminUser(ctx, "b", "x", false, 1)
		var wg sync.WaitGroup
		for _, id := range []int64{a, b} {
			wg.Add(1)
			go func() { defer wg.Done(); _ = s.SetAdminUserDisabled(ctx, id, true) }()
		}
		wg.Wait()
		require.Equal(t, 1, count(t, s, `SELECT count(*) FROM admin_user WHERE NOT disabled`))
	}
}

func insertAudit(t *testing.T, s *Store, tNs int64, actor, action, result string, diff any) {
	t.Helper()
	var d any
	if diff != nil {
		b, err := json.Marshal(diff)
		require.NoError(t, err)
		d = b
	}
	_, err := s.pool.Exec(context.Background(), `INSERT INTO audit_log (t, t_ns, actor_id, actor_name, ip, ua, action, object, result, reason, diff)
VALUES ($1, $2, 7, $3, '192.0.2.9', 'ua', $4, 'obj', $5, '', $6::jsonb)`, tsz(tNs), tNs, actor, action, result, d)
	require.NoError(t, err)
}

func TestAuditLogHasIncreasingID(t *testing.T) {
	s := newAuthStore(t)
	base := time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC).UnixNano()
	insertAudit(t, s, base, "a", "x", "success", nil)
	insertAudit(t, s, base, "a", "x", "success", nil)
	var lo, hi int64
	require.NoError(t, s.pool.QueryRow(context.Background(), `SELECT min(id), max(id) FROM audit_log`).Scan(&lo, &hi))
	assert.Greater(t, hi, lo)
}

func TestAuditLogPage(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	base := time.Date(2026, 11, 24, 10, 0, 0, 0, time.UTC).UnixNano()
	// Three rows share one timestamp: the id breaks the tie.
	for i := range 7 {
		ts := base + int64(i)*int64(time.Second)
		if i >= 4 {
			ts = base + 4*int64(time.Second)
		}
		actor, result := "alice", "success"
		if i%2 == 1 {
			actor, result = "bob", "failure"
		}
		insertAudit(t, s, ts, actor, "server.update", result, map[string]any{"label": map[string]any{"from": "a", "to": "b"}, "i": i})
	}
	insertAudit(t, s, base-int64(time.Hour), "carol", "login", "success", nil)

	// Page through everything, 3 at a time, newest first.
	var all []AuditEntry
	var after *AuditCursor
	for {
		page, err := s.AuditLogPage(ctx, AuditFilter{Limit: 3, After: after})
		require.NoError(t, err)
		all = append(all, page...)
		if len(page) < 3 {
			break
		}
		c := page[len(page)-1].Cursor()
		after = &c
	}
	require.Len(t, all, 8)
	seen := map[int64]bool{}
	for i, e := range all {
		require.False(t, seen[e.ID], "no duplicates across pages")
		seen[e.ID] = true
		if i > 0 {
			prev := all[i-1]
			require.True(t, prev.TNs > e.TNs || prev.TNs == e.TNs && prev.ID > e.ID, "strictly descending")
		}
	}
	assert.Equal(t, "carol", all[7].ActorName)
	assert.Equal(t, "192.0.2.9", all[0].IP)
	assert.Equal(t, int64(7), all[0].ActorID)
	assert.JSONEq(t, `{"label":{"from":"a","to":"b"},"i":6}`, string(all[0].Diff))
	assert.Nil(t, all[7].Diff)

	// Filters.
	page, err := s.AuditLogPage(ctx, AuditFilter{ActorName: "bob"})
	require.NoError(t, err)
	assert.Len(t, page, 3)
	page, err = s.AuditLogPage(ctx, AuditFilter{Result: "failure", Action: "server.update"})
	require.NoError(t, err)
	assert.Len(t, page, 3)
	page, err = s.AuditLogPage(ctx, AuditFilter{Action: "login"})
	require.NoError(t, err)
	assert.Len(t, page, 1)
	page, err = s.AuditLogPage(ctx, AuditFilter{FromNs: base + int64(time.Second), ToNs: base + 3*int64(time.Second)})
	require.NoError(t, err)
	assert.Len(t, page, 2, "from inclusive, to exclusive")
	page, err = s.AuditLogPage(ctx, AuditFilter{ActorName: "nobody"})
	require.NoError(t, err)
	assert.Empty(t, page)

	_, err = s.AuditLogPage(ctx, AuditFilter{Limit: MaxAuditPage + 1})
	require.Error(t, err)
	_, err = s.AuditLogPage(ctx, AuditFilter{Result: "maybe"})
	require.Error(t, err)
}

func TestRecentSNMPErrorsAndKoD(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	now := time.Now().UnixNano()
	for i, ok := range []bool{false, true, false} {
		at := now - int64(3-i)*int64(time.Minute)
		require.NoError(t, s.InsertSNMPPoll(ctx, SNMPPollRecord{ServerID: id, AtNs: at, OK: ok, Err: map[bool]string{false: "timeout"}[ok]}))
	}
	// One far in the past, outside the window.
	require.NoError(t, s.InsertSNMPPoll(ctx, SNMPPollRecord{ServerID: id, AtNs: now - 48*int64(time.Hour), Err: "old"}))
	errs, err := s.RecentSNMPErrors(ctx, now-int64(time.Hour), 10)
	require.NoError(t, err)
	require.Len(t, errs, 2)
	assert.Equal(t, "a.example", errs[0].Label)
	assert.Equal(t, "timeout", errs[0].Error)
	assert.Greater(t, errs[0].TNs, errs[1].TNs, "newest first")
	errs, err = s.RecentSNMPErrors(ctx, now-int64(time.Hour), 1)
	require.NoError(t, err)
	assert.Len(t, errs, 1)

	_, err = s.pool.Exec(ctx, `INSERT INTO ntp_cycle (t, server_id, epoch, reason, kiss, has_sample) VALUES
 ($1, $2, 10, '', 'RATE', false), ($3, $2, 11, '', '', true), ($4, $2, 12, '', 'DENY', false)`,
		tsz(now-2*int64(time.Minute)), id, tsz(now-int64(time.Minute)), tsz(now))
	require.NoError(t, err)
	kods, err := s.RecentKoDEvents(ctx, now-int64(time.Hour), 10)
	require.NoError(t, err)
	require.Len(t, kods, 2)
	assert.Equal(t, "DENY", kods[0].Kiss)
	assert.Equal(t, int64(12), kods[0].Epoch)
	assert.Equal(t, "RATE", kods[1].Kiss)
	assert.Equal(t, id, kods[1].ServerID)
	assert.Equal(t, "a.example", kods[1].Label)
}

func TestRetentionChange(t *testing.T) {
	cur := map[Series]RetentionSetting{}
	for k, v := range DefaultRetention {
		cur[k] = RetentionSetting{Effective: v}
	}
	old, shortening, err := RetentionChange(cur, SeriesNTPRequest, 3*retentionDay)
	require.NoError(t, err)
	assert.Equal(t, 7*retentionDay, old)
	assert.True(t, shortening)

	_, shortening, err = RetentionChange(cur, SeriesNTPRequest, 30*retentionDay)
	require.NoError(t, err)
	assert.False(t, shortening)

	// Forever to finite is shortening.
	_, shortening, err = RetentionChange(cur, SeriesAgg1h, 400*retentionDay)
	require.NoError(t, err)
	assert.True(t, shortening)
	// Finite to forever is not.
	_, shortening, err = RetentionChange(cur, SeriesAgg1m, 0)
	require.Error(t, err, "forever only for agg_1h")
	assert.False(t, shortening)

	_, _, err = RetentionChange(cur, SeriesAuditLog, 30*retentionDay)
	require.Error(t, err, "the audit floor")
	_, _, err = RetentionChange(cur, Series("nope"), retentionDay)
	require.Error(t, err)
	// Invalid stored values are replaced by their effective value.
	cur[SeriesNTPSample] = RetentionSetting{Effective: 90 * retentionDay, Stored: true, Raw: "x", Invalid: "not a duration"}
	_, _, err = RetentionChange(cur, SeriesNTPSample, 60*retentionDay)
	require.NoError(t, err)
}

func updateServer(ctx context.Context, s *Store, sv Server) error {
	_, err := s.UpdateServer(ctx, sv, nil)
	return err
}

// A new host or port clears the stored SNMP credentials and
// disables the block, atomically with the update; any other edit keeps them.
func TestUpdateServerClearsSNMPCredentialsOnMove(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	tg := testTarget(id)
	tg.Enabled = true
	tg.CommunityEnc, tg.V3AuthPassEnc, tg.V3PrivPassEnc = []byte("c"), []byte("a"), []byte("p")
	require.NoError(t, s.UpsertSNMPTarget(ctx, tg))

	sv, _, _ := s.GetServer(ctx, id)
	sv.Label = "renamed"
	cleared, err := s.UpdateServer(ctx, sv, nil)
	require.NoError(t, err)
	assert.False(t, cleared)
	sv.Host = "A.Example" // the same name: host names ignore case
	cleared, err = s.UpdateServer(ctx, sv, nil)
	require.NoError(t, err)
	assert.False(t, cleared)
	got, ok, err := s.GetSNMPTarget(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)
	assert.True(t, got.Enabled)
	assert.NotEmpty(t, got.CommunityEnc)

	for i, move := range []func(*Server){func(v *Server) { v.Host = "b.example" }, func(v *Server) { v.Port = 1123 }} {
		tg.Enabled = true
		require.NoError(t, s.UpsertSNMPTarget(ctx, tg))
		sv, _, _ = s.GetServer(ctx, id)
		move(&sv)
		cleared, err = s.UpdateServer(ctx, sv, nil)
		require.NoError(t, err)
		assert.True(t, cleared, "move %d", i)
		got, ok, err = s.GetSNMPTarget(ctx, id)
		require.NoError(t, err)
		require.True(t, ok, "the block itself stays")
		assert.False(t, got.Enabled)
		assert.Empty(t, got.CommunityEnc)
		assert.Empty(t, got.V3AuthPassEnc)
		assert.Empty(t, got.V3PrivPassEnc)
		assert.Equal(t, tg.PollIntervalS, got.PollIntervalS)
	}

	// Nothing stored, nothing cleared.
	sv, _, _ = s.GetServer(ctx, id)
	sv.Host = "c.example"
	cleared, err = s.UpdateServer(ctx, sv, nil)
	require.NoError(t, err)
	assert.False(t, cleared)

	// A refused update (conflict) clears nothing.
	taken, _, _ := s.GetServer(ctx, addTestServer(t, s, "taken.example", false))
	tg.Enabled = true
	require.NoError(t, s.UpsertSNMPTarget(ctx, tg))
	sv, _, _ = s.GetServer(ctx, id)
	sv.Host, sv.Port = taken.Host, taken.Port
	_, err = s.UpdateServer(ctx, sv, nil)
	require.ErrorIs(t, err, ErrServerExists)
	got, _, _ = s.GetSNMPTarget(ctx, id)
	assert.NotEmpty(t, got.CommunityEnc)
}

func TestModifySNMPTarget(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)

	require.NoError(t, s.ModifySNMPTarget(ctx, id, func(_ Server, prev *SNMPTarget) (SNMPTarget, error) {
		assert.Nil(t, prev)
		tg := testTarget(id)
		tg.CommunityEnc = []byte("one")
		return tg, nil
	}))
	require.NoError(t, s.ModifySNMPTarget(ctx, id, func(_ Server, prev *SNMPTarget) (SNMPTarget, error) {
		require.NotNil(t, prev)
		assert.Equal(t, []byte("one"), prev.CommunityEnc)
		tg := *prev
		tg.CommunityEnc = []byte("two")
		return tg, nil
	}))
	boom := errors.New("refused")
	require.ErrorIs(t, s.ModifySNMPTarget(ctx, id, func(Server, *SNMPTarget) (SNMPTarget, error) { return SNMPTarget{}, boom }), boom)
	got, _, _ := s.GetSNMPTarget(ctx, id)
	assert.Equal(t, []byte("two"), got.CommunityEnc)
	require.ErrorIs(t, s.ModifySNMPTarget(ctx, id+99, func(Server, *SNMPTarget) (SNMPTarget, error) { return testTarget(id + 99), nil }), pgx.ErrNoRows)

	// Read-modify-write is serialized: n concurrent appends all land.
	const n = 8
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			assert.NoError(t, s.ModifySNMPTarget(ctx, id, func(_ Server, prev *SNMPTarget) (SNMPTarget, error) {
				tg := *prev
				tg.CommunityEnc = append(append([]byte(nil), prev.CommunityEnc...), 'x')
				return tg, nil
			}))
		}()
	}
	wg.Wait()
	got, _, _ = s.GetSNMPTarget(ctx, id)
	assert.Equal(t, "two"+strings.Repeat("x", n), string(got.CommunityEnc))
}

// Concurrent adds never share a position.
func TestAddLinkTextConcurrentPositions(t *testing.T) {
	ctx := context.Background()
	s := newContentStore(t)
	const n = 12
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.AddLink(ctx, fmt.Sprintf("l%d", i), "https://example.org/")
			assert.NoError(t, err)
			_, err = s.AddText(ctx, fmt.Sprintf("t%d", i))
			assert.NoError(t, err)
		}()
	}
	wg.Wait()
	links, err := s.ListLinks(ctx)
	require.NoError(t, err)
	seen := map[int]bool{}
	for _, l := range links {
		assert.False(t, seen[l.Position], "position %d twice", l.Position)
		seen[l.Position] = true
	}
	assert.Len(t, seen, n)
	texts, err := s.ListTexts(ctx)
	require.NoError(t, err)
	seen = map[int]bool{}
	for _, x := range texts {
		assert.False(t, seen[x.Position], "position %d twice", x.Position)
		seen[x.Position] = true
	}
	assert.Len(t, seen, n)
}

// A locked account cannot log in, so it does not count as a remaining
// admin: the last enabled and unlocked one cannot be disabled or deleted.
func TestLastAdminIgnoresLocked(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	a := addTestAdmin(t, s, "anna")
	b := addTestAdmin(t, s, "bert")
	_, err := s.pool.Exec(ctx, `UPDATE admin_user SET locked = true WHERE id = $1`, b)
	require.NoError(t, err)
	require.ErrorIs(t, s.SetAdminUserDisabled(ctx, a, true), ErrLastAdmin)
	require.ErrorIs(t, s.DeleteAdminUser(ctx, a), ErrLastAdmin)
	// The locked one may go; unlocking it makes anna dispensable.
	require.NoError(t, s.UnlockAdminUser(ctx, b))
	require.NoError(t, s.SetAdminUserDisabled(ctx, a, true))
	require.ErrorIs(t, s.DeleteAdminUser(ctx, b), ErrLastAdmin)
}

func TestResetAdminPasswordUnknownUser(t *testing.T) {
	s := newAuthStore(t)
	_, err := s.ResetAdminPassword(context.Background(), 987654, "phc")
	require.ErrorIs(t, err, ErrUserNotFound)
}

// The update's check sees the stored row under its lock and can refuse;
// host names differing only in case are the same host for the KoD reset
// too.
func TestUpdateServerCheckAndHostCase(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	require.NoError(t, s.UpdateKoD(ctx, id, ntp.KoDState{BackoffMult: 8}))
	sv, _, _ := s.GetServer(ctx, id)

	stale := errors.New("stale")
	sv.Label = "refused"
	_, err := s.UpdateServer(ctx, sv, func(cur Server) error {
		assert.Equal(t, "a.example", cur.Host)
		assert.Equal(t, 8, cur.BackoffMult)
		return stale
	})
	require.ErrorIs(t, err, stale)
	got, _, _ := s.GetServer(ctx, id)
	assert.Equal(t, "a.example", got.Label, "a refused update changes nothing")

	sv.Label, sv.Host = "ok", "A.Example"
	_, err = s.UpdateServer(ctx, sv, func(Server) error { return nil })
	require.NoError(t, err)
	got, _, _ = s.GetServer(ctx, id)
	assert.Equal(t, "ok", got.Label)
	assert.Equal(t, "A.Example", got.Host)
	assert.Equal(t, 8, got.BackoffMult, "the same host in another case keeps its KoD state")

	sv.Host = "b.example"
	_, err = s.UpdateServer(ctx, sv, nil)
	require.NoError(t, err)
	got, _, _ = s.GetServer(ctx, id)
	assert.Equal(t, 1, got.BackoffMult)

	sv.ID = 9999
	called := false
	_, err = s.UpdateServer(ctx, sv, func(Server) error { called = true; return nil })
	require.ErrorIs(t, err, pgx.ErrNoRows)
	assert.False(t, called)
}

func TestGetServerWithSNMP(t *testing.T) {
	ctx := context.Background()
	s := newTestStore(t)
	id := addTestServer(t, s, "a.example", false)
	sv, tg, ok, err := s.GetServerWithSNMP(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "a.example", sv.Host)
	assert.Nil(t, tg)
	require.NoError(t, s.UpsertSNMPTarget(ctx, testTarget(id)))
	_, tg, ok, err = s.GetServerWithSNMP(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)
	require.NotNil(t, tg)
	assert.Equal(t, testTarget(id).V3AuthPassEnc, tg.V3AuthPassEnc)
	_, tg, ok, err = s.GetServerWithSNMP(ctx, id+99)
	require.NoError(t, err)
	assert.False(t, ok)
	assert.Nil(t, tg)
}

func TestAdminUserLockedAndUnlock(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	id := addTestAdmin(t, s, "hank")
	_, err := s.pool.Exec(ctx, `UPDATE admin_user SET locked = true, failed_count = 50, next_allowed_ns = 99 WHERE id = $1`, id)
	require.NoError(t, err)
	u, ok, err := s.AdminUserSummaryByID(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)
	assert.True(t, u.Locked)
	list, err := s.ListAdminUserSummaries(ctx)
	require.NoError(t, err)
	require.Len(t, list, 1)
	assert.True(t, list[0].Locked)
	require.NoError(t, s.UnlockAdminUser(ctx, id))
	u, _, _ = s.AdminUserSummaryByID(ctx, id)
	assert.False(t, u.Locked)
	require.ErrorIs(t, s.UnlockAdminUser(ctx, id+99), ErrUserNotFound)
}

// The two entries of a mutation share a request id; the first has the
// result "requested".
func TestAuditRequestIDAndRequested(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	base := time.Now().UnixNano()
	require.NoError(t, s.InsertAudit(ctx, AuditRow{TimeNs: base, ActorName: "ida", Action: "server.update", Object: "PATCH /x", Result: "requested", RequestID: "abc123"}))
	require.NoError(t, s.InsertAudit(ctx, AuditRow{TimeNs: base + 1, ActorName: "ida", Action: "server.update", Object: "server:1", Result: "success", RequestID: "abc123"}))
	require.NoError(t, s.InsertAudit(ctx, AuditRow{TimeNs: base + 2, ActorName: "ida", Action: "login", Result: "success"}))
	require.Error(t, s.InsertAudit(ctx, AuditRow{TimeNs: base + 3, Action: "x", Result: "maybe"}), "the result is constrained")

	all, err := s.AuditLogPage(ctx, AuditFilter{ActorName: "ida"})
	require.NoError(t, err)
	require.Len(t, all, 3)
	assert.Equal(t, "", all[0].RequestID)
	assert.Equal(t, "abc123", all[1].RequestID)
	assert.Equal(t, "abc123", all[2].RequestID)
	req, err := s.AuditLogPage(ctx, AuditFilter{ActorName: "ida", Result: "requested"})
	require.NoError(t, err)
	require.Len(t, req, 1)
	assert.Equal(t, "PATCH /x", req[0].Object)
	_, err = s.AuditLogPage(ctx, AuditFilter{Result: "maybe"})
	require.Error(t, err)
}
