//go:build ignore

// gen_blocklist derives blocklist.txt from the pinned upstream list (see
// THIRD_PARTY.md). It keeps only the entries that could match a password
// the policy accepts: at most MaxPasswordBytes bytes, and at least
// MinPasswordRunes code points in either the NFC form or the case-folded
// comparison key (folding can lengthen a string, e.g. ß -> ss, so an entry
// of 14 code points can still equal the key of a 15 code point password).
// Entries are NFC-normalised, case-folded, de-duplicated and sorted.
//
// Usage: go run gen_blocklist.go <xato-net-10-million-passwords-1000000.txt>
package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"sort"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// The SHA-256 of the upstream file at the pinned commit.
const upstreamSHA256 = "424a3e03a17df0a2bc2b3ca749d81b04e79d59cb7aeec8876a5a3f308d0caf51"

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: go run gen_blocklist.go <upstream file>")
		os.Exit(2)
	}
	raw, err := os.ReadFile(os.Args[1])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	sum := sha256.Sum256(raw)
	if got := hex.EncodeToString(sum[:]); got != upstreamSHA256 {
		fmt.Fprintf(os.Stderr, "upstream SHA-256 mismatch: got %s, want %s\n", got, upstreamSHA256)
		os.Exit(1)
	}
	seen := map[string]bool{}
	sc := bufio.NewScanner(bytes.NewReader(raw))
	for sc.Scan() {
		line := sc.Bytes()
		line = bytes.TrimSuffix(line, []byte("\r"))
		if !utf8.Valid(line) {
			continue
		}
		s := norm.NFC.String(string(line))
		key := norm.NFC.String(cases.Fold().String(s))
		if max(utf8.RuneCountInString(s), utf8.RuneCountInString(key)) < 15 || len(s) > 1024 {
			continue
		}
		seen[key] = true
	}
	if err := sc.Err(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	sort.Strings(out)
	var b bytes.Buffer
	for _, k := range out {
		b.WriteString(k)
		b.WriteByte('\n')
	}
	if err := os.WriteFile("blocklist.txt", b.Bytes(), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("wrote %d entries\n", len(out))
}
