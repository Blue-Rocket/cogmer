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
	return earlierStateDir(t, newPhraseTestUser(t).machine(t, "desktop"), map[string]string{
		dataVersionFile: "1\n",
		"shared.key":    "the shared key\n",
	})
}

// beforeUsersStateDir makes a state directory as a release before user identities, such as
// 0.10.5, left it: an identity with no user, its key, no data version, a membership database and a
// room database.
func beforeUsersStateDir(t *testing.T) (string, map[string]string) {
	t.Helper()
	return earlierStateDir(t, &Identity{PeerID: testIdentity(t).PeerID, UserID: "ann", UserDisplayName: "Ann", MachineID: "desk"}, nil)
}

// earlierStateDir writes id and the files every earlier release left, with the extra files, and
// returns the directory and the bytes and mode of every file in it.
func earlierStateDir(t *testing.T, id *Identity, extra map[string]string) (string, map[string]string) {
	t.Helper()
	home := filepath.Join(t.TempDir(), ".cogmer")
	if err := saveIdentityIn(home, id); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"identity.key":      "a key a release before this one wrote\n",
		"membership.db":     "the membership database a release before this one wrote",
		"rooms/abc.db":      "a room's database",
		"bound-sessions/s1": "",
	}
	for name, body := range extra {
		files[name] = body
	}
	for name, body := range files {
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

// A daemon that finds a state directory from before this release, one whose identity was made from
// a recovery phrase or one a release before user identities wrote, leaves every file of it as it
// was and runs nothing as its user, and the only file it adds is its state mark, which says what
// to do. A command says the same, and a hook says nothing (D-372, a state directory from
// a release before passkey identities is never run by the general release).
func TestAStateDirectoryFromBeforeIsLeftUntouchedAndToldToBackUpAndStartFresh(t *testing.T) {
	bin := buildVersion(t, t.TempDir(), "0.11.0")
	for name, make := range map[string]func(*testing.T) (string, map[string]string){
		"a recovery phrase's":         phraseStateDir,
		"from before user identities": beforeUsersStateDir,
	} {
		t.Run(name, func(t *testing.T) {
			home, before := make(t)
			earlierStateIsLeftUntouched(t, bin, home, before)
		})
	}
}

func earlierStateIsLeftUntouched(t *testing.T, bin, home string, before map[string]string) {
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
			t.Fatalf("cogmer %v ran on with a state directory from before this release:\n%s", args, out.String())
			return "", 0
		}
	}

	out, code := run("", "daemon")
	if code != 0 || !strings.Contains(out, "not starting") {
		t.Errorf("the daemon exited %d and logged:\n%s", code, out)
	}
	if daemonAlreadyServing(addr) {
		t.Error("a daemon serves for a state directory from before this release")
	}
	for _, args := range [][]string{{"whoami"}, {"rooms"}, {"stop"}} {
		out, code := run("", args...)
		if code != 0 || strings.TrimSpace(out) != freshStartText {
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
	if f[0] != needsMoveState || f[2] != freshStartText {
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
	if system, context := start("127.0.0.1:1"); system != freshStartText || !strings.Contains(context, freshStartText) {
		t.Errorf("the session's start showed %q and told the model %q", system, context)
	}
	// A daemon of an earlier release that still runs for the identity does not hide the line.
	older := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true,"peerId":"x","version":"0.10.5"}`))
	}))
	defer older.Close()
	if system, _ := start(strings.TrimPrefix(older.URL, "http://")); system != freshStartText {
		t.Errorf("beside a daemon of an earlier release, the session's start showed %q", system)
	}
}

// A passkey identity, and a machine with no identity yet or with no user identity yet, whose data
// carries this release's version, are not taken for a state directory from before. An identity
// made from a phrase, one with no user and no data version, and an unfinished move to a passkey
// identity are.
func TestOnlyAStateDirectoryFromBeforeIsGuarded(t *testing.T) {
	home := filepath.Join(t.TempDir(), ".cogmer")
	t.Setenv("COGMER_HOME", home)
	if earlierStateHere() {
		t.Error("a state directory that does not exist is taken for one from before")
	}
	if err := saveIdentityIn(home, newTestUser(t).machine(t, "desktop")); err != nil {
		t.Fatal(err)
	}
	if earlierStateHere() {
		t.Error("a passkey identity is taken for one from before")
	}
	for _, f := range movedFiles {
		writeFile(t, filepath.Join(home, f), []byte("[]"))
		if !earlierStateHere() {
			t.Errorf("a state directory holding %s, which an unfinished move left for the new identity to take in, is not guarded", f)
		}
		if err := os.Remove(filepath.Join(home, f)); err != nil {
			t.Fatal(err)
		}
	}
	if err := saveIdentityIn(home, newPhraseTestUser(t).machine(t, "desktop")); err != nil {
		t.Fatal(err)
	}
	if !earlierStateHere() {
		t.Error("an identity made from a phrase is not guarded")
	}
	if err := saveIdentityIn(home, &Identity{PeerID: "peer", UserID: "ann"}); err != nil {
		t.Fatal(err)
	}
	if !earlierStateHere() {
		t.Error("an identity with no user in a state directory with no data version is not guarded")
	}
	if err := writeDataVersion(dataVersion); err != nil {
		t.Fatal(err)
	}
	if earlierStateHere() {
		t.Error("a machine of this release with no user identity yet is taken for one from before")
	}
	if err := os.Rename(home, home+movingSuffix); err != nil {
		t.Fatal(err)
	}
	if !earlierStateHere() {
		t.Error("a new state directory that an unfinished move staged beside this one is not guarded")
	}
}
