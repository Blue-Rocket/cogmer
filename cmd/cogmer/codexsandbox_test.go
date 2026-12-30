package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// sandboxLine is the line a Codex command gives when Codex ran it inside its sandbox, where it can
// neither write cogmer's state nor reach its program (D-457, a Codex command asks Codex each time for the access cogmer needs beyond the sandbox).
const sandboxLine = "Codex ran this command inside its sandbox, where cogmer can neither write its own files nor reach its program on this computer, so nothing was done. " +
	"Run it again and allow cogmer's request for access when Codex asks, or give this chat permissions that allow it, such as Approve for me or Full access."

// A Codex command that Codex ran in its sandbox runs nothing and says how to let it out, where the
// raw failure was a database refusing a write. Codex marks such a command in its environment (B38,
// Codex marks a command it runs in its sandbox in the command's environment).
func TestACodexCommandInCodexsSandboxSaysHowToLetItOutAndRunsNothing(t *testing.T) {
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
	out := codexCommandIn(t, readOnly, sid, []string{"CODEX_SANDBOX=seatbelt"}, "start")
	if strings.TrimSpace(out) != sandboxLine {
		t.Errorf("a command in a sandbox that cannot write the state directory got %q", out)
	}

	// A state directory that does not exist yet and cannot be made.
	parent := t.TempDir()
	if err := os.Chmod(parent, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(parent, 0o700) })
	out = codexCommandIn(t, filepath.Join(parent, ".cogmer"), sid, []string{"CODEX_SANDBOX=seatbelt"}, "start")
	if !strings.Contains(out, sandboxLine) || strings.Contains(out, "RAN") {
		t.Errorf("a command in a sandbox that cannot make the state directory got %q", out)
	}

	// A sandbox with the network cut, as on Linux, where Codex sets no CODEX_SANDBOX.
	home := filepath.Join(t.TempDir(), ".cogmer")
	marked(home)
	out = codexCommandIn(t, home, sid, []string{"CODEX_SANDBOX_NETWORK_DISABLED=1"}, "create")
	if strings.TrimSpace(out) != sandboxLine {
		t.Errorf("a command in a sandbox with no network got %q", out)
	}

	// A sandbox that lets the command write the state directory and use the network runs it, as one
	// does once the user grants the access the skill asks for: Codex still marks the command as
	// sandboxed, and the network mark is gone.
	if out := codexCommandIn(t, home, sid, []string{"CODEX_SANDBOX=seatbelt"}, "start"); strings.Contains(out, "sandbox") || !strings.Contains(out, "RAN start") {
		t.Errorf("a command in a sandbox that allows what cogmer needs got %q", out)
	}
	if _, err := os.Stat(filepath.Join(home, ".write-check")); err == nil {
		t.Error("the check left a file in the state directory")
	}
	entries, _ := os.ReadDir(home)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".write-check") {
			t.Errorf("the check left %s in the state directory", e.Name())
		}
	}

	// A command run outside any sandbox is left to the program, whatever the directory's mode.
	if out := codexCommandIn(t, readOnly, sid, nil, "start"); strings.Contains(out, "sandbox") || !strings.Contains(out, "RAN start") {
		t.Errorf("a command outside the sandbox got %q", out)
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
