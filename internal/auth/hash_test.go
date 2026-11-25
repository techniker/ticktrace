package auth

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/argon2"
)

// fastParams keeps the unit tests quick; DefaultParams is checked separately.
var fastParams = Params{Memory: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}

func TestDefaultParamsMatchThePlan(t *testing.T) {
	// m = 64 MiB, t = 3, p = 4, 16-byte salt, 32-byte tag (RFC 9106 second option).
	require.Equal(t, Params{Memory: 65536, Time: 3, Threads: 4, SaltLen: 16, KeyLen: 32}, DefaultParams)
	require.Equal(t, 4, MaxConcurrentHashes)
}

func TestHashVerifyRoundTripDefaultParams(t *testing.T) {
	h := NewHasher(DefaultParams, MaxConcurrentHashes)
	ctx := context.Background()
	phc, err := h.Hash(ctx, "correct horse battery staple")
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(phc, "$argon2id$v=19$m=65536,t=3,p=4$"), phc)
	parts := strings.Split(phc, "$")
	require.Len(t, parts, 6)
	require.Len(t, parts[4], 22) // 16 bytes, unpadded base64
	require.Len(t, parts[5], 43) // 32 bytes, unpadded base64

	ok, rehash, err := h.Verify(ctx, phc, "correct horse battery staple")
	require.NoError(t, err)
	require.True(t, ok)
	require.False(t, rehash)
	ok, _, err = h.Verify(ctx, phc, "correct horse battery stapl")
	require.NoError(t, err)
	require.False(t, ok)
}

// A PHC string built from an independent argon2.IDKey call verifies, so the
// encoding and the parameter order agree with the library.
func TestVerifyMatchesIndependentArgon2(t *testing.T) {
	salt := []byte("0123456789abcdef")
	key := argon2.IDKey([]byte("password"), salt, 2, 64, 1, 32)
	phc := PHC{Params: Params{Memory: 64, Time: 2, Threads: 1, SaltLen: 16, KeyLen: 32}, Salt: salt, Key: key}.String()
	require.Equal(t, "$argon2id$v=19$m=64,t=2,p=1$MDEyMzQ1Njc4OWFiY2RlZg$", phc[:len("$argon2id$v=19$m=64,t=2,p=1$MDEyMzQ1Njc4OWFiY2RlZg$")])
	h := NewHasher(fastParams, 1)
	ok, rehash, err := h.Verify(context.Background(), phc, "password")
	require.NoError(t, err)
	require.True(t, ok)
	require.False(t, rehash, "stored t=2 is stronger than the current t=1")
}

func TestSaltIsRandom(t *testing.T) {
	h := NewHasher(fastParams, 4)
	a, err := h.Hash(context.Background(), "same password here")
	require.NoError(t, err)
	b, err := h.Hash(context.Background(), "same password here")
	require.NoError(t, err)
	require.NotEqual(t, a, b)
}

func TestHashNormalisesNFC(t *testing.T) {
	h := NewHasher(fastParams, 1)
	ctx := context.Background()
	composed := "café au lait, bitte sehr" // é as one code point
	decomposed := "café au lait, bitte sehr"
	phc, err := h.Hash(ctx, composed)
	require.NoError(t, err)
	ok, _, err := h.Verify(ctx, phc, decomposed)
	require.NoError(t, err)
	require.True(t, ok, "NFC: both spellings are the same password")
}

func TestHashRejectsOverlongAndInvalidInput(t *testing.T) {
	h := NewHasher(fastParams, 1)
	ctx := context.Background()
	_, err := h.Hash(ctx, strings.Repeat("a", MaxPasswordBytes+1))
	require.ErrorIs(t, err, ErrPasswordTooLong)
	_, err = h.Hash(ctx, "abc\xffdef")
	require.ErrorIs(t, err, ErrPasswordEncoding)
	phc, err := h.Hash(ctx, "whatever password 1")
	require.NoError(t, err)
	ok, _, err := h.Verify(ctx, phc, strings.Repeat("a", MaxPasswordBytes+1))
	require.ErrorIs(t, err, ErrPasswordTooLong)
	require.False(t, ok)
}

func TestNeedsRehash(t *testing.T) {
	cur := DefaultParams
	mk := func(p Params) string {
		return PHC{Params: p, Salt: make([]byte, p.SaltLen), Key: make([]byte, p.KeyLen)}.String()
	}
	h := NewHasher(cur, 1)
	require.False(t, h.NeedsRehash(mk(cur)))
	weaker := []Params{
		{Memory: 19456, Time: 3, Threads: 4, SaltLen: 16, KeyLen: 32},
		{Memory: 65536, Time: 2, Threads: 4, SaltLen: 16, KeyLen: 32},
		{Memory: 65536, Time: 3, Threads: 1, SaltLen: 16, KeyLen: 32},
		{Memory: 65536, Time: 3, Threads: 4, SaltLen: 16, KeyLen: 16},
	}
	for _, p := range weaker {
		require.True(t, h.NeedsRehash(mk(p)), "%+v", p)
	}
	stronger := Params{Memory: 131072, Time: 4, Threads: 4, SaltLen: 32, KeyLen: 64}
	require.False(t, h.NeedsRehash(mk(stronger)))
	require.True(t, h.NeedsRehash("garbage"), "unparseable hashes are replaced on next login")
}

func TestVerifyReportsRehash(t *testing.T) {
	ctx := context.Background()
	old := NewHasher(fastParams, 1)
	phc, err := old.Hash(ctx, "a long enough password")
	require.NoError(t, err)
	cur := NewHasher(Params{Memory: 128, Time: 2, Threads: 1, SaltLen: 16, KeyLen: 32}, 1)
	ok, rehash, err := cur.Verify(ctx, phc, "a long enough password")
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, rehash)
	// A wrong password never asks for a rehash.
	ok, rehash, err = cur.Verify(ctx, phc, "a wrong password, sorry")
	require.NoError(t, err)
	require.False(t, ok)
	require.False(t, rehash)
}

func TestParsePHCRoundTrip(t *testing.T) {
	const s = "$argon2id$v=19$m=65536,t=2,p=1$gZiV/M1gPc22ElAH/Jh1Hw$CWOrkoo7oJBQ/iyh7uJ0LO2aLEfrHwTWllSAxT0zRno"
	p, err := ParsePHC(s) // the C2SP example
	require.NoError(t, err)
	require.Equal(t, Params{Memory: 65536, Time: 2, Threads: 1, SaltLen: 16, KeyLen: 32}, p.Params)
	require.Equal(t, s, p.String())
}

func TestParsePHCStrict(t *testing.T) {
	const salt = "gZiV/M1gPc22ElAH/Jh1Hw"
	const key = "CWOrkoo7oJBQ/iyh7uJ0LO2aLEfrHwTWllSAxT0zRno"
	good := "$argon2id$v=19$m=65536,t=2,p=1$" + salt + "$" + key
	_, err := ParsePHC(good)
	require.NoError(t, err)
	bad := map[string]string{
		"empty":            "",
		"argon2i":          "$argon2i$v=19$m=65536,t=2,p=1$" + salt + "$" + key,
		"argon2d":          "$argon2d$v=19$m=65536,t=2,p=1$" + salt + "$" + key,
		"no version":       "$argon2id$m=65536,t=2,p=1$" + salt + "$" + key,
		"version 16":       "$argon2id$v=16$m=65536,t=2,p=1$" + salt + "$" + key,
		"version leading0": "$argon2id$v=019$m=65536,t=2,p=1$" + salt + "$" + key,
		"param order":      "$argon2id$v=19$t=2,m=65536,p=1$" + salt + "$" + key,
		"unknown param":    "$argon2id$v=19$m=65536,t=2,p=1,x=1$" + salt + "$" + key,
		"keyid":            "$argon2id$v=19$m=65536,t=2,p=1,keyid=abc$" + salt + "$" + key,
		"missing p":        "$argon2id$v=19$m=65536,t=2$" + salt + "$" + key,
		"leading zero":     "$argon2id$v=19$m=065536,t=2,p=1$" + salt + "$" + key,
		"plus sign":        "$argon2id$v=19$m=+65536,t=2,p=1$" + salt + "$" + key,
		"t zero":           "$argon2id$v=19$m=65536,t=0,p=1$" + salt + "$" + key,
		"p zero":           "$argon2id$v=19$m=65536,t=2,p=0$" + salt + "$" + key,
		"p 256":            "$argon2id$v=19$m=65536,t=2,p=256$" + salt + "$" + key,
		"m below 8p":       "$argon2id$v=19$m=7,t=2,p=1$" + salt + "$" + key,
		"m too large":      "$argon2id$v=19$m=4294967296,t=2,p=1$" + salt + "$" + key,
		"m above cap":      "$argon2id$v=19$m=4194304,t=2,p=1$" + salt + "$" + key,
		"t above cap":      "$argon2id$v=19$m=65536,t=1000,p=1$" + salt + "$" + key,
		"no hash":          "$argon2id$v=19$m=65536,t=2,p=1$" + salt,
		"empty hash":       "$argon2id$v=19$m=65536,t=2,p=1$" + salt + "$",
		"extra field":      good + "$x",
		"padded salt":      "$argon2id$v=19$m=65536,t=2,p=1$" + salt + "==$" + key,
		"padded hash":      "$argon2id$v=19$m=65536,t=2,p=1$" + salt + "$" + key + "=",
		"urlsafe b64":      "$argon2id$v=19$m=65536,t=2,p=1$gZiV_M1gPc22ElAH_Jh1Hw$" + key,
		"noncanonical":     "$argon2id$v=19$m=65536,t=2,p=1$gZiV/M1gPc22ElAH/Jh1Hx$" + key,
		"short salt":       "$argon2id$v=19$m=65536,t=2,p=1$AAAAAAAAAAA$" + key,
		"short hash":       "$argon2id$v=19$m=65536,t=2,p=1$" + salt + "$AAAAAAAAAAAAAAAAAAAA",
		"long hash":        "$argon2id$v=19$m=65536,t=2,p=1$" + salt + "$" + strings.Repeat("A", 88),
		"whitespace":       good + "\n",
		"space in params":  "$argon2id$v=19$m=65536, t=2,p=1$" + salt + "$" + key,
	}
	for name, s := range bad {
		_, err := ParsePHC(s)
		require.Error(t, err, name)
		require.ErrorIs(t, err, ErrMalformedHash, name)
	}
}

func TestVerifyMalformedHashIsError(t *testing.T) {
	h := NewHasher(fastParams, 1)
	ok, rehash, err := h.Verify(context.Background(), "$argon2id$v=19$garbage", "pw pw pw pw pw pw")
	require.ErrorIs(t, err, ErrMalformedHash)
	require.False(t, ok)
	require.False(t, rehash)
	require.NotContains(t, err.Error(), "garbage", "the stored value is not echoed")
}

func TestHasherLimitsConcurrency(t *testing.T) {
	h := NewHasher(fastParams, 4)
	var cur, peak atomic.Int32
	release := make(chan struct{})
	h.kdf = func(pw, salt []byte, p Params) []byte {
		n := cur.Add(1)
		for {
			old := peak.Load()
			if n <= old || peak.CompareAndSwap(old, n) {
				break
			}
		}
		<-release
		cur.Add(-1)
		return make([]byte, p.KeyLen)
	}
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = h.Hash(context.Background(), "x password y z w")
		}()
	}
	require.Eventually(t, func() bool { return cur.Load() == 4 }, 2*time.Second, time.Millisecond)
	time.Sleep(20 * time.Millisecond)
	require.Equal(t, int32(4), cur.Load())
	close(release)
	wg.Wait()
	require.Equal(t, int32(4), peak.Load())
}

func TestHasherWaitHonoursContext(t *testing.T) {
	h := NewHasher(fastParams, 1)
	block := make(chan struct{})
	h.kdf = func(pw, salt []byte, p Params) []byte { <-block; return make([]byte, p.KeyLen) }
	go func() { _, _ = h.Hash(context.Background(), "first one waiting") }()
	time.Sleep(10 * time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := h.Hash(ctx, "second, will time out")
	require.True(t, errors.Is(err, context.DeadlineExceeded), "%v", err)
	_, _, err = h.Verify(ctx, PHC{Params: fastParams, Salt: make([]byte, 16), Key: make([]byte, 32)}.String(), "pw")
	require.True(t, errors.Is(err, context.DeadlineExceeded), "%v", err)
	close(block)
}

func TestDummyVerifyTakesAHash(t *testing.T) {
	h := NewHasher(fastParams, 1)
	var calls atomic.Int32
	h.kdf = func(pw, salt []byte, p Params) []byte { calls.Add(1); return make([]byte, p.KeyLen) }
	require.NoError(t, h.DummyVerify(context.Background(), "anything"))
	require.Equal(t, int32(1), calls.Load())
	// Over-long input fails before hashing on both paths (known and unknown
	// user), so neither is distinguishable by time.
	long := strings.Repeat("a", MaxPasswordBytes+1)
	require.ErrorIs(t, h.DummyVerify(context.Background(), long), ErrPasswordTooLong)
	_, _, err := h.Verify(context.Background(), h.dummy.String(), long)
	require.ErrorIs(t, err, ErrPasswordTooLong)
	require.Equal(t, int32(1), calls.Load())
}

// The argon2id v=19 vector of the reference implementation
// (P-H-C/phc-winner-argon2, src/test.c): password "password", salt
// "somesalt", t=2, m=65536, p=1. Its 8-byte salt is below this package's
// 16-byte minimum, so the KDF and the hash encoding are checked directly.
func TestKDFReferenceVector(t *testing.T) {
	p := Params{Memory: 65536, Time: 2, Threads: 1, SaltLen: 8, KeyLen: 32}
	key := argon2idKDF([]byte("password"), []byte("somesalt"), p)
	require.Equal(t, "09316115d5cf24ed5a15a31a3ba326e5cf32edc24702987c02b6566f61913cf7", hex.EncodeToString(key))
	require.Equal(t, "$argon2id$v=19$m=65536,t=2,p=1$c29tZXNhbHQ$CTFhFdXPJO1aFaMaO6Mm5c8y7cJHAph8ArZWb2GRPPc",
		PHC{Params: p, Salt: []byte("somesalt"), Key: key}.String())
}

// The cost caps are relative to DefaultParams: m <= 256 MiB, t <= 16, p <= 16.
func TestParsePHCCostCaps(t *testing.T) {
	const tail = "$gZiV/M1gPc22ElAH/Jh1Hw$CWOrkoo7oJBQ/iyh7uJ0LO2aLEfrHwTWllSAxT0zRno"
	ok := []string{"m=262144,t=3,p=4", "m=65536,t=16,p=4", "m=65536,t=3,p=16", "m=262144,t=16,p=16"}
	for _, c := range ok {
		_, err := ParsePHC("$argon2id$v=19$" + c + tail)
		require.NoError(t, err, c)
	}
	bad := []string{"m=262145,t=3,p=4", "m=65536,t=17,p=4", "m=65536,t=3,p=17", "m=127,t=1,p=16"}
	for _, c := range bad {
		_, err := ParsePHC("$argon2id$v=19$" + c + tail)
		require.ErrorIs(t, err, ErrMalformedHash, c)
	}
	require.LessOrEqual(t, uint32(maxMemory), 4*DefaultParams.Memory)
	require.LessOrEqual(t, uint32(maxThreads), 4*uint32(DefaultParams.Threads))
}

// VerifyLogin: malformed and legacy stored hashes cost at least one hash at
// the current parameters; a current hash costs exactly one.
func TestVerifyLoginConstantCost(t *testing.T) {
	ctx := context.Background()
	cur := Params{Memory: 128, Time: 2, Threads: 1, SaltLen: 16, KeyLen: 32}
	legacy := Params{Memory: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	curHasher := NewHasher(cur, 1)
	curPHC, err := curHasher.Hash(ctx, "a long enough password")
	require.NoError(t, err)
	legacyPHC, err := NewHasher(legacy, 1).Hash(ctx, "a long enough password")
	require.NoError(t, err)

	h := NewHasher(cur, 1)
	var calls []Params
	h.kdf = func(pw, salt []byte, p Params) []byte {
		calls = append(calls, p)
		return argon2idKDF(pw, salt, p)
	}
	atCurrent := func() int {
		n := 0
		for _, p := range calls {
			if p == cur {
				n++
			}
		}
		return n
	}

	calls = nil
	ok, rehash, err := h.VerifyLogin(ctx, curPHC, "a long enough password")
	require.NoError(t, err)
	require.True(t, ok)
	require.False(t, rehash)
	require.Len(t, calls, 1)
	require.Equal(t, 1, atCurrent())

	calls = nil
	ok, rehash, err = h.VerifyLogin(ctx, legacyPHC, "a long enough password")
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, rehash)
	require.Len(t, calls, 2)
	require.Equal(t, 1, atCurrent(), "legacy check plus one dummy at current params")

	calls = nil
	ok, _, err = h.VerifyLogin(ctx, legacyPHC, "the wrong password!!")
	require.NoError(t, err)
	require.False(t, ok)
	require.Equal(t, 1, atCurrent(), "a failed legacy check is padded too")

	calls = nil
	ok, rehash, err = h.VerifyLogin(ctx, "$argon2id$v=19$corrupt", "a long enough password")
	require.ErrorIs(t, err, ErrMalformedHash)
	require.False(t, ok)
	require.False(t, rehash)
	require.Len(t, calls, 1)
	require.Equal(t, 1, atCurrent(), "a malformed stored hash costs a dummy hash")

	calls = nil
	_, _, err = h.VerifyLogin(ctx, "$argon2id$v=19$corrupt", strings.Repeat("a", MaxPasswordBytes+1))
	require.ErrorIs(t, err, ErrPasswordTooLong)
	require.Empty(t, calls, "over-long input fails before hashing on every path")
}
