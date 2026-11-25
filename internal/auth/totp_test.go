package auth

import (
	"bytes"
	"encoding/base32"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"sixtopia.net/ticktrace/internal/secret"
)

// The ASCII secret of RFC 4226 Appendix D and RFC 6238 Appendix B (SHA-1).
var rfcSecret = []byte("12345678901234567890")

// RFC 4226 Appendix D: HOTP values for counters 0..9 (6 digits).
func TestHOTPRFC4226AppendixD(t *testing.T) {
	want := []string{"755224", "287082", "359152", "969429", "338314",
		"254676", "287922", "162583", "399871", "520489"}
	for c, w := range want {
		require.Equal(t, w, hotp(rfcSecret, uint64(c), 6), "counter %d", c)
	}
}

// RFC 6238 Appendix B: TOTP SHA-1 values (8 digits, T0 = 0, X = 30).
func TestTOTPRFC6238AppendixB(t *testing.T) {
	cases := []struct {
		unix int64
		step uint64
		want string
	}{
		{59, 0x1, "94287082"},
		{1111111109, 0x23523EC, "07081804"},
		{1111111111, 0x23523ED, "14050471"},
		{1234567890, 0x273EF07, "89005924"},
		{2000000000, 0x3F940AA, "69279037"},
		{20000000000, 0x27BC86AA, "65353130"},
	}
	for _, c := range cases {
		step := TOTPStep(time.Unix(c.unix, 0))
		require.Equal(t, int64(c.step), step, "step at %d", c.unix)
		require.Equal(t, c.want, hotp(rfcSecret, uint64(step), 8), "code at %d", c.unix)
	}
}

func TestTOTPStepBeforeEpochIsNegativeFloor(t *testing.T) {
	// Not a realistic clock, but the step must floor, not truncate toward 0.
	require.Equal(t, int64(-1), TOTPStep(time.Unix(-1, 0)))
	require.Equal(t, int64(0), TOTPStep(time.Unix(29, 999999999)))
	require.Equal(t, int64(1), TOTPStep(time.Unix(30, 0)))
}

func codeAt(key []byte, step int64) string { return hotp(key, uint64(step), TOTPDigits) }

func TestVerifyTOTPWindowAndReplay(t *testing.T) {
	key := bytes.Repeat([]byte{0x42}, TOTPSecretLen)
	now := time.Unix(1_800_000_015, 0)
	cur := TOTPStep(now)

	// Current step accepted, matched step returned.
	step, ok := VerifyTOTP(key, codeAt(key, cur), now, 0)
	require.True(t, ok)
	require.Equal(t, cur, step)

	// One step back accepted.
	step, ok = VerifyTOTP(key, codeAt(key, cur-1), now, 0)
	require.True(t, ok)
	require.Equal(t, cur-1, step)

	// Two steps back and one step ahead rejected.
	_, ok = VerifyTOTP(key, codeAt(key, cur-2), now, 0)
	require.False(t, ok)
	_, ok = VerifyTOTP(key, codeAt(key, cur+1), now, 0)
	require.False(t, ok)

	// Replay rule: a step at or before last_accepted_step is rejected.
	_, ok = VerifyTOTP(key, codeAt(key, cur), now, cur)
	require.False(t, ok, "same step replayed")
	_, ok = VerifyTOTP(key, codeAt(key, cur-1), now, cur-1)
	require.False(t, ok, "previous step replayed")
	_, ok = VerifyTOTP(key, codeAt(key, cur-1), now, cur)
	require.False(t, ok, "older than last accepted")
	step, ok = VerifyTOTP(key, codeAt(key, cur), now, cur-1)
	require.True(t, ok, "newer than last accepted")
	require.Equal(t, cur, step)
}

func TestVerifyTOTPRejectsMalformedCodes(t *testing.T) {
	key := bytes.Repeat([]byte{0x07}, TOTPSecretLen)
	now := time.Unix(1_800_000_000, 0)
	good := codeAt(key, TOTPStep(now))
	for _, c := range []string{"", "12345", "1234567", "12345a", " " + good, good + " ",
		"１２３４５６", "-12345", "+12345"} {
		_, ok := VerifyTOTP(key, c, now, 0)
		require.False(t, ok, "%q", c)
	}
	// Wrong key length is rejected rather than verified.
	_, ok := VerifyTOTP(key[:10], good, now, 0)
	require.False(t, ok)
}

func TestNewTOTPSecret(t *testing.T) {
	a, err := NewTOTPSecret()
	require.NoError(t, err)
	b, err := NewTOTPSecret()
	require.NoError(t, err)
	require.Len(t, a, 20)
	require.NotEqual(t, a, b)
}

func TestSecretEncodingRoundTrip(t *testing.T) {
	key := []byte("Hello!\xde\xad\xbe\xef") // the Key-Uri-Format wiki example
	require.Equal(t, "JBSWY3DPEHPK3PXP", EncodeTOTPSecret(key))
	key20 := bytes.Repeat([]byte{0xff}, 20)
	enc := EncodeTOTPSecret(key20)
	require.NotContains(t, enc, "=")
	got, err := DecodeTOTPSecret(enc)
	require.NoError(t, err)
	require.Equal(t, key20, got)
	// Lower case is accepted.
	got, err = DecodeTOTPSecret(strings.ToLower(enc))
	require.NoError(t, err)
	require.Equal(t, key20, got)
	// Whitespace (CR/LF would be skipped by the base32 decoder), padding,
	// junk and any length other than 20 bytes are refused.
	for _, bad := range []string{
		"not base32!", enc[:8] + " " + enc[8:], enc[:8] + "\n" + enc[8:], enc[:8] + "\r\n" + enc[8:],
		enc + "\n", "\t" + enc, enc + "====", "JBSWY3DPEHPK3PXP", enc + "AAAAAAAA", "",
	} {
		_, err = DecodeTOTPSecret(bad)
		require.Error(t, err, "%q", bad)
	}
}

func TestOTPAuthURI(t *testing.T) {
	key := bytes.Repeat([]byte{0x01}, 20)
	u, err := OTPAuthURI("ACME Co", "john.doe@email.com", key)
	require.NoError(t, err)
	sec := strings.TrimRight(base32.StdEncoding.EncodeToString(key), "=")
	require.Equal(t, "otpauth://totp/ACME%20Co:john.doe%40email.com?secret="+sec+
		"&issuer=ACME%20Co&algorithm=SHA1&digits=6&period=30", u)
	p, err := url.Parse(u)
	require.NoError(t, err)
	require.Equal(t, "otpauth", p.Scheme)
	require.Equal(t, "totp", p.Host)
	require.Equal(t, "ACME Co", p.Query().Get("issuer"))

	// Neither part may contain a colon (Key-Uri-Format: Label).
	_, err = OTPAuthURI("a:b", "x", key)
	require.Error(t, err)
	_, err = OTPAuthURI("a", "x:y", key)
	require.Error(t, err)
	_, err = OTPAuthURI("", "x", key)
	require.Error(t, err)
	_, err = OTPAuthURI("a", "x", key[:5])
	require.Error(t, err)
}

func TestTOTPSeedSealOpen(t *testing.T) {
	box, err := secret.New(bytes.Repeat([]byte{9}, 32))
	require.NoError(t, err)
	key := bytes.Repeat([]byte{0x5a}, TOTPSecretLen)
	blob := SealTOTPSecret(box, 7, key)
	require.False(t, bytes.Contains(blob, key))
	got, err := OpenTOTPSecret(box, 7, blob)
	require.NoError(t, err)
	require.Equal(t, key, got)
	// Bound to the user: another user's row cannot carry this seed.
	_, err = OpenTOTPSecret(box, 8, blob)
	require.Error(t, err)
	// Bound to the field: an SNMP secret AAD does not open it.
	_, err = box.Open(blob, secret.AAD(7, "totp"))
	require.Error(t, err)
	require.Equal(t, "ticktrace/admin_user/7/totp", string(TOTPSeedAAD(7)))
}
