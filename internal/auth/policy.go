package auth

import (
	"bufio"
	_ "embed"
	"sort"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// Password length limits (NIST SP 800-63B-4 §3.1.1.2). TOTP is optional, so
// the single-factor minimum of 15 applies. Characters are Unicode code
// points after NFC normalisation; the byte cap bounds the hashing input.
const (
	MinPasswordRunes = 15
	MaxPasswordBytes = 1024
)

// PolicyError is a password rejection. Reason is the message to show the
// user (NIST requires the reason to be given); it never contains the password.
type PolicyError struct {
	code   string
	reason string
}

func (e *PolicyError) Error() string { return "auth: password rejected: " + e.reason }

// Code is a stable machine-readable identifier of the rejection.
func (e *PolicyError) Code() string { return e.code }

// Reason is the user-facing explanation.
func (e *PolicyError) Reason() string { return e.reason }

// The policy rejections; compare with errors.Is.
var (
	ErrPasswordEncoding = &PolicyError{"encoding", "the password is not valid UTF-8 text"}
	ErrPasswordTooShort = &PolicyError{"too_short", "the password must be at least 15 characters long"}
	ErrPasswordTooLong  = &PolicyError{"too_long", "the password must be at most 1024 bytes long"}
	ErrPasswordCommon   = &PolicyError{"common", "the password is on the list of commonly used passwords"}
	ErrPasswordContext  = &PolicyError{"context", "the password consists mostly of the product name, the username or the site title"}
)

// PolicyContext carries the context-specific words a password is checked
// against, in addition to the product name.
type PolicyContext struct {
	Username  string
	SiteTitle string
}

// NormalizePassword checks the encoding and byte cap and returns the NFC
// form, which is what gets hashed. It does not trim or change case: the
// password is verified exactly as received apart from normalisation. The
// cap is checked before normalising (bounding the work) and after (NFC can
// lengthen a string).
func NormalizePassword(pw string) (string, error) {
	if len(pw) > MaxPasswordBytes {
		return "", ErrPasswordTooLong
	}
	if !utf8.ValidString(pw) {
		return "", ErrPasswordEncoding
	}
	n := norm.NFC.String(pw)
	if len(n) > MaxPasswordBytes {
		return "", ErrPasswordTooLong
	}
	return n, nil
}

// policyKey is the comparison form used for the blocklist: NFC, Unicode
// case folding, NFC again (folding can denormalise).
func policyKey(s string) string {
	return norm.NFC.String(cases.Fold().String(norm.NFC.String(s)))
}

// skeleton keeps only the letters and digits of the comparison form, so that
// separators and punctuation cannot hide a context word.
func skeleton(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return -1
	}, policyKey(s))
}

//go:embed blocklist.txt
var blocklistData string

var (
	blocklistOnce sync.Once
	blocklistSet  map[string]struct{}
)

func blocklist() map[string]struct{} {
	blocklistOnce.Do(func() {
		blocklistSet = make(map[string]struct{}, 11000)
		sc := bufio.NewScanner(strings.NewReader(blocklistData))
		for sc.Scan() {
			if l := sc.Text(); l != "" {
				// Re-derive the key so the comparison does not depend on how
				// the file was generated.
				blocklistSet[policyKey(l)] = struct{}{}
			}
		}
	})
	return blocklistSet
}

func blocklistSize() int { return len(blocklist()) }

// Context-word rule parameters (see contextDominated).
const (
	productName        = "ticktrace"
	minContextWord     = 3 // letters/digits of a whole context value
	minContextToken    = 4 // letters/digits of one word of a context value
	minContextLeftover = 8 // letters/digits that must remain
)

// contextWords returns the skeletons of the context-specific words: the
// product name, the username and the site title as wholes (at least 3
// letters/digits), and each whitespace- or punctuation-separated word of
// the username and the site title (at least 4). Longest first.
func contextWords(pc PolicyContext) []string {
	set := map[string]bool{productName: true}
	for _, v := range []string{pc.Username, pc.SiteTitle} {
		if w := skeleton(v); utf8.RuneCountInString(w) >= minContextWord {
			set[w] = true
		}
		for _, tok := range strings.FieldsFunc(v, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) }) {
			if w := skeleton(tok); utf8.RuneCountInString(w) >= minContextToken {
				set[w] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for w := range set {
		out = append(out, w)
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i]) != len(out[j]) {
			return len(out[i]) > len(out[j])
		}
		return out[i] < out[j]
	})
	return out
}

// contextDominated implements the context-word rule. The password's
// skeleton (case-folded letters and digits) has every occurrence of every
// context word removed, repeatedly until nothing changes. If anything was
// removed, the password is rejected when fewer than 8 letters/digits remain
// or when the removed part is at least as long as what remains, i.e. when
// it equals a context word, or context words make up half or more of it.
func contextDominated(pw string, pc PolicyContext) bool {
	rest := skeleton(pw)
	total := utf8.RuneCountInString(rest)
	words := contextWords(pc)
	for changed := true; changed; {
		changed = false
		for _, w := range words {
			if strings.Contains(rest, w) {
				rest = strings.ReplaceAll(rest, w, "")
				changed = true
			}
		}
	}
	left := utf8.RuneCountInString(rest)
	removed := total - left
	return removed > 0 && (left < minContextLeftover || removed >= left)
}

// CheckPassword applies the password policy to a new password: valid UTF-8,
// at most MaxPasswordBytes bytes (before and after NFC), at least
// MinPasswordRunes code points after NFC, not on the bundled blocklist
// (whole password, case-insensitive after NFC), and not dominated by a
// context word (see contextDominated). There are no composition rules. The
// returned error is a *PolicyError.
func CheckPassword(pw string, pc PolicyContext) error {
	n, err := NormalizePassword(pw)
	if err != nil {
		return err
	}
	if utf8.RuneCountInString(n) < MinPasswordRunes {
		return ErrPasswordTooShort
	}
	if _, hit := blocklist()[policyKey(n)]; hit {
		return ErrPasswordCommon
	}
	if contextDominated(n, pc) {
		return ErrPasswordContext
	}
	return nil
}
