package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// Audit page sizes.
const (
	DefaultAuditPage = 50
	MaxAuditPage     = 500
)

// AuditResults are the values of audit_log.result: the outcome of an
// event, or "requested" for the entry written before an admin mutation.
var AuditResults = []string{"success", "failure", "requested"}

// AuditEntry is one audit_log row as an administrator reads it. Diff was
// redacted when the entry was written (auth.AuditDiff) and is returned as
// stored. ID is 0 for rows written before the id column existed.
type AuditEntry struct {
	ID        int64
	T         time.Time // the indexed timestamptz (µs)
	TNs       int64     // exact time, Unix ns
	ActorID   int64     // 0: none
	ActorName string
	IP        string // "" when unknown
	UA        string
	Action    string
	Object    string
	Result    string
	Reason    string
	Diff      json.RawMessage // nil when the entry has no diff
	RequestID string          // links the entries of one admin mutation; "" if alone
}

// AuditCursor is the keyset position after which the next page starts.
type AuditCursor struct {
	T   time.Time
	TNs int64
	ID  int64
}

// Cursor returns the position of e, to request the page after it.
func (e AuditEntry) Cursor() AuditCursor { return AuditCursor{T: e.T, TNs: e.TNs, ID: e.ID} }

// AuditFilter selects audit entries. Zero fields do not filter.
type AuditFilter struct {
	ActorName string // exact account name (as recorded)
	Action    string // exact action, or a prefix when it ends in "*" ("server.*")
	Result    string // "success", "failure" or "requested"
	FromNs    int64  // t_ns >= FromNs
	ToNs      int64  // t_ns < ToNs
	Limit     int    // 1..MaxAuditPage; 0 selects DefaultAuditPage
	After     *AuditCursor
}

// AuditLogPage returns audit entries newest first, ordered by (t, t_ns, id)
// descending, which is a stable keyset: pass the last entry's Cursor as
// After for the next page. The t bounds only prune chunks; t_ns decides.
func (s *Store) AuditLogPage(ctx context.Context, f AuditFilter) ([]AuditEntry, error) {
	limit := f.Limit
	if limit == 0 {
		limit = DefaultAuditPage
	}
	if limit < 1 || limit > MaxAuditPage {
		return nil, fmt.Errorf("store: audit page size must be 1 to %d", MaxAuditPage)
	}
	if f.Result != "" && !slices.Contains(AuditResults, f.Result) {
		return nil, errors.New("store: unknown audit result filter")
	}
	var where []string
	var args []any
	arg := func(v any) string {
		args = append(args, v)
		return fmt.Sprintf("$%d", len(args))
	}
	if f.ActorName != "" {
		where = append(where, "actor_name = "+arg(f.ActorName)+"::text")
	}
	if p, ok := strings.CutSuffix(f.Action, "*"); ok {
		// LIKE with the prefix's own wildcards escaped.
		esc := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(p)
		where = append(where, "action LIKE "+arg(esc+"%")+"::text")
	} else if f.Action != "" {
		where = append(where, "action = "+arg(f.Action)+"::text")
	}
	if f.Result != "" {
		where = append(where, "result = "+arg(f.Result)+"::text")
	}
	if f.FromNs != 0 {
		where = append(where, "t >= "+arg(tsz(f.FromNs).Add(-time.Microsecond)), "t_ns >= "+arg(f.FromNs)+"::bigint")
	}
	if f.ToNs != 0 {
		where = append(where, "t < "+arg(tsz(f.ToNs).Add(time.Microsecond)), "t_ns < "+arg(f.ToNs)+"::bigint")
	}
	if c := f.After; c != nil {
		// The plain bound on t lets the planner exclude newer chunks; the
		// row comparison (not usable for that) decides the exact position.
		where = append(where, "t <= "+arg(c.T),
			fmt.Sprintf("(t, t_ns, COALESCE(id, 0)) < (%s, %s::bigint, %s::bigint)", arg(c.T), arg(c.TNs), arg(c.ID)))
	}
	q := `SELECT COALESCE(id, 0), t, t_ns, COALESCE(actor_id, 0), actor_name, COALESCE(host(ip), ''), ua, action, object,
  result, reason, diff, request_id FROM audit_log`
	if len(where) > 0 {
		q += " WHERE " + strings.Join(where, " AND ")
	}
	q += " ORDER BY t DESC, t_ns DESC, COALESCE(id, 0) DESC LIMIT " + arg(limit) + "::int"
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: audit log page: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (AuditEntry, error) {
		var e AuditEntry
		var diff []byte
		err := r.Scan(&e.ID, &e.T, &e.TNs, &e.ActorID, &e.ActorName, &e.IP, &e.UA, &e.Action, &e.Object,
			&e.Result, &e.Reason, &diff, &e.RequestID)
		if diff != nil {
			e.Diff = json.RawMessage(diff)
		}
		e.T = e.T.UTC()
		return e, err
	})
	if err != nil {
		return nil, fmt.Errorf("store: audit log page: %w", err)
	}
	return out, nil
}
