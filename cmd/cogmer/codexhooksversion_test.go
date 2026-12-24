package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Codex trusts a plugin's hooks for the installed folder as a whole, so every update of cogmer in
// Codex drops the trust until the user gives it again. cogmer tells from what it keeps itself:
// a Codex command records the version of the plugin it ran from, and each Codex hook that runs leaves
// a mark holding the version of the plugin it ran from. When the newest command's version is newer
// than every mark's, no hook of that version has run, and the status and the daemon's page say so.

// A Codex prompt hook's mark holds the version of the plugin the hook ran from.
func TestACodexHookMarkHoldsItsPluginsVersion(t *testing.T) {
	root, home := hookHarness(t)
	writeFile(t, filepath.Join(root, "VERSION"), []byte("0.11.25\n"))
	sid := "019b2c4e-7a1f-7d02-9c3e-1f2a3b4c5d6e"
	runHookScript(t, root, home, `{"session_id":"`+sid+`","prompt":"hello"}`, "hook", "--host", "codex", "prompt")
	got, err := os.ReadFile(filepath.Join(home, "codex-hooks", sid))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(got)) != "0.11.25" {
		t.Errorf("the mark holds %q, want the plugin's version", got)
	}
}

// A Codex command records the version of the plugin it ran from, and a command with no version to
// give records nothing.
func TestACodexCommandRecordsItsPluginsVersion(t *testing.T) {
	root, _ := cliHarness(t)
	src, err := os.ReadFile("../../plugin/codex-cli.sh")
	if err != nil {
		t.Fatal(err)
	}
	if err := writeExecutable(filepath.Join(root, "codex-cli.sh"), src, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(root, "VERSION"), []byte("0.11.25\n"))
	home := t.TempDir()
	bin := standInProgram(t, t.TempDir(), "cogmer", `echo "RAN $*"`, "echo RAN %*")
	cmd := exec.Command("bash", filepath.Join(root, "codex-cli.sh"), "whoami")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home, "COGMER_HOME=" + home, "COGMER_BIN=" + bin,
		"COGMER_ADDR=127.0.0.1:1", "CODEX_THREAD_ID=some-session"}
	if _, err := cmd.Output(); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(home, codexInstalledFile))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(got)) != "0.11.25" {
		t.Errorf("the record holds %q, want the plugin's version", got)
	}
}

// The notice appears only when a Codex command of a version ran and no hook of that version or a
// newer one has, and never for a user who has run no Codex command.
func TestTheStatusSaysWhenNoCodexHookOfTheInstalledVersionHasRun(t *testing.T) {
	marks := func(home string, versions map[string]string) {
		dir := filepath.Join(home, "codex-hooks")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		for sid, v := range versions {
			writeFile(t, filepath.Join(dir, sid), []byte(v))
		}
	}
	for _, c := range []struct {
		name      string
		installed string
		marks     map[string]string
		want      bool
	}{
		{"no Codex command ever ran", "", map[string]string{"a": "0.11.24"}, false},
		{"no Codex command, no marks", "", nil, false},
		{"installed and no hook ever ran", "0.11.25", nil, true},
		{"only an older version's hooks ran", "0.11.25", map[string]string{"a": "0.11.24", "b": "0.11.23"}, true},
		{"only marks from before marks held a version", "0.11.25", map[string]string{"a": ""}, true},
		{"a hook of the installed version ran", "0.11.25", map[string]string{"a": "0.11.24", "b": "0.11.25\n"}, false},
		{"a hook of a newer version ran", "0.11.25", map[string]string{"a": "0.11.26"}, false},
	} {
		home := t.TempDir()
		if c.installed != "" {
			writeFile(t, filepath.Join(home, codexInstalledFile), []byte(c.installed+"\n"))
		}
		if c.marks != nil {
			marks(home, c.marks)
		}
		got := codexHooksNotice(home)
		if (got != "") != c.want {
			t.Errorf("%s: the notice is %q", c.name, got)
		}
		if c.want && (!strings.Contains(got, "Settings, then Hooks") || !strings.Contains(got, "/hooks") || !strings.Contains(got, "start a new session")) {
			t.Errorf("%s: the notice does not say where to trust the hooks: %q", c.name, got)
		}
		if strings.Contains(got, c.installed) && c.installed != "" {
			t.Errorf("%s: the notice names the version cogmer keeps for itself: %q", c.name, got)
		}
	}
}

// A daemon as the program builds it names no home of its own and reads the state directory, so the
// notice on its page comes from the record there. The test below sets the daemon's home, which hid a
// page that read the empty field and so never showed the notice outside a test.
func TestTheDaemonsPageReadsTheRecordFromTheStateDirectoryWhenItNamesNoHome(t *testing.T) {
	home := t.TempDir()
	t.Setenv("COGMER_HOME", home)
	writeFile(t, filepath.Join(home, codexInstalledFile), []byte("0.11.25\n"))
	d := &Daemon{}
	if st := d.releaseState(); st.CodexHooks == "" {
		t.Errorf("a daemon that names no home of its own leaves the notice off its page: %+v", st)
	}
}

// The daemon's answer to its page carries the notice, and the page shows it whether or not the
// plugin is older than the newest release.
func TestTheDaemonsPageShowsTheCodexHooksNotice(t *testing.T) {
	home := t.TempDir()
	writeFile(t, filepath.Join(home, codexInstalledFile), []byte("0.11.25\n"))
	d := &Daemon{home: home}
	if st := d.releaseState(); st.CodexHooks == "" {
		t.Errorf("the state lacks the notice: %+v", st)
	}
	page := string(uiPage)
	for _, want := range []string{"st.codexHooks", "if(!st) return;"} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	if strings.Contains(page, "if(!st||!st.outdated) return;") {
		t.Error("the page shows nothing unless the plugin is older, so it never shows the notice alone")
	}
}
