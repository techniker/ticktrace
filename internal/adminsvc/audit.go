package adminsvc

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/store"
)

// AuditStore is the repository subset the audit log reader uses.
type AuditStore interface {
	AuditLogPage(ctx context.Context, f store.AuditFilter) ([]store.AuditEntry, error)
}

// Audit reads the audit log (newest first, keyset-paginated). The log is
// append-only; there is no way to change or delete entries here.
type Audit struct{ st AuditStore }

// NewAudit returns the audit log reader.
func NewAudit(st AuditStore) *Audit { return &Audit{st: st} }

// Page sizes.
const (
	DefaultAuditPage = store.DefaultAuditPage
	MaxAuditPage     = 200
)

// AuditQuery selects a page. Zero fields do not filter. Action matches
// exactly, or as a prefix when it ends in "*" ("server.*"). From is
// inclusive, To exclusive. Cursor is NextCursor of the previous page.
type AuditQuery struct {
	Actor  string
	Action string
	Result string // "success", "failure" or "requested"
	From   time.Time
	To     time.Time
	Limit  int // 1..MaxAuditPage, 0 = DefaultAuditPage
	Cursor string
}

// AuditEntryView is one entry. Diff is the stored, already redacted diff.
type AuditEntryView struct {
	ID        int64           `json:"id"`
	Time      string          `json:"time"`
	ActorID   int64           `json:"actor_id"`
	ActorName string          `json:"actor_name"`
	IP        string          `json:"ip"`
	UA        string          `json:"ua"`
	Action    string          `json:"action"`
	Object    string          `json:"object"`
	Result    string          `json:"result"`
	Reason    string          `json:"reason"`
	Diff      json.RawMessage `json:"diff"`
	// RequestID is shared by the "requested" entry and the outcome entry
	// of one admin mutation; "" for entries that stand alone.
	RequestID string `json:"request_id"`
}

// AuditPage is one page; NextCursor is "" on the last page.
type AuditPage struct {
	Entries    []AuditEntryView `json:"entries"`
	NextCursor string           `json:"next_cursor"`
}

// encodeCursor packs a keyset position as an opaque token.
func encodeCursor(c store.AuditCursor) string {
	raw := fmt.Sprintf("%d.%d.%d", c.T.UnixMicro(), c.TNs, c.ID)
	return base64.RawURLEncoding.EncodeToString([]byte(raw))
}

var errCursor = adminval.Invalid("cursor", "is not a cursor of this listing")

// maxCursorMicro bounds a cursor's time (year 9999), far inside what
// timestamptz holds, so a forged cursor is refused here and never reaches
// the database as an out-of-range value.
var maxCursorMicro = time.Date(9999, 12, 31, 23, 59, 59, 0, time.UTC).UnixMicro()

// decodeCursor unpacks a cursor. Anything this package would not have
// produced (bad encoding, negative or absurd numbers, a nanosecond time
// that does not belong to the microsecond time) is a validation error.
func decodeCursor(s string) (store.AuditCursor, error) {
	if len(s) > 128 {
		return store.AuditCursor{}, errCursor
	}
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return store.AuditCursor{}, errCursor
	}
	parts := strings.Split(string(b), ".")
	if len(parts) != 3 {
		return store.AuditCursor{}, errCursor
	}
	var n [3]int64
	for i, p := range parts {
		if n[i], err = strconv.ParseInt(p, 10, 64); err != nil || n[i] < 0 {
			return store.AuditCursor{}, errCursor
		}
	}
	micro, ns := n[0], n[1]
	// t is t_ns truncated to microseconds (store.InsertAudit).
	if micro > maxCursorMicro || ns/1000 != micro {
		return store.AuditCursor{}, errCursor
	}
	return store.AuditCursor{T: time.UnixMicro(micro).UTC(), TNs: ns, ID: n[2]}, nil
}

// Page returns one page of the audit log.
func (a *Audit) Page(ctx context.Context, q AuditQuery) (AuditPage, error) {
	limit := q.Limit
	if limit == 0 {
		limit = DefaultAuditPage
	}
	if limit < 1 || limit > MaxAuditPage {
		return AuditPage{}, adminval.Invalid("limit", "must be 1 to %d", MaxAuditPage)
	}
	if q.Result != "" && !slices.Contains(store.AuditResults, q.Result) {
		return AuditPage{}, adminval.Invalid("result", "want success, failure or requested")
	}
	if !q.From.IsZero() && !q.To.IsZero() && !q.From.Before(q.To) {
		return AuditPage{}, adminval.Invalid("to", "must be after from")
	}
	f := store.AuditFilter{ActorName: q.Actor, Action: q.Action, Result: q.Result, Limit: limit + 1}
	if !q.From.IsZero() {
		f.FromNs = q.From.UnixNano()
	}
	if !q.To.IsZero() {
		f.ToNs = q.To.UnixNano()
	}
	if q.Cursor != "" {
		c, err := decodeCursor(q.Cursor)
		if err != nil {
			return AuditPage{}, err
		}
		f.After = &c
	}
	rows, err := a.st.AuditLogPage(ctx, f)
	if err != nil {
		return AuditPage{}, err
	}
	p := AuditPage{Entries: []AuditEntryView{}}
	if len(rows) > limit {
		rows = rows[:limit]
		p.NextCursor = encodeCursor(rows[limit-1].Cursor())
	}
	for _, e := range rows {
		p.Entries = append(p.Entries, AuditEntryView{
			ID: e.ID, Time: timeString(e.TNs), ActorID: e.ActorID, ActorName: e.ActorName, IP: e.IP, UA: e.UA,
			Action: e.Action, Object: e.Object, Result: e.Result, Reason: e.Reason, Diff: e.Diff, RequestID: e.RequestID,
		})
	}
	return p, nil
}
