package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The person is shown one line when the install finishes and when cogmer needs repair (D-282,
// the person is shown one line when the install finishes and when cogmer needs repair).

func TestTheInstallNoticeIsTakenOnceAndNamesTheVersionAndTheNextCommand(t *testing.T) {
	t.Setenv("COGMER_HOME", t.TempDir())
	if takeInstallNotice() != "" {
		t.Fatal("a notice came with no mark")
	}
	if err := os.WriteFile(installNoticePath(), []byte("0.10.6\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	line := takeInstallNotice()
	if !strings.Contains(line, "cogmer 0.10.6 is installed") || !strings.Contains(line, "/cogmer:start") {
		t.Errorf("the notice reads %q", line)
	}
	if _, err := os.Stat(installNoticePath()); err == nil {
		t.Error("the mark stayed after it was taken")
	}
	if takeInstallNotice() != "" {
		t.Error("the notice was shown twice")
	}
	if err := os.WriteFile(installNoticePath(), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if line := takeInstallNotice(); !strings.HasPrefix(line, "cogmer is installed") {
		t.Errorf("an empty mark gave %q", line)
	}
}

// identityWithUser is the part of identity.json that says a machine speaks for a user.
const identityWithUser = `{"peerId": "ed25519:m", "user": "p256:u", "chain": {"shared": {}}}`

// The line for a finished install sends a user with no identity to /cogmer:room-create, which makes the
// identity and then the room, with /cogmer:start for setting up without a room, and a user whose
// identity exists to /cogmer:start, to see the next step, as when the install script's page made it
// before any session showed the line (D-432).
func TestTheInstallNoticeSendsANewUserToMakeARoom(t *testing.T) {
	home := t.TempDir()
	t.Setenv("COGMER_HOME", home)
	notice := func() string {
		t.Helper()
		if err := os.WriteFile(installNoticePath(), []byte("0.11.12\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return takeInstallNotice()
	}
	if got := notice(); got != "cogmer 0.11.12 is installed. Run /cogmer:room-create to share this session: it opens a page where "+
		"your passkey makes your identity, and makes the room once it exists. To set up without a room, run /cogmer:start." {
		t.Errorf("with no identity the line is %q", got)
	}
	for _, partial := range []string{`{"peerId": "ed25519:m"}`, `{"peerId": "ed25519:m", "user": "p256:u"}`, `{"user": "p256:u", "chain": null}`, "{not json"} {
		writeFile(t, filepath.Join(home, "identity.json"), []byte(partial))
		if got := notice(); !strings.Contains(got, "Run /cogmer:room-create") {
			t.Errorf("identity.json %s gave %q", partial, got)
		}
	}
	writeFile(t, filepath.Join(home, "identity.json"), []byte(identityWithUser))
	if got := notice(); got != "cogmer 0.11.12 is installed and set up here. Run /cogmer:start to see your next step." {
		t.Errorf("with an identity the line is %q", got)
	}
	if strings.Contains(installNoticeText("1", false)+installNoticeText("1", true), "self-status") {
		t.Error("the line still sends the user to /cogmer:self-status")
	}
}

// The model is told at a session's start that setup is unfinished, and that the next step is the start
// command in the host's own form, while this machine has no identity, with the instruction to mention
// none of it unless the user asks about cogmer, and nothing of it once the identity exists or in a
// cloud session, whose identity its daemon writes (D-432).
func TestTheSessionStartTellsTheModelSetupIsUnfinishedOnlyWithNoIdentity(t *testing.T) {
	bin := noticeStand(t)
	context := func(v map[string]any) string {
		h, _ := v["hookSpecificOutput"].(map[string]any)
		s, _ := h["additionalContext"].(string)
		return s
	}
	for _, c := range []struct {
		host, start, other string
	}{{"claude", "send /cogmer:room-create in the session they want to share", "$cogmer"}, {"codex", "send $cogmer room-create in the session they want to share", "/cogmer:"}} {
		home := t.TempDir()
		var args []string
		if c.host == "codex" {
			args = []string{"codex"}
		}
		got := context(startHook(t, home, bin, args...))
		if !strings.Contains(got, "standing policy") || !strings.Contains(got, "its setup is unfinished: this machine has no cogmer identity yet") ||
			!strings.Contains(got, "Do not mention cogmer or its setup unless the user asks about cogmer") ||
			!strings.Contains(got, c.start) || strings.Contains(got, c.other) {
			t.Errorf("%s with no identity was told %q", c.host, got)
		}
		writeFile(t, filepath.Join(home, "identity.json"), []byte(identityWithUser))
		if got := context(startHook(t, home, bin, args...)); strings.Contains(got, "setup") || strings.Contains(got, "start") || !strings.Contains(got, "standing policy") {
			t.Errorf("%s with an identity was told %q", c.host, got)
		}
	}
	for _, env := range []string{"CLAUDE_CODE_REMOTE=true"} {
		if got := context(startHookWith(t, []string{env}, t.TempDir(), bin)); strings.Contains(got, "setup") {
			t.Errorf("a cloud session with %s was told %q", env, got)
		}
	}
	// With no program, the commands cannot run, and the context says why instead.
	root, home := cliHarness(t)
	writeFile(t, filepath.Join(root, "VERSION"), []byte("0.11.4\n"))
	if got := context(startHookIn(t, root, home, "/missing")); strings.Contains(got, "setup is unfinished") {
		t.Errorf("a machine with no program was told %q", got)
	}
}

func TestOnlyAHostThatShowsALineTakesTheNotice(t *testing.T) {
	t.Setenv("COGMER_HOME", t.TempDir())
	if err := os.WriteFile(installNoticePath(), []byte("0.10.6\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, h := range []Host{codexHost{}} {
		if noticeFor(h) != "" {
			t.Errorf("%s took a notice it cannot show", h.Name())
		}
		if _, err := os.Stat(installNoticePath()); err != nil {
			t.Fatalf("%s removed the mark: %v", h.Name(), err)
		}
	}
	if line := noticeFor(claudeHost{}); !strings.Contains(line, "0.10.6") {
		t.Errorf("Claude Code took %q", line)
	}
	if _, err := os.Stat(installNoticePath()); err == nil {
		t.Error("Claude Code left the mark")
	}
}

func TestAPromptHookCarriesTheNoticeInTheFormAHostShows(t *testing.T) {
	// Claude Code, with a notice and with context.
	var both struct {
		System string `json:"systemMessage"`
		Hook   struct {
			Event   string `json:"hookEventName"`
			Context string `json:"additionalContext"`
		} `json:"hookSpecificOutput"`
	}
	raw := promptHookOutput(claudeHost{}, "NOTICE", "CONTEXT")
	if err := json.Unmarshal(raw, &both); err != nil || both.System != "NOTICE" || both.Hook.Context != "CONTEXT" || both.Hook.Event != "UserPromptSubmit" {
		t.Errorf("Claude Code's output is %q: %v", raw, err)
	}
	// With a notice and no context, a message and nothing else.
	var only map[string]any
	if err := json.Unmarshal(promptHookOutput(claudeHost{}, "NOTICE", ""), &only); err != nil || len(only) != 1 || only["systemMessage"] != "NOTICE" {
		t.Errorf("a notice with no context is %v: %v", only, err)
	}
	// With no notice, the context in the form the host has always read.
	if got := promptHookOutput(claudeHost{}, "", "CONTEXT"); string(got) != "CONTEXT\n" {
		t.Errorf("Claude Code's plain context is %q", got)
	}
	if got := promptHookOutput(claudeHost{}, "", ""); len(got) != 0 {
		t.Errorf("nothing to say wrote %q", got)
	}
	// A host that shows nothing gets the context alone, and never a systemMessage.
	for _, h := range []Host{codexHost{}} {
		got := promptHookOutput(h, "NOTICE", "CONTEXT")
		if bytes.Contains(got, []byte("systemMessage")) || bytes.Contains(got, []byte("NOTICE")) || !bytes.Contains(got, []byte("CONTEXT")) {
			t.Errorf("%s's output is %q", h.Name(), got)
		}
		if got := promptHookOutput(h, "NOTICE", ""); len(got) != 0 {
			t.Errorf("%s wrote %q for a notice alone", h.Name(), got)
		}
	}
}

// startHook runs the session-start hook as it is, with a stand-in program for cogmer that
// reports a version and, for the install notice, prints a line and removes the mark as the real
// one does. It returns the JSON the hook printed.
func startHook(t *testing.T, home, bin string, args ...string) map[string]any {
	t.Helper()
	return startHookWith(t, nil, home, bin, args...)
}

// startHookWith is startHook with env added to the hook's environment.
func startHookWith(t *testing.T, env []string, home, bin string, args ...string) map[string]any {
	t.Helper()
	root, _ := cliHarness(t)
	src, err := os.ReadFile("../../plugin/hooks-handlers/session-start.sh")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "hooks-handlers", "session-start.sh")
	if err := writeExecutable(path, src, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", append([]string{path}, args...)...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home, "COGMER_HOME=" + home, "CLAUDE_PLUGIN_ROOT=" + root,
		"COGMER_BIN=" + bin, "COGMER_ADDR=127.0.0.1:1"}
	cmd.Env = append(cmd.Env, env...)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(out, &v); err != nil {
		t.Fatalf("the hook did not print one JSON value: %v\n%s", err, out)
	}
	return v
}

func noticeStand(t *testing.T) string {
	t.Helper()
	return standInProgram(t, t.TempDir(), "cogmer",
		`case "$1" in version) echo 9.9.9;; notice) echo "STUB NOTICE"; rm -f "$COGMER_HOME/install-notice";; esac`,
		"echo 9.9.9")
}

func systemMessage(v map[string]any) string {
	s, _ := v["systemMessage"].(string)
	return s
}

// oneBoundStart is the longest a session start may take when one of its waits runs to the hook's
// one-second bound: the bound, and the rest of the hook, which took 0.07s on its own and over a second
// more while the suite ran in four processes on a machine of four cores, on 2026-12-04.
const oneBoundStart = 3 * time.Second

// startHookIn runs the session-start hook with the plugin root root, as startHook does.
func startHookIn(t *testing.T, root, home, bin string) map[string]any {
	t.Helper()
	return startHookInWith(t, root, home, bin, nil)
}

// startHookInWith is startHookIn with more variables in the hook's environment, which win over
// startHookIn's own.
func startHookInWith(t *testing.T, root, home, bin string, env []string) map[string]any {
	t.Helper()
	src, err := os.ReadFile("../../plugin/hooks-handlers/session-start.sh")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "hooks-handlers", "session-start.sh")
	if err := writeExecutable(path, src, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", path)
	cmd.Env = append([]string{"PATH=/usr/bin:/bin", "HOME=" + home, "COGMER_HOME=" + home, "CLAUDE_PLUGIN_ROOT=" + root,
		"COGMER_BIN=" + bin, "COGMER_ADDR=127.0.0.1:1"}, env...)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(out, &v); err != nil {
		t.Fatalf("the hook did not print one JSON value: %v\n%s", err, out)
	}
	return v
}

// A machine with no program whose plugin's program cannot be unpacked is shown why in one line, and
// the model is given the same reason. A machine whose older program still runs is shown nothing.
func TestTheSessionStartHookShowsAnUnpackThatFailedWhenThereIsNoProgram(t *testing.T) {
	root, home := cliHarness(t)
	writeFile(t, filepath.Join(root, "VERSION"), []byte("0.11.4\n"))
	writeFile(t, filepath.Join(root, "distribution.txt"), []byte("Some/repository\n"))
	v := startHookIn(t, root, home, "/missing")
	if got := systemMessage(v); !strings.Contains(got, "cogmer could not unpack its program") || !strings.Contains(got, "Some/repository") {
		t.Errorf("a failed unpack is shown as %q", got)
	}
	if h, _ := v["hookSpecificOutput"].(map[string]any); !strings.Contains(h["additionalContext"].(string), "standing policy") ||
		!strings.Contains(h["additionalContext"].(string), "could not unpack its program") {
		t.Errorf("the note for the model is %v", h)
	}

	if err := os.MkdirAll(filepath.Join(home, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := writeExecutable(filepath.Join(home, "bin", "cogmer"), versionScript("0.11.1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := systemMessage(startHookIn(t, root, home, "/missing")); got != "" {
		t.Errorf("a machine whose older program runs is shown %q", got)
	}
}

// The first session of a new install unpacks the program and starts its daemon itself, and
// prints nothing but the hook's one JSON value.
func TestTheSessionStartHookUnpacksTheProgramOnAMachineWithNone(t *testing.T) {
	root, home := cliHarness(t)
	withBuilds(t, root, "0.11.4")
	start := time.Now()
	startHookIn(t, root, home, "/missing")
	t.Logf("the hook took %s with an unpack", time.Since(start))
	if out, err := exec.Command(filepath.Join(home, "bin", "cogmer"), "version").Output(); err != nil || strings.TrimSpace(string(out)) != "0.11.4" {
		t.Errorf("the hook left %q: %v", out, err)
	}
	log, _ := os.ReadFile(filepath.Join(home, "daemon.log"))
	if !strings.Contains(string(log), "hook: starting "+filepath.Join(home, "bin", "cogmer")) {
		t.Errorf("the hook did not start the unpacked program:\n%s", log)
	}
}

func TestTheSessionStartHookShowsABlockedDaemonAndAFailedUpgradeAndNothingWhenAllIsWell(t *testing.T) {
	bin := noticeStand(t)
	for state, want := range map[string]string{
		"blocked":        "cogmer's daemon could not start: port 4782 is held by another program. Nothing is captured or shared",
		"upgrade-failed": "cogmer could not upgrade its data: the copy of the databases was not complete. Nothing is captured or shared",
	} {
		_, home := cliHarness(t)
		detail := map[string]string{"blocked": "port 4782 is held by another program", "upgrade-failed": "the copy of the databases was not complete"}[state]
		mark := state + "\t" + itoaNow() + "\t" + detail + "\n"
		if err := os.WriteFile(filepath.Join(home, "daemon-state"), []byte(mark), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := systemMessage(startHook(t, home, bin)); !strings.Contains(got, want) {
			t.Errorf("a %s daemon is shown as %q", state, got)
		}
	}
	_, home := cliHarness(t)
	if got := systemMessage(startHook(t, home, bin)); got != "" {
		t.Errorf("a machine with nothing wrong is shown %q", got)
	}
}

func itoaNow() string { return strconv.FormatInt(time.Now().Unix(), 10) }

func TestTheSessionStartHookAnnouncesAFirstInstallOnceAndNeverToCodex(t *testing.T) {
	bin := noticeStand(t)
	_, home := cliHarness(t)
	if err := os.WriteFile(filepath.Join(home, "install-notice"), []byte("9.9.9\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Codex's hook line passes codex, and Codex is not shown a line.
	if got := systemMessage(startHook(t, home, bin, "codex")); got != "" {
		t.Errorf("Codex was given the line %q", got)
	}
	if _, err := os.Stat(filepath.Join(home, "install-notice")); err != nil {
		t.Fatal("Codex's hook took the mark")
	}
	if got := systemMessage(startHook(t, home, bin)); got != "STUB NOTICE" {
		t.Errorf("the finished install is shown as %q", got)
	}
	if got := systemMessage(startHook(t, home, bin)); got != "" {
		t.Errorf("the finished install was shown twice: %q", got)
	}

	// A fault is shown before the announcement, and the mark waits.
	_, home = cliHarness(t)
	if err := os.WriteFile(filepath.Join(home, "install-notice"), []byte("9.9.9\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "daemon-state"), []byte("blocked\t"+itoaNow()+"\tport in use\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := systemMessage(startHook(t, home, bin)); !strings.Contains(got, "could not start") {
		t.Errorf("a fault was shown as %q", got)
	}
	if _, err := os.Stat(filepath.Join(home, "install-notice")); err != nil {
		t.Error("a fault consumed the announcement")
	}
}

// A program that hangs when asked its version delays no session start past the second a hook waits
// for a program, and the session start replaces neither the daemon that answers nor the program,
// since nothing says either is older (D-150, the session-start hook starts the daemon, and never
// delays the session). The session start asks the version to compare the program with a daemon
// that answers, and to decide whether to unpack the plugin's program over it.
func TestAProgramThatHangsOnItsVersionDelaysNoSessionStartPastTheBound(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in that hangs is a shell script")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"version":"1.0.0"}`)
	}))
	defer srv.Close()
	addr := "COGMER_ADDR=" + strings.TrimPrefix(srv.URL, "http://")
	hang := `case "$1" in version) sleep 30; echo 9.9.9;; esac`
	timed := func(what string, run func()) {
		t.Helper()
		start := time.Now()
		run()
		took := time.Since(start)
		if took > oneBoundStart {
			t.Errorf("the session start took %s %s", took, what)
		}
		t.Logf("the session start took %s %s", took, what)
	}
	logSays := func(home, file, want string) {
		t.Helper()
		if b, _ := os.ReadFile(filepath.Join(home, file)); !strings.Contains(string(b), want) {
			t.Errorf("%s does not say %q:\n%s", file, want, b)
		}
	}

	// The program the user named, compared with the daemon that answers.
	root, home := cliHarness(t)
	bin := standInProgram(t, t.TempDir(), "cogmer", hang, "")
	timed("comparing a program that hangs with a daemon", func() { startHookInWith(t, root, home, bin, []string{addr}) })
	logSays(home, "daemon.log", "did not say its version within a second; leaving the daemon")
	if b, _ := os.ReadFile(filepath.Join(home, "daemon.log")); strings.Contains(string(b), "hook: starting") {
		t.Errorf("the session start started a daemon to replace one that answers:\n%s", b)
	}

	// The unpacked program, which the plugin's would replace if it were older.
	root, home = cliHarness(t)
	writeFile(t, filepath.Join(root, "VERSION"), []byte("0.11.4\n"))
	if err := os.MkdirAll(filepath.Join(home, "bin"), 0o700); err != nil {
		t.Fatal(err)
	}
	target := standInProgram(t, filepath.Join(home, "bin"), "cogmer", hang, "")
	before := mustRead(t, target)
	timed("with an unpacked program that hangs", func() { startHookInWith(t, root, home, "", []string{addr}) })
	logSays(home, "install.log", "keeping "+target+": it did not say its version within a second")
	if after := mustRead(t, target); !bytes.Equal(before, after) {
		t.Error("the session start replaced a program that did not say its version")
	}
	if _, err := os.Stat(filepath.Join(home, "install-notice")); err == nil {
		t.Error("the session start announced an install over a program that did not say its version")
	}
}

// The install script's `claude -p` session shows the person no hook's line, so a session whose
// environment sets COGMER_KEEP_INSTALL_NOTICE leaves the mark for the next session, in the
// session-start hook and in the program (D-425, the install script installs cogmer only through a host's own commands).
func TestASessionThatKeepsTheInstallNoticeLeavesTheMark(t *testing.T) {
	bin := noticeStand(t)
	_, home := cliHarness(t)
	mark := filepath.Join(home, "install-notice")
	if err := os.WriteFile(mark, []byte("9.9.9\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := systemMessage(startHookWith(t, []string{keepInstallNoticeVar + "=1"}, home, bin)); got != "" {
		t.Errorf("the install script's session was given the line %q", got)
	}
	if _, err := os.Stat(mark); err != nil {
		t.Fatal("the install script's session took the mark")
	}
	if got := systemMessage(startHook(t, home, bin)); got != "STUB NOTICE" {
		t.Errorf("the next session was shown %q", got)
	}

	t.Setenv("COGMER_HOME", t.TempDir())
	if err := os.WriteFile(installNoticePath(), []byte("0.10.6\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(keepInstallNoticeVar, "1")
	if line := noticeFor(claudeHost{}); line != "" {
		t.Errorf("the program gave the install script's session the line %q", line)
	}
	if _, err := os.Stat(installNoticePath()); err != nil {
		t.Error("the program took the mark in the install script's session")
	}
	t.Setenv(keepInstallNoticeVar, "")
	if line := noticeFor(claudeHost{}); !strings.Contains(line, "0.10.6") {
		t.Errorf("the next session was given %q", line)
	}
}
