package adminsvc

import (
	"encoding/json"
	"log/slog"
)

// Secret is a write-only input value (an SNMP community or passphrase, a
// password). The zero value means "not provided": an update keeps the
// stored secret. It decodes from a JSON string (null means not provided)
// and never encodes, prints or logs its value.
type Secret struct {
	v   string
	set bool
}

// NewSecret returns a provided secret.
func NewSecret(v string) Secret { return Secret{v: v, set: true} }

// Value returns the value and whether one was provided.
func (s Secret) Value() (string, bool) { return s.v, s.set }

const redacted = "<redacted>"

// String hides the value.
func (s Secret) String() string { return redacted }

// GoString hides the value from %#v.
func (s Secret) GoString() string { return redacted }

// LogValue hides the value from slog.
func (s Secret) LogValue() slog.Value { return slog.StringValue(redacted) }

// MarshalJSON never writes the value.
func (s Secret) MarshalJSON() ([]byte, error) {
	if !s.set {
		return []byte("null"), nil
	}
	return []byte(`"` + redacted + `"`), nil
}

// UnmarshalJSON accepts a string, or null for "not provided".
func (s *Secret) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		*s = Secret{}
		return nil
	}
	var v string
	if err := json.Unmarshal(b, &v); err != nil {
		return err
	}
	*s = NewSecret(v)
	return nil
}
