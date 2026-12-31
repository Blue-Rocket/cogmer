package main

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A command Codex ran in its sandbox is run by the daemon as a process of its own, with the session's
// identity and none the daemon carried, its arguments as the shell-free request gave them, and stop
// refused, since stopping the daemon would end the request that asked, and a session whose own record
// shows no call of the command cannot have it run (D-510).
func TestTheDaemonRunsACodexCommandFromTheSandboxAsItsOwnProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in program is a shell script")
	}
	d, _ := testDaemon(t)
	srv := localTestServer(t, d)
	self := filepath.Join(t.TempDir(), "cogmer")
	writeFile(t, self, []byte("#!/bin/sh\nprintf 'ARG<%s>\\n' \"$@\"\necho \"HOST=$COGMER_HOST THREAD=$CODEX_THREAD_ID CLAUDE=${CLAUDE_CODE_SESSION_ID:-none} HOME=$COGMER_HOME\"\n"))
	if err := os.Chmod(self, 0o755); err != nil {
		t.Fatal(err)
	}
	orig := codexRunSelf
	codexRunSelf = func() (string, error) { return self, nil }
	t.Cleanup(func() { codexRunSelf = orig })
	// A session with no rollout runs nothing, whatever it names.
	t.Setenv("CODEX_HOME", t.TempDir())
	if codexCallRunning("019b-thread", "rooms") {
		t.Error("a session with no record of the call counts as running it")
	}
	running := map[string]bool{"019b-thread": true}
	origRunning := codexCallRunning
	codexCallRunning = func(thread, sub string) bool { return running[thread] }
	t.Cleanup(func() { codexCallRunning = origRunning })
	t.Setenv("CLAUDE_CODE_SESSION_ID", "the-session-that-started-the-daemon")

	run := func(req codexRunRequest) (int, string) {
		raw, _ := json.Marshal(req)
		resp, err := localPost(localClient(0), srv.URL+"/codex/command", raw)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	code, out := run(codexRunRequest{Thread: "019b-thread", Args: []string{"join", "x;touch $(id)"}})
	if code != http.StatusOK || !strings.Contains(out, "ARG<join>\nARG<x;touch $(id)>\n") {
		t.Errorf("the daemon's run got %d %q", code, out)
	}
	if !strings.Contains(out, "HOST=codex THREAD=019b-thread CLAUDE=none HOME="+homeDir()) {
		t.Errorf("the daemon ran the command with another identity: %q", out)
	}
	for _, req := range []codexRunRequest{
		{Thread: "019b-thread", Args: []string{"stop"}},
		{Thread: "019b-thread", Args: []string{"doctor"}},
		{Thread: "019b-thread", Args: []string{"health", "extended"}},
		{Thread: "another-thread", Args: []string{"leave"}},
		{Thread: "019b-thread", Args: []string{"daemon"}},
		{Thread: "019b-thread"},
		{Thread: "../x", Args: []string{"rooms"}},
		{Args: []string{"rooms"}},
	} {
		if code, out := run(req); code == http.StatusOK || strings.Contains(out, "ARG<") {
			t.Errorf("the daemon ran %+v: %d %q", req, code, out)
		}
	}
}
