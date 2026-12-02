//go:build !windows

package main

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// phraseStateDir makes a state directory as a release before this one left it for a machine whose
// identity was made from a recovery phrase: its identity, its key, its data version, a membership
// database and a room database, each with bytes of its own, and returns the bytes and mode of every
// file in it.
func phraseStateDir(t *testing.T) (string, map[string]string) {
	t.Helper()
	home := filepath.Join(t.TempDir(), ".cogmer")
	id := newTestUser(t).machine(t, "desktop")
	if err := saveIdentityIn(home, id); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"identity.key":      "a key a release before this one wrote\n",
		dataVersionFile:     "1\n",
		"membership.db":     "the membership database a release before this one wrote",
		"rooms/abc.db":      "a room's database",
		"shared.key":        "the shared key\n",
		"bound-sessions/s1": "",
	} {
		p := filepath.Join(home, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return home, snapshotDir(t, home)
}

// snapshotDir is every file under dir, by its path, as its mode and its bytes.
func snapshotDir(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if e.IsDir() {
			out[rel+"/"] = info.Mode().String()
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		out[rel] = info.Mode().String() + " " + string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// A daemon that finds an identity made from a recovery phrase leaves every file of the state
// directory as it was and runs nothing as that identity, and the only file it adds is its state
// mark, which says what to install. A command says the same, and a hook says nothing (D-372, an
// identity made from a recovery phrase runs only in the move release).
func TestAPhraseIdentityIsLeftUntouchedAndToldToInstallTheMoveRelease(t *testing.T) {
	bin := buildVersion(t, t.TempDir(), "0.11.0")
	home, before := phraseStateDir(t)
	addr := freeAddr(t)
	run := func(stdin string, args ...string) (string, int) {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Env = append(os.Environ(), "COGMER_HOME="+home, "COGMER_ADDR="+addr, "COGMER_PEER_ADDR="+freeAddr(t),
			"COGMER_HOST=claude", "CLAUDE_CODE_SESSION_ID=s1", "COGMER_PREFLIGHT=off", "COGMER_IDENTITY_PAGE=off")
		cmd.Stdin = strings.NewReader(stdin)
		var out bytes.Buffer
		cmd.Stdout, cmd.Stderr = &out, &out
		done := make(chan error, 1)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		go func() { done <- cmd.Wait() }()
		select {
		case err := <-done:
			code := 0
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			}
			return out.String(), code
		case <-time.After(15 * time.Second):
			_ = cmd.Process.Kill()
			t.Fatalf("cogmer %v ran on with an identity made from a recovery phrase:\n%s", args, out.String())
			return "", 0
		}
	}

	out, code := run("", "daemon")
	if code != 0 || !strings.Contains(out, "not starting") {
		t.Errorf("the daemon exited %d and logged:\n%s", code, out)
	}
	if daemonAlreadyServing(addr) {
		t.Error("a daemon serves for an identity made from a recovery phrase")
	}
	for _, args := range [][]string{{"whoami"}, {"rooms"}, {"stop"}} {
		out, code := run("", args...)
		if code != 0 || strings.TrimSpace(out) != needsMoveText {
			t.Errorf("cogmer %v exited %d and said:\n%s", args, code, out)
		}
	}
	if out, code := run(`{"session_id":"s1","prompt":"hello"}`, "hook", "prompt"); code != 0 || out != "" {
		t.Errorf("the prompt hook exited %d and said %q", code, out)
	}

	after := snapshotDir(t, home)
	for path, was := range before {
		if after[path] != was {
			t.Errorf("%s changed: it was %q and is %q", path, was, after[path])
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok && path != "daemon-state" {
			t.Errorf("%s was added to the state directory", path)
		}
	}
	f := markLine(t, home)
	if f[0] != needsMoveState || f[2] != needsMoveText {
		t.Errorf("the daemon's mark is %q", f)
	}

	// The session's start shows the one line, and tells the model the same.
	root, _ := cliHarness(t)
	src, err := os.ReadFile("../../plugin/hooks-handlers/session-start.sh")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "hooks-handlers", "session-start.sh")
	if err := writeExecutable(path, src, 0o755); err != nil {
		t.Fatal(err)
	}
	start := func(addr string) (system, context string) {
		t.Helper()
		cmd := exec.Command("bash", path)
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home, "COGMER_HOME=" + home, "CLAUDE_PLUGIN_ROOT=" + root,
			"COGMER_BIN=/missing", "COGMER_ADDR=" + addr}
		raw, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		var v struct {
			System string `json:"systemMessage"`
			H      struct {
				C string `json:"additionalContext"`
			} `json:"hookSpecificOutput"`
		}
		if err := json.Unmarshal(raw, &v); err != nil {
			t.Fatalf("the hook did not emit one JSON value: %v\n%s", err, raw)
		}
		return v.System, v.H.C
	}
	if system, context := start("127.0.0.1:1"); system != needsMoveText || !strings.Contains(context, needsMoveText) {
		t.Errorf("the session's start showed %q and told the model %q", system, context)
	}
	// A daemon of an earlier release that still runs for the identity does not hide the line.
	older := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"peerId":"x","version":"0.10.5"}`))
	}))
	defer older.Close()
	if system, _ := start(strings.TrimPrefix(older.URL, "http://")); system != needsMoveText {
		t.Errorf("beside a daemon of an earlier release, the session's start showed %q", system)
	}
}

// A passkey identity, and a machine with no identity yet, are not taken for one made from a
// recovery phrase.
func TestOnlyAnIdentityMadeFromAPhraseIsGuarded(t *testing.T) {
	home := t.TempDir()
	t.Setenv("COGMER_HOME", home)
	if phraseIdentityHere() {
		t.Error("a state directory with no identity is taken for one made from a phrase")
	}
	if err := saveIdentityIn(home, &Identity{PeerID: "peer", User: "p256:abc"}); err != nil {
		t.Fatal(err)
	}
	if phraseIdentityHere() {
		t.Error("a passkey identity is taken for one made from a phrase")
	}
	if err := saveIdentityIn(home, newTestUser(t).machine(t, "desktop")); err != nil {
		t.Fatal(err)
	}
	if !phraseIdentityHere() {
		t.Error("an identity made from a phrase is not guarded")
	}
}
