package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeBrowsers puts a program of every name the opener runs at the front of PATH. Each
// writes a marker file, so a test can tell whether a page would have been opened on the
// machine that runs the tests.
func fakeBrowsers(t *testing.T) (pathValue, marker string) {
	t.Helper()
	dir := t.TempDir()
	marker = filepath.Join(dir, "opened")
	script := "#!/bin/sh\necho \"$@\" >> " + marker + "\n"
	for _, name := range []string{"open", "xdg-open", "rundll32"} {
		if err := writeExecutable(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir + ":/usr/bin:/bin", marker
}

// A test has no person at the screen. A page opened from one is a stray tab in the
// maintainer's browser that points at a daemon which has already exited, and a full run
// of the suite opened several.
func TestNoTestOpensABrowser(t *testing.T) {
	path, marker := fakeBrowsers(t)
	t.Setenv("PATH", path)
	if err := openInBrowser("http://127.0.0.1:1/identity"); err == nil || !strings.Contains(err.Error(), "could not open a browser") {
		t.Errorf("a test process opened a page, or reported no failure: %v", err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Error("a test process ran a browser")
	}
}

// A command that needs the identity page opens it only when a daemon is there to serve it,
// so the binary runs one.
func TestABinaryBuiltByATestOpensNoBrowser(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the binary")
	}
	dir := t.TempDir()
	bin := buildVersion(t, dir, testBuildVersion)
	path, marker := fakeBrowsers(t)
	hooks, peer := freeAddr(t), freeAddr(t)
	env := []string{"PATH=" + path, "HOME=" + dir, "COGMER_HOME=" + filepath.Join(dir, "home"),
		"COGMER_ADDR=" + hooks, "COGMER_PEER_ADDR=" + peer,
		"COGMER_PREFLIGHT=off", "COGMER_PEERS=", "CLAUDE_CODE_SESSION_ID=s"}
	daemon := exec.Command(bin, "daemon")
	daemon.Env = env
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = daemon.Process.Kill(); _ = daemon.Wait() }()
	waitForVersion(t, hooks, testBuildVersion)

	cmd := exec.Command(bin, "machines")
	cmd.Env = env
	out, _ := cmd.CombinedOutput()
	if _, err := os.Stat(marker); err == nil {
		t.Errorf("a binary built for a test ran a browser:\n%s", out)
	}
	if !strings.Contains(string(out), "needs your cogmer identity") {
		t.Errorf("the command did not say what the page is for:\n%s", out)
	}
}

// A page that could not be opened is given as an address on a line of its own, unindented, so that a
// chat makes it a link, and in Codex's sandbox the user is told the sandbox kept the browser closed
// rather than given an exit status.
func TestAPageThatCouldNotBeOpenedIsGivenAsALinkOnItsOwnLine(t *testing.T) {
	url := "http://127.0.0.1:4782/identity"
	cause := errors.New("could not open a browser (exit status 1)")

	t.Setenv("CODEX_SANDBOX", "")
	var b strings.Builder
	writePageAddress(&b, cause, url)
	lines := strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
	if lines[len(lines)-1] != url {
		t.Errorf("the address is not on a line of its own: %q", b.String())
	}
	if !strings.Contains(b.String(), "exit status 1") || !strings.Contains(b.String(), "your own browser") {
		t.Errorf("outside Codex's sandbox the cause and the instruction are missing: %q", b.String())
	}

	t.Setenv("CODEX_SANDBOX", "seatbelt")
	b.Reset()
	writePageAddress(&b, cause, url)
	lines = strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
	if lines[len(lines)-1] != url || strings.Contains(b.String(), "exit status") || !strings.Contains(b.String(), "Codex's sandbox") {
		t.Errorf("in Codex's sandbox got %q", b.String())
	}
}
