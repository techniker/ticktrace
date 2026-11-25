package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/store"
)

// auditRec records audit rows in memory; fail makes the next writes fail.
type auditRec struct {
	rows []store.AuditRow
	fail bool
}

func (a *auditRec) InsertAudit(_ context.Context, r store.AuditRow) error {
	if a.fail {
		return errors.New("audit store down")
	}
	a.rows = append(a.rows, r)
	return nil
}

// outcomes returns the outcome rows (not "requested") of action.
func (a *auditRec) outcomes(action string) []store.AuditRow {
	var out []store.AuditRow
	for _, r := range a.rows {
		if r.Action == action && r.Result != "requested" {
			out = append(out, r)
		}
	}
	return out
}

func newTestAudit() (Audit, *auditRec) {
	rec := &auditRec{}
	return Audit{W: rec, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Now: func() time.Time { return time.Unix(1_800_000_000, 0) }}, rec
}

// testAudit is an Audit for tests that do not look at the entries.
func testAudit() Audit { a, _ := newTestAudit(); return a }

func jsonOf(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return string(b)
}

// Every audited change writes a "requested" row and an outcome row with
// the same request id, actor "cli".
func requirePair(t *testing.T, rec *auditRec, action, object, result string) store.AuditRow {
	t.Helper()
	var req, out *store.AuditRow
	for i := range rec.rows {
		r := &rec.rows[i]
		if r.Action != action {
			continue
		}
		if r.Result == "requested" {
			req = r
		} else {
			out = r
		}
	}
	require.NotNil(t, req, "requested row of %s", action)
	require.NotNil(t, out, "outcome row of %s", action)
	require.Equal(t, "cli", req.ActorName)
	require.Equal(t, "cli", out.ActorName)
	require.NotEmpty(t, out.RequestID)
	require.Equal(t, req.RequestID, out.RequestID)
	require.Equal(t, object, out.Object)
	require.Equal(t, result, out.Result)
	return *out
}

func TestAuditFailsClosed(t *testing.T) {
	st := &fakeStore{}
	au, rec := newTestAudit()
	rec.fail = true
	err := RunServer(context.Background(), st, au, []string{"add", "--host", "ntp.example", "--label", "A"}, io.Discard)
	require.ErrorContains(t, err, "nothing was changed")
	require.Empty(t, st.added, "no change without its requested entry")
}

func TestAuditClipsObject(t *testing.T) {
	f := &fakeGraphs{}
	au, rec := newTestAudit()
	slug := strings.Repeat("x", 1000)
	require.Error(t, RunGraph(context.Background(), f, au, []string{"remove", slug}, io.Discard))
	require.NotEmpty(t, rec.rows)
	for _, r := range rec.rows {
		require.LessOrEqual(t, len(r.Object), maxCLIObject)
	}
}

// normalize round-trips v through JSON (numbers as float64), so diffs can be
// compared with map literals.
func normalize(t *testing.T, v any) map[string]any {
	t.Helper()
	var out map[string]any
	require.NoError(t, json.Unmarshal([]byte(jsonOf(t, v)), &out))
	return out
}
