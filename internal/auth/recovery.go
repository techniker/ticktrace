package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"strings"
)

// Recovery codes: 10 single-use codes of 120 random bits each (NIST and
// ASVS 6.5.2: at 112 bits or more a plain SHA-256 is an adequate stored
// form). A code is shown as 24 base32 characters in six groups of four,
// for example "ABCD-EFGH-IJKL-MNOP-QRST-UVWX".
const (
	RecoveryCodeCount = 10
	RecoveryCodeBytes = 15
)

const recoveryCodeChars = RecoveryCodeBytes * 8 / 5 // 24, no padding

// ErrMalformedRecoveryCode is returned for input that cannot be a recovery
// code. It does not echo the input.
var ErrMalformedRecoveryCode = errors.New("auth: malformed recovery code")

func formatRecoveryCode(raw []byte) string {
	s := b32.EncodeToString(raw)
	var b strings.Builder
	for i := 0; i < len(s); i += 4 {
		if i > 0 {
			b.WriteByte('-')
		}
		b.WriteString(s[i : i+4])
	}
	return b.String()
}

// NewRecoveryCodes returns RecoveryCodeCount fresh codes for display and
// their SHA-256 hashes for storage, index for index. Only the hashes may be
// stored; the codes are shown once.
func NewRecoveryCodes() (codes []string, hashes [][]byte, err error) {
	seen := map[string]bool{}
	for len(codes) < RecoveryCodeCount {
		raw := make([]byte, RecoveryCodeBytes)
		if _, err := rand.Read(raw); err != nil {
			return nil, nil, errors.New("auth: entropy source failed")
		}
		c := formatRecoveryCode(raw)
		if seen[c] {
			continue
		}
		seen[c] = true
		h := sha256.Sum256(raw)
		codes = append(codes, c)
		hashes = append(hashes, h[:])
	}
	return codes, hashes, nil
}

// HashRecoveryCode normalises a typed code (case, hyphens and spaces are
// ignored) and returns the SHA-256 of its 15 bytes, the stored form.
func HashRecoveryCode(input string) ([]byte, error) {
	if len(input) > 4*recoveryCodeChars {
		return nil, ErrMalformedRecoveryCode
	}
	s := strings.Map(func(r rune) rune {
		switch {
		case r == '-' || r == ' ':
			return -1
		case r >= 'a' && r <= 'z':
			return r - 'a' + 'A'
		}
		return r
	}, input)
	if len(s) != recoveryCodeChars {
		return nil, ErrMalformedRecoveryCode
	}
	raw, err := b32.DecodeString(s) // 24 chars are exactly 120 bits: no trailing bits to canonicalise
	if err != nil || len(raw) != RecoveryCodeBytes {
		return nil, ErrMalformedRecoveryCode
	}
	h := sha256.Sum256(raw)
	return h[:], nil
}
