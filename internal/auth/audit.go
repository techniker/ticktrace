package auth

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
)

// RedactedValue stands in the audit diff for a secret value.
const RedactedValue = "<changed>"

// secretNameParts mark a field as secret by name, at any depth, whatever the
// caller passes: passwords and their hashes, TOTP seeds and codes, recovery
// codes, tokens and verifiers, SNMP credentials and keys. This deliberately
// over-redacts (a field named "key" is redacted too).
var secretNameParts = []string{"password", "passphrase", "pass", "phc", "totp", "recovery",
	"secret", "token", "verifier", "csrf", "community", "key", "otp", "seed"}

// secretSpec holds the caller's explicit secret fields: dotted paths
// ("snmp.community", "snmp.v3.auth_pass") match exactly that path, a name
// without a dot matches a key of that name at any depth.
type secretSpec struct {
	paths map[string]bool
	names map[string]bool
}

func newSecretSpec(fields []string) secretSpec {
	s := secretSpec{paths: map[string]bool{}, names: map[string]bool{}}
	for _, f := range fields {
		if strings.Contains(f, ".") {
			s.paths[f] = true
		} else {
			s.names[f] = true
		}
	}
	return s
}

// secret reports whether the value under key (at dotted path) is secret.
func (s secretSpec) secret(key, path string) bool {
	if s.paths[path] || s.names[key] {
		return true
	}
	n := strings.ToLower(key)
	for _, p := range secretNameParts {
		if strings.Contains(n, p) {
			return true
		}
	}
	return false
}

func join(path, key string) string {
	if path == "" {
		return key
	}
	return path + "." + key
}

// normalise turns v into plain JSON values (map[string]any, []any, string,
// json.Number, bool, nil) by a JSON round trip, so structs, typed maps and
// slices cannot hide fields from the redaction walk. Values JSON cannot
// encode are refused.
func normalise(v any) (any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, errors.New("auth: audit diff value is not JSON-encodable")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var out any
	if err := d.Decode(&out); err != nil {
		return nil, errors.New("auth: audit diff value is not JSON-encodable")
	}
	return out, nil
}

// redact returns a copy of v (plain JSON) with every value under a secret
// key replaced by RedactedValue, at any depth. Slice elements keep the path
// of their slice.
func (s secretSpec) redact(v any, path string) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, e := range t {
			p := join(path, k)
			if s.secret(k, p) {
				out[k] = RedactedValue
			} else {
				out[k] = s.redact(e, p)
			}
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, e := range t {
			out[i] = s.redact(e, path)
		}
		return out
	}
	return v
}

// diff compares two plain JSON maps under path, adding changes to out.
func (s secretSpec) diff(before, after map[string]any, path string, out map[string]any) {
	keys := map[string]bool{}
	for k := range before {
		keys[k] = true
	}
	for k := range after {
		keys[k] = true
	}
	for k := range keys {
		from, hadFrom := before[k]
		to, hadTo := after[k]
		if hadFrom == hadTo && reflect.DeepEqual(from, to) {
			continue
		}
		p := join(path, k)
		if s.secret(k, p) {
			out[k] = RedactedValue
			continue
		}
		fm, okF := from.(map[string]any)
		tm, okT := to.(map[string]any)
		if okF && okT {
			sub := map[string]any{}
			s.diff(fm, tm, p, sub)
			if len(sub) > 0 {
				out[k] = sub
			}
			continue
		}
		// A scalar change, a slice change, or a subtree added, removed or
		// replaced by another type: both sides are shown with every secret
		// inside them redacted.
		out[k] = map[string]any{"from": s.redact(from, p), "to": s.redact(to, p)}
	}
}

// AuditDiff returns the field diff of an admin mutation for audit_log.diff.
//
// Both sides are first normalised to plain JSON (numbers become
// json.Number); a value JSON cannot encode is an error. Then, recursively:
// an unchanged field is omitted; a changed field whose key is secret (listed
// in secretFields, or with a secret-looking name) appears only as
// RedactedValue; two nested objects are diffed field by field (a nested
// diff is an object of the same shape); any other change is
// {"from": old, "to": new} (nil for an added or removed field) with every
// secret inside either side replaced by RedactedValue. secretFields entries
// with a dot are paths from the top ("snmp.v3.auth_pass"), entries without
// a dot are key names matched at any depth. No secret value or hash ever
// reaches the result.
func AuditDiff(before, after map[string]any, secretFields ...string) (map[string]any, error) {
	nb, err := normalise(before)
	if err != nil {
		return nil, err
	}
	na, err := normalise(after)
	if err != nil {
		return nil, err
	}
	bm, _ := nb.(map[string]any) // nil map marshals to null: treat as empty
	am, _ := na.(map[string]any)
	out := map[string]any{}
	newSecretSpec(secretFields).diff(bm, am, "", out)
	return out, nil
}
