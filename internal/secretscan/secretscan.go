// Package secretscan checks that no configured secret value appears in what
// the admin API returns: service views, HTTP response bodies, audit diffs
// and error texts. It backs TestNoSecretsInResponses. Only tests import it.
package secretscan

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// text renders v the way a client would see it: strings, bytes and raw
// JSON as they are, errors by their text, everything else as JSON.
func text(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []byte:
		return string(t)
	case json.RawMessage:
		return string(t)
	case error:
		return t.Error()
	case fmt.Stringer:
		// A Stringer may hide fields from %v; scan its JSON form too.
		b, _ := json.Marshal(v)
		return t.String() + "\n" + string(b)
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%+v", v)
	}
	return string(b)
}

// forms returns the spellings of s that can appear in a rendering: the raw
// value and its JSON string escaping (quotes, backslashes, <, >, & and
// control characters are escaped by encoding/json).
func forms(s string) []string {
	b, _ := json.Marshal(s)
	esc := string(b[1 : len(b)-1])
	if esc == s {
		return []string{s}
	}
	return []string{s, esc}
}

// Find returns the indexes of the secrets that appear in v. Empty secrets
// are ignored.
func Find(v any, secrets ...string) []int {
	t := text(v)
	var hits []int
	for i, s := range secrets {
		if s == "" {
			continue
		}
		for _, f := range forms(s) {
			if strings.Contains(t, f) {
				hits = append(hits, i)
				break
			}
		}
	}
	return hits
}

// AssertNone fails t when any secret appears in v. The failure names the
// secret by its position in the list, never by value.
func AssertNone(t testing.TB, v any, secrets ...string) {
	t.Helper()
	for _, i := range Find(v, secrets...) {
		t.Errorf("secretscan: secret #%d (of %d) appears in a %T", i, len(secrets), v)
	}
}
