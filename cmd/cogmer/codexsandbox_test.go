package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A Codex command that cannot write the state directory, as in Codex's sandbox, writes nothing and
// hands the command to the daemon, which runs it outside the sandbox (D-510, a Codex command in the
// sandbox is run by the daemon, and the routes only hooks and commands call require a proof that the
// caller can write the state directory). Before, such a command needed the sandbox opened to the state
// directory, which let room content that steers the model write the membership database itself.
func TestACodexCommandThatCannotWriteTheStateDirectoryIsHandedToTheDaemon(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes a directory whatever its mode")
	}
	sid := "019b2c4e-7a1f-7d02-9c3e-1f2a3b4c5d6e"
	marked := func(home string) {
		if err := os.MkdirAll(filepath.Join(home, "codex-hooks"), 0o700); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(home, "codex-hooks", sid), nil)
	}

	// A state directory the sandbox lets the command read but not write, as on a Mac.
	readOnly := filepath.Join(t.TempDir(), ".cogmer")
	marked(readOnly)
	if err := os.Chmod(readOnly, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(readOnly, 0o700) })
	if out := codexCommandIn(t, readOnly, sid, []string{"CODEX_SANDBOX=seatbelt"}, "start"); strings.TrimSpace(out) != "RAN codex-run start" {
		t.Errorf("a command in a sandbox that cannot write the state directory got %q", out)
	}
	// Linux's sandbox marks nothing once the network is allowed, and the state directory's mode is
	// what tells it.
	if out := codexCommandIn(t, readOnly, sid, nil, "join", "--stdin"); strings.TrimSpace(out) != "RAN codex-run join --stdin" {
		t.Errorf("an unmarked command that cannot write the state directory got %q", out)
	}

	// A state directory that does not exist yet and cannot be made.
	parent := t.TempDir()
	if err := os.Chmod(parent, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(parent, 0o700) })
	if out := codexCommandIn(t, filepath.Join(parent, ".cogmer"), sid, []string{"CODEX_SANDBOX=seatbelt"}, "start"); !strings.Contains(out, "RAN codex-run start") {
		t.Errorf("a command in a sandbox that cannot make the state directory got %q", out)
	}

	// A sandbox with the network cut, as on Linux, where Codex sets no CODEX_SANDBOX: the command is
	// handed over, and the handing over finds the network cut.
	if out := codexCommandIn(t, readOnly, sid, []string{"CODEX_SANDBOX_NETWORK_DISABLED=1"}, "create"); strings.TrimSpace(out) != "RAN codex-run create" {
		t.Errorf("a command in a sandbox with no network got %q", out)
	}

	// A command Codex runs outside its sandbox once the user approves it carries the chat's
	// CODEX_SANDBOX_NETWORK_DISABLED=1 with the network open, and runs. Refusing it on the variable
	// told a user who had just allowed the request to allow it.
	home := filepath.Join(t.TempDir(), ".cogmer")
	marked(home)
	if out := codexCommandIn(t, home, sid, []string{"CODEX_SANDBOX_NETWORK_DISABLED=1"}, "join", "--stdin"); strings.TrimSpace(out) != "RAN join --stdin" {
		t.Errorf("a command Codex ran outside its sandbox, with the chat's mark of a cut network, got %q", out)
	}

	// A command that can write the state directory runs as any command does, since nothing then keeps
	// the model's shell from the directory in any case.
	if out := codexCommandIn(t, home, sid, []string{"CODEX_SANDBOX=seatbelt"}, "start"); !strings.Contains(out, "RAN start") || strings.Contains(out, "codex-run") {
		t.Errorf("a command that can write the state directory got %q", out)
	}
	entries, _ := os.ReadDir(home)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".write-check") {
			t.Errorf("the check left %s in the state directory", e.Name())
		}
	}
}

// The Codex skill never asks Codex to open cogmer's state directory to the model's shell, only the
// network: a shell that could write the directory could change the membership database past every
// check cogmer makes, as a sandbox check on 2026-12-29 saw it end a pause.
func TestTheCodexSkillAsksForTheNetworkAloneAndNeverForTheStateDirectory(t *testing.T) {
	b, err := os.ReadFile("../../plugin/codex-skills/cogmer/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	skill := string(b)
	for _, grant := range []string{"file_system", `"write"`, "COGMER_HOME"} {
		if strings.Contains(skill, grant) {
			t.Errorf("the Codex skill asks for access to cogmer's state directory (%s)", grant)
		}
	}
	if !strings.Contains(skill, `"network": {"enabled": true}`) {
		t.Error("the Codex skill no longer asks for the network its commands need")
	}
}

// A command handed over from a sandbox that cuts the network says so, names every way to give a
// command the network, with the cost of Codex's feature for asking, and never asks the user to allow a
// request as the only way, since a chat may have refused it or never shown it (D-457, a Codex command
// asks Codex each time for the access cogmer needs beyond the sandbox). Where the network is open and
// the daemon does not answer, the line says the daemon is not running instead.
func TestACodexCommandInASandboxWithTheNetworkCutSaysSoAndNamesEveryWayOut(t *testing.T) {
	// A sandbox refuses to open the connection, where a stopped daemon refuses it at the port; an
	// address no connection can be opened to stands in for the sandbox.
	t.Setenv("COGMER_ADDR", "127.0.0.1:99999")
	t.Setenv("CODEX_THREAD_ID", "019b2c4e-7a1f-7d02-9c3e-1f2a3b4c5d6e")
	t.Setenv("CODEX_SANDBOX_NETWORK_DISABLED", "1")
	out := string(captureStdout(t, func() { runCodexRun([]string{"create"}) }))
	if strings.TrimSpace(out) != codexNoNetworkLine {
		t.Fatalf("a command whose sandbox cuts the network got %q", out)
	}
	for _, want := range []string{"nothing was done", "allow cogmer's request", "codex features enable request_permissions_tool",
		"start a new session", "warning", "every session", `"Approve for me"`, `"Full Access"`} {
		if !strings.Contains(out, want) {
			t.Errorf("the line lacks %q: %q", want, out)
		}
	}
	if strings.Contains(out, "Run it again and allow") {
		t.Errorf("the line gives allowing the request as the only way: %q", out)
	}

	// A connection refused at the port found the network open and no daemon, whatever Codex's mark
	// says, as after the user allowed the network alone and no daemon was running.
	t.Setenv("COGMER_ADDR", "127.0.0.1:1")
	if out := string(captureStdout(t, func() { runCodexRun([]string{"create"}) })); !strings.Contains(out, "is not running on this computer") {
		t.Errorf("a command whose connection the port refused got %q", out)
	}
	t.Setenv("CODEX_SANDBOX_NETWORK_DISABLED", "")
	if out := string(captureStdout(t, func() { runCodexRun([]string{"create"}) })); !strings.Contains(out, "is not running on this computer") {
		t.Errorf("a command with the network and no daemon got %q", out)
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

func TestB38DetectsACodexThatDoesNotMarkASandboxedCommand(t *testing.T) {
	b := codexBehavior(t, "B38")
	for _, mark := range []string{"seatbelt", "seatbelt network-disabled", "network-disabled"} {
		if err := b.Check(&Probe{ToolRan: true, ToolSandboxMark: mark}); err != nil {
			t.Errorf("a command marked %q failed the check: %v", mark, err)
		}
	}
	if b.Check(&Probe{ToolRan: true}) == nil {
		t.Error("a sandboxed command with no mark passed")
	}
	if b.Check(&Probe{}) == nil {
		t.Error("a probe whose tool never ran passed")
	}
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

func TestB40DetectsACodexThatDropsOrTurnsOnItsFeatureForAsking(t *testing.T) {
	b := codexBehavior(t, "B40")
	list := "agent_message_board                      under development  false\nrequest_permissions_tool                 under development  false\n"
	if err := b.Check(&Probe{CodexAskingFeature: askingFeatureIn(list)}); err != nil {
		t.Errorf("a Codex that lists the feature under development and off failed the check: %v", err)
	}
	if b.Check(&Probe{CodexAskingFeature: askingFeatureIn("agent_message_board  under development  false\n")}) == nil {
		t.Error("a Codex whose list does not name the feature passed")
	}
	if b.Check(&Probe{CodexAskingFeature: askingFeatureIn("request_permissions_tool   stable   true\n")}) == nil {
		t.Error("a Codex that turns the feature on by default passed")
	}
	if b.Check(&Probe{CodexAskingFeature: askingFeatureIn("request_permissions_tool   under development   true\n")}) == nil {
		t.Error("a Codex that lists the feature on with no settings passed")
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

// B48 is the same check for a sandbox with the network allowed, as cogmer's request asks.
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
