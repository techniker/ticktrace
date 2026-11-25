package cli

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"sixtopia.net/ticktrace/internal/admin"
	"sixtopia.net/ticktrace/internal/adminsvc"
	"sixtopia.net/ticktrace/internal/auth"
	"sixtopia.net/ticktrace/internal/store"
)

// Audit records the changes of the server, snmp, setting, retention, link,
// text and graph commands in audit_log with the actor "cli", in the shape
// of the admin area's changes: a "requested" entry before the change (if it
// cannot be written, nothing is changed), then the outcome with the field
// diff, secrets redacted as in the admin area (adminsvc.SecretPaths and
// auth.AuditDiff's name rules), linked by a request id. Actions are the
// admin area's (server.create, dashboard.set, ...). Read-only subcommands
// write nothing; neither does input refused before the change is tried.
type Audit struct {
	W   admin.AuditWriter
	Log admin.Logger
	Now func() time.Time
}

// change is what an audited mutation reports: the object when it is known
// only afterwards (the id of a created record) and the before and after
// maps of its diff. Secrets never go into the maps, only markers.
type change struct {
	object        string
	before, after map[string]any
}

// maxCLIReason and maxCLIObject bound the failure reason and the object of
// an entry in bytes (an object can contain a slug typed on the command line).
const (
	maxCLIReason = 512
	maxCLIObject = 256
)

// run writes the "requested" entry for action on object, runs fn and writes
// its outcome. fn's error is returned unchanged.
func (a Audit) run(ctx context.Context, action, object string, fn func() (change, error)) error {
	var b [8]byte
	_, _ = rand.Read(b[:])
	rid := hex.EncodeToString(b[:])
	write := func(object, result, reason string, diff map[string]any) error {
		object = clip(object, maxCLIObject)
		return admin.WriteAudit(ctx, a.W, a.Log, store.AuditRow{
			TimeNs: a.Now().UnixNano(), ActorName: cliActor, Action: action, Object: object,
			Result: result, Reason: reason, Diff: diff, RequestID: rid,
		})
	}
	if err := write(object, "requested", "", nil); err != nil {
		return fmt.Errorf("audit (nothing was changed): %w", err)
	}
	ch, err := fn()
	if ch.object != "" {
		object = ch.object
	}
	var diff map[string]any
	var diffErr error
	if ch.before != nil || ch.after != nil {
		// On an error diff is nil: an unredacted diff is never written.
		diff, diffErr = auth.AuditDiff(ch.before, ch.after, adminsvc.SecretPaths...)
	}
	if err != nil {
		_ = write(object, "failure", clip(err.Error(), maxCLIReason), diff)
		return err
	}
	if diffErr != nil {
		const msg = "the change was applied, but its audit diff could not be built"
		_ = write(object, "failure", msg, nil)
		return fmt.Errorf("%s: %w", msg, diffErr)
	}
	if err := write(object, "success", "", diff); err != nil {
		return fmt.Errorf("the change was applied, but its outcome could not be recorded in the audit log: %w", err)
	}
	return nil
}

// clip bounds s to n bytes of valid UTF-8, ending a clipped one in "…".
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return strings.ToValidUTF8(s[:n-len("…")], "") + "…"
}

// serverAudit is a server's configuration for the audit diff (the fields
// of the admin area's server entries that the CLI can change or show).
func serverAudit(s store.Server) map[string]any {
	return map[string]any{
		"host": s.Host, "port": s.Port, "label": s.Label, "description": s.Description, "enabled": s.Enabled,
		"public": s.Public, "reference": s.IsReference, "interval_s": s.IntervalS, "backoff_mult": s.BackoffMult,
		"state": s.State,
	}
}

// snmpAudit is an SNMP block for the audit diff, nested under "snmp" as in
// the admin area's entries; nil when there is none. Credentials are
// markers only: "set", "not set", or "replaced" for one this change wrote.
func snmpAudit(t *store.SNMPTarget, replaced bool) map[string]any {
	if t == nil {
		return map[string]any{"snmp": nil}
	}
	cred := func(b []byte) string {
		switch {
		case len(b) == 0:
			return adminsvc.CredNotSet
		case replaced:
			return "replaced"
		}
		return adminsvc.CredSet
	}
	prof := t.ProfileOverride
	if prof == "" {
		prof = "auto"
	}
	return map[string]any{"snmp": map[string]any{
		"enabled": t.Enabled, "version": t.Version, "port": t.Port, "profile": prof, "interval_s": t.PollIntervalS,
		"show_position": !t.HidePosition, "show_identifiers": !t.HideIdentifiers,
		"community": cred(t.CommunityEnc), "v3_user": t.V3User, "v3_auth_proto": t.V3AuthProto,
		"v3_auth_pass": cred(t.V3AuthPassEnc), "v3_priv_proto": t.V3PrivProto, "v3_priv_pass": cred(t.V3PrivPassEnc),
	}}
}

func graphAudit(g store.Graph) map[string]any {
	return map[string]any{"slug": g.Slug, "type": g.Type, "server_ids": g.ServerIDs,
		"default_range": g.DefaultRange, "title": g.Title, "public": g.Public}
}

func objectID(kind string, id int64) string { return fmt.Sprintf("%s:%d", kind, id) }
