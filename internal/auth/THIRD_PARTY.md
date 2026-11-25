# Third-party material embedded in the Go binary (internal/auth)

## Common-password blocklist (`blocklist.txt`)

- Embedded with `go:embed` by `policy.go`. The password policy rejects a new password whose whole text, after NFC normalisation and Unicode case folding, equals an entry.
- Upstream file: `Passwords/Common-Credentials/xato-net-10-million-passwords-1000000.txt` from SecLists, https://github.com/danielmiessler/SecLists, commit `fcde9140df969b1e4d7bb056122646dace4ed4cc` (2026-11-24). It is the 1 000 000 most common entries of Mark Burnett's "ten million passwords" data set, sorted by frequency.
  - SHA-256 of the upstream file: `424a3e03a17df0a2bc2b3ca749d81b04e79d59cb7aeec8876a5a3f308d0caf51` (1 000 000 lines).
- Licences:
  - The data set: Mark Burnett released it to the public domain. His announcement (https://web.archive.org/web/20150211131735/https://xato.net/passwords/ten-million-passwords/, read 2026-11-24) says: "So I built a data set of ten million usernames and passwords that I am releasing to the public domain" and "this is why I have released it to the public domain". (The CC BY-SA 3.0 notice in that site's footer covers the site's articles, not the released data.)
  - The SecLists compilation (deduplicated and sorted) is under the MIT License; full text below.
- Derivation (modified, as the MIT License permits): `gen_blocklist.go` (in this directory, build tag `ignore`) checks the upstream SHA-256, drops invalid UTF-8 lines, normalises each entry to NFC and computes its comparison key (Unicode case folding, then NFC). It keeps an entry when it is at most 1024 bytes and max(code points of the NFC form, code points of the key) ≥ 15. Folding can lengthen a string (ß → ss), so a 14-code-point entry can still equal the key of a 15-code-point password. Shorter entries can never match a password the policy accepts, so they are not shipped. The keys are de-duplicated and sorted. Regenerate with:

  ```sh
  cd internal/auth && go run gen_blocklist.go /path/to/xato-net-10-million-passwords-1000000.txt
  ```

- Result (regenerated 2026-11-24 with the max(NFC, key) filter; identical to the first run, because no upstream entry under 15 code points folds to 15 or more): 10 898 entries, 191 989 bytes. SHA-256 of `blocklist.txt`: `cbdc28a68ea4bc20d214755fb333d816c55ceada6cc3da3bd9b70ecea42aead0`.

### SecLists licence

```
MIT License

Copyright (c) 2018 Daniel Miessler

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

## Go modules used here

- `golang.org/x/crypto` v0.58.0 (published 2026-10-09; v0.59.0 of 2026-11-11 was under two weeks old), package `argon2`. BSD-3-Clause.
- `golang.org/x/text` v0.44.0 (already a dependency), packages `unicode/norm` and `cases`. BSD-3-Clause.
