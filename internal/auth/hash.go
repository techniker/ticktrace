// Package auth holds the admin area's credential primitives: argon2id
// password hashing, the password policy, TOTP, recovery codes and the
// audit-log diff helper. Nothing in this package logs, and no error it
// returns contains a password, code, seed or stored hash.
package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Params are the argon2id cost parameters and output sizes.
type Params struct {
	Memory  uint32 // KiB
	Time    uint32 // passes
	Threads uint8  // lanes
	SaltLen uint32 // bytes
	KeyLen  uint32 // bytes
}

// DefaultParams is RFC 9106 §4's second recommended option: argon2id,
// m = 64 MiB, t = 3, p = 4, a 128-bit salt and a 256-bit tag.
var DefaultParams = Params{Memory: 64 * 1024, Time: 3, Threads: 4, SaltLen: 16, KeyLen: 32}

// MaxConcurrentHashes bounds the hash computations running at once, so that
// login attempts cannot exhaust memory (4 x 64 MiB at the default params).
const MaxConcurrentHashes = 4

// Bounds the parser accepts. The minimums are this package's policy (a
// 128-bit salt and tag at least). The cost maximums are set relative to
// DefaultParams (4x memory, about 5x time, 4x lanes), so a tampered stored
// hash cannot turn one verification into a memory or CPU exhaustion: at the
// semaphore's 4 concurrent computations the worst case is 1 GiB.
const (
	minSaltLen = 16
	maxSaltLen = 48 // C2SP Argon2 encoding
	minKeyLen  = 16
	maxKeyLen  = 64         // C2SP Argon2 encoding
	maxMemory  = 256 * 1024 // KiB = 256 MiB
	maxTime    = 16
	maxThreads = 16
)

// ErrMalformedHash is returned for a stored hash that is not a PHC string
// this package accepts. It never includes the offending value.
var ErrMalformedHash = errors.New("auth: malformed password hash")

// PHC is a decoded argon2id PHC string (C2SP phc-strings, Argon2 encoding).
type PHC struct {
	Params Params // SaltLen and KeyLen follow len(Salt) and len(Key)
	Salt   []byte
	Key    []byte
}

var b64 = base64.RawStdEncoding.Strict()

// String encodes p as $argon2id$v=19$m=<m>,t=<t>,p=<p>$<salt>$<hash>, with
// standard base64 without padding.
func (p PHC) String() string {
	var b strings.Builder
	b.WriteString("$argon2id$v=19$m=")
	b.WriteString(strconv.FormatUint(uint64(p.Params.Memory), 10))
	b.WriteString(",t=")
	b.WriteString(strconv.FormatUint(uint64(p.Params.Time), 10))
	b.WriteString(",p=")
	b.WriteString(strconv.FormatUint(uint64(p.Params.Threads), 10))
	b.WriteByte('$')
	b.WriteString(b64.EncodeToString(p.Salt))
	b.WriteByte('$')
	b.WriteString(b64.EncodeToString(p.Key))
	return b.String()
}

// parseDec parses a canonical decimal: digits only, no sign, no leading zero.
func parseDec(s string, max uint64) (uint64, bool) {
	if s == "" || len(s) > 10 || (len(s) > 1 && s[0] == '0') {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil || v > max {
		return 0, false
	}
	return v, true
}

// decodeB64 decodes canonical unpadded standard base64: the strict decoder
// rejects non-zero trailing bits, and the re-encoding check rejects anything
// else that would not round-trip (padding, other alphabets, whitespace).
func decodeB64(s string) ([]byte, bool) {
	if s == "" {
		return nil, false
	}
	v, err := b64.DecodeString(s)
	if err != nil || b64.EncodeToString(v) != s {
		return nil, false
	}
	return v, true
}

// ParsePHC strictly decodes an argon2id PHC string: version 19 only, exactly
// the parameters m, t, p in that order (no keyid or data), canonical decimal
// values within bounds, canonical unpadded base64, a 16 to 48 byte salt and
// a 16 to 64 byte hash.
func ParsePHC(s string) (PHC, error) {
	f := strings.Split(s, "$")
	if len(f) != 6 || f[0] != "" || f[1] != "argon2id" || f[2] != "v=19" {
		return PHC{}, ErrMalformedHash
	}
	kv := strings.Split(f[3], ",")
	if len(kv) != 3 || !strings.HasPrefix(kv[0], "m=") || !strings.HasPrefix(kv[1], "t=") || !strings.HasPrefix(kv[2], "p=") {
		return PHC{}, ErrMalformedHash
	}
	p, okP := parseDec(kv[2][2:], maxThreads)
	t, okT := parseDec(kv[1][2:], maxTime)
	m, okM := parseDec(kv[0][2:], maxMemory)
	if !okP || !okT || !okM || p < 1 || t < 1 || m < 8*p {
		return PHC{}, ErrMalformedHash
	}
	salt, ok := decodeB64(f[4])
	if !ok || len(salt) < minSaltLen || len(salt) > maxSaltLen {
		return PHC{}, ErrMalformedHash
	}
	key, ok := decodeB64(f[5])
	if !ok || len(key) < minKeyLen || len(key) > maxKeyLen {
		return PHC{}, ErrMalformedHash
	}
	return PHC{
		Params: Params{Memory: uint32(m), Time: uint32(t), Threads: uint8(p),
			SaltLen: uint32(len(salt)), KeyLen: uint32(len(key))},
		Salt: salt, Key: key,
	}, nil
}

// weaker reports whether stored is weaker than cur in any dimension.
func (stored Params) weaker(cur Params) bool {
	return stored.Memory < cur.Memory || stored.Time < cur.Time || stored.Threads < cur.Threads ||
		stored.SaltLen < cur.SaltLen || stored.KeyLen < cur.KeyLen
}

func argon2idKDF(pw, salt []byte, p Params) []byte {
	return argon2.IDKey(pw, salt, p.Time, p.Memory, p.Threads, p.KeyLen)
}

// Hasher hashes and verifies passwords with argon2id, running at most a
// fixed number of computations at once.
type Hasher struct {
	params Params
	sem    chan struct{}
	kdf    func(pw, salt []byte, p Params) []byte // replaced in tests
	dummy  PHC
}

// NewHasher returns a Hasher producing hashes with p and running at most
// maxConcurrent computations at once (at least 1).
func NewHasher(p Params, maxConcurrent int) *Hasher {
	if maxConcurrent < 1 {
		maxConcurrent = 1
	}
	return &Hasher{
		params: p,
		sem:    make(chan struct{}, maxConcurrent),
		kdf:    argon2idKDF,
		// A fixed, well-formed hash with the current parameters, verified
		// against for unknown users so their timing matches a real check.
		dummy: PHC{Params: p, Salt: make([]byte, p.SaltLen), Key: make([]byte, p.KeyLen)},
	}
}

// compute runs the KDF under the semaphore. Waiting honours ctx; a started
// computation runs to completion (argon2 cannot be interrupted).
func (h *Hasher) compute(ctx context.Context, pw, salt []byte, p Params) ([]byte, error) {
	select {
	case h.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	defer func() { <-h.sem }()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return h.kdf(pw, salt, p), nil
}

// Hash normalises password (NFC, see NormalizePassword) and returns its
// argon2id PHC string with a fresh random salt. It does not apply the
// password policy; call CheckPassword first when setting a password.
func (h *Hasher) Hash(ctx context.Context, password string) (string, error) {
	pw, err := NormalizePassword(password)
	if err != nil {
		return "", err
	}
	salt := make([]byte, h.params.SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", errors.New("auth: entropy source failed")
	}
	key, err := h.compute(ctx, []byte(pw), salt, h.params)
	if err != nil {
		return "", err
	}
	return PHC{Params: h.params, Salt: salt, Key: key}.String(), nil
}

// Verify reports whether password matches the stored PHC string, comparing
// in constant time. rehash is true when the password matched and the stored
// parameters are weaker than the Hasher's, so the caller should store a new
// hash. A malformed stored hash yields ErrMalformedHash; a password over the
// byte limit or not valid UTF-8 yields the policy error without hashing.
func (h *Hasher) Verify(ctx context.Context, encoded, password string) (ok, rehash bool, err error) {
	pw, err := NormalizePassword(password)
	if err != nil {
		return false, false, err
	}
	stored, err := ParsePHC(encoded)
	if err != nil {
		return false, false, err
	}
	key, err := h.compute(ctx, []byte(pw), stored.Salt, stored.Params)
	if err != nil {
		return false, false, err
	}
	ok = subtle.ConstantTimeCompare(key, stored.Key) == 1
	clear(key)
	if !ok {
		return false, false, nil
	}
	return true, stored.Params.weaker(h.params), nil
}

// DummyVerify runs one hash computation with the current parameters and
// discards the result. Call it for an unknown user so that the response
// time does not reveal whether the account exists. Like Verify, it returns
// the policy error without hashing for a password over the byte limit or
// not valid UTF-8, so both paths take the same time for such input too.
func (h *Hasher) DummyVerify(ctx context.Context, password string) error {
	pw, err := NormalizePassword(password)
	if err != nil {
		return err
	}
	key, err := h.compute(ctx, []byte(pw), h.dummy.Salt, h.dummy.Params)
	if err != nil {
		return err
	}
	_ = subtle.ConstantTimeCompare(key, h.dummy.Key)
	clear(key)
	return nil
}

// VerifyLogin is Verify for the login path, where response time must not
// depend on the stored value. Every outcome costs at least one hash at the
// Hasher's current parameters:
//   - a malformed stored hash runs DummyVerify and then returns
//     ErrMalformedHash (so a corrupted row is not faster than a real check);
//   - a stored hash with weaker (legacy) parameters is verified and then
//     DummyVerify runs as well, so a cheap legacy hash is not faster than a
//     current one (the caller re-hashes on success, see rehash);
//   - a current hash costs exactly one computation.
//
// Together with DummyVerify for unknown users, an attacker cannot tell
// unknown, corrupted, legacy and current accounts apart by timing. Input
// over the byte limit or not valid UTF-8 fails before any hashing on every
// path, Verify and DummyVerify alike.
func (h *Hasher) VerifyLogin(ctx context.Context, encoded, password string) (ok, rehash bool, err error) {
	if _, err := NormalizePassword(password); err != nil {
		return false, false, err
	}
	stored, perr := ParsePHC(encoded)
	if perr != nil {
		if err := h.DummyVerify(ctx, password); err != nil {
			return false, false, err
		}
		return false, false, perr
	}
	ok, rehash, err = h.Verify(ctx, encoded, password)
	if err != nil {
		return false, false, err
	}
	if stored.Params.weaker(h.params) {
		if err := h.DummyVerify(ctx, password); err != nil {
			return false, false, err
		}
	}
	return ok, rehash, nil
}

// NeedsRehash reports whether encoded should be replaced: it is malformed,
// or its parameters are weaker than the Hasher's in any dimension.
func (h *Hasher) NeedsRehash(encoded string) bool {
	stored, err := ParsePHC(encoded)
	if err != nil {
		return true
	}
	return stored.Params.weaker(h.params)
}
