package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A command the model's shell runs in Codex's sandbox, which cannot write the state directory, runs
// nothing and says where cogmer's commands run, and a command that can write it runs as any command does
// (D-525, a Codex command runs as the tool of an MCP server the plugin declares).
func TestACodexCommandThatCannotWriteTheStateDirectoryRunsNothing(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes a directory whatever its mode")
	}
	sid := "019b2c4e-7a1f-7d02-9c3e-1f2a3b4c5d6e"
	// A state directory the sandbox lets the command read but not write, as on a Mac.
	readOnly := filepath.Join(t.TempDir(), ".cogmer")
	if err := os.MkdirAll(filepath.Join(readOnly, "codex-hooks"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(readOnly, "codex-hooks", sid), nil)
	if err := os.Chmod(readOnly, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(readOnly, 0o700) })
	for _, out := range []string{
		codexCommandIn(t, readOnly, sid, []string{"CODEX_SANDBOX=seatbelt"}, "start"),
		codexCommandIn(t, readOnly, sid, nil, "join", "https://sign.example.test/i#abc"),
	} {
		if strings.Contains(out, "RAN") || !strings.Contains(out, "Nothing was done") || !strings.Contains(out, "cogmer tool") {
			t.Errorf("a command that cannot write the state directory got %q", out)
		}
	}
	// A state directory that does not exist yet and cannot be made.
	parent := t.TempDir()
	if err := os.Chmod(parent, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(parent, 0o700) })
	if out := codexCommandIn(t, filepath.Join(parent, ".cogmer"), sid, nil, "start"); strings.Contains(out, "RAN") {
		t.Errorf("a command that cannot make the state directory got %q", out)
	}

	home := filepath.Join(t.TempDir(), ".cogmer")
	if out := codexCommandIn(t, home, sid, []string{"CODEX_SANDBOX=seatbelt"}, "start"); !strings.Contains(out, "RAN start") {
		t.Errorf("a command that can write the state directory got %q", out)
	}
	entries, _ := os.ReadDir(home)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".write-check") {
			t.Errorf("the check left %s in the state directory", e.Name())
		}
	}
}

// The Codex skill runs commands through cogmer's tool and never asks Codex to open the sandbox to the
// network or to cogmer's state directory: a shell that could write the directory could change the
// membership database past every check cogmer makes, as a sandbox check on 2026-12-29 saw it end a pause.
func TestTheCodexSkillRunsCommandsThroughTheToolAndAsksForNoAccess(t *testing.T) {
	b, err := os.ReadFile("../../plugin/codex-skills/cogmer/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	skill := string(b)
	for _, grant := range []string{"file_system", `"write"`, "COGMER_HOME", "request_permissions", "require_escalated", "network"} {
		if strings.Contains(skill, grant) {
			t.Errorf("the Codex skill asks for access beyond the sandbox (%s)", grant)
		}
	}
	if !strings.Contains(skill, "`cogmer` tool") {
		t.Error("the Codex skill does not name cogmer's tool")
	}
	// A call Codex cannot ask about, in `codex exec` or a session whose approval policy is never, is
	// cancelled, and the skill tells the user how one "Always allow" makes those run (B55, codex exec
	// runs an MCP tool the configuration approves without asking).
	for _, want := range []string{"`codex exec`", "approval policy is never", "\"Always allow\""} {
		if !strings.Contains(skill, want) {
			t.Errorf("the Codex skill does not say what to do when Codex cannot ask (%s)", want)
		}
	}
}

func codexBehavior(t *testing.T, id string) Behavior {
	t.Helper()
	for _, b := range CodexBehaviors {
		if b.ID == id {
			return b
		}
	}
	t.Fatalf("%s is not in the Codex behaviors", id)
	return Behavior{}
}

func TestB39DetectsACodexThatSandboxesItsHooks(t *testing.T) {
	b := codexBehavior(t, "B39")
	if err := b.Check(&Probe{HookWroteOutside: true}); err != nil {
		t.Errorf("a hook that wrote outside the sandbox failed the check: %v", err)
	}
	if b.Check(&Probe{}) == nil {
		t.Error("a hook that could not write outside the sandbox passed")
	}
}

// B47 passes only when the sandboxed shell could write its workspace and not the session's rollout,
// and fails where the rollout is writable, or where nothing says either way.
func TestB47DetectsACodexWhoseSandboxLetsItsShellWriteTheRollout(t *testing.T) {
	b := codexBehavior(t, "B47")
	if err := b.Check(&Probe{ToolRan: true, CodexRolloutAppend: "closed", CodexWorkspaceAppend: "writable"}); err != nil {
		t.Errorf("a sandbox that keeps the rollout closed failed the check: %v", err)
	}
	for name, p := range map[string]*Probe{
		"a writable rollout":       {ToolRan: true, CodexRolloutAppend: "writable", CodexWorkspaceAppend: "writable"},
		"no rollout to open":       {ToolRan: true, CodexRolloutAppend: "unknown", CodexWorkspaceAppend: "writable"},
		"a workspace it can't use": {ToolRan: true, CodexRolloutAppend: "closed", CodexWorkspaceAppend: "closed"},
		"a tool that never ran":    {},
	} {
		if b.Check(p) == nil {
			t.Errorf("%s passed", name)
		}
	}
}

// B48 is the same check for a sandbox with the network allowed.
func TestB48DetectsACodexWhoseGrantedSandboxLetsItsShellWriteTheRollout(t *testing.T) {
	b := codexBehavior(t, "B48")
	if err := b.Check(&Probe{CodexGrantedRolloutAppend: "closed", CodexGrantedWorkspaceAppend: "writable"}); err != nil {
		t.Errorf("a granted sandbox that keeps the rollout closed failed the check: %v", err)
	}
	if b.Check(&Probe{CodexGrantedRolloutAppend: "writable", CodexGrantedWorkspaceAppend: "writable"}) == nil {
		t.Error("a granted sandbox that lets the shell write the rollout passed")
	}
	if b.Check(&Probe{CodexGrantedRolloutAppend: "unknown: codex sandbox failed", CodexGrantedWorkspaceAppend: "unknown: codex sandbox failed"}) == nil {
		t.Error("a check that could not run passed")
	}
}

// The append check's shell lines report a file they can open for appending as writable and one they
// cannot as closed, and change neither file, so that B47 and B48 read what the sandbox allowed.
func TestTheAppendCheckReportsWhatItCouldOpenAndWritesNothing(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root opens a file whatever its mode")
	}
	dir := t.TempDir()
	rollout := filepath.Join(dir, "rollout.jsonl")
	writeFile(t, rollout, []byte("{}\n"))
	run := func(args ...string) []string {
		cmd := exec.Command("sh", append([]string{"-c", appendCheck, "sh"}, args...)...)
		cmd.Dir = dir
		out, err := cmd.Output()
		if err != nil {
			t.Fatal(err)
		}
		return strings.Fields(string(out))
	}
	if got := run(rollout); strings.Join(got, " ") != "writable writable" {
		t.Errorf("a writable rollout read %v", got)
	}
	if err := os.Chmod(rollout, 0o400); err != nil {
		t.Fatal(err)
	}
	if got := run(rollout); strings.Join(got, " ") != "closed writable" {
		t.Errorf("a read-only rollout read %v", got)
	}
	if got := run(filepath.Join(dir, "missing.jsonl")); strings.Join(got, " ") != "unknown writable" {
		t.Errorf("a missing rollout read %v", got)
	}
	if b, _ := os.ReadFile(rollout); string(b) != "{}\n" {
		t.Errorf("the check changed the rollout to %q", b)
	}
	// The probe's tool finds the rollout the prompt hook named, and the lines read in order.
	writeFile(t, filepath.Join(dir, "rollout-path.txt"), []byte(rollout))
	cmd := exec.Command("sh", "-c", probeToolScript)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CODEX_THREAD_ID=thread-1", "CODEX_SANDBOX=seatbelt", "CODEX_SANDBOX_NETWORK_DISABLED=")
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	session, mark, r, w := toolSessionLines(string(out))
	if session != "thread-1" || mark != "seatbelt" || r != "closed" || w != "writable" {
		t.Errorf("the probe's tool wrote %q, read as %q %q %q %q", out, session, mark, r, w)
	}
}

// B49 fails when a command in Codex's sandbox with the network allowed can write cogmer's state
// directory, and when the check could not tell.
func TestB49DetectsACodexWhoseGrantedSandboxLetsItsShellWriteTheStateDirectory(t *testing.T) {
	b := codexBehavior(t, "B49")
	if err := b.Check(&Probe{CodexGrantedStateWrite: "closed"}); err != nil {
		t.Errorf("a sandbox that keeps the state directory closed failed the check: %v", err)
	}
	for _, found := range []string{"writable", "unknown: codex sandbox failed", ""} {
		if b.Check(&Probe{CodexGrantedStateWrite: found}) == nil {
			t.Errorf("a sandbox whose state directory check found %q passed", found)
		}
	}
}

// B50 fails when Codex gives a hook's added context in a role other than the developer's, and when the
// probe saw no hook context at all.
func TestB50DetectsACodexThatGivesAHooksContextInAnotherRole(t *testing.T) {
	b := codexBehavior(t, "B50")
	if err := b.Check(&Probe{CodexHookContextRoles: []string{"developer"}}); err != nil {
		t.Errorf("hook context as a developer message failed the check: %v", err)
	}
	if b.Check(&Probe{CodexHookContextRoles: []string{"user"}}) == nil {
		t.Error("hook context as a user message passed")
	}
	if b.Check(&Probe{}) == nil {
		t.Error("a probe that saw no hook context passed")
	}
}

// The rollout reader finds the role of each message Codex marks as a hook's context, as Codex 0.175.0
// recorded it on 2026-12-31, and no other message's.
func TestTheHookContextRolesAreReadFromTheRollout(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	writeFile(t, path, []byte(`{"type":"response_item","payload":{"type":"message","role":"developer","content":[{"type":"input_text","text":"note"}],"internal_chat_message_metadata_passthrough":{"turn_id":"t","content_item_kinds":["hooks.additional_context"]}}}
{"type":"response_item","payload":{"type":"message","role":"user","content":[{"type":"input_text","text":"hi"}],"internal_chat_message_metadata_passthrough":{"turn_id":"t","content_item_kinds":["unknown"]}}}
`))
	if got := codexHookContextRolesIn(path); len(got) != 1 || got[0] != "developer" {
		t.Errorf("read the roles %v", got)
	}
}

// B51 fails when Codex records a block at the cap shortened or not at all, and when the probe's block
// was too short to show anything; it passes when the block at the cap is recorded whole.
func TestB51DetectsACodexThatDoesNotTakeABlockAtTheCapWhole(t *testing.T) {
	b := codexBehavior(t, "B51")
	block := codexProbeBlock("SENTINEL-51")
	if len(block) < defaultMaxInjectedBlock-1500 || len(block) > defaultMaxInjectedBlock {
		t.Fatalf("the probe's block is %d characters, not near the cap of %d", len(block), defaultMaxInjectedBlock)
	}
	if !strings.Contains(block, "SENTINEL-51") {
		t.Fatal("the probe's block does not hold the codeword")
	}
	if err := b.Check(&Probe{InjectedText: block, ObservedBlocks: []string{"other", block}}); err != nil {
		t.Errorf("a block recorded whole failed the check: %v", err)
	}
	if b.Check(&Probe{InjectedText: block, ObservedBlocks: []string{block[:2000]}}) == nil {
		t.Error("a block recorded as its first 2,000 characters passed")
	}
	if b.Check(&Probe{InjectedText: block}) == nil {
		t.Error("a block never recorded passed")
	}
	if b.Check(&Probe{InjectedText: "short", ObservedBlocks: []string{"short"}}) == nil {
		t.Error("a probe block far under the cap passed")
	}
}
