package auth

import (
	"crypto/sha256"
	"encoding/base32"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

var codeFormat = regexp.MustCompile(`^[A-Z2-7]{4}(-[A-Z2-7]{4}){5}$`)

func TestRecoveryCodeParameters(t *testing.T) {
	require.Equal(t, 10, RecoveryCodeCount)
	require.GreaterOrEqual(t, RecoveryCodeBytes*8, 112, "at least 112 bits per code")
}

func TestNewRecoveryCodes(t *testing.T) {
	codes, hashes, err := NewRecoveryCodes()
	require.NoError(t, err)
	require.Len(t, codes, RecoveryCodeCount)
	require.Len(t, hashes, RecoveryCodeCount)
	seen := map[string]bool{}
	for i, c := range codes {
		require.Regexp(t, codeFormat, c)
		require.False(t, seen[c], "codes are distinct")
		seen[c] = true
		raw, err := base32.StdEncoding.DecodeString(strings.ReplaceAll(c, "-", ""))
		require.NoError(t, err)
		require.Len(t, raw, RecoveryCodeBytes)
		want := sha256.Sum256(raw)
		require.Equal(t, want[:], hashes[i], "stored as SHA-256 of the code's bytes")
		got, err := HashRecoveryCode(c)
		require.NoError(t, err)
		require.Equal(t, hashes[i], got)
	}
	again, _, err := NewRecoveryCodes()
	require.NoError(t, err)
	require.NotEqual(t, codes, again)
}

func TestHashRecoveryCodeNormalises(t *testing.T) {
	codes, hashes, err := NewRecoveryCodes()
	require.NoError(t, err)
	c := codes[0]
	for _, typed := range []string{
		strings.ToLower(c),
		strings.ReplaceAll(c, "-", ""),
		strings.ReplaceAll(c, "-", " "),
		"  " + c + "  ",
	} {
		got, err := HashRecoveryCode(typed)
		require.NoError(t, err, typed)
		require.Equal(t, hashes[0], got, typed)
	}
}

func TestHashRecoveryCodeRejectsMalformed(t *testing.T) {
	codes, _, err := NewRecoveryCodes()
	require.NoError(t, err)
	c := codes[0]
	for _, bad := range []string{
		"",
		c[:len(c)-1],
		c + "A",
		strings.Replace(c, c[:1], "1", 1), // '1' is not in the base32 alphabet
		c[:len(c)-4] + "AAA=",
		"ÄBCD-EFGH-IJKL-MNOP-QRST-UVWX",
		strings.Repeat("A", 4096),
	} {
		_, err := HashRecoveryCode(bad)
		require.ErrorIs(t, err, ErrMalformedRecoveryCode, "%q", bad)
		if bad != "" {
			require.NotContains(t, err.Error(), bad)
		}
	}
}
