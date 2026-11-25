package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"
)

// newAuthStore returns a test store with empty admin tables.
func newAuthStore(t *testing.T) *Store {
	t.Helper()
	s := newTestStore(t)
	ctx := context.Background()
	_, err := s.pool.Exec(ctx, `TRUNCATE admin_user, admin_recovery_code, admin_session RESTART IDENTITY CASCADE`)
	require.NoError(t, err)
	clearAuditLog(t, s)
	return s
}

// clearAuditLog empties audit_log for test isolation. The table refuses
// TRUNCATE, so the guard is disabled inside one transaction (DDL is
// transactional: no other session ever sees it disabled).
func clearAuditLog(t *testing.T, s *Store) {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for _, q := range []string{
			`ALTER TABLE audit_log DISABLE TRIGGER audit_log_no_truncate`,
			`TRUNCATE audit_log`,
			`ALTER TABLE audit_log ENABLE TRIGGER audit_log_no_truncate`,
		} {
			if _, err := tx.Exec(ctx, q); err != nil {
				return err
			}
		}
		return nil
	}))
}

func addTestAdmin(t *testing.T, s *Store, name string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, s.pool.QueryRow(context.Background(),
		`INSERT INTO admin_user (username, phc, created_ns) VALUES ($1, 'x', 1) RETURNING id`, name).Scan(&id))
	return id
}

func codeHash(s string) []byte { h := sha256.Sum256([]byte(s)); return h[:] }

func TestRecoveryCodesSingleUse(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	u := addTestAdmin(t, s, "alice")
	v := addTestAdmin(t, s, "bob")
	hashes := [][]byte{codeHash("a"), codeHash("b"), codeHash("c")}
	require.NoError(t, s.ReplaceRecoveryCodes(ctx, u, hashes))

	ok, err := s.UseRecoveryCode(ctx, u, codeHash("b"), 100)
	require.NoError(t, err)
	require.True(t, ok)
	// The same code a second time is refused.
	ok, err = s.UseRecoveryCode(ctx, u, codeHash("b"), 101)
	require.NoError(t, err)
	require.False(t, ok)
	// Another user cannot use it, an unknown code is refused.
	ok, err = s.UseRecoveryCode(ctx, v, codeHash("a"), 102)
	require.NoError(t, err)
	require.False(t, ok)
	ok, err = s.UseRecoveryCode(ctx, u, codeHash("zzz"), 103)
	require.NoError(t, err)
	require.False(t, ok)

	n, err := s.UnusedRecoveryCodes(ctx, u)
	require.NoError(t, err)
	require.Equal(t, 2, n)
	require.Equal(t, int64(100), int64(count(t, s, `SELECT used_ns FROM admin_recovery_code WHERE user_id=$1 AND sha256=$2`, u, codeHash("b"))))

	// A new set replaces the old one entirely: old codes stop working.
	require.NoError(t, s.ReplaceRecoveryCodes(ctx, u, [][]byte{codeHash("new")}))
	ok, err = s.UseRecoveryCode(ctx, u, codeHash("a"), 104)
	require.NoError(t, err)
	require.False(t, ok)
	n, err = s.UnusedRecoveryCodes(ctx, u)
	require.NoError(t, err)
	require.Equal(t, 1, n)
}

func TestRecoveryCodeConcurrentUseOnlyOnce(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	u := addTestAdmin(t, s, "carol")
	require.NoError(t, s.ReplaceRecoveryCodes(ctx, u, [][]byte{codeHash("only")}))
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ok, err := s.UseRecoveryCode(ctx, u, codeHash("only"), int64(200+i))
			require.NoError(t, err)
			if ok {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	require.Equal(t, 1, wins)
}

func TestReplaceRecoveryCodesValidates(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	u := addTestAdmin(t, s, "dave")
	require.Error(t, s.ReplaceRecoveryCodes(ctx, u, [][]byte{[]byte("short")}))
	require.Error(t, s.ReplaceRecoveryCodes(ctx, u, [][]byte{codeHash("x"), codeHash("x")}))
	_, err := s.UseRecoveryCode(ctx, u, []byte("short"), 1)
	require.Error(t, err)
	// A failed replace keeps the previous set.
	require.NoError(t, s.ReplaceRecoveryCodes(ctx, u, [][]byte{codeHash("keep")}))
	require.Error(t, s.ReplaceRecoveryCodes(ctx, u, [][]byte{codeHash("y"), bytes.Repeat([]byte{1}, 31)}))
	ok, err := s.UseRecoveryCode(ctx, u, codeHash("keep"), 5)
	require.NoError(t, err)
	require.True(t, ok)
}

func TestAuthSchema(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	// Usernames are unique regardless of case.
	addTestAdmin(t, s, "Erin")
	_, err := s.pool.Exec(ctx, `INSERT INTO admin_user (username, phc, created_ns) VALUES ('erin', 'x', 1)`)
	require.Error(t, err)
	// Defaults of a new user.
	var must, disabled bool
	var failed int
	var next, last int64
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT must_change_password, disabled, failed_count, next_allowed_ns, totp_last_step
FROM admin_user WHERE username='Erin'`).Scan(&must, &disabled, &failed, &next, &last))
	require.False(t, must)
	require.False(t, disabled)
	require.Zero(t, failed)
	require.Zero(t, next)
	require.Zero(t, last)

	// A pre-auth (login) session may have no user; a full session must.
	_, err = s.pool.Exec(ctx, `INSERT INTO admin_session (id, user_id, verifier_sha256, created_ns, last_seen_ns, csrf, pre_auth)
VALUES ('p1', NULL, $1, 1, 1, 'c', true)`, codeHash("v"))
	require.NoError(t, err)
	_, err = s.pool.Exec(ctx, `INSERT INTO admin_session (id, user_id, verifier_sha256, created_ns, last_seen_ns, csrf, pre_auth)
VALUES ('s1', NULL, $1, 1, 1, 'c', false)`, codeHash("v"))
	require.Error(t, err)

	// Deleting a user removes its sessions and codes.
	u := addTestAdmin(t, s, "frank")
	require.NoError(t, s.ReplaceRecoveryCodes(ctx, u, [][]byte{codeHash("f")}))
	_, err = s.pool.Exec(ctx, `INSERT INTO admin_session (id, user_id, verifier_sha256, created_ns, last_seen_ns, csrf)
VALUES ('s2', $1, $2, 1, 1, 'c')`, u, codeHash("v"))
	require.NoError(t, err)
	_, err = s.pool.Exec(ctx, `DELETE FROM admin_user WHERE id=$1`, u)
	require.NoError(t, err)
	require.Equal(t, 0, count(t, s, `SELECT count(*) FROM admin_session WHERE user_id=$1`, u))
	require.Equal(t, 0, count(t, s, `SELECT count(*) FROM admin_recovery_code WHERE user_id=$1`, u))
}

func TestAuditLogIsAppendOnlyHypertable(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM timescaledb_information.hypertables WHERE hypertable_name='audit_log'`))
	_, err := s.pool.Exec(ctx, `INSERT INTO audit_log (t, t_ns, actor_id, actor_name, ip, ua, action, object, result, reason, diff)
VALUES (now(), 1, NULL, '', '192.0.2.1', 'ua', 'login', 'admin_user/1', 'failure', 'invalid credentials', '{"a":1}')`)
	require.NoError(t, err)
	_, err = s.pool.Exec(ctx, `UPDATE audit_log SET reason='x'`)
	require.ErrorContains(t, err, "append-only")
	_, err = s.pool.Exec(ctx, `DELETE FROM audit_log`)
	require.ErrorContains(t, err, "append-only")
	_, err = s.pool.Exec(ctx, `TRUNCATE audit_log`)
	require.ErrorContains(t, err, "append-only")
	// Row DML on a chunk directly is refused too: TimescaleDB copies row
	// triggers to every chunk. (It does not copy statement triggers, so a
	// TRUNCATE naming an internal chunk is not blocked; see the migration.)
	var chunk string
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT c::text FROM show_chunks('audit_log') c LIMIT 1`).Scan(&chunk))
	_, err = s.pool.Exec(ctx, `DELETE FROM `+chunk)
	require.ErrorContains(t, err, "append-only")
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM audit_log`))
	_, err = s.pool.Exec(ctx, `INSERT INTO audit_log (t, t_ns, action, result) VALUES (now(), 2, 'x', 'maybe')`)
	require.Error(t, err, "result is success or failure")
	// Compression (a chunk operation, not row DML) still works.
	require.NoError(t, s.applyCompression(ctx, "audit_log", "", "t DESC"))
	_, err = s.pool.Exec(ctx, `SELECT compress_chunk(c, if_not_compressed => true) FROM show_chunks('audit_log') c`)
	require.NoError(t, err)
	require.GreaterOrEqual(t, count(t, s, `SELECT count(*) FROM audit_log`), 1)
	// Retention (drop_chunks) removes old chunks despite the row trigger.
	_, err = s.pool.Exec(ctx, `INSERT INTO audit_log (t, t_ns, action, result) VALUES (now() - interval '400 days', 3, 'old', 'success')`)
	require.NoError(t, err)
	_, err = s.pool.Exec(ctx, `SELECT drop_chunks('audit_log', older_than => interval '365 days')`)
	require.NoError(t, err)
	require.Equal(t, 0, count(t, s, `SELECT count(*) FROM audit_log WHERE action = 'old'`))
	require.GreaterOrEqual(t, count(t, s, `SELECT count(*) FROM audit_log WHERE action = 'login'`), 1)
	// The retention policy job itself (drop_chunks run by the scheduler's
	// procedure) also works with the row and TRUNCATE triggers in place.
	_, err = s.pool.Exec(ctx, `INSERT INTO audit_log (t, t_ns, action, result) VALUES (now() - interval '400 days', 4, 'old2', 'success')`)
	require.NoError(t, err)
	require.NoError(t, s.applyRetention(ctx, SeriesAuditLog, 365*day))
	var job int
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT job_id FROM timescaledb_information.jobs
WHERE proc_name = 'policy_retention' AND hypertable_name = 'audit_log'`).Scan(&job))
	_, err = s.pool.Exec(ctx, `CALL run_job($1)`, job)
	require.NoError(t, err)
	require.Equal(t, 0, count(t, s, `SELECT count(*) FROM audit_log WHERE action = 'old2'`))
}

// Rows inserted into an already compressed chunk are folded in by
// recompression, both by compress_chunk and by the compression policy job,
// with the append-only triggers in place.
func TestAuditLogRecompressWithTriggers(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	require.NoError(t, s.applyCompression(ctx, "audit_log", "", "t DESC"))
	ins := func(age string, n int) {
		t.Helper()
		_, err := s.pool.Exec(ctx, `INSERT INTO audit_log (t, t_ns, action, result) VALUES (now() - $1::interval, $2, 'r', 'success')`, age, n)
		require.NoError(t, err)
	}
	isCompressed := func() int {
		return count(t, s, `SELECT count(*) FROM timescaledb_information.chunks
WHERE hypertable_name = 'audit_log' AND is_compressed`)
	}

	// Manual path: compress, insert into the compressed chunk, recompress.
	ins("30 days", 1)
	_, err := s.pool.Exec(ctx, `SELECT compress_chunk(c) FROM show_chunks('audit_log') c`)
	require.NoError(t, err)
	require.Equal(t, 1, isCompressed())
	ins("30 days", 2)
	_, err = s.pool.Exec(ctx, `SELECT compress_chunk(c) FROM show_chunks('audit_log') c`)
	require.NoError(t, err)
	require.Equal(t, 2, count(t, s, `SELECT count(*) FROM audit_log WHERE action = 'r'`))
	require.Equal(t, 0, count(t, s, `SELECT count(*) FROM ONLY `+chunkOf(t, s)), "no uncompressed rows remain in the chunk")

	// Policy path: another insert, then the compression policy job.
	ins("30 days", 3)
	var job int
	require.NoError(t, s.pool.QueryRow(ctx, `SELECT job_id FROM timescaledb_information.jobs
WHERE proc_name = 'policy_compression' AND hypertable_name = 'audit_log'`).Scan(&job))
	_, err = s.pool.Exec(ctx, `CALL run_job($1)`, job)
	require.NoError(t, err)
	require.Equal(t, 3, count(t, s, `SELECT count(*) FROM audit_log WHERE action = 'r'`))
	require.Equal(t, 0, count(t, s, `SELECT count(*) FROM ONLY `+chunkOf(t, s)), "the policy recompressed the chunk")
}

// chunkOf returns the only chunk of audit_log.
func chunkOf(t *testing.T, s *Store) string {
	t.Helper()
	var c string
	require.NoError(t, s.pool.QueryRow(context.Background(), `SELECT c::text FROM show_chunks('audit_log') c`).Scan(&c))
	return c
}

func TestAuditRetentionDefault(t *testing.T) {
	require.Equal(t, 365*day, DefaultRetention[SeriesAuditLog])
	require.Equal(t, []string{"audit_log"}, seriesRelations[SeriesAuditLog])
}

// The audit log keeps at least 90 days; forever is not allowed.
func TestAuditRetentionFloor(t *testing.T) {
	require.Equal(t, 90*day, MinAuditRetention)
	cur := map[Series]time.Duration{}
	for k, v := range DefaultRetention {
		cur[k] = v
	}
	require.ErrorContains(t, ValidateRetentionChange(cur, SeriesAuditLog, 89*day), "at least 90 days")
	require.ErrorContains(t, ValidateRetentionChange(cur, SeriesAuditLog, 2*day), "at least 90 days")
	require.ErrorContains(t, ValidateRetentionChange(cur, SeriesAuditLog, 0), "forever is only allowed for agg_1h")
	require.NoError(t, ValidateRetentionChange(cur, SeriesAuditLog, 90*day))
	require.NoError(t, ValidateRetentionChange(cur, SeriesAuditLog, 3*365*day))
	// A stored value below the floor is ignored in favour of the default.
	require.Equal(t, "must be at least 90 days: the audit trail of logins and admin changes is kept at least that long",
		seriesRule(SeriesAuditLog, 30*day))
}

func TestMigration0011DownUpAndRerun(t *testing.T) {
	ctx := context.Background()
	s := newAuthStore(t)
	db := stdlib.OpenDBFromPool(s.pool)
	defer db.Close()
	p, err := goose.NewProvider(goose.DialectPostgres, db, mustSub())
	require.NoError(t, err)
	const tables = `('admin_user','admin_recovery_code','admin_session','audit_log')`
	_, err = p.DownTo(ctx, 10)
	require.NoError(t, err)
	require.Equal(t, 0, count(t, s, `SELECT count(*) FROM information_schema.tables WHERE table_schema='public' AND table_name IN `+tables))
	_, err = p.Up(ctx)
	require.NoError(t, err)
	require.Equal(t, 4, count(t, s, `SELECT count(*) FROM information_schema.tables WHERE table_schema='public' AND table_name IN `+tables))
	// Re-running 0011 over its own objects succeeds (idempotent statements).
	_, err = s.pool.Exec(ctx, `DELETE FROM goose_db_version WHERE version_id >= 11`)
	require.NoError(t, err)
	_, err = p.Up(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, count(t, s, `SELECT count(*) FROM goose_db_version WHERE version_id = 11 AND is_applied`))
}
