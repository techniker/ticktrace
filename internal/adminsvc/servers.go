package adminsvc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"

	"sixtopia.net/ticktrace/internal/adminval"
	"sixtopia.net/ticktrace/internal/secret"
	"sixtopia.net/ticktrace/internal/snmppoll"
	"sixtopia.net/ticktrace/internal/store"
)

// ServerStore is the repository subset the server and SNMP services use
// (implemented by *store.Store).
type ServerStore interface {
	ListServers(ctx context.Context) ([]store.Server, error)
	GetServer(ctx context.Context, id int64) (store.Server, bool, error)
	AddServer(ctx context.Context, s store.Server) (int64, error)
	// UpdateServer reports whether the update cleared the server's SNMP
	// credentials (a new host or port). check sees the
	// stored row under its lock and can refuse the update.
	UpdateServer(ctx context.Context, s store.Server, check func(cur store.Server) error) (snmpCleared bool, err error)
	// GetServerWithSNMP reads a server and its SNMP target in one snapshot.
	GetServerWithSNMP(ctx context.Context, id int64) (store.Server, *store.SNMPTarget, bool, error)
	RemoveServer(ctx context.Context, id int64) error
	SetEnabled(ctx context.Context, id int64, enabled bool) error
	ResetBackoff(ctx context.Context, id int64) (int, error)
	ListSNMPTargets(ctx context.Context) ([]store.SNMPTarget, error)
	GetSNMPTarget(ctx context.Context, serverID int64) (store.SNMPTarget, bool, error)
	// ModifySNMPTarget is a transactional read-modify-write of a server's
	// SNMP target (store.ModifySNMPTarget).
	ModifySNMPTarget(ctx context.Context, serverID int64, fn func(sv store.Server, prev *store.SNMPTarget) (store.SNMPTarget, error)) error
	RemoveSNMPTarget(ctx context.Context, serverID int64) error
}

// Servers manages monitored servers and their SNMP blocks.
type Servers struct {
	st  ServerStore
	box *secret.Box // seals SNMP credentials; nil refuses credential writes
}

// NewServers returns the server service. box is the AES-256-GCM box of
// TICKTRACE_SECRET_KEY.
func NewServers(st ServerStore, box *secret.Box) *Servers { return &Servers{st: st, box: box} }

// Limits are the optional operator limits; nil = none.
type Limits struct {
	OffsetNs   *int64 `json:"offset_ns"`
	RootDistNs *int64 `json:"root_dist_ns"`
	DelayNs    *int64 `json:"delay_ns"`
	TempC      *int64 `json:"temp_c"`
}

// LimitsInput is the input form of Limits.
type LimitsInput = Limits

// ServerInput is the full set of administrator-set server fields (create
// and update both replace all of them). Port 0 selects 123, IntervalS 0
// selects 64.
type ServerInput struct {
	Host        string      `json:"host"`
	Port        int         `json:"port"`
	Label       string      `json:"label"`
	Description string      `json:"description"`
	Enabled     bool        `json:"enabled"`
	Public      bool        `json:"public"`
	Reference   bool        `json:"reference"`
	IntervalS   int         `json:"interval_s"`
	Limits      LimitsInput `json:"limits"`
}

// ServerView is a server as the admin API shows it.
type ServerView struct {
	ID          int64  `json:"id"`
	Host        string `json:"host"`
	Port        uint16 `json:"port"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Enabled     bool   `json:"enabled"`
	Public      bool   `json:"public"`
	Reference   bool   `json:"reference"`
	IntervalS   int    `json:"interval_s"` // configured
	// EffectiveIntervalS is the probing interval in force: the RATE
	// back-off applied, and for the reference every epoch while it follows
	// the other servers.
	EffectiveIntervalS int       `json:"effective_interval_s"`
	BackoffMult        int       `json:"backoff_mult"`
	State              string    `json:"state"` // "active" or "refused"
	Limits             Limits    `json:"limits"`
	SNMP               *SNMPView `json:"snmp"` // nil: no SNMP block
	// Version identifies the administrator-set fields as they are stored.
	// An update must name the version it was based on (Servers.Update);
	// the KoD state and the SNMP block do not change it.
	Version string `json:"version"`
	// Notice tells the administrator about a side effect of the change
	// just made, e.g. NoticeSNMPClearedHost; "" otherwise.
	Notice string `json:"notice,omitempty"`
}

// Notices of Servers.Update when a new host or port cleared the SNMP
// credentials.
const (
	NoticeSNMPClearedHost = "SNMP credentials cleared: host changed"
	NoticeSNMPClearedPort = "SNMP credentials cleared: port changed"
	NoticeSNMPClearedBoth = "SNMP credentials cleared: host and port changed"
)

// versionOf is a fingerprint of the administrator-set fields of a
// stored server: equal fields, equal version. It is not a secret and not a
// counter; it only lets an update detect that the record changed since it
// was read.
func versionOf(s store.Server) string {
	p := func(v *int64) string {
		if v == nil {
			return "-"
		}
		return strconv.FormatInt(*v, 10)
	}
	h := sha256.New()
	// %q keeps field boundaries unambiguous.
	fmt.Fprintf(h, "%q %d %q %q %t %t %t %d %s %s %s %s", s.Host, s.Port, s.Label, s.Description, s.Enabled, s.Public,
		s.IsReference, s.IntervalS, p(s.Limits.OffsetNs), p(s.Limits.RootDistNs), p(s.Limits.DelayNs), p(s.Limits.TempC))
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// ErrVersion is the conflict of an update based on a stale read: the
// server was changed by someone else in the meantime.
var ErrVersion = &ConflictError{Msg: "the server was changed in the meantime; reload it and apply the change again"}

func limitsOf(l store.Limits) Limits {
	return Limits{OffsetNs: l.OffsetNs, RootDistNs: l.RootDistNs, DelayNs: l.DelayNs, TempC: l.TempC}
}

func viewOf(s store.Server, follows bool, t *store.SNMPTarget) ServerView {
	v := ServerView{
		ID: s.ID, Host: s.Host, Port: s.Port, Label: s.Label, Description: s.Description, Enabled: s.Enabled,
		Public: s.Public, Reference: s.IsReference, IntervalS: s.IntervalS,
		EffectiveIntervalS: s.EffectiveIntervalS(follows), BackoffMult: s.BackoffMult, State: s.State,
		Limits: limitsOf(s.Limits), Version: versionOf(s),
	}
	if t != nil {
		sv := snmpViewOf(*t)
		v.SNMP = &sv
	}
	return v
}

// auditMap is the server's configuration for the audit diff: the
// administrator-set fields and the KoD state (changed by enable and RATE
// reset), with the SNMP block's credentials as markers. replaced marks the
// credentials written by this change.
func (v ServerView) auditMap(replaced map[string]bool) map[string]any {
	m := map[string]any{
		"host": v.Host, "port": v.Port, "label": v.Label, "description": v.Description, "enabled": v.Enabled,
		"public": v.Public, "reference": v.Reference, "interval_s": v.IntervalS, "backoff_mult": v.BackoffMult,
		"state": v.State,
		"limits": map[string]any{"offset_ns": v.Limits.OffsetNs, "root_dist_ns": v.Limits.RootDistNs,
			"delay_ns": v.Limits.DelayNs, "temp_c": v.Limits.TempC},
		"snmp": nil,
	}
	if v.SNMP != nil {
		m["snmp"] = v.SNMP.auditMap(replaced)
	}
	return m
}

// load returns the view of server id, or ErrNotFound.
func (s *Servers) load(ctx context.Context, id int64) (ServerView, error) {
	sv, ok, err := s.st.GetServer(ctx, id)
	if err != nil {
		return ServerView{}, err
	}
	if !ok {
		return ServerView{}, ErrNotFound
	}
	follows := true
	if sv.IsReference {
		all, err := s.st.ListServers(ctx)
		if err != nil {
			return ServerView{}, err
		}
		follows = store.FollowsOthers(all)
	}
	t, has, err := s.st.GetSNMPTarget(ctx, id)
	if err != nil {
		return ServerView{}, err
	}
	var tp *store.SNMPTarget
	if has {
		tp = &t
	}
	return viewOf(sv, follows, tp), nil
}

// List returns every server with its SNMP block, ordered by id.
func (s *Servers) List(ctx context.Context) ([]ServerView, error) {
	all, err := s.st.ListServers(ctx)
	if err != nil {
		return nil, err
	}
	targets, err := s.st.ListSNMPTargets(ctx)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]*store.SNMPTarget, len(targets))
	for i := range targets {
		byID[targets[i].ServerID] = &targets[i]
	}
	follows := store.FollowsOthers(all)
	out := make([]ServerView, 0, len(all))
	for _, sv := range all {
		out = append(out, viewOf(sv, follows, byID[sv.ID]))
	}
	return out, nil
}

// Get returns one server, or ErrNotFound.
func (s *Servers) Get(ctx context.Context, id int64) (ServerView, error) { return s.load(ctx, id) }

// validServer checks in and returns the store form (without id and KoD
// state). Every invalid field is reported (adminval.Errors), not only the
// first.
func validServer(in ServerInput) (store.Server, error) {
	host, hostErr := adminval.Host(in.Host)
	p := in.Port
	if p == 0 {
		p = 123
	}
	port, portErr := adminval.Port(p)
	label, labelErr := adminval.Label(in.Label)
	desc, descErr := adminval.Description(in.Description)
	iv := in.IntervalS
	if iv == 0 {
		iv = 64
	}
	iv, ivErr := adminval.IntervalS(iv)
	l := in.Limits
	limErr := adminval.Limits(l.OffsetNs, l.RootDistNs, l.DelayNs, l.TempC)
	if err := adminval.Join(hostErr, portErr, labelErr, descErr, ivErr, limErr); err != nil {
		return store.Server{}, err
	}
	return store.Server{
		Host: host, Port: port, Label: label, Description: desc, Enabled: in.Enabled, Public: in.Public,
		IsReference: in.Reference, IntervalS: iv,
		Limits: store.Limits{OffsetNs: l.OffsetNs, RootDistNs: l.RootDistNs, DelayNs: l.DelayNs, TempC: l.TempC},
	}, nil
}

// conflict maps the store's uniqueness errors to *ConflictError.
func conflict(err error) error {
	switch {
	case errors.Is(err, store.ErrReferenceExists):
		return &ConflictError{Msg: "a reference server already exists; clear its reference flag first"}
	case errors.Is(err, store.ErrServerExists):
		return &ConflictError{Msg: "a server with this host and port already exists"}
	}
	return notFound(err)
}

// Create adds a server.
func (s *Servers) Create(ctx context.Context, in ServerInput) (ServerView, Change, error) {
	sv, err := validServer(in)
	if err != nil {
		return ServerView{}, Change{}, err
	}
	sv.BackoffMult = 1
	id, err := s.st.AddServer(ctx, sv)
	if err != nil {
		return ServerView{}, Change{}, conflict(err)
	}
	v, err := s.load(ctx, id)
	if err != nil {
		return ServerView{}, Change{}, err
	}
	return v, Change{Before: map[string]any{}, After: v.auditMap(nil)}, nil
}

// Update replaces the administrator-set fields of server id. A new host or
// port resets the KoD state; enabling a disabled server lifts a refusal
// (see store.UpdateServer).
//
// A new host or port also clears the server's SNMP credentials:
// they are write-only and were entered for the old address, so
// they must not be sent to a new one. The sealed values are removed and
// the SNMP block is disabled, in the same transaction as the update,
// until credentials are entered again. The view's Notice says so, and the
// audit change marks the cleared credentials (the diff shows "<changed>").
//
// version is the ServerView.Version the change is based on. If the stored
// record no longer has it, nothing is changed and the error is ErrVersion:
// in is a complete record built from an earlier read, and writing it would
// undo what someone else changed since. The comparison happens under the
// row lock of the update itself. "" skips the check (the CLI's own,
// single-operator use).
func (s *Servers) Update(ctx context.Context, id int64, in ServerInput, version string) (ServerView, Change, error) {
	sv, err := validServer(in)
	if err != nil {
		return ServerView{}, Change{}, err
	}
	before, err := s.load(ctx, id)
	if err != nil {
		return ServerView{}, Change{}, err
	}
	sv.ID = id
	var check func(store.Server) error
	if version != "" {
		check = func(cur store.Server) error {
			if versionOf(cur) != version {
				return ErrVersion
			}
			return nil
		}
	}
	cleared, err := s.st.UpdateServer(ctx, sv, check)
	if err != nil {
		return ServerView{}, Change{}, conflict(err)
	}
	after, err := s.load(ctx, id)
	if err != nil {
		return ServerView{}, Change{}, err
	}
	var replaced map[string]bool
	if cleared {
		replaced = map[string]bool{}
		if before.SNMP != nil {
			for field, state := range map[string]string{snmppoll.FieldCommunity: before.SNMP.Community,
				snmppoll.FieldV3AuthPass: before.SNMP.V3AuthPass, snmppoll.FieldV3PrivPass: before.SNMP.V3PrivPass} {
				if state == CredSet {
					replaced[field] = true
				}
			}
		}
		hostMoved, portMoved := before.Host != after.Host, before.Port != after.Port
		switch {
		case hostMoved && portMoved:
			after.Notice = NoticeSNMPClearedBoth
		case portMoved:
			after.Notice = NoticeSNMPClearedPort
		default:
			after.Notice = NoticeSNMPClearedHost
		}
	}
	return after, Change{Before: before.auditMap(nil), After: after.auditMap(replaced)}, nil
}

// SetEnabled turns monitoring of a server on or off. Enabling lifts a
// DENY/RSTR refusal (probing resumes only when the admin re-enables).
func (s *Servers) SetEnabled(ctx context.Context, id int64, enabled bool) (ServerView, Change, error) {
	return s.mutate(ctx, id, func() error { return s.st.SetEnabled(ctx, id, enabled) })
}

// ResetRate sets the server's RATE back-off multiplier to 1.
// The collector reads it at the next epoch; nothing else of the scheduler
// is touched. The change (backoff_mult from → 1) goes to the audit log.
func (s *Servers) ResetRate(ctx context.Context, id int64) (ServerView, Change, error) {
	return s.mutate(ctx, id, func() error {
		_, err := s.st.ResetBackoff(ctx, id)
		return err
	})
}

// mutate runs fn between two loads of server id.
func (s *Servers) mutate(ctx context.Context, id int64, fn func() error) (ServerView, Change, error) {
	before, err := s.load(ctx, id)
	if err != nil {
		return ServerView{}, Change{}, err
	}
	if err := fn(); err != nil {
		return ServerView{}, Change{}, notFound(err)
	}
	after, err := s.load(ctx, id)
	if err != nil {
		return ServerView{}, Change{}, err
	}
	return after, Change{Before: before.auditMap(nil), After: after.auditMap(nil)}, nil
}

// Delete removes a server and, by cascade, its SNMP block and measurements.
func (s *Servers) Delete(ctx context.Context, id int64) (Change, error) {
	before, err := s.load(ctx, id)
	if err != nil {
		return Change{}, err
	}
	if err := s.st.RemoveServer(ctx, id); err != nil {
		return Change{}, notFound(err)
	}
	return Change{Before: before.auditMap(nil), After: map[string]any{}}, nil
}

// SNMPInput is the SNMP block of a server. Credentials are write-only: a
// Secret left unset keeps the stored value, as long as the version stays
// the same. Switching version requires the new version's credentials and
// drops the old ones. Port 0 selects 161, IntervalS 0 selects 60, Profile
// "" selects auto.
type SNMPInput struct {
	Enabled         bool   `json:"enabled"`
	Version         string `json:"version"` // "2c" or "3"
	Port            int    `json:"port"`
	Profile         string `json:"profile"` // auto, ltng, mbgos, lt
	IntervalS       int    `json:"interval_s"`
	ShowPosition    bool   `json:"show_position"`
	ShowIdentifiers bool   `json:"show_identifiers"`
	Community       Secret `json:"community"`
	V3User          string `json:"v3_user"`
	V3AuthProto     string `json:"v3_auth_proto"` // SHA224, SHA256, SHA384, SHA512
	V3AuthPass      Secret `json:"v3_auth_pass"`
	V3PrivProto     string `json:"v3_priv_proto"` // AES, AES192, AES256
	V3PrivPass      Secret `json:"v3_priv_pass"`
}

// SNMPView is the SNMP block as the admin API shows it. Credentials appear
// only as CredSet or CredNotSet.
type SNMPView struct {
	Enabled         bool   `json:"enabled"`
	Version         string `json:"version"`
	Port            int    `json:"port"`
	Profile         string `json:"profile"` // the override, or "auto"
	DetectedProfile string `json:"detected_profile"`
	IntervalS       int    `json:"interval_s"`
	ShowPosition    bool   `json:"show_position"`
	ShowIdentifiers bool   `json:"show_identifiers"`
	Community       string `json:"community"`
	V3User          string `json:"v3_user"`
	V3AuthProto     string `json:"v3_auth_proto"`
	V3AuthPass      string `json:"v3_auth_pass"`
	V3PrivProto     string `json:"v3_priv_proto"`
	V3PrivPass      string `json:"v3_priv_pass"`
	LastOK          string `json:"last_ok"`       // RFC 3339, "" never
	LastError       string `json:"last_error"`    // scrubbed by the poller
	LastErrorAt     string `json:"last_error_at"` // RFC 3339, "" none
}

func snmpViewOf(t store.SNMPTarget) SNMPView {
	prof := t.ProfileOverride
	if prof == "" {
		prof = "auto"
	}
	return SNMPView{
		Enabled: t.Enabled, Version: t.Version, Port: t.Port, Profile: prof, DetectedProfile: t.DetectedProfile,
		IntervalS: t.PollIntervalS, ShowPosition: !t.HidePosition, ShowIdentifiers: !t.HideIdentifiers,
		Community: credState(t.CommunityEnc), V3User: t.V3User, V3AuthProto: t.V3AuthProto,
		V3AuthPass: credState(t.V3AuthPassEnc), V3PrivProto: t.V3PrivProto, V3PrivPass: credState(t.V3PrivPassEnc),
		LastOK: timeString(t.LastOKNs), LastError: t.LastError, LastErrorAt: timeString(t.LastErrorNs),
	}
}

// auditMap is the SNMP configuration for the audit diff. Credentials are
// markers; a credential replaced by this change reads "replaced", so the
// diff records that it changed (as auth.RedactedValue) even when it was
// set before and after.
func (v SNMPView) auditMap(replaced map[string]bool) map[string]any {
	cred := func(field, state string) string {
		if replaced[field] {
			return credReplaced
		}
		return state
	}
	return map[string]any{
		"enabled": v.Enabled, "version": v.Version, "port": v.Port, "profile": v.Profile, "interval_s": v.IntervalS,
		"show_position": v.ShowPosition, "show_identifiers": v.ShowIdentifiers,
		"community": cred(snmppoll.FieldCommunity, v.Community), "v3_user": v.V3User, "v3_auth_proto": v.V3AuthProto,
		"v3_auth_pass": cred(snmppoll.FieldV3AuthPass, v.V3AuthPass), "v3_priv_proto": v.V3PrivProto,
		"v3_priv_pass": cred(snmppoll.FieldV3PrivPass, v.V3PrivPass),
	}
}

// SetSNMP creates or replaces the SNMP block of server id. Credentials are
// sealed with the secret box (AAD bound to server and field, as the poller
// opens them) before they reach the store; the plaintext is dropped. The
// stored block is read, checked against and replaced in one transaction
// (store.ModifySNMPTarget), so two concurrent changes, or a change racing
// a host change that clears the credentials, cannot write back a stale
// copy.
//
// serverVersion is the ServerView.Version of the server the credentials
// were entered for. If the stored server no longer has it (its host was
// changed meanwhile, say), nothing is stored and the error is ErrVersion:
// credentials are never saved against a server record the administrator
// did not see. The comparison happens under the same row lock. "" skips
// the check.
func (s *Servers) SetSNMP(ctx context.Context, id int64, in SNMPInput, serverVersion string) (ServerView, Change, error) {
	before, err := s.load(ctx, id)
	if err != nil {
		return ServerView{}, Change{}, err
	}
	var replaced map[string]bool
	err = s.st.ModifySNMPTarget(ctx, id, func(sv store.Server, prev *store.SNMPTarget) (store.SNMPTarget, error) {
		replaced = map[string]bool{} // the transaction may run this again
		if serverVersion != "" && versionOf(sv) != serverVersion {
			return store.SNMPTarget{}, ErrVersion
		}
		t, plain, err := validSNMP(id, in, prev)
		if err != nil {
			return t, err
		}
		if len(plain) > 0 && s.box == nil {
			return t, ErrNoSecretKey
		}
		for field, v := range plain {
			blob := s.box.Seal([]byte(v), secret.AAD(id, field))
			switch field {
			case snmppoll.FieldCommunity:
				t.CommunityEnc = blob
			case snmppoll.FieldV3AuthPass:
				t.V3AuthPassEnc = blob
			case snmppoll.FieldV3PrivPass:
				t.V3PrivPassEnc = blob
			}
			replaced[field] = true
		}
		// A credential dropped by a version switch also counts as changed.
		if prev != nil {
			if len(prev.CommunityEnc) > 0 && len(t.CommunityEnc) == 0 {
				replaced[snmppoll.FieldCommunity] = true
			}
			if len(prev.V3AuthPassEnc) > 0 && len(t.V3AuthPassEnc) == 0 {
				replaced[snmppoll.FieldV3AuthPass] = true
			}
			if len(prev.V3PrivPassEnc) > 0 && len(t.V3PrivPassEnc) == 0 {
				replaced[snmppoll.FieldV3PrivPass] = true
			}
		}
		return t, nil
	})
	if err != nil {
		return ServerView{}, Change{}, notFound(err)
	}
	after, err := s.load(ctx, id)
	if err != nil {
		return ServerView{}, Change{}, err
	}
	return after, Change{Before: before.auditMap(nil), After: after.auditMap(replaced)}, nil
}

// RemoveSNMP deletes the SNMP block of server id (measurements are kept).
func (s *Servers) RemoveSNMP(ctx context.Context, id int64) (ServerView, Change, error) {
	before, err := s.load(ctx, id)
	if err != nil {
		return ServerView{}, Change{}, err
	}
	if before.SNMP == nil {
		return ServerView{}, Change{}, ErrNotFound
	}
	if err := s.st.RemoveSNMPTarget(ctx, id); err != nil {
		return ServerView{}, Change{}, notFound(err)
	}
	after, err := s.load(ctx, id)
	if err != nil {
		return ServerView{}, Change{}, err
	}
	return after, Change{Before: before.auditMap(nil), After: after.auditMap(nil)}, nil
}
