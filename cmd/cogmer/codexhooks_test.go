package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A Codex command in a session whose cogmer hooks never ran, because the user has not trusted them,
// says so in one line and still runs, and a session whose prompt hook ran says nothing of it (D-433, a
// Codex command tells a session whose cogmer hooks have not run by a mark its prompt hook leaves).

// untrustedLine is the line a Codex command gives in a session whose hooks have not run.
const untrustedLine = "cogmer's hooks have not run in this Codex session, so nothing in it is captured or shared: " +
	"trust cogmer's hooks (in the ChatGPT or Codex app under Settings > Hooks, in the Codex CLI with /hooks), start a new session, and send $cogmer start there."

// codexCommand runs codex-cli.sh, with cli.sh and a stand-in program that prints what it was given, as
// the skill runs it in the session sid.
func codexCommand(t *testing.T, home, sid string, args ...string) string {
	t.Helper()
	return codexCommandIn(t, home, sid, nil, args...)
}

// codexCommandIn is codexCommand with env added to the command's environment, as Codex adds its
// own to a command it runs in its sandbox.
func codexCommandIn(t *testing.T, home, sid string, env []string, args ...string) string {
	t.Helper()
	root, _ := cliHarness(t)
	src, err := os.ReadFile("../../plugin/codex-cli.sh")
	if err != nil {
		t.Fatal(err)
	}
	if err := writeExecutable(filepath.Join(root, "codex-cli.sh"), src, 0o755); err != nil {
		t.Fatal(err)
	}
	bin := standInProgram(t, t.TempDir(), "cogmer", `echo "RAN $*"`, "echo RAN %*")
	cmd := exec.Command("bash", append([]string{filepath.Join(root, "codex-cli.sh")}, args...)...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home, "COGMER_HOME=" + home, "COGMER_BIN=" + bin,
		"COGMER_ADDR=127.0.0.1:1", "CODEX_THREAD_ID=" + sid}
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestACodexCommandSaysWhenItsSessionsHooksHaveNotRun(t *testing.T) {
	root, home := hookHarness(t)
	sid := "019b2c4e-7a1f-7d02-9c3e-1f2a3b4c5d6e"

	out := codexCommand(t, home, sid, "start")
	if !strings.HasPrefix(out, untrustedLine+"\n") || !strings.Contains(out, "RAN start") {
		t.Errorf("a session whose hooks never ran got %q", out)
	}

	// A prompt in a session in no room ends in the hook script, and still marks the session first.
	if err := os.MkdirAll(filepath.Join(home, "bound-sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	if ran, _ := runHookScript(t, root, home, `{"session_id":"`+sid+`","prompt":"hello"}`, "hook", "--host", "codex", "prompt"); ran {
		t.Error("a prompt in a session in no room reached the program")
	}
	if out := codexCommand(t, home, sid, "start"); strings.Contains(out, "hooks have not run") || !strings.Contains(out, "RAN start") {
		t.Errorf("a session whose prompt hook ran got %q", out)
	}
	if out := codexCommand(t, home, "another-session", "whoami"); !strings.HasPrefix(out, untrustedLine) {
		t.Errorf("another session's mark spoke for this one: %q", out)
	}

	// Only a Codex hook marks a session, and only by an identifier a file can be named for.
	for _, c := range []struct {
		payload string
		args    []string
	}{
		{`{"session_id":"claude-one"}`, []string{"hook", "prompt"}},
		{`{"session_id":"../escape"}`, []string{"hook", "--host", "codex", "prompt"}},
		{`{"turn_id":"t"}`, []string{"hook", "--host", "codex", "stop"}},
	} {
		runHookScript(t, root, home, c.payload, c.args...)
	}
	entries, _ := os.ReadDir(filepath.Join(home, "codex-hooks"))
	if len(entries) != 1 || entries[0].Name() != sid {
		t.Errorf("the marks are %v, want only %s", entries, sid)
	}
	if _, err := os.Stat(filepath.Join(home, "escape")); err == nil {
		t.Error("a payload's identifier named a file outside the marks")
	}

	// An identifier that cannot name a file is not judged, since no mark could match it.
	if out := codexCommand(t, home, "a/b", "whoami"); strings.Contains(out, "hooks have not run") {
		t.Errorf("an identifier with a slash got %q", out)
	}
}

// A Codex session start removes marks untouched for 30 days, and leaves the rest, since a session in
// use marks itself again at each prompt.
func TestACodexSessionStartRemovesOldMarks(t *testing.T) {
	bin := noticeStand(t)
	home := t.TempDir()
	marks := filepath.Join(home, "codex-hooks")
	if err := os.MkdirAll(marks, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(marks, "old"), nil)
	writeFile(t, filepath.Join(marks, "new"), nil)
	old := time.Now().Add(-31 * 24 * time.Hour)
	if err := os.Chtimes(filepath.Join(marks, "old"), old, old); err != nil {
		t.Fatal(err)
	}
	startHook(t, home, bin)
	if _, err := os.Stat(filepath.Join(marks, "old")); err != nil {
		t.Error("a Claude Code session start touched Codex's marks")
	}
	startHook(t, home, bin, "codex")
	if _, err := os.Stat(filepath.Join(marks, "old")); err == nil {
		t.Error("a mark untouched for 31 days was kept")
	}
	if _, err := os.Stat(filepath.Join(marks, "new")); err != nil {
		t.Error("a fresh mark was removed")
	}
}
