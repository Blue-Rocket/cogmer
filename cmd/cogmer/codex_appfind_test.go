package main

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

// fakeAppCodex makes an app bundle under root whose Codex answers --version, laid out as the
// ChatGPT app lays out its own, and returns the Codex's path.
func fakeAppCodex(t *testing.T, root, app, version string) string {
	t.Helper()
	bin := filepath.Join(root, app, "Contents", "Resources", "codex-cli", "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(bin, "codex")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho '"+version+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// A user with the ChatGPT or Codex app and no codex command has a Codex all the same, and the
// behavior check finds it there, as the install script does, rather than calling it unknown.
func TestTheBehaviorCheckFindsTheCodexAnAppCarriesWhenNoneIsOnPath(t *testing.T) {
	apps := t.TempDir()
	want := fakeAppCodex(t, apps, "ChatGPT.app", "codex-cli 0.180.0")
	t.Setenv("PATH", t.TempDir())
	t.Setenv("COGMER_CODEX_BIN", "")
	old := appCodexFolders
	appCodexFolders = func() []string { return []string{filepath.Join(apps, "Codex.app"), filepath.Join(apps, "ChatGPT.app")} }
	t.Cleanup(func() { appCodexFolders = old })

	if got := codexExecutable(); got != want {
		t.Fatalf("the check would run %q; want the app's Codex %q", got, want)
	}
	if got := CodexVersion(); got != "codex-cli 0.180.0" {
		t.Fatalf("the version is %q; want the app's Codex's version", got)
	}
	if !(codexHost{}).Installed() {
		t.Fatal("Codex is reported as not installed though an app carries it")
	}

	named := filepath.Join(t.TempDir(), "codex")
	t.Setenv("COGMER_CODEX_BIN", named)
	if got := codexExecutable(); got != named {
		t.Fatalf("COGMER_CODEX_BIN names %q, but the check would run %q", named, got)
	}
}

// With no Codex anywhere, the check says so in words, and records nothing.
func TestTheBehaviorCheckSaysPlainlyWhenNoCodexIsFound(t *testing.T) {
	useHome(t)
	t.Setenv("PATH", t.TempDir())
	t.Setenv("COGMER_CODEX_BIN", "")
	t.Setenv("COGMER_PREFLIGHT", "")
	old := appCodexFolders
	appCodexFolders = func() []string { return nil }
	t.Cleanup(func() { appCodexFolders = old })

	r, w, _ := os.Pipe()
	stderr := os.Stderr
	os.Stderr = w
	EnsureCodexVerified()
	os.Stderr = stderr
	w.Close()
	out, _ := io.ReadAll(r)
	if string(out) != noCodexLine+"\n" {
		t.Fatalf("with no Codex the check printed %q; want %q", out, noCodexLine)
	}
	if _, ok := loadVerifications()["codex:unknown"]; ok {
		t.Fatal("the check recorded a result for a Codex that is not there")
	}
}
