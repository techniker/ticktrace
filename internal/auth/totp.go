package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"

	"sixtopia.net/ticktrace/internal/secret"
)

// TOTP parameters (RFC 6238 with RFC 4226 HOTP): HMAC-SHA-1, a 30 s step
// from T0 = 0, 6 digits and a 20-byte (HMAC-SHA-1 output length) secret.
const (
	TOTPPeriod    = 30
	TOTPDigits    = 6
	TOTPSecretLen = 20
)

var pow10 = [...]uint32{1, 10, 100, 1000, 10000, 100000, 1000000, 10000000, 100000000}

// hotp is RFC 4226 §5.3: HMAC-SHA-1 over the big-endian 8-byte counter,
// dynamic truncation, modulo 10^digits, zero-padded.
func hotp(key []byte, counter uint64, digits int) string {
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], counter)
	m := hmac.New(sha1.New, key)
	m.Write(msg[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	bin := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	s := strconv.FormatUint(uint64(bin%pow10[digits]), 10)
	return strings.Repeat("0", digits-len(s)) + s
}

// TOTPStep returns the RFC 6238 time step of t: floor(unix / 30).
func TOTPStep(t time.Time) int64 {
	u := t.Unix()
	s := u / TOTPPeriod
	if u%TOTPPeriod < 0 {
		s--
	}
	return s
}

// isCode reports whether c is exactly TOTPDigits ASCII digits.
func isCode(c string) bool {
	if len(c) != TOTPDigits {
		return false
	}
	for i := 0; i < len(c); i++ {
		if c[i] < '0' || c[i] > '9' {
			return false
		}
	}
	return true
}

// VerifyTOTP checks code against the current time step of now and the one
// before it (at most one step of network delay, RFC 6238 §5.2). A step at or
// before lastStep (the last accepted step stored for the user; 0 when none)
// is never accepted, so a code cannot be replayed. On success it returns the
// matched step, which the caller must store as the new last accepted step
// atomically (UPDATE ... WHERE totp_last_step < step) before treating the
// login as successful. Both candidates are always computed and compared in
// constant time.
func VerifyTOTP(key []byte, code string, now time.Time, lastStep int64) (int64, bool) {
	if len(key) != TOTPSecretLen || !isCode(code) {
		return 0, false
	}
	cur := TOTPStep(now)
	matched := int64(0)
	ok := false
	for _, s := range [2]int64{cur, cur - 1} {
		if s < 0 {
			continue
		}
		eq := subtle.ConstantTimeCompare([]byte(hotp(key, uint64(s), TOTPDigits)), []byte(code)) == 1
		if eq && s > lastStep && !ok {
			matched, ok = s, true
		}
	}
	return matched, ok
}

// NewTOTPSecret returns a fresh random 20-byte secret.
func NewTOTPSecret() ([]byte, error) {
	k := make([]byte, TOTPSecretLen)
	if _, err := rand.Read(k); err != nil {
		return nil, errors.New("auth: entropy source failed")
	}
	return k, nil
}

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// EncodeTOTPSecret returns the secret in base32 without padding, as used in
// the otpauth URI and for manual entry.
func EncodeTOTPSecret(key []byte) string { return b32.EncodeToString(key) }

// DecodeTOTPSecret decodes an unpadded base32 secret (either case) of
// exactly TOTPSecretLen bytes. Whitespace of any kind is refused explicitly,
// because the base32 decoder would otherwise skip CR and LF silently, and
// so is padding. The error does not echo the input.
func DecodeTOTPSecret(s string) ([]byte, error) {
	bad := errors.New("auth: TOTP secret must be 32 base32 characters (20 bytes)")
	if strings.ContainsFunc(s, unicode.IsSpace) || strings.Contains(s, "=") {
		return nil, bad
	}
	k, err := b32.DecodeString(strings.ToUpper(s))
	if err != nil || len(k) != TOTPSecretLen {
		return nil, bad
	}
	return k, nil
}

// uriEscape percent-encodes s for the otpauth URI (spaces as %20, as in the
// Key-Uri-Format examples).
func uriEscape(s string) string { return strings.ReplaceAll(url.QueryEscape(s), "+", "%20") }

// OTPAuthURI builds the provisioning URI documented in the Google
// Authenticator wiki "Key Uri Format":
//
//	otpauth://totp/<issuer>:<account>?secret=<base32>&issuer=<issuer>&algorithm=SHA1&digits=6&period=30
//
// The label carries the issuer prefix and the issuer parameter repeats it,
// as the wiki recommends; neither may contain a colon. The secret is
// unpadded base32. The URI contains the secret: hand it only to the
// enrolling user, once.
func OTPAuthURI(issuer, account string, key []byte) (string, error) {
	if issuer == "" || account == "" || strings.Contains(issuer, ":") || strings.Contains(account, ":") {
		return "", errors.New("auth: issuer and account must be non-empty and contain no colon")
	}
	if len(key) != TOTPSecretLen {
		return "", errors.New("auth: TOTP secret must be 20 bytes")
	}
	return "otpauth://totp/" + uriEscape(issuer) + ":" + uriEscape(account) +
		"?secret=" + EncodeTOTPSecret(key) + "&issuer=" + uriEscape(issuer) +
		"&algorithm=SHA1&digits=" + strconv.Itoa(TOTPDigits) + "&period=" + strconv.Itoa(TOTPPeriod), nil
}

// TOTPSeedAAD binds an encrypted TOTP seed to its user row and field, so a
// ciphertext copied to another user (or field) does not decrypt.
func TOTPSeedAAD(userID int64) []byte {
	return []byte("ticktrace/admin_user/" + strconv.FormatInt(userID, 10) + "/totp")
}

// SealTOTPSecret encrypts a seed for admin_user.totp_enc with the secret box.
func SealTOTPSecret(box *secret.Box, userID int64, key []byte) []byte {
	return box.Seal(key, TOTPSeedAAD(userID))
}

// OpenTOTPSecret decrypts admin_user.totp_enc. Any failure, including a
// seed of the wrong length, yields secret.ErrUndecryptable.
func OpenTOTPSecret(box *secret.Box, userID int64, blob []byte) ([]byte, error) {
	k, err := box.Open(blob, TOTPSeedAAD(userID))
	if err != nil {
		return nil, err
	}
	if len(k) != TOTPSecretLen {
		clear(k)
		return nil, secret.ErrUndecryptable
	}
	return k, nil
}

// TOTPPendingAAD binds the sealed seed of an unconfirmed enrolment
// (admin_user.totp_pending_enc) to its user row; it differs from the active
// seed's AAD, so a pending blob can never be opened as an active seed.
func TOTPPendingAAD(userID int64) []byte {
	return []byte("ticktrace/admin_user/" + strconv.FormatInt(userID, 10) + "/totp_pending")
}

// SealTOTPPending encrypts the seed of a started enrolment.
func SealTOTPPending(box *secret.Box, userID int64, key []byte) []byte {
	return box.Seal(key, TOTPPendingAAD(userID))
}

// OpenTOTPPending decrypts admin_user.totp_pending_enc; any failure,
// including a seed of the wrong length, yields secret.ErrUndecryptable.
func OpenTOTPPending(box *secret.Box, userID int64, blob []byte) ([]byte, error) {
	k, err := box.Open(blob, TOTPPendingAAD(userID))
	if err != nil {
		return nil, err
	}
	if len(k) != TOTPSecretLen {
		clear(k)
		return nil, secret.ErrUndecryptable
	}
	return k, nil
}
