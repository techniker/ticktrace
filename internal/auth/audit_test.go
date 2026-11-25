package auth

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func diffJSON(t *testing.T, before, after map[string]any, secret ...string) (map[string]any, string) {
	t.Helper()
	d, err := AuditDiff(before, after, secret...)
	require.NoError(t, err)
	js, err := json.Marshal(d)
	require.NoError(t, err)
	return d, string(js)
}

func TestAuditDiffRedactsSecrets(t *testing.T) {
	before := map[string]any{
		"label": "old", "host": "ntp.example", "port": 123,
		"community": "public-old", "auth_pass": "hunter2-old", "notes": "same",
	}
	after := map[string]any{
		"label": "new", "host": "ntp.example", "port": 124,
		"community": "public-new", "auth_pass": "hunter2-old", "notes": "same",
		"priv_pass": "fresh-secret",
	}
	d, js := diffJSON(t, before, after, "community", "auth_pass", "priv_pass")
	require.Equal(t, map[string]any{
		"label":     map[string]any{"from": "old", "to": "new"},
		"port":      map[string]any{"from": json.Number("123"), "to": json.Number("124")},
		"community": RedactedValue,
		"priv_pass": RedactedValue,
	}, d)
	// An unchanged secret leaves no trace at all.
	_, has := d["auth_pass"]
	require.False(t, has)
	require.Equal(t, "<changed>", RedactedValue)
	for _, s := range []string{"public-old", "public-new", "hunter2-old", "fresh-secret"} {
		require.NotContains(t, js, s)
	}
}

// Fields with well-known secret names are redacted even when the caller
// forgets to list them.
func TestAuditDiffRedactsKnownSecretNames(t *testing.T) {
	before := map[string]any{"password": "a", "phc": "$argon2id$x", "totp_enc": []byte{1}, "token": "t1", "secret_key": "k1"}
	after := map[string]any{"password": "b", "phc": "$argon2id$y", "totp_enc": []byte{2}, "token": "t2", "secret_key": "k2"}
	d, js := diffJSON(t, before, after)
	for k := range before {
		require.Equal(t, RedactedValue, d[k], k)
	}
	for _, s := range []string{"argon2id", "t1", "t2", "k1", "k2"} {
		require.NotContains(t, js, s)
	}
}

func TestAuditDiffAddedAndRemovedFields(t *testing.T) {
	d, _ := diffJSON(t, map[string]any{"gone": 1}, map[string]any{"new": "x"})
	require.Equal(t, map[string]any{
		"gone": map[string]any{"from": json.Number("1"), "to": nil},
		"new":  map[string]any{"from": nil, "to": "x"},
	}, d)
	d, _ = diffJSON(t, map[string]any{"a": []int{1}}, map[string]any{"a": []int{1}})
	require.Empty(t, d)
}

// Secrets nested inside non-secret fields are redacted at any depth.
func TestAuditDiffNestedSecrets(t *testing.T) {
	before := map[string]any{
		"label": "a",
		"snmp": map[string]any{
			"community": "comm-OLD-1", "port": 161,
			"v3":     map[string]any{"user": "u1", "auth_pass": "auth-OLD-2", "level": "authPriv"},
			"opaque": "opq-OLD-3",
		},
	}
	after := map[string]any{
		"label": "b",
		"snmp": map[string]any{
			"community": "comm-NEW-1", "port": 1161,
			"v3":     map[string]any{"user": "u2", "auth_pass": "auth-NEW-2", "level": "authPriv"},
			"opaque": "opq-NEW-3",
		},
	}
	// "snmp.opaque" has no secret-looking name: only the explicit dotted path marks it.
	d, js := diffJSON(t, before, after, "snmp.opaque")
	require.Equal(t, map[string]any{
		"label": map[string]any{"from": "a", "to": "b"},
		"snmp": map[string]any{
			"community": RedactedValue,
			"port":      map[string]any{"from": json.Number("161"), "to": json.Number("1161")},
			"opaque":    RedactedValue,
			"v3": map[string]any{
				"user":      map[string]any{"from": "u1", "to": "u2"},
				"auth_pass": RedactedValue,
			},
		},
	}, d)
	for _, s := range []string{"comm-", "auth-OLD", "auth-NEW", "opq-"} {
		require.NotContains(t, js, s)
	}
	// The dotted path matches only that path, not the same name elsewhere.
	d, js = diffJSON(t, map[string]any{"opaque": "x1"}, map[string]any{"opaque": "x2"}, "snmp.opaque")
	require.Contains(t, js, "x1")
	require.Contains(t, js, "x2")
	require.NotEqual(t, RedactedValue, d["opaque"])
}

// Whole subtrees that are added, removed, replaced or inside slices are
// shown with their secrets redacted.
func TestAuditDiffSubtreesAndSlices(t *testing.T) {
	before := map[string]any{
		"targets": []any{
			map[string]any{"host": "h1", "community": "slice-SECRET-1"},
		},
		"snmp": nil,
	}
	after := map[string]any{
		"targets": []any{
			map[string]any{"host": "h1", "community": "slice-SECRET-1"},
			map[string]any{"host": "h2", "community": "slice-SECRET-2", "nested": []any{map[string]any{"token": "tok-SECRET-3"}}},
		},
		"snmp":  map[string]any{"community": "added-SECRET-4", "version": "2c"},
		"extra": map[string]any{"opaque": "path-SECRET-5"},
	}
	_, js := diffJSON(t, before, after, "extra.opaque")
	for _, s := range []string{"slice-SECRET", "tok-SECRET", "added-SECRET", "path-SECRET"} {
		require.NotContains(t, js, s)
	}
	// The non-secret changes stay visible.
	for _, s := range []string{`"h2"`, `"2c"`, `"targets"`, `"snmp"`, `"extra"`} {
		require.Contains(t, js, s)
	}
}

type snmpCfg struct {
	Host      string `json:"host"`
	Community string `json:"community"`
	Inner     struct {
		AuthPass string `json:"auth_pass"`
	} `json:"inner"`
}

// Structs are normalised through JSON, so their fields go through the walk;
// values JSON cannot encode are refused.
func TestAuditDiffStructsAndUnencodable(t *testing.T) {
	var a, b snmpCfg
	a.Host, a.Community, a.Inner.AuthPass = "h1", "struct-SECRET-1", "struct-SECRET-2"
	b.Host, b.Community, b.Inner.AuthPass = "h2", "struct-SECRET-3", "struct-SECRET-4"
	_, js := diffJSON(t, map[string]any{"cfg": a}, map[string]any{"cfg": b})
	require.NotContains(t, js, "struct-SECRET")
	require.Contains(t, js, `"h2"`)

	_, err := AuditDiff(map[string]any{"c": make(chan int)}, nil)
	require.Error(t, err)
	_, err = AuditDiff(nil, map[string]any{"f": math.NaN()})
	require.Error(t, err)
}
