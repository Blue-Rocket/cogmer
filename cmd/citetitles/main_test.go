package main

import (
	"os"
	"path/filepath"
	"testing"
)

// The program rewrites a stale citation in a file the tests read, and a second run
// leaves every file as the first left it.
func TestRunRewritesTheTreeAndASecondRunChangesNothing(t *testing.T) {
	root := t.TempDir()
	write := func(rel, text string) {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(rel string) string {
		data, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	write("docs/decisions/D-054-gates.md", "# D-054 — Verification gates sync\n\n**Date:** 2026-12-22 · **Status:** active · **Areas:** sync\n\n"+
		"**Decision.** Sync waits.\n\n**Why a decision.** It governs every later change.\n\n**Rejected.**\n- *Not waiting.* It leaks.\n")
	write("cmd/cogmer/sync.go", "package main\n\n// Sync waits for D-054 (the old\n// name of it).\n")
	write("docs/open.md", "An item, as D-054 (verification gates sync) says.\n")
	write("plugin/README.md", "The plugin.\n")

	if err := run(root, nil); err != nil {
		t.Fatal(err)
	}
	if got, want := read("cmd/cogmer/sync.go"), "package main\n\n// Sync waits for D-054 (Verification gates sync).\n"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got, want := read("docs/open.md"), "An item, as D-054 (verification gates sync) says.\n"; got != want {
		t.Errorf("rewrote a citation that passed: %q", got)
	}

	before := read("cmd/cogmer/sync.go") + read("docs/open.md") + read("docs/decisions/D-054-gates.md")
	if err := run(root, nil); err != nil {
		t.Fatal(err)
	}
	if after := read("cmd/cogmer/sync.go") + read("docs/open.md") + read("docs/decisions/D-054-gates.md"); after != before {
		t.Errorf("the second run changed the tree:\n%s\nto\n%s", before, after)
	}
}
