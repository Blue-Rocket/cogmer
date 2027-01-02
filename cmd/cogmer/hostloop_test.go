package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A session counts as one whose shell runs apart from its hooks only where Claude Desktop gives its
// hooks the folder it gives a local Cowork session's, and never in a cloud session (B52, D-524).
func TestOnlyALocalCoworkSessionsHooksCountAsRunningApartFromItsShell(t *testing.T) {
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	local := "/var/folders/1m/x/T/claude-hostloop-plugins/82c1c3dae8a61226"
	if !hostLoopSession(env(map[string]string{"CLAUDE_CONFIG_DIR": local})) {
		t.Error("a local Cowork session's hooks do not count")
	}
	for name, kv := range map[string]map[string]string{
		"an ordinary Claude Code session":  {"CLAUDE_CONFIG_DIR": "/Users/u/.claude"},
		"no folder named":                  {},
		"a Cowork cloud session":           {"CLAUDE_CONFIG_DIR": local, "CLAUDE_CODE_ENTRYPOINT": "remote_cowork"},
		"a Claude Code on the web session": {"CLAUDE_CONFIG_DIR": local, "CLAUDE_CODE_REMOTE": "true"},
	} {
		if hostLoopSession(env(kv)) {
			t.Errorf("%s counts as a local Cowork session", name)
		}
	}
}

// The hook carries out every command the plugin gives, with the lines its file gives, so that no
// command a user types in a local Cowork session is left to a shell that cannot reach cogmer (D-524).
func TestTheHookFindsEveryCommandsLinesInItsFile(t *testing.T) {
	files, _ := filepath.Glob("../../plugin/commands/*.md")
	if len(files) < 10 {
		t.Skip("plugin commands not readable")
	}
	bang := regexp.MustCompile("(?m)^!`(.*)`$")
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".md")
		src, _ := os.ReadFile(f)
		want := bang.FindAllStringSubmatch(string(src), -1)
		got := hostLoopLines("../../plugin", name)
		if len(got) != len(want) || len(got) == 0 {
			t.Errorf("%s: the hook reads %d lines of the %d the file runs", name, len(got), len(want))
			continue
		}
		for i, args := range got {
			if !strings.HasSuffix(want[i][1], `/cli.sh" `+strings.Join(args, " ")) {
				t.Errorf("%s: the hook runs %q where the file runs %q", name, args, want[i][1])
			}
		}
	}
	if hostLoopLines("../../plugin", "../cli") != nil || hostLoopLines("../../plugin", "no-such-command") != nil {
		t.Error("a name that is no command gave lines")
	}
}

// Usability run 34: in a local Cowork session, /cogmer:room-join blizzard-outcrop was heard by the
// computer's daemon each time it was sent, while the host refused the command's own line and the
// model ran it in a sandbox whose cogmer had no rooms, so the join never happened and the session was
// told to send it again. The prompt hook now carries the command out on the computer, for the
// session, and tells the model what it printed and not to run it (D-524, a local Cowork session's
// typed commands are carried out by its prompt hook on the user's computer).
func TestTheHookCarriesOutACommandTypedInALocalCoworkSession(t *testing.T) {
	var ran [][]string
	old := runHostLoopScript
	t.Cleanup(func() { runHostLoopScript = old })
	runHostLoopScript = func(_ context.Context, root, sid string, args []string) string {
		if root != "../../plugin" || sid != "2a83ce41-5d76-4b12-b27a-e56d7b86548a" {
			t.Errorf("ran in %q for session %q", root, sid)
		}
		ran = append(ran, args)
		return "printed by " + strings.Join(args, " ") + "\n"
	}
	t.Setenv("COGMER_HOST", "claude")
	t.Setenv("CLAUDE_PLUGIN_ROOT", "../../plugin")
	t.Setenv("CLAUDE_CODE_ENTRYPOINT", "")
	t.Setenv("CLAUDE_CODE_REMOTE", "")
	payload := map[string]any{"session_id": "2a83ce41-5d76-4b12-b27a-e56d7b86548a"}

	t.Setenv("CLAUDE_CONFIG_DIR", "/Users/u/.claude")
	if got := hostLoopCommand(payload, claudeHost{}, "room-join"); got != "" || len(ran) != 0 {
		t.Fatalf("an ordinary session's hook ran %v and said %q, when its host runs the command's own line", ran, got)
	}

	t.Setenv("CLAUDE_CONFIG_DIR", "/var/folders/1m/x/T/claude-hostloop-plugins/82c1c3dae8a61226")
	got := hostLoopCommand(payload, claudeHost{}, "room-join")
	if len(ran) != 1 || strings.Join(ran[0], " ") != "join --typed" {
		t.Fatalf("the hook ran %v, want the join with what the user typed", ran)
	}
	for _, want := range []string{"cogmer has carried out /cogmer:room-join", "printed by join --typed", "do not run the command"} {
		if !strings.Contains(got, want) {
			t.Errorf("the model was told %q, which lacks %q", got, want)
		}
	}

	ran = nil
	_ = hostLoopCommand(payload, claudeHost{}, "room-status")
	if len(ran) != 3 || ran[0][0] != "rooms" || ran[1][0] != "people" || ran[2][0] != "where" {
		t.Errorf("room-status ran %v, want its three lines in order", ran)
	}
	ran = nil
	if got := hostLoopCommand(map[string]any{"session_id": "../x"}, claudeHost{}, "room-join"); got != "" || len(ran) != 0 {
		t.Errorf("a session named with a path ran %v", ran)
	}
	if got := hostLoopCommand(payload, codexHost{}, "room-join"); got != "" {
		t.Errorf("a Codex hook carried out a command: %q", got)
	}
}

// A command run in a local Cowork session's sandbox, which has no cogmer that can hear the user,
// does nothing and says where cogmer runs, rather than unpacking and starting a cogmer there that
// registers a machine of no use with the relay; the hook's own run, and a cloud session's, run the
// program (B52, D-524).
func TestACommandRunInALocalCoworkSandboxDoesNothingAndSaysWhereCogmerRuns(t *testing.T) {
	plain, home := cliHarness(t)
	for _, mark := range []string{"claude-hostloop-plugins", ".remote-plugins"} {
		root := filepath.Join(t.TempDir(), mark, "plugin_01")
		if err := os.MkdirAll(filepath.Dir(root), 0o755); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("cp", "-R", plain, root).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		if err := os.MkdirAll(filepath.Join(home, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := writeExecutable(filepath.Join(home, "bin", "cogmer"), []byte("#!/usr/bin/env bash\necho ran-the-program\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		run := func(extra ...string) string {
			cmd := exec.Command("bash", filepath.Join(root, "cli.sh"), "whoami")
			cmd.Env = append([]string{"PATH=/usr/bin:/bin", "HOME=" + home, "COGMER_HOME=" + home}, extra...)
			out, _ := cmd.CombinedOutput()
			return string(out)
		}
		if got := run(); !strings.Contains(got, "Nothing was done here") || strings.Contains(got, "ran-the-program") {
			t.Errorf("under %s the sandbox's run said %q", mark, got)
		}
		for _, extra := range []string{hostLoopVar + "=1", "CLAUDE_CODE_ENTRYPOINT=remote_cowork", "CLAUDE_CODE_REMOTE=true"} {
			if got := run(extra); !strings.Contains(got, "ran-the-program") {
				t.Errorf("under %s with %s the command did not run the program: %q", mark, extra, got)
			}
		}
	}
	if out, _ := runCLI(t, plain, home, "whoami"); strings.Contains(out, "Nothing was done here") {
		t.Errorf("a command from an ordinary plugin folder was refused: %q", out)
	}
}

// Each command's fallback section tells the model to take the output the prompt hook gave in a local
// Cowork session and to run nothing, before it tells the model to run the command's lines itself,
// which in that session run in a sandbox that reaches no cogmer (D-524).
func TestEachCommandTakesTheHooksOutputBeforeRunningItsLines(t *testing.T) {
	files, _ := filepath.Glob("../../plugin/commands/*.md")
	if len(files) < 10 {
		t.Skip("plugin commands not readable")
	}
	for _, f := range files {
		src, _ := os.ReadFile(f)
		body := string(src)
		start := strings.Index(body, "## If the output above is missing\n")
		block := strings.Index(body, "`<cogmer-command-output>` block")
		run := strings.Index(body, "yourself with the Bash tool")
		if start < 0 || block < start || run < block {
			t.Errorf("%s does not tell the model to take the hook's output before running its lines", f)
		}
	}
	if !strings.Contains(hostLoopContextFrame, "<cogmer-command-output>") {
		t.Error("the hook's block is not the one the command files name")
	}
}

// A local Cowork session's model is told at the session's start that cogmer carries out the commands
// its user types and that its own shell cannot reach cogmer, and no other session's is (D-524).
func TestALocalCoworkSessionIsToldAtItsStartThatItsShellCannotReachCogmer(t *testing.T) {
	root, home := cliHarness(t)
	src, err := os.ReadFile("../../plugin/hooks-handlers/session-start.sh")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "hooks-handlers", "session-start.sh")
	if err := writeExecutable(path, src, 0o755); err != nil {
		t.Fatal(err)
	}
	start := func(extra ...string) string {
		t.Helper()
		cmd := exec.Command("bash", path)
		cmd.Env = append([]string{"PATH=/usr/bin:/bin", "HOME=" + home, "COGMER_HOME=" + home, "CLAUDE_PLUGIN_ROOT=" + root,
			"COGMER_BIN=/missing", "COGMER_ADDR=127.0.0.1:1"}, extra...)
		raw, _ := cmd.Output()
		return string(raw)
	}
	const told = "the shell you run commands in is a sandbox apart from it"
	if got := start("CLAUDE_CONFIG_DIR=/var/folders/x/T/claude-hostloop-plugins/82c1"); !strings.Contains(got, told) {
		t.Errorf("a local Cowork session's start said %q", got)
	}
	if got := start("CLAUDE_CONFIG_DIR=" + home); strings.Contains(got, told) {
		t.Errorf("an ordinary session's start said %q", got)
	}
}

// B52's check fails where a shell with a local Cowork session's folder runs it beside the hooks, and
// passes in the hook's own run of a command and in any other session.
func TestB52FailsWhereTheShellRunsBesideTheHooks(t *testing.T) {
	var check func(*Probe) error
	for _, b := range Behaviors {
		if b.ID == "B52" {
			check = b.Check
		}
	}
	if check == nil {
		t.Fatal("B52 is not in the registry")
	}
	t.Setenv("CLAUDE_CODE_ENTRYPOINT", "")
	t.Setenv("CLAUDE_CODE_REMOTE", "")
	t.Setenv(hostLoopVar, "")
	t.Setenv("CLAUDE_CONFIG_DIR", "/Users/u/.claude")
	if err := check(nil); err != nil {
		t.Errorf("an ordinary session failed: %v", err)
	}
	t.Setenv("CLAUDE_CONFIG_DIR", "/var/folders/x/T/claude-hostloop-plugins/82c1")
	if err := check(nil); err == nil {
		t.Error("a shell beside a local Cowork session's hooks passed")
	}
	t.Setenv(hostLoopVar, "1")
	if err := check(nil); err != nil {
		t.Errorf("the hook's own run failed: %v", err)
	}
}
