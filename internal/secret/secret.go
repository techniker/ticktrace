// Package secret encrypts stored credentials with AES-256-GCM.
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

const (
	keyLen    = 32
	versionV1 = byte(0x01)
	nonceLen  = 12
	errBadKey = "secret key must be 32 bytes as 44-char base64 or 64-char hex"
)

// ErrUndecryptable is returned by Open for any failure.
var ErrUndecryptable = errors.New("secret undecryptable")

// ParseKey decodes a 32-byte key from 44-char standard base64 or 64-char hex.
// The error never echoes the input.
func ParseKey(s string) ([]byte, error) {
	s = strings.TrimSpace(s)
	var key []byte
	switch len(s) {
	case 44:
		key, _ = base64.StdEncoding.DecodeString(s)
	case 64:
		key, _ = hex.DecodeString(s)
	}
	if len(key) != keyLen {
		return nil, errors.New(errBadKey)
	}
	return key, nil
}

// Box seals and opens secrets with AES-256-GCM.
type Box struct{ aead cipher.AEAD }

// New builds a Box from a 32-byte key.
func New(key []byte) (*Box, error) {
	if len(key) != keyLen {
		return nil, fmt.Errorf("secret key must be %d bytes", keyLen)
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	return &Box{aead: g}, nil
}

// Seal returns 0x01 || nonce || ciphertext+tag.
func (b *Box) Seal(plaintext, aad []byte) []byte {
	out := make([]byte, 1+nonceLen, 1+nonceLen+len(plaintext)+b.aead.Overhead())
	out[0] = versionV1
	if _, err := rand.Read(out[1 : 1+nonceLen]); err != nil {
		panic("secret: entropy source failed: " + err.Error())
	}
	return b.aead.Seal(out, out[1:1+nonceLen], plaintext, aad)
}

// Open reverses Seal; any failure yields ErrUndecryptable.
func (b *Box) Open(blob, aad []byte) ([]byte, error) {
	if len(blob) < 1+nonceLen+b.aead.Overhead() || blob[0] != versionV1 {
		return nil, ErrUndecryptable
	}
	pt, err := b.aead.Open(nil, blob[1:1+nonceLen], blob[1+nonceLen:], aad)
	if err != nil {
		return nil, ErrUndecryptable
	}
	return pt, nil
}

// AAD binds a ciphertext of an SNMP credential to its server and field.
func AAD(serverID int64, field string) []byte { return AADFor("snmp_target", serverID, field) }

// AADFor binds a ciphertext to its table, server and field, so a sealed
// value cannot be moved to another column, server or table.
func AADFor(table string, serverID int64, field string) []byte {
	return []byte(fmt.Sprintf("ticktrace/%s/%d/%s", table, serverID, field))
}
