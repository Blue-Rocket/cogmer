package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runStartIn runs the session-start hook with the installer replaced by a stand-in that
// leaves a mark, in an environment of the given extra variables, and returns what it
// printed and the state folder, where the stand-in leaves its mark.
func runStartIn(t *testing.T, extra ...string) (string, string) {
	t.Helper()
	root, home := cliHarness(t)
	src, err := os.ReadFile("../../plugin/hooks-handlers/session-start.sh")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "hooks-handlers", "session-start.sh")
	if err := writeExecutable(path, src, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", path)
	cmd.Env = append([]string{"PATH=/usr/bin:/bin", "HOME=" + home, "COGMER_HOME=" + home,
		"CLAUDE_PLUGIN_ROOT=" + root, "COGMER_BIN=/missing", "COGMER_ADDR=127.0.0.1:1"}, extra...)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	return string(out), home
}

// A Cowork cloud session none of whose sandbox's sessions is in a room unpacks nothing, starts
// nothing and adds nothing to the session, since a daemon there would speak for nobody until a
// command asks for it (D-286, a Cowork cloud session in no room starts nothing unless its user's approval is under way), whatever
// its environment or its synced plugins hold. An unpack that ran would log to install.log, which the
// harness's plugin, carrying no program, makes it do.
func TestACoworkCloudSessionInNoRoomStartsNothing(t *testing.T) {
	withPlugin := t.TempDir()
	plugins := filepath.Join(withPlugin, ".claude", "plugins", "synced", "account", "cogmer-cloud-0123abcd")
	if err := os.MkdirAll(plugins, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(plugins, "cloud.value"), []byte("cogmer-cloud-v1:x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, env := range map[string][]string{
		"nothing more":                  nil,
		"a cloud.value a plugin synced": {"HOME=" + withPlugin},
		"a variable of that form":       {"COGMER_CLOUD_KEY=cogmer-cloud-v1:x"},
	} {
		out, home := runStartIn(t, append([]string{"CLAUDE_CODE_ENTRYPOINT=remote_cowork", "CLAUDE_CODE_REMOTE=true"}, env...)...)
		if _, err := os.Stat(filepath.Join(home, "install.log")); err == nil {
			t.Errorf("%s: the program was unpacked", name)
		}
		if strings.TrimSpace(out) != "" {
			t.Errorf("%s: the hook printed %q", name, out)
		}
	}
}

// Every other session starts as it would without the check: a cloud session of Claude Code, whose
// entrypoint is not Cowork's, and a local session.
func TestASessionThatMayHaveAUserStartsTheDaemon(t *testing.T) {
	for name, env := range map[string][]string{
		"a Claude Code cloud session": {"CLAUDE_CODE_REMOTE=true"},
		"a local session":             nil,
	} {
		out, home := runStartIn(t, env...)
		if _, err := os.Stat(filepath.Join(home, "install.log")); err != nil {
			t.Errorf("%s: the program was not unpacked", name)
		}
		if !strings.Contains(out, "standing policy") {
			t.Errorf("%s: the hook printed %q", name, out)
		}
	}
}

// A Cowork cloud task in which a session is in a room, which its user approved with their passkey,
// starts the daemon at its start, so that a woken task shares again (D-286, a Cowork cloud session in no room starts nothing unless its user's approval is under way; D-386, a cloud task is certified by one passkey assertion that
// also approves it for its first room).
func TestACoworkTaskWithASessionInARoomStartsTheDaemon(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, "bound-sessions"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "bound-sessions", "claude_s1"), []byte("room"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, _ = runStartIn(t, "CLAUDE_CODE_ENTRYPOINT=remote_cowork", "CLAUDE_CODE_REMOTE=true", "COGMER_HOME="+home)
	if _, err := os.Stat(filepath.Join(home, "install.log")); err != nil {
		t.Error("the program was not unpacked in a task whose session is in a room")
	}
}

// A Cowork cloud task in no room whose user asked, with a command, for an approval that has not yet
// completed starts the daemon at its start, so that the sandbox woken by the user's message serves the
// page where they approve it, and the page's word that a message wakes the session is true (D-286, a Cowork cloud session in no room starts nothing unless its user's approval is under way). A request that completed or failed
// starts nothing.
func TestACoworkTaskWaitingForItsUsersApprovalStartsTheDaemon(t *testing.T) {
	for name, c := range map[string]struct {
		task  string
		start bool
	}{
		"an approval under way": {`{"intent":{"op":"join","args":["https://x.example/i#a"],"session":"s1"}}`, true},
		"an approval done":      {`{"intent":{"op":"join","session":"s1","done":"joined"}}`, false},
		"an approval failed":    {`{"intent":{"op":"join","session":"s1","failed":"refused"}}`, false},
		"machines only":         {`{"machines":[{"peer":"x"}]}`, false},
	} {
		home := t.TempDir()
		if err := os.WriteFile(filepath.Join(home, "task.json"), []byte(c.task), 0o600); err != nil {
			t.Fatal(err)
		}
		_, _ = runStartIn(t, "CLAUDE_CODE_ENTRYPOINT=remote_cowork", "CLAUDE_CODE_REMOTE=true", "COGMER_HOME="+home)
		_, err := os.Stat(filepath.Join(home, "install.log"))
		if started := err == nil; started != c.start {
			t.Errorf("%s: started %v, want %v", name, started, c.start)
		}
	}
}
