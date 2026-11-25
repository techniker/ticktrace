// Command notices generates THIRD_PARTY_NOTICES, the licence notices for
// everything shipped in the TickTrace image, or checks that the committed file
// is current.
//
//	go run ./tools/notices          write THIRD_PARTY_NOTICES
//	go run ./tools/notices -check   exit 1 when the file is stale
//
// Sources, in output order:
//
//  1. static/*.txt: hand-written entries (credits, fonts and data that are
//     not Go modules or npm packages, the Go standard library). A line
//     "@include <path>" is replaced by the file's content: a path relative
//     to the repository root, or "$GOROOT/<path>" for a file of the Go
//     toolchain in use (resolved with `go env GOROOT`).
//  2. Go modules linked into the binary: the modules of the non-standard-library
//     packages in `go list -deps` of ./cmd/ticktrace and ./internal/graph, for
//     linux/amd64 and linux/arm64 with CGO_ENABLED=0 (the image's targets).
//     Test-only dependencies are not listed. Licence files are read from the
//     module cache (run `go mod download` first); no network is needed.
//  3. npm packages in the production web bundle: read from the output of the
//     web build (internal/web/dist/app/assets/licences, written by
//     web/scripts/licences.mjs), so run `make web` first.
//
// It must run in the repository root (every path above is relative to it)
// and refuses to run anywhere else.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

const outFile = "THIRD_PARTY_NOTICES"

// goRoots are the packages whose dependency closure is shipped. internal/graph
// is listed explicitly so the PNG renderer's libraries are covered even where
// a build of the server does not import it yet.
var goRoots = []string{"./cmd/ticktrace", "./internal/graph"}

var licenceFile = regexp.MustCompile(`(?i)^(licen[cs]e|copying|notice|patents|unlicense)([-_.].*)?$`)

// extraLicenceFiles are licence texts that live outside the module root.
var extraLicenceFiles = map[string][]string{
	"github.com/golang/freetype": {"licenses/ftl.txt"},
}

// skipLicenceFiles are files that match licenceFile but are not part of the
// terms that apply (the GPL alternative of a dual licence we do not take).
var skipLicenceFiles = map[string][]string{}

// idOverrides fixes the identifier where the files alone are ambiguous.
var idOverrides = map[string]string{
	"github.com/golang/freetype":       "FTL (taken from the choice FTL or GPL-2.0-or-later)",
	"codeberg.org/go-fonts/liberation": "BSD-3-Clause (Go code); OFL-1.1 (font data, LICENSE-SIL)",
}

type module struct {
	path, version, dir string
}

func main() {
	check := flag.Bool("check", false, "fail if "+outFile+" is stale instead of writing it")
	web := flag.String("web", "internal/web/dist/app", "web build output (contains assets/licences)")
	flag.Parse()
	if err := run(*check, *web); err != nil {
		fmt.Fprintln(os.Stderr, "notices:", err)
		os.Exit(1)
	}
}

// modulePath is the module whose root the generator must run in.
const modulePath = "sixtopia.net/ticktrace"

// checkRoot fails unless the working directory is the repository root:
// every input and the output file are named relative to it, and run
// elsewhere the generator would read nothing or write a stray file.
func checkRoot() error {
	wd, _ := os.Getwd()
	data, err := os.ReadFile("go.mod")
	if err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			if f := strings.Fields(line); len(f) == 2 && f[0] == "module" {
				if f[1] == modulePath {
					return nil
				}
				break
			}
		}
	}
	return fmt.Errorf("run from the repository root (the directory with the go.mod of %s), not from %s", modulePath, wd)
}

// goroot returns the root of the Go toolchain in use, as `go env GOROOT`
// reports it (with GOTOOLCHAIN=auto that is the toolchain go.mod selects).
func goroot() (string, error) {
	out, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		return "", fmt.Errorf("go env GOROOT: %w", err)
	}
	root := strings.TrimSpace(string(out))
	if root == "" || !filepath.IsAbs(root) {
		return "", fmt.Errorf("go env GOROOT returned %q", root)
	}
	return root, nil
}

// includePath resolves the path of an "@include" line: "$GOROOT/<path>" is
// a file of the Go toolchain, anything else a path inside the repository.
// A path that leaves either root is refused.
func includePath(p string) (string, error) {
	rest, inGoroot := strings.CutPrefix(p, "$GOROOT/")
	if strings.HasPrefix(p, "$") && !inGoroot {
		return "", fmt.Errorf("@include %s: only $GOROOT/<path> is known", p)
	}
	if !filepath.IsLocal(filepath.FromSlash(rest)) {
		return "", fmt.Errorf("@include %s: the path must stay inside its root", p)
	}
	if !inGoroot {
		return p, nil
	}
	root, err := goroot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, filepath.FromSlash(rest)), nil
}

func run(check bool, webDir string) error {
	if err := checkRoot(); err != nil {
		return err
	}
	var b bytes.Buffer
	b.WriteString("THIRD-PARTY NOTICES\n\n" +
		"TickTrace includes the third-party software and fonts listed below. Each entry\n" +
		"gives the component, version, licence, source and the full licence text.\n" +
		"This file is generated by `make notices` (tools/notices); do not edit it.\n")

	if err := writeStatic(&b); err != nil {
		return err
	}
	mods, err := goModules()
	if err != nil {
		return err
	}
	for _, m := range mods {
		if err := writeGoModule(&b, m); err != nil {
			return err
		}
	}
	if err := writeNPM(&b, webDir); err != nil {
		return err
	}

	if !check {
		return os.WriteFile(outFile, b.Bytes(), 0o644)
	}
	have, err := os.ReadFile(outFile)
	if err != nil {
		return fmt.Errorf("%s: %w (run `make notices`)", outFile, err)
	}
	if !bytes.Equal(have, b.Bytes()) {
		return fmt.Errorf("%s is out of date with go.mod/go.sum, package-lock.json or tools/notices/static: run `make notices` and commit the result", outFile)
	}
	return nil
}

func entry(b *bytes.Buffer, name, version, licence, source, text string) {
	b.WriteString("\n" + strings.Repeat("=", 78) + "\n")
	title := name
	if version != "" {
		title += " " + version
	}
	fmt.Fprintf(b, "%s\nLicence: %s\nSource: %s\n", title, licence, source)
	b.WriteString(strings.Repeat("-", 78) + "\n")
	b.WriteString(strings.TrimRight(text, "\n \t") + "\n")
}

func writeStatic(b *bytes.Buffer) error {
	files, err := filepath.Glob("tools/notices/static/*.txt")
	if err != nil {
		return err
	}
	sort.Strings(files)
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		var out []string
		for _, line := range strings.Split(string(data), "\n") {
			if p, ok := strings.CutPrefix(line, "@include "); ok {
				path, err := includePath(strings.TrimSpace(p))
				if err != nil {
					return fmt.Errorf("%s: %w", f, err)
				}
				inc, err := os.ReadFile(path)
				if err != nil {
					return fmt.Errorf("%s: %w", f, err)
				}
				line = strings.TrimRight(toUTF8(inc), "\n")
			}
			out = append(out, line)
		}
		b.WriteString("\n" + strings.Repeat("=", 78) + "\n")
		b.WriteString(strings.TrimRight(strings.Join(out, "\n"), "\n") + "\n")
	}
	return nil
}

func goModules() ([]module, error) {
	seen := map[string]module{}
	for _, arch := range []string{"amd64", "arm64"} {
		args := append([]string{"list", "-deps", "-f", "{{if and .Module (not .Module.Main)}}{{.Module.Path}}\t{{.Module.Version}}\t{{.Module.Dir}}{{end}}"}, goRoots...)
		cmd := exec.Command("go", args...)
		cmd.Env = append(os.Environ(), "GOOS=linux", "GOARCH="+arch, "CGO_ENABLED=0")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("go list (%s): %v\n%s", arch, err, stderr.String())
		}
		for _, line := range strings.Split(string(out), "\n") {
			if line == "" {
				continue
			}
			f := strings.Split(line, "\t")
			if len(f) != 3 || f[2] == "" {
				return nil, fmt.Errorf("module source missing for %q (run `go mod download`)", line)
			}
			seen[f[0]] = module{f[0], f[1], f[2]}
		}
	}
	mods := make([]module, 0, len(seen))
	for _, m := range seen {
		mods = append(mods, m)
	}
	sort.Slice(mods, func(i, j int) bool { return mods[i].path < mods[j].path })
	return mods, nil
}

func writeGoModule(b *bytes.Buffer, m module) error {
	entries, err := os.ReadDir(m.dir)
	if err != nil {
		return err
	}
	var files []string
	for _, e := range entries {
		if e.IsDir() || !licenceFile.MatchString(e.Name()) || contains(skipLicenceFiles[m.path], e.Name()) {
			continue
		}
		files = append(files, e.Name())
	}
	files = append(files, extraLicenceFiles[m.path]...)
	if len(files) == 0 {
		return fmt.Errorf("%s %s: no licence file found in %s", m.path, m.version, m.dir)
	}
	var text strings.Builder
	var ids []string
	for i, f := range files {
		data, err := os.ReadFile(filepath.Join(m.dir, f))
		if err != nil {
			return err
		}
		t := toUTF8(data)
		if len(files) > 1 {
			if i > 0 {
				text.WriteString("\n\n")
			}
			fmt.Fprintf(&text, "[%s]\n\n", f)
		}
		text.WriteString(strings.TrimRight(t, "\n \t") + "\n")
		if strings.EqualFold(f, "PATENTS") {
			continue // patent grant that accompanies the BSD licence; no identifier of its own
		}
		id := classify(t)
		if id == "" && idOverrides[m.path] == "" {
			return fmt.Errorf("%s: cannot identify the licence in %s; add an entry to idOverrides", m.path, f)
		}
		if id != "" && !contains(ids, id) {
			ids = append(ids, id)
		}
	}
	id := strings.Join(ids, "; ")
	if o := idOverrides[m.path]; o != "" {
		id = o
	}
	entry(b, m.path, m.version, id, sourceURL(m.path), text.String())
	return nil
}

func writeNPM(b *bytes.Buffer, webDir string) error {
	dir := filepath.Join(webDir, "assets", "licences")
	idx, err := os.ReadFile(filepath.Join(dir, "index.txt"))
	if err != nil {
		return fmt.Errorf("%w (run `make web` first: the npm entries come from the web build)", err)
	}
	re := regexp.MustCompile(`^(\S+) (\S+) \(([^)]*)\): /assets/licences/(\S+)$`)
	var lines []string
	for _, l := range strings.Split(string(idx), "\n") {
		if re.MatchString(l) {
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return fmt.Errorf("%s lists no packages", filepath.Join(dir, "index.txt"))
	}
	sort.Strings(lines)
	for _, l := range lines {
		m := re.FindStringSubmatch(l)
		data, err := os.ReadFile(filepath.Join(dir, m[4]))
		if err != nil {
			return err
		}
		entry(b, "npm:"+m[1], m[2], m[3], "https://www.npmjs.com/package/"+m[1], toUTF8(data))
	}
	return nil
}

func sourceURL(path string) string {
	parts := strings.Split(path, "/")
	switch parts[0] {
	case "github.com", "codeberg.org", "git.sr.ht":
		if len(parts) >= 3 {
			return "https://" + strings.Join(parts[:3], "/")
		}
	}
	return "https://pkg.go.dev/" + path
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// toUTF8 passes UTF-8 through and decodes anything else as Latin-1 (the
// FreeType licence text is Latin-1).
func toUTF8(data []byte) string {
	if utf8.Valid(data) {
		return strings.ReplaceAll(string(data), "\r\n", "\n")
	}
	r := make([]rune, len(data))
	for i, c := range data {
		r[i] = rune(c)
	}
	return strings.ReplaceAll(string(r), "\r\n", "\n")
}

// classify names the licence of a text, "" when unknown.
func classify(t string) string {
	l := strings.Join(strings.Fields(strings.ToLower(t)), " ")
	has := func(s ...string) bool {
		for _, x := range s {
			if !strings.Contains(l, x) {
				return false
			}
		}
		return true
	}
	switch {
	case has("sil open font license") && has("version 1.1"):
		return "OFL-1.1"
	case has("creative commons attribution 4.0"):
		return "CC-BY-4.0"
	case has("apache license") && has("version 2.0"):
		return "Apache-2.0"
	case has("mozilla public license") && has("2.0"):
		return "MPL-2.0"
	case has("freetype license") && has("the freetype project"):
		return "FTL"
	case has("permission is hereby granted, free of charge"):
		return "MIT"
	case has("permission to use, copy, modify, and/or distribute this software for any purpose"),
		has("permission to use, copy, modify, and distribute this software for any purpose with or without fee"):
		return "ISC"
	case has("redistribution and use in source and binary forms") && has("neither the name"):
		return "BSD-3-Clause"
	case has("redistribution and use in source and binary forms"):
		return "BSD-2-Clause"
	}
	return ""
}
