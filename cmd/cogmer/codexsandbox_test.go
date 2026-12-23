package main

import (
	"os"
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
