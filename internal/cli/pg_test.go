package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/secret"
	"sixtopia.net/ticktrace/internal/store"
)

// pgCLI opens the real store (make test-db) and a direct connection for
// checks. Skipped without TICKTRACE_TEST_DB_URL.
func pgCLI(t *testing.T) (*store.Store, *pgx.Conn) {
	t.Helper()
	url := os.Getenv("TICKTRACE_TEST_DB_URL")
	if url == "" {
		t.Skip("TICKTRACE_TEST_DB_URL not set")
	}
	ctx := context.Background()
	st, err := store.Open(ctx, url)
	require.NoError(t, err)
	t.Cleanup(st.Close)
	conn, err := pgx.Connect(ctx, url)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close(context.Background()) })
	return st, conn
}

// pgAuditRow is one audit_log row as the CLI tests read it back.
type pgAuditRow struct {
	Actor, Action, Object, Result, RequestID string
	Diff                                     map[string]any
}

// pgAudit returns the CLI's audit rows written since sinceNs, oldest first.
func pgAudit(t *testing.T, conn *pgx.Conn, sinceNs int64) []pgAuditRow {
	t.Helper()
	rows, err := conn.Query(context.Background(), `SELECT actor_name, action, coalesce(object, ''), result,
coalesce(request_id, ''), coalesce(diff::text, 'null') FROM audit_log WHERE t_ns >= $1 AND actor_name = 'cli' ORDER BY t_ns, id`, sinceNs)
	require.NoError(t, err)
	defer rows.Close()
	var out []pgAuditRow
	for rows.Next() {
		var r pgAuditRow
		var diff string
		require.NoError(t, rows.Scan(&r.Actor, &r.Action, &r.Object, &r.Result, &r.RequestID, &diff))
		require.NoError(t, json.Unmarshal([]byte(diff), &r.Diff))
		out = append(out, r)
	}
	require.NoError(t, rows.Err())
	return out
}

func TestPostgresAdminReset2FA(t *testing.T) {
	st, conn := pgCLI(t)
	ctx := context.Background()
	name := fmt.Sprintf("cli2fa%d", time.Now().UnixNano()%1_000_000_000)
	id, err := st.CreateAdminUser(ctx, name, "x", false, 1)
	require.NoError(t, err)
	require.NoError(t, st.SetTOTPPending(ctx, id, []byte("p"), 1))
	ok, err := st.EnableTOTP(ctx, id, []byte("p"), []byte("sealed"), 1, [][]byte{make([]byte, 32)})
	require.NoError(t, err)
	require.True(t, ok)
	_, err = conn.Exec(ctx, `INSERT INTO admin_session (id, user_id, verifier_sha256, created_ns, last_seen_ns, csrf)
VALUES ($2, $1, $3, 1, 1, 'c')`, id, name, make([]byte, 32))
	require.NoError(t, err)

	since := time.Now().UnixNano()
	d := AdminDeps{Store: st, Now: time.Now, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	out := &bytes.Buffer{}
	require.NoError(t, RunAdmin(ctx, d, []string{"reset-2fa", name}, nil, out))
	require.Contains(t, out.String(), "1 session(s) ended")

	u, found, err := st.AdminUserByName(ctx, name)
	require.NoError(t, err)
	require.True(t, found)
	require.Nil(t, u.TOTPEnc)
	left, err := st.UnusedRecoveryCodes(ctx, id)
	require.NoError(t, err)
	require.Zero(t, left)
	var sessions int
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM admin_session WHERE user_id = $1`, id).Scan(&sessions))
	require.Zero(t, sessions)

	rows := pgAudit(t, conn, since)
	require.Len(t, rows, 1)
	require.Equal(t, "cli", rows[0].Actor)
	require.Equal(t, "cli.reset_2fa", rows[0].Action)
	require.Equal(t, "user:"+name, rows[0].Object)
	require.Equal(t, "success", rows[0].Result)

	require.ErrorContains(t, RunAdmin(ctx, d, []string{"reset-2fa", name + "-missing"}, nil, out), "no such user")
	require.Len(t, pgAudit(t, conn, since), 1)
}

// The management commands against the real store: every change leaves its
// requested and outcome rows in audit_log, the SNMP community never
// reaches it, and read-only commands write nothing.
func TestPostgresCLIAudit(t *testing.T) {
	st, conn := pgCLI(t)
	ctx := context.Background()
	_, err := conn.Exec(ctx, `TRUNCATE server RESTART IDENTITY CASCADE`)
	require.NoError(t, err)
	box, err := secret.New(bytes.Repeat([]byte{5}, 32))
	require.NoError(t, err)
	au := Audit{W: st, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Now: time.Now}
	since := time.Now().UnixNano()
	out := &bytes.Buffer{}

	require.NoError(t, RunServer(ctx, st, au, []string{"add", "--host", "ntp.example", "--label", "A"}, out))
	require.NoError(t, RunServer(ctx, st, au, []string{"disable", "1"}, out))
	const community = "pg-community-7f3a"
	d := SNMPDeps{Store: st, Box: box, Audit: au}
	require.NoError(t, RunSNMP(ctx, d, []string{"set", "1", "--version", "2c"}, strings.NewReader(community+"\n"), out))
	require.NoError(t, RunSetting(ctx, st, au, []string{"set", "comparison_mode", "ensemble"}, out))
	require.NoError(t, RunSetting(ctx, st, au, []string{"set", "comparison_mode", "reference"}, out))
	require.NoError(t, RunServer(ctx, st, au, []string{"list"}, out))
	require.NoError(t, RunSNMP(ctx, d, []string{"show", "1"}, nil, out))
	require.NoError(t, RunSetting(ctx, st, au, []string{"get", "comparison_mode"}, out))
	require.NoError(t, RunServer(ctx, st, au, []string{"remove", "1"}, out))

	rows := pgAudit(t, conn, since)
	var got []string
	for _, r := range rows {
		got = append(got, r.Action+" "+r.Result+" "+r.Object)
	}
	require.Equal(t, []string{
		"server.create requested server", "server.create success server:1",
		"server.update requested server:1", "server.update success server:1",
		"server.snmp.set requested server:1", "server.snmp.set success server:1",
		"comparison.set requested settings:comparison_mode", "comparison.set success settings:comparison_mode",
		"comparison.set requested settings:comparison_mode", "comparison.set success settings:comparison_mode",
		"server.delete requested server:1", "server.delete success server:1",
	}, got)
	for i := 0; i < len(rows); i += 2 {
		require.NotEmpty(t, rows[i].RequestID)
		require.Equal(t, rows[i].RequestID, rows[i+1].RequestID)
	}
	require.Equal(t, map[string]any{"from": true, "to": false}, rows[3].Diff["enabled"])
	require.Equal(t, "<changed>", rows[5].Diff["snmp"].(map[string]any)["to"].(map[string]any)["community"])
	var all string
	require.NoError(t, conn.QueryRow(ctx, `SELECT coalesce(string_agg(diff::text || reason || object, ' '), '') FROM audit_log WHERE t_ns >= $1`, since).Scan(&all))
	require.NotContains(t, all, community)
}
