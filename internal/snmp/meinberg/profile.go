package meinberg

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"sixtopia.net/ticktrace/internal/snmp"
)

// Profile selects which Meinberg MIB a device is polled with.
type Profile string

const (
	ProfileLTNG  Profile = "ltng"
	ProfileMbgOS Profile = "mbgos"
	ProfileLT    Profile = "lt"
)

const (
	oidSysDescr    = "1.3.6.1.2.1.1.1.0"
	oidSysObjectID = "1.3.6.1.2.1.1.2.0"

	rootLTNG  = "1.3.6.1.4.1.5597.30"
	rootMbgOS = "1.3.6.1.4.1.5597.7"
	rootLT    = "1.3.6.1.4.1.5597.3"
)

// trimArcs drops the last n arcs of a dotted OID. The generated constants
// cover scalars and table columns only, so walk roots for tables and groups
// are derived from a column OID by removing the column (and entry) arcs.
func trimArcs(oid string, n int) string {
	for ; n > 0; n-- {
		oid = oid[:strings.LastIndexByte(oid, '.')]
	}
	return oid
}

// instance returns the scalar instance OID (suffix .0) of a scalar object.
func instance(oid string) string { return oid + ".0" }

// Detect picks the profile from sysObjectID (a root OID or anything below
// it). When sysObjectID is not a Meinberg profile root (for example a
// generic net-snmp value), it probes one scalar per profile in the order
// ltng, mbgos, lt; the first that is not noSuch wins.
func Detect(ctx context.Context, s snmp.Session) (Profile, error) {
	vbs, err := s.Get(ctx, []string{oidSysObjectID})
	if err != nil {
		return "", err
	}
	if len(vbs) == 1 && vbs[0].Type == snmp.VBOID {
		id := vbs[0].Str
		for _, c := range []struct {
			root string
			p    Profile
		}{{rootLTNG, ProfileLTNG}, {rootMbgOS, ProfileMbgOS}, {rootLT, ProfileLT}} {
			if id == c.root || strings.HasPrefix(id, c.root+".") {
				return c.p, nil
			}
		}
	}
	for _, c := range []struct {
		oid string
		p   Profile
	}{
		{instance(OIDMbgLtNgFirmwareVersion), ProfileLTNG},
		{instance(OIDMbgOsNtpSysStateStratum), ProfileMbgOS},
		{instance(OIDMbgLtFirmwareVersion), ProfileLT},
	} {
		vbs, err := s.Get(ctx, []string{c.oid})
		if err != nil {
			return "", err
		}
		if len(vbs) == 1 && vbs[0].Type != snmp.VBNoSuch {
			return c.p, nil
		}
	}
	return "", errors.New("meinberg: device is not a recognised Meinberg SNMP profile")
}

// Poll is the raw result of one collection round.
type Poll struct {
	Profile Profile
	// AtNs is the monitor time (UnixNano of the injected clock) taken right
	// after the scalar request returned. The request counter, subagent
	// uptime and CC StartedAt are in that same request and share it.
	AtNs   int64
	Values []Value
}

// Collect polls the objects of profile p.
func Collect(ctx context.Context, s snmp.Session, p Profile, now func() time.Time) (Poll, error) {
	switch p {
	case ProfileLTNG:
		return collectLTNG(ctx, s, now)
	case ProfileMbgOS:
		return collectMbgOS(ctx, s, now)
	case ProfileLT:
		return collectLT(ctx, s, now)
	}
	return Poll{}, fmt.Errorf("meinberg: unknown profile %q", p)
}

func decodeAll(dst []Value, vbs []snmp.VarBind) []Value {
	for _, vb := range vbs {
		dst = append(dst, Decode(vb))
	}
	return dst
}

// walkAll walks every root and appends the decoded values.
func walkAll(ctx context.Context, s snmp.Session, poll *Poll, roots []string) error {
	for _, r := range roots {
		vbs, err := s.Walk(ctx, r)
		if err != nil {
			return fmt.Errorf("meinberg: walk %s: %w", r, err)
		}
		poll.Values = decodeAll(poll.Values, vbs)
	}
	return nil
}

// view indexes a Poll's values by raw OID for the snapshot builders.
type view map[string]Value

func newView(vals []Value) view {
	v := make(view, len(vals))
	for _, x := range vals {
		v[x.Raw.OID] = x
	}
	return v
}

// at returns the value of column/scalar oid at index idx ("0" for scalars).
func (v view) at(oid, idx string) (Value, bool) {
	x, ok := v[oid+"."+idx]
	if !ok || x.Raw.Type == snmp.VBNoSuch {
		return Value{}, false
	}
	return x, true
}

func (v view) str(oid, idx string) *string {
	if x, ok := v.at(oid, idx); ok {
		return x.Str
	}
	return nil
}

// strNA is str for objects whose MIB DEFVAL is the literal "n/a"; that
// value means "no data" and is returned as nil.
func (v view) strNA(oid, idx string) *string {
	if s := v.str(oid, idx); s != nil && *s != "n/a" {
		return s
	}
	return nil
}

// i64Above is i64 for objects whose MIB DEFVAL is a "no data" sentinel: a
// value below min is returned as nil.
func (v view) i64Above(oid, idx string, min int64) *int64 {
	if n := v.i64(oid, idx); n != nil && *n >= min {
		return n
	}
	return nil
}

func (v view) i64(oid, idx string) *int64 {
	x, ok := v.at(oid, idx)
	if !ok {
		return nil
	}
	if x.Int != nil {
		return x.Int
	}
	if x.Uint != nil && *x.Uint <= 1<<63-1 {
		i := int64(*x.Uint)
		return &i
	}
	return nil
}

func (v view) u64(oid, idx string) *uint64 {
	x, ok := v.at(oid, idx)
	if !ok {
		return nil
	}
	if x.Uint != nil {
		return x.Uint
	}
	if x.Int != nil && *x.Int >= 0 {
		u := uint64(*x.Int)
		return &u
	}
	return nil
}

// label is the enum label of oid at idx, "" when absent or not an enum.
func (v view) label(oid, idx string) string {
	if x, ok := v.at(oid, idx); ok {
		return x.Label
	}
	return ""
}

// indexes returns the sorted integer row indexes present in the given
// columns (single-arc indexes only).
func (v view) indexes(cols ...string) []int64 {
	seen := map[int64]bool{}
	for _, c := range cols {
		for oid, x := range v {
			if x.Raw.Type == snmp.VBNoSuch || !strings.HasPrefix(oid, c+".") {
				continue
			}
			if n, err := strconv.ParseInt(oid[len(c)+1:], 10, 64); err == nil {
				seen[n] = true
			}
		}
	}
	out := make([]int64, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func idxStr(n int64) string { return strconv.FormatInt(n, 10) }
