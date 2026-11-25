package auth

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestPolicyConstants(t *testing.T) {
	require.Equal(t, 15, MinPasswordRunes)
	require.Equal(t, 1024, MaxPasswordBytes)
}

func TestPolicyLengthCountsCodePointsAfterNFC(t *testing.T) {
	var none PolicyContext
	require.ErrorIs(t, CheckPassword("vq7#Lm2pZx9!kR", none), ErrPasswordTooShort) // 14
	require.NoError(t, CheckPassword("vq7#Lm2pZx9!kR4", none))                     // 15
	require.ErrorIs(t, CheckPassword("", none), ErrPasswordTooShort)

	// 15 x "e" + combining acute: 30 code points as typed, 15 after NFC.
	dec := strings.Repeat("é", 15)
	require.Equal(t, 30, utf8.RuneCountInString(dec))
	require.NoError(t, CheckPassword(dec, none))
	// 8 such pairs: 16 code points as typed, only 8 after NFC.
	require.ErrorIs(t, CheckPassword(strings.Repeat("é", 8), none), ErrPasswordTooShort)

	// Every code point is one character, emoji included (4 bytes each).
	require.NoError(t, CheckPassword(strings.Repeat("😀", 15), none))
	require.ErrorIs(t, CheckPassword(strings.Repeat("😀", 14), none), ErrPasswordTooShort)
	// Spaces count; there are no composition rules.
	require.NoError(t, CheckPassword("aaaa bbbb cccc d", none))
}

func TestPolicyByteCap(t *testing.T) {
	var none PolicyContext
	ok := "Zq" + strings.Repeat("x7", 511) // 1024 bytes
	require.Len(t, ok, 1024)
	require.NoError(t, CheckPassword(ok, none))
	require.ErrorIs(t, CheckPassword(ok+"y", none), ErrPasswordTooLong)
	// Multi-byte: 341 x "€" (3 bytes) is 1023 bytes, 342 is 1026.
	require.NoError(t, CheckPassword(strings.Repeat("€", 341), none))
	require.ErrorIs(t, CheckPassword(strings.Repeat("€", 342), none), ErrPasswordTooLong)
	// The cap applies to the normalised form too: U+0958 (3 bytes) is a
	// composition exclusion and becomes U+0915 U+093C (6 bytes) under NFC.
	grow := strings.Repeat("क़", 300)
	require.Len(t, grow, 900)
	require.ErrorIs(t, CheckPassword(grow, none), ErrPasswordTooLong)
}

func TestPolicyRejectsInvalidUTF8(t *testing.T) {
	require.ErrorIs(t, CheckPassword("valid prefix \xff\xfe and more", PolicyContext{}), ErrPasswordEncoding)
}

func TestNormalizePassword(t *testing.T) {
	got, err := NormalizePassword("café au lait")
	require.NoError(t, err)
	require.Equal(t, "café au lait", got)
	// No trimming, no case change: verified exactly as received (ASVS 6.2.8).
	got, err = NormalizePassword("  MiXeD  ")
	require.NoError(t, err)
	require.Equal(t, "  MiXeD  ", got)
}

func TestPolicyBlocklist(t *testing.T) {
	var none PolicyContext
	for _, pw := range []string{
		"passwordpassword",
		"PasswordPassword", // case-insensitive
		"PASSWORDPASSWORD",
		"qwertyuiopasdfghjkl",
		"iloveyouforever",
		"000000000000000",
	} {
		err := CheckPassword(pw, none)
		require.ErrorIs(t, err, ErrPasswordCommon, pw)
	}
	// The whole password is compared, not substrings (NIST 800-63B-4 3.1.1.2).
	require.NoError(t, CheckPassword("passwordpassword plus my own words", none))
	require.NoError(t, CheckPassword("Gl4cier-Tram-Velvet", none))
	require.Greater(t, blocklistSize(), 10000)
}

func TestPolicyBlocklistFoldsUnicodeCase(t *testing.T) {
	// The comparison key folds case and normalises: these spellings are one entry.
	require.Equal(t, policyKey("STRASSE STRASSE X"), policyKey("straße straße x")) // full folding: ß = ss
	require.Equal(t, policyKey("ÉCOLE ÉCOLE ÉCOLE"), policyKey("école école école"))
}

func TestPolicyContextWords(t *testing.T) {
	pc := PolicyContext{Username: "alexander", SiteTitle: "Sixtopia Time Lab"}
	reject := []string{
		"ticktraceticktrace",       // product name only
		"TickTrace-2026!!!!!!!",    // product name plus too little else
		"Tick.Trace.Tick.Trace.42", // separators are ignored
		"alexanderalexander",       // username
		"Alexander1234567",         // username dominates (7 left)
		"alexander12345678",        // 9 of 17 letters/digits are the username
		"SixtopiaTimeLab!!!!",      // the site title
		"sixtopia sixtopia sixtopia",
		"tickalexandertrace!!!!", // nested: removal repeats until stable
	}
	for _, pw := range reject {
		require.ErrorIs(t, CheckPassword(pw, pc), ErrPasswordContext, pw)
	}
	accept := []string{
		"correct horse battery ticktrace", // the word is a minority part
		"alexander and the velvet glacier tram",
		"time flies like a velvet arrow", // a short title token is a minor part
		"Gl4cier-Tram-Velvet",
	}
	for _, pw := range accept {
		require.NoError(t, CheckPassword(pw, pc), pw)
	}
	// Short context words (under 3 letters/digits) are not used.
	require.NoError(t, CheckPassword("al al al al al al al al", PolicyContext{Username: "al"}))
	// Empty context still includes the product name.
	require.ErrorIs(t, CheckPassword("ticktrace!!!!!!!!!", PolicyContext{}), ErrPasswordContext)
}

func TestPolicyErrorsNeverEchoThePassword(t *testing.T) {
	pc := PolicyContext{Username: "someone"}
	for _, pw := range []string{"short", "passwordpassword", "someonesomeone!!", strings.Repeat("Q", 2000), "bad\xffutf8 here ok"} {
		err := CheckPassword(pw, pc)
		require.Error(t, err)
		require.NotContains(t, err.Error(), pw)
		var pe *PolicyError
		require.True(t, errors.As(err, &pe), "%T", err)
		require.NotEmpty(t, pe.Reason())
	}
}
