package secret_test

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/secret"
)

func newBox(t *testing.T, fill byte) *secret.Box {
	t.Helper()
	b, err := secret.New(bytes.Repeat([]byte{fill}, 32))
	require.NoError(t, err)
	return b
}

func TestSealOpenRoundTrip(t *testing.T) {
	b := newBox(t, 1)
	aad := secret.AAD(1, "auth_key")
	blob := b.Seal([]byte("hunter2"), aad)
	require.Equal(t, byte(0x01), blob[0])
	got, err := b.Open(blob, aad)
	require.NoError(t, err)
	assert.Equal(t, []byte("hunter2"), got)
}

func TestOpenRejectsWrongAAD(t *testing.T) {
	b := newBox(t, 1)
	blob := b.Seal([]byte("x"), secret.AAD(1, "auth_key"))
	_, err := b.Open(blob, secret.AAD(2, "auth_key"))
	require.ErrorIs(t, err, secret.ErrUndecryptable)
}

func TestOpenRejectsWrongKey(t *testing.T) {
	blob := newBox(t, 1).Seal([]byte("x"), nil)
	_, err := newBox(t, 2).Open(blob, nil)
	require.ErrorIs(t, err, secret.ErrUndecryptable)
}

func TestOpenRejectsTruncatedAndBadVersion(t *testing.T) {
	b := newBox(t, 1)
	blob := b.Seal([]byte("x"), nil)
	for _, bad := range [][]byte{nil, {0x01}, blob[:13], blob[:len(blob)-1]} {
		_, err := b.Open(bad, nil)
		require.ErrorIs(t, err, secret.ErrUndecryptable)
	}
	v := append([]byte{}, blob...)
	v[0] = 0x02
	_, err := b.Open(v, nil)
	require.ErrorIs(t, err, secret.ErrUndecryptable)
}

func TestNoncesDiffer(t *testing.T) {
	b := newBox(t, 1)
	assert.NotEqual(t, b.Seal([]byte("x"), nil), b.Seal([]byte("x"), nil))
}

func TestNewRejectsBadKeyLength(t *testing.T) {
	_, err := secret.New(make([]byte, 16))
	require.Error(t, err)
}

func TestAAD(t *testing.T) {
	assert.Equal(t, []byte("ticktrace/snmp_target/7/priv_key"), secret.AAD(7, "priv_key"))
	assert.Equal(t, []byte("ticktrace/device_api_target/7/password"), secret.AADFor("device_api_target", 7, "password"))
	// A value sealed for one table does not open as another's.
	b := newBox(t, 3)
	blob := b.Seal([]byte("pw"), secret.AADFor("device_api_target", 7, "password"))
	_, err := b.Open(blob, secret.AAD(7, "password"))
	assert.ErrorIs(t, err, secret.ErrUndecryptable)
}

func TestParseKey(t *testing.T) {
	raw := bytes.Repeat([]byte{0xab}, 32)
	for name, in := range map[string]string{
		"base64":    base64.StdEncoding.EncodeToString(raw),
		"hex":       hex.EncodeToString(raw),
		"padded ws": "  " + base64.StdEncoding.EncodeToString(raw) + "\n",
	} {
		got, err := secret.ParseKey(in)
		require.NoError(t, err, name)
		assert.Equal(t, raw, got, name)
	}
	for name, in := range map[string]string{
		"31 bytes b64": base64.StdEncoding.EncodeToString(make([]byte, 31)),
		"33 bytes b64": base64.StdEncoding.EncodeToString(make([]byte, 33)),
		"31 bytes hex": hex.EncodeToString(make([]byte, 31)),
		"33 bytes hex": hex.EncodeToString(make([]byte, 33)),
		"garbage":      "not-a-key-at-all",
		"empty":        "",
		"b64 no pad":   base64.RawStdEncoding.EncodeToString(raw),
	} {
		_, err := secret.ParseKey(in)
		require.Error(t, err, name)
		if in != "" {
			assert.NotContains(t, err.Error(), in, name)
		}
	}
}
