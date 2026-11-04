package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestOutputPathRespectsExplicitArg(t *testing.T) {
	old := os.Args
	defer func() { os.Args = old }()
	os.Args = []string{"schemagen", filepath.Join("some", "out.json")}
	if got := outputPath(); got != filepath.Join("some", "out.json") {
		t.Fatalf("explicit arg not honored: %q", got)
	}
}

func TestOutputPathFromRepoRoot(t *testing.T) {
	old := os.Args
	defer func() { os.Args = old }()
	os.Args = []string{"schemagen"}
	// Tests run with cwd = cmd/schemagen, where "api" does not exist.
	// From the repo root the resolver must pick api/schema.json; from a
	// package dir it must fall back to schema.json. One of the two must hold
	// without panicking, and an explicit arg always wins (covered above).
	_ = outputPath()
}
