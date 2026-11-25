package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestClassify(t *testing.T) {
	cases := map[string]string{
		"Permission is hereby granted, free of charge, to any person":                                    "MIT",
		"Redistribution and use in source and binary forms ... Neither the name of Google":               "BSD-3-Clause",
		"Redistribution and use in source and binary forms, with or without modification, are permitted": "BSD-2-Clause",
		"Apache License\nVersion 2.0, January 2004":                                                      "Apache-2.0",
		"Creative Commons Attribution 4.0 International Public License":                                  "CC-BY-4.0",
		"SIL OPEN FONT LICENSE Version 1.1 - 26 February 2007":                                           "OFL-1.1",
		"all rights reserved": "",
	}
	for text, want := range cases {
		if got := classify(text); got != want {
			t.Errorf("classify(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestSourceURL(t *testing.T) {
	cases := map[string]string{
		"github.com/jackc/pgx/v5": "https://github.com/jackc/pgx",
		"git.sr.ht/~sbinet/gg":    "https://git.sr.ht/~sbinet/gg",
		"golang.org/x/text":       "https://pkg.go.dev/golang.org/x/text",
	}
	for in, want := range cases {
		if got := sourceURL(in); got != want {
			t.Errorf("sourceURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCheckRoot(t *testing.T) {
	// The package directory is not the repository root.
	err := checkRoot()
	if err == nil || !strings.Contains(err.Error(), "repository root") {
		t.Fatalf("in tools/notices: want an error naming the repository root, got %v", err)
	}
	t.Chdir(t.TempDir())
	if err := checkRoot(); err == nil {
		t.Fatal("in an empty directory: want an error")
	}
	// Another module's root is refused too.
	if err := os.WriteFile("go.mod", []byte("module example.org/other\n\ngo 1.26\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := checkRoot(); err == nil {
		t.Fatal("in another module: want an error")
	}
	if err := os.WriteFile("go.mod", []byte("// c\nmodule sixtopia.net/ticktrace\n\ngo 1.26\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := checkRoot(); err != nil {
		t.Fatalf("in the module root: %v", err)
	}
}

func TestIncludePath(t *testing.T) {
	p, err := includePath("web/public/assets/OFL-JetBrainsMono.txt")
	if err != nil || p != "web/public/assets/OFL-JetBrainsMono.txt" {
		t.Fatalf("a repository path is used as it is: %q, %v", p, err)
	}
	// $GOROOT is the root of the toolchain that runs the build (go env GOROOT).
	p, err = includePath("$GOROOT/LICENSE")
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(p) || filepath.Base(p) != "LICENSE" {
		t.Fatalf("$GOROOT/LICENSE resolved to %q", p)
	}
	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "The Go Authors") || classify(string(data)) != "BSD-3-Clause" {
		t.Fatalf("%s is not the Go licence", p)
	}
	for _, bad := range []string{"$GOROOT/../etc/passwd", "$GOROOT", "$HOME/x", "../outside.txt", "/etc/passwd"} {
		if _, err := includePath(bad); err == nil {
			t.Errorf("%q: want an error", bad)
		}
	}
}
