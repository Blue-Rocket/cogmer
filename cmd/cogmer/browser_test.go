package main

import (
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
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

// serveTestDaemon serves a daemon's local routes at a free loopback address, which COGMER_ADDR
// names, and records each page the daemon opens. fail makes the daemon's opener fail.
func serveTestDaemon(t *testing.T, fail bool) (opened *[]string) {
	t.Helper()
	d, _ := testDaemon(t)
	opened = new([]string)
	var mu sync.Mutex
	d.opener = func(url string) error {
		if fail {
			return errors.New("could not open a browser (no screen)")
		}
		mu.Lock()
		defer mu.Unlock()
		*opened = append(*opened, url)
		return nil
	}
	local := freeAddr(t)
	t.Setenv("COGMER_ADDR", local)
	ln, err := net.Listen("tcp", local)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: d.LocalHandler()}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return opened
}

// failCommandOpener makes a command's own attempt to open a page fail, as Codex's sandbox makes it.
func failCommandOpener(t *testing.T) {
	t.Helper()
	was := commandOpener
	commandOpener = func(string) error { return errors.New("could not open a browser (exit status 1)") }
	t.Cleanup(func() { commandOpener = was })
}

// A command whose own attempt to open the page fails, as one Codex runs in its sandbox does, asks the
// daemon, which a hook started outside the sandbox, to open it, and the page opens.
func TestACommandThatCannotOpenThePageAsksTheDaemonToOpenIt(t *testing.T) {
	opened := serveTestDaemon(t, false)
	failCommandOpener(t)
	t.Setenv("CODEX_SANDBOX", "seatbelt")
	var b strings.Builder
	openPage(&b, "machines")
	if len(*opened) != 1 || (*opened)[0] != identityPageURL("machines") {
		t.Fatalf("the daemon opened %v, want the identity page's machines section; the command said:\n%s", *opened, b.String())
	}
	if !strings.Contains(b.String(), "Opened the page in your browser") || strings.Contains(b.String(), "sandbox") {
		t.Errorf("the command did not say the page is open:\n%s", b.String())
	}
}

// When neither the command nor the daemon can open the page, the command gives its address on a line
// of its own for the user to open.
func TestAPageNeitherTheCommandNorTheDaemonCanOpenIsGivenAsAnAddress(t *testing.T) {
	serveTestDaemon(t, true)
	failCommandOpener(t)
	t.Setenv("CODEX_SANDBOX", "")
	var b strings.Builder
	openPage(&b, "")
	lines := strings.Split(strings.TrimRight(b.String(), "\n"), "\n")
	if lines[len(lines)-1] != identityPageURL("") || !strings.Contains(b.String(), "your own browser") {
		t.Errorf("the address was not given on a line of its own:\n%s", b.String())
	}
}

// The daemon opens only its own identity page: a request names a section, never an address, an
// unknown section is refused, and a web page, which cannot send the local header, cannot ask at all.
func TestTheDaemonOpensOnlyItsOwnIdentityPageAndOnlyForItsOwnCode(t *testing.T) {
	opened := serveTestDaemon(t, false)
	post := func(body string, header bool) int {
		req, err := http.NewRequest(http.MethodPost, "http://"+addr()+"/identity/open", strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if header {
			req.Header.Set(localGuardHeader, localGuardValue)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	for _, body := range []string{`{"section":"https://evil.example/"}`, `{"section":"x\"><script>"}`} {
		if code := post(body, true); code != http.StatusBadRequest {
			t.Errorf("%s got %d, want it refused", body, code)
		}
	}
	if code := post(`{"section":""}`, false); code != http.StatusForbidden {
		t.Errorf("a request without the local header got %d, want it refused", code)
	}
	if len(*opened) != 0 {
		t.Fatalf("the daemon opened %v for a request it should have refused", *opened)
	}
	if code := post(`{"section":"machines"}`, true); code != http.StatusOK || len(*opened) != 1 || (*opened)[0] != identityPageURL("machines") {
		t.Errorf("its own code's request got %d and opened %v", code, *opened)
	}
}
