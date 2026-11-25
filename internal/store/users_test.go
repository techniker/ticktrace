package store

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

var testPolicy = FailurePolicy{BaseDelay: time.Second, MaxDelay: 15 * time.Minute, LockAfter: 50}

func TestAdminUserLookup(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	id, created, err := s.BootstrapAdminUser(ctx, "Alice", "phc-a", 42)
	require.NoError(t, err)
	require.True(t, created)

	u, ok, err := s.AdminUserByName(ctx, "alice") // case-insensitive
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, id, u.ID)
	require.Equal(t, "Alice", u.Username)
	require.Equal(t, "phc-a", u.PHC)
	require.True(t, u.MustChangePassword, "a bootstrapped admin must change the password")
	require.False(t, u.Disabled)
	require.False(t, u.Locked)
	require.Nil(t, u.TOTPEnc)
	require.EqualValues(t, 42, u.CreatedNs)

	u2, ok, err := s.AdminUserByID(ctx, id)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, u, u2)

	_, ok, err = s.AdminUserByName(ctx, "nobody")
	require.NoError(t, err)
	require.False(t, ok)
	_, ok, err = s.AdminUserByID(ctx, id+100)
	require.NoError(t, err)
	require.False(t, ok)

	n, err := s.CountAdminUsers(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
}

func TestBootstrapOnlyIntoEmptyTable(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	_, created, err := s.BootstrapAdminUser(ctx, "first", "p", 1)
	require.NoError(t, err)
	require.True(t, created)
	_, created, err = s.BootstrapAdminUser(ctx, "second", "p", 2)
	require.NoError(t, err)
	require.False(t, created, "bootstrap must not add a user to a non-empty table")
	n, err := s.CountAdminUsers(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, n)
}

// Two instances starting at once must not create two admins, even with
// different usernames (so the unique constraint alone cannot help).
func TestBootstrapConcurrent(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	const n = 8
	var wg sync.WaitGroup
	results := make(chan bool, n)
	errs := make(chan error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, created, err := s.BootstrapAdminUser(ctx, fmt.Sprintf("admin%d", i), "p", int64(i))
			errs <- err
			results <- created
		}()
	}
	wg.Wait()
	close(results)
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	createdCount := 0
	for c := range results {
		if c {
			createdCount++
		}
	}
	require.Equal(t, 1, createdCount)
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM admin_user`))
}

func TestClaimAuthAttemptScheduleAndLock(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	id := addTestAdmin(t, s, "bob")
	now := int64(1_000_000_000_000)
	for i := 1; i <= 50; i++ {
		f, ok, err := s.ClaimAuthAttempt(ctx, id, now, testPolicy)
		require.NoError(t, err)
		require.True(t, ok, "attempt %d", i)
		require.Equal(t, i, f.Count)
		want := time.Second << (i - 1)
		if i > 20 || want > 15*time.Minute {
			want = 15 * time.Minute
		}
		require.Equal(t, now+int64(want), f.NextAllowedNs, "attempt %d", i)
		require.Equal(t, i >= 50, f.Locked, "attempt %d", i)
		require.Equal(t, i == 50, f.LockedNow, "attempt %d", i)
		// Inside the delay no attempt can be claimed.
		_, ok, err = s.ClaimAuthAttempt(ctx, id, f.NextAllowedNs-1, testPolicy)
		require.NoError(t, err)
		require.False(t, ok, "claimed inside the delay after attempt %d", i)
		now = f.NextAllowedNs
	}
	// Locked: nothing can be claimed, however late.
	_, ok, err := s.ClaimAuthAttempt(ctx, id, now+int64(time.Hour*1000), testPolicy)
	require.NoError(t, err)
	require.False(t, ok)
	u, _, err := s.AdminUserByID(ctx, id)
	require.NoError(t, err)
	require.True(t, u.Locked)
	require.Equal(t, 50, u.FailedCount)
	require.False(t, u.Disabled, "a lockout is not an administrator's disable")

	// A success does not clear a lockout; unlock does.
	require.NoError(t, s.ResetAuthFailures(ctx, id))
	u, _, _ = s.AdminUserByID(ctx, id)
	require.True(t, u.Locked)
	require.Zero(t, u.FailedCount)
	require.NoError(t, s.UnlockAdminUser(ctx, id))
	u, _, _ = s.AdminUserByID(ctx, id)
	require.False(t, u.Locked)
	require.Zero(t, u.FailedCount)
	require.Zero(t, u.NextAllowedNs)

	// A disabled account and an unknown id claim nothing.
	_, err = s.pool.Exec(ctx, `UPDATE admin_user SET disabled = true WHERE id = $1`, id)
	require.NoError(t, err)
	_, ok, err = s.ClaimAuthAttempt(ctx, id, now, testPolicy)
	require.NoError(t, err)
	require.False(t, ok)
	_, ok, err = s.ClaimAuthAttempt(ctx, 0, now, testPolicy)
	require.NoError(t, err)
	require.False(t, ok)
}

// Parallel attempts on one account: exactly one is claimed (and may be
// verified); the others are refused without counting.
func TestClaimAuthAttemptConcurrent(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	id := addTestAdmin(t, s, "carol")
	var wg sync.WaitGroup
	claims := make(chan bool, 60)
	for range 60 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, ok, err := s.ClaimAuthAttempt(ctx, id, 1, testPolicy)
			if err == nil {
				claims <- ok
			}
		}()
	}
	wg.Wait()
	close(claims)
	n, total := 0, 0
	for c := range claims {
		total++
		if c {
			n++
		}
	}
	require.Equal(t, 60, total)
	require.Equal(t, 1, n)
	u, _, _ := s.AdminUserByID(ctx, id)
	require.Equal(t, 1, u.FailedCount)
}

// A refund takes back the pre-charged attempt of a correct password whose
// login continues (second factor), including a lock it set, but only if no
// other attempt was claimed since.
func TestRefundAuthAttempt(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	id := addTestAdmin(t, s, "dora")
	p := FailurePolicy{BaseDelay: time.Second, MaxDelay: time.Minute, LockAfter: 2}
	f1, ok, err := s.ClaimAuthAttempt(ctx, id, 10, p)
	require.NoError(t, err)
	require.True(t, ok)
	f2, ok, err := s.ClaimAuthAttempt(ctx, id, f1.NextAllowedNs, p)
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, f2.LockedNow)
	require.NoError(t, s.RefundAuthAttempt(ctx, id, f2.Count, f2.NextAllowedNs))
	u, _, _ := s.AdminUserByID(ctx, id)
	require.False(t, u.Locked)
	require.Equal(t, 1, u.FailedCount)
	require.Zero(t, u.NextAllowedNs)
	// A stale refund (another attempt claimed meanwhile) changes nothing.
	f3, ok, err := s.ClaimAuthAttempt(ctx, id, 20, p)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.RefundAuthAttempt(ctx, id, f3.Count-1, f3.NextAllowedNs))
	u, _, _ = s.AdminUserByID(ctx, id)
	require.Equal(t, 2, u.FailedCount)
	require.True(t, u.Locked)
}

// Of two sessions submitting the same TOTP step at once, exactly one wins.
func TestAdvanceTOTPStepAtomic(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	id := addTestAdmin(t, s, "dave")
	ok, err := s.AdvanceTOTPStep(ctx, id, 100)
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = s.AdvanceTOTPStep(ctx, id, 100)
	require.NoError(t, err)
	require.False(t, ok, "same step again")
	ok, err = s.AdvanceTOTPStep(ctx, id, 99)
	require.NoError(t, err)
	require.False(t, ok, "an earlier step")

	var wg sync.WaitGroup
	wins := make(chan bool, 10)
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := s.AdvanceTOTPStep(ctx, id, 101)
			if err == nil {
				wins <- ok
			}
		}()
	}
	wg.Wait()
	close(wins)
	n := 0
	for w := range wins {
		if w {
			n++
		}
	}
	require.Equal(t, 1, n)
}

func TestAdminPasswordAndTOTPLifecycle(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	id, _, err := s.BootstrapAdminUser(ctx, "erin", "old", 1)
	require.NoError(t, err)

	require.NoError(t, s.UpdateAdminPHC(ctx, id, "rehashed"))
	u, _, _ := s.AdminUserByID(ctx, id)
	require.Equal(t, "rehashed", u.PHC)
	require.True(t, u.MustChangePassword, "a re-hash keeps the must-change flag")

	require.NoError(t, s.SetAdminPassword(ctx, id, "new", false))
	u, _, _ = s.AdminUserByID(ctx, id)
	require.Equal(t, "new", u.PHC)
	require.False(t, u.MustChangePassword)

	_, _, err = s.ClaimAuthAttempt(ctx, id, 5, FailurePolicy{BaseDelay: time.Second, MaxDelay: time.Minute, LockAfter: 1})
	require.NoError(t, err)
	_, err = s.pool.Exec(ctx, `INSERT INTO admin_session (id, user_id, verifier_sha256, created_ns, last_seen_ns, csrf)
VALUES ('e1', $1, $2, 1, 1, 'c'), ('e2', $1, $2, 1, 1, 'c')`, id, codeHash("v"))
	require.NoError(t, err)
	ended, err := s.ResetAdminPassword(ctx, id, "reset")
	require.NoError(t, err)
	require.EqualValues(t, 2, ended, "the reset ends the user's sessions in the same transaction")
	require.Equal(t, 0, count(t, s, `SELECT count(*) FROM admin_session WHERE user_id = $1`, id))
	u, _, _ = s.AdminUserByID(ctx, id)
	require.Equal(t, "reset", u.PHC)
	require.True(t, u.MustChangePassword)
	require.False(t, u.Locked)
	require.Zero(t, u.FailedCount)
	require.Zero(t, u.NextAllowedNs)

	// TOTP: pending, then enabled with recovery codes, compare-and-swap on
	// the pending blob.
	require.NoError(t, s.SetTOTPPending(ctx, id, []byte("pending-1"), 77))
	u, _, _ = s.AdminUserByID(ctx, id)
	require.Equal(t, []byte("pending-1"), u.TOTPPendingEnc)
	require.EqualValues(t, 77, u.TOTPPendingNs)
	ok, err := s.EnableTOTP(ctx, id, []byte("pending-other"), []byte("enc"), 500, [][]byte{codeHash("r1")})
	require.NoError(t, err)
	require.False(t, ok, "a stale pending blob must not enable TOTP")
	ok, err = s.EnableTOTP(ctx, id, []byte("pending-1"), []byte("enc"), 500, [][]byte{codeHash("r1"), codeHash("r2")})
	require.NoError(t, err)
	require.True(t, ok)
	u, _, _ = s.AdminUserByID(ctx, id)
	require.Equal(t, []byte("enc"), u.TOTPEnc)
	require.Nil(t, u.TOTPPendingEnc)
	require.EqualValues(t, 500, u.TOTPLastStep)
	left, err := s.UnusedRecoveryCodes(ctx, id)
	require.NoError(t, err)
	require.Equal(t, 2, left)

	require.NoError(t, s.DisableTOTP(ctx, id))
	u, _, _ = s.AdminUserByID(ctx, id)
	require.Nil(t, u.TOTPEnc)
	require.Nil(t, u.TOTPPendingEnc)
	left, _ = s.UnusedRecoveryCodes(ctx, id)
	require.Zero(t, left)
}

func TestInsertAudit(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	ts := time.Date(2026, 11, 24, 12, 0, 0, 0, time.UTC)
	require.NoError(t, s.InsertAudit(ctx, AuditRow{
		TimeNs: ts.UnixNano(), ActorID: 7, ActorName: "alice", IP: netip.MustParseAddr("192.0.2.1"),
		UA: "ua", Action: "login", Object: "user:alice", Result: "failure", Reason: "bad password",
		Diff: map[string]any{"phc": "<changed>"},
	}))
	require.NoError(t, s.InsertAudit(ctx, AuditRow{TimeNs: ts.UnixNano() + 1, Action: "csrf_reject", Result: "failure"}))
	rows, err := s.pool.Query(ctx, `SELECT t, t_ns, actor_id, actor_name, host(ip), ua, action, object, result, reason, diff
FROM audit_log ORDER BY t_ns`)
	require.NoError(t, err)
	defer rows.Close()
	var got []string
	for rows.Next() {
		var tt time.Time
		var tns int64
		var actor *int64
		var name, ua, action, object, result, reason string
		var ip *string
		var diff []byte
		require.NoError(t, rows.Scan(&tt, &tns, &actor, &name, &ip, &ua, &action, &object, &result, &reason, &diff))
		require.Equal(t, time.Unix(0, tns).Truncate(time.Microsecond).UnixNano(), tt.UnixNano())
		a, i := "nil", "nil"
		if actor != nil {
			a = fmt.Sprint(*actor)
		}
		if ip != nil {
			i = *ip
		}
		var d any
		if diff != nil {
			require.NoError(t, json.Unmarshal(diff, &d))
		}
		got = append(got, fmt.Sprintf("%s|%s|%s|%s|%s|%s|%s|%s|%v", a, name, i, ua, action, object, result, reason, d))
	}
	require.Equal(t, []string{
		"7|alice|192.0.2.1|ua|login|user:alice|failure|bad password|map[phc:<changed>]",
		"nil||nil||csrf_reject||failure||<nil>",
	}, got)
	require.Error(t, s.InsertAudit(ctx, AuditRow{TimeNs: 1, Action: "x", Result: "maybe"}))
}

// Deterministic form of the race: while another transaction holds the
// bootstrap lock and has inserted (but not committed) an admin, a bootstrap
// must wait for it and then see the table non-empty. Without the lock it
// would see an empty table and insert a second admin.
func TestBootstrapWaitsForLock(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	tx, err := s.pool.Begin(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback(ctx) }()
	_, err = tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext($1))`, bootstrapLockKey)
	require.NoError(t, err)
	_, err = tx.Exec(ctx, `INSERT INTO admin_user (username, phc, must_change_password, created_ns) VALUES ('first', 'p', true, 1)`)
	require.NoError(t, err)

	type res struct {
		created bool
		err     error
	}
	done := make(chan res, 1)
	go func() {
		_, created, err := s.BootstrapAdminUser(ctx, "second", "p", 2)
		done <- res{created, err}
	}()
	select {
	case r := <-done:
		t.Fatalf("bootstrap did not wait for the lock: %+v", r)
	case <-time.After(300 * time.Millisecond):
	}
	require.NoError(t, tx.Commit(ctx))
	r := <-done
	require.NoError(t, r.err)
	require.False(t, r.created)
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM admin_user`))
}

// A refund only acts on the row exactly as its own claim left it: after an
// operator reset and a new claim that happens to carry the same count, the
// stale refund (with the old delay) changes nothing.
func TestRefundAuthAttemptMatchesItsOwnDelay(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	id := addTestAdmin(t, s, "erin")
	p := FailurePolicy{BaseDelay: time.Second, MaxDelay: time.Minute, LockAfter: 5}
	old, ok, err := s.ClaimAuthAttempt(ctx, id, 10, p)
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.UnlockAdminUser(ctx, id)) // an operator clears the account
	cur, ok, err := s.ClaimAuthAttempt(ctx, id, 5_000_000_000, p)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, old.Count, cur.Count)
	require.NotEqual(t, old.NextAllowedNs, cur.NextAllowedNs)

	require.NoError(t, s.RefundAuthAttempt(ctx, id, old.Count, old.NextAllowedNs))
	u, _, _ := s.AdminUserByID(ctx, id)
	require.Equal(t, 1, u.FailedCount, "the newer claim's charge stays")
	require.Equal(t, cur.NextAllowedNs, u.NextAllowedNs)

	require.NoError(t, s.RefundAuthAttempt(ctx, id, cur.Count, cur.NextAllowedNs))
	u, _, _ = s.AdminUserByID(ctx, id)
	require.Zero(t, u.FailedCount)
	require.Zero(t, u.NextAllowedNs)
}

// A successful attempt lifts only the lock it set itself.
func TestUnlockClaimedAttempt(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	id := addTestAdmin(t, s, "finn")
	p := FailurePolicy{BaseDelay: time.Second, MaxDelay: time.Minute, LockAfter: 2}
	f1, _, err := s.ClaimAuthAttempt(ctx, id, 10, p)
	require.NoError(t, err)
	f2, ok, err := s.ClaimAuthAttempt(ctx, id, f1.NextAllowedNs, p)
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, f2.LockedNow)

	// Another count: not this attempt's lock.
	require.NoError(t, s.UnlockClaimedAttempt(ctx, id, f2.Count+1))
	u, _, _ := s.AdminUserByID(ctx, id)
	require.True(t, u.Locked)
	require.NoError(t, s.UnlockClaimedAttempt(ctx, id, f2.Count))
	u, _, _ = s.AdminUserByID(ctx, id)
	require.False(t, u.Locked)
	require.Zero(t, u.FailedCount)
	require.Zero(t, u.NextAllowedNs)

	// Not locked (any more): the count alone is not enough to reset it.
	f3, _, err := s.ClaimAuthAttempt(ctx, id, 20, p)
	require.NoError(t, err)
	require.NoError(t, s.UnlockClaimedAttempt(ctx, id, f3.Count))
	u, _, _ = s.AdminUserByID(ctx, id)
	require.Equal(t, 1, u.FailedCount)
}

func TestRegenerateRecoveryCodes(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	id := addTestAdmin(t, s, "gina")

	ok, err := s.RegenerateRecoveryCodes(ctx, id, [][]byte{codeHash("n1")})
	require.NoError(t, err)
	require.False(t, ok, "no TOTP, no recovery codes")
	ok, err = s.RegenerateRecoveryCodes(ctx, id+99, [][]byte{codeHash("n1")})
	require.NoError(t, err)
	require.False(t, ok)

	require.NoError(t, s.SetTOTPPending(ctx, id, []byte("pending"), 1))
	enabled, err := s.EnableTOTP(ctx, id, []byte("pending"), []byte("seed"), 1, [][]byte{codeHash("o1"), codeHash("o2")})
	require.NoError(t, err)
	require.True(t, enabled)
	used, err := s.UseRecoveryCode(ctx, id, codeHash("o1"), 5)
	require.NoError(t, err)
	require.True(t, used)

	_, err = s.RegenerateRecoveryCodes(ctx, id, [][]byte{[]byte("short")})
	require.Error(t, err)
	ok, err = s.RegenerateRecoveryCodes(ctx, id, [][]byte{codeHash("n1"), codeHash("n2"), codeHash("n3")})
	require.NoError(t, err)
	require.True(t, ok)
	left, err := s.UnusedRecoveryCodes(ctx, id)
	require.NoError(t, err)
	require.Equal(t, 3, left)
	used, err = s.UseRecoveryCode(ctx, id, codeHash("o2"), 6)
	require.NoError(t, err)
	require.False(t, used, "an old code is invalid")
	used, err = s.UseRecoveryCode(ctx, id, codeHash("n2"), 7)
	require.NoError(t, err)
	require.True(t, used)
}

func TestResetAdminTOTP(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	id := addTestAdmin(t, s, "alice")
	other := addTestAdmin(t, s, "bob")
	require.NoError(t, s.SetTOTPPending(ctx, id, []byte("p"), 1))
	ok, err := s.EnableTOTP(ctx, id, []byte("p"), []byte("enc"), 9, [][]byte{codeHash("r1"), codeHash("r2")})
	require.NoError(t, err)
	require.True(t, ok)
	require.NoError(t, s.SetTOTPPending(ctx, id, []byte("p2"), 2))
	require.NoError(t, s.ReplaceRecoveryCodes(ctx, other, [][]byte{codeHash("b1")}))
	_, err = s.pool.Exec(ctx, `INSERT INTO admin_session (id, user_id, verifier_sha256, created_ns, last_seen_ns, csrf)
VALUES ('t1', $1, $3, 1, 1, 'c'), ('t2', $1, $3, 1, 1, 'c'), ('t3', $2, $3, 1, 1, 'c')`, id, other, codeHash("v"))
	require.NoError(t, err)

	ended, err := s.ResetAdminTOTP(ctx, id)
	require.NoError(t, err)
	require.EqualValues(t, 2, ended)
	u, _, _ := s.AdminUserByID(ctx, id)
	require.Nil(t, u.TOTPEnc)
	require.Nil(t, u.TOTPPendingEnc)
	require.Zero(t, u.TOTPPendingNs)
	require.Equal(t, 0, count(t, s, `SELECT count(*) FROM admin_recovery_code WHERE user_id = $1`, id))
	require.Equal(t, 0, count(t, s, `SELECT count(*) FROM admin_session WHERE user_id = $1`, id))
	// Other accounts keep theirs.
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM admin_recovery_code WHERE user_id = $1`, other))
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM admin_session WHERE user_id = $1`, other))

	_, err = s.ResetAdminTOTP(ctx, 999999)
	require.ErrorIs(t, err, ErrUserNotFound)
}
