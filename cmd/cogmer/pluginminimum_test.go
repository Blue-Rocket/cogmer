package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A program or a domain names the oldest plugin it serves, and a session whose plugin is older says so
// when it starts, and on the user's pages, with how to update; a session whose plugin is served is told
// nothing (D-504, a program or a domain names the oldest plugin it serves, and a session whose plugin is
// older says so when it starts).

func TestTheReleaseDocumentsOldestPluginIsTakenOnlyAsDottedNumbersByItsExactName(t *testing.T) {
	for body, want := range map[string]string{
		`{"version":"0.12.1","minimumPlugin":"0.12.0"}`: "0.12.0",
		`{"version":"0.12.1"}`:                          "",
		`{"version":"0.12.1","minimumPlugin":"v0.12"}`:  "",
		`{"version":"0.12.1","minimumPlugin":""}`:       "",
		`{"version":"0.12.1","minimumPlugin":12}`:       "",
		`{"version":"0.12.1","MinimumPlugin":"0.12.0"}`: "",
		`not json`: "",
	} {
		if got := parseMinimumPlugin([]byte(body)); got != want {
			t.Errorf("%s gave %q, want %q", body, got, want)
		}
	}
}

func TestTheDaemonKeepsTheNewerOfTheProgramsAndTheDomainsOldestPlugin(t *testing.T) {
	doc := `{"version":"0.12.1","minimumPlugin":"0.12.0"}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(doc))
	}))
	t.Cleanup(srv.Close)
	home := t.TempDir()
	d := &Daemon{home: home}
	file := filepath.Join(home, pluginMinimumFile)

	if err := d.fetchNewestRelease(context.Background(), srv.Client(), srv.URL); err != nil {
		t.Fatal(err)
	}
	if got := readPluginMinimum(home); got != "0.12.0" {
		t.Errorf("the domain's oldest plugin was kept as %q", got)
	}
	// A read that fails leaves what the domain last said.
	d.settlePluginMinimum(false, "")
	if got := readPluginMinimum(home); got != "0.12.0" {
		t.Errorf("a failed read left %q", got)
	}
	// The program's own oldest plugin wins when it is newer.
	real := oldestPluginServed
	t.Cleanup(func() { oldestPluginServed = real })
	oldestPluginServed = "0.13.0"
	if err := d.fetchNewestRelease(context.Background(), srv.Client(), srv.URL); err != nil {
		t.Fatal(err)
	}
	if got := readPluginMinimum(home); got != "0.13.0" {
		t.Errorf("with the program serving from 0.13.0 the file holds %q", got)
	}
	// With neither naming one, no file is left for a hook to read.
	oldestPluginServed = ""
	doc = `{"version":"0.12.1"}`
	if err := d.fetchNewestRelease(context.Background(), srv.Client(), srv.URL); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("with no oldest plugin named the file is there: %v", err)
	}
}

func TestReleaseStateMarksACopyOlderThanTheOldestPluginServed(t *testing.T) {
	real := version
	version = "0.11.44"
	t.Cleanup(func() { version = real })
	t.Setenv(distributionVar, "Blue-Rocket/cogmer-plugin")
	home := t.TempDir()
	recordCopy(home, "claude", pluginRootOf(t, "0.11.44"))
	recordCopy(home, "codex", pluginRootOf(t, "0.12.0"))
	d := &Daemon{home: home}
	d.newest.set("0.12.1")
	if st := d.releaseState(); st.TooOld || st.Minimum != "" || len(st.Copies) != 2 || st.Copies[0].TooOld || st.Copies[1].TooOld {
		t.Errorf("with no oldest plugin named the state is %+v", st)
	}
	d.newest.setMinimum("0.12.0")
	st := d.releaseState()
	if !st.TooOld || st.Minimum != "0.12.0" {
		t.Errorf("a program of 0.11.44 under a minimum of 0.12.0 is %+v", st)
	}
	for _, c := range st.Copies {
		if want := c.Version == "0.11.44"; c.TooOld != want {
			t.Errorf("the copy in %s at %s is marked too old: %v", c.Host, c.Version, c.TooOld)
		}
	}
}

func pluginRootOf(t *testing.T, v string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "VERSION"), []byte(v+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestTheLineForAPluginTooOldSaysWhatIsNeededAndHowToUpdate(t *testing.T) {
	for _, plugin := range []string{"0.12.0", "0.12.3", "dev", ""} {
		if got := pluginTooOldText(plugin, "0.12.0", nil, false); got != "" {
			t.Errorf("a plugin of %q is called too old: %q", plugin, got)
		}
	}
	step := updateStepFor(routeClaude, "", "", "127.0.0.1:4782", false)
	got := pluginTooOldText("0.11.44", "0.12.0", step, false)
	for _, want := range []string{"0.11.44", "too old to share anything", "0.12.0 or newer",
		"claude plugin marketplace update blue-rocket, then claude plugin update cogmer@blue-rocket.", "start a new session"} {
		if !strings.Contains(got, want) {
			t.Errorf("the line lacks %q: %q", want, got)
		}
	}
	if strings.Contains(got, "\n") {
		t.Errorf("the line is more than one line: %q", got)
	}
	if cloud := pluginTooOldText("0.11.44", "0.12.0", nil, true); !strings.Contains(cloud, "Check for updates") {
		t.Errorf("a cloud session's line gives no way to update: %q", cloud)
	}
}

// pluginAgeHook runs Claude Code's session-start hook of a plugin of version have for the session
// "s1", with a state directory whose plugin-minimum holds minimum, or none when minimum is "", and in
// which the session is in a room when inRoom says so. The file is written in the form every release's
// hook reads, by its literal name and bytes. The stand-in program runs the real program for `cogmer
// notice`, so that the line is the program's own, and does nothing else, so that no daemon starts.
func pluginAgeHook(t *testing.T, have, minimum string, inRoom bool) map[string]any {
	t.Helper()
	real := buildVersion(t, t.TempDir(), "0.12.1")
	bin := standInProgram(t, t.TempDir(), "cogmer",
		`case "$1" in version) echo 0.12.1;; notice) exec "`+real+`" "$@";; esac`, "echo 0.12.1")
	root, _ := cliHarness(t)
	src, err := os.ReadFile("../../plugin/hooks-handlers/session-start.sh")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "hooks-handlers", "session-start.sh")
	if err := writeExecutable(path, src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "VERSION"), []byte(have+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	if minimum != "" {
		if err := os.WriteFile(filepath.Join(home, "plugin-minimum"), []byte(minimum+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if inRoom {
		if err := os.MkdirAll(filepath.Join(home, "bound-sessions"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, "bound-sessions", "s1"), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("bash", path)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home, "COGMER_HOME=" + home, "CLAUDE_PLUGIN_ROOT=" + root,
		"COGMER_BIN=" + bin, "COGMER_ADDR=127.0.0.1:1", "COGMER_DISTRIBUTION=Blue-Rocket/cogmer-plugin"}
	cmd.Stdin = strings.NewReader(`{"session_id":"s1","hook_event_name":"SessionStart","source":"resume"}`)
	start := time.Now()
	out, err := cmd.Output()
	lastPluginAgeHookTook = time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(out, &v); err != nil {
		t.Fatalf("the hook did not print one JSON value: %v\n%s", err, out)
	}
	return v
}

// lastPluginAgeHookTook is how long the hook pluginAgeHook last ran took, without the build before it.
var lastPluginAgeHookTook time.Duration

func TestASessionWhosePluginIsServedIsToldNothingOfItsAge(t *testing.T) {
	for _, minimum := range []string{"", "0.11.44", "0.11.40", "not a version"} {
		v := pluginAgeHook(t, "0.11.44", minimum, true)
		ctx := hookContext(v)
		if msg := systemMessage(v); msg != "" || strings.Contains(ctx, "too old") {
			t.Errorf("with plugin-minimum %q a served plugin's session was told %q, context %q", minimum, msg, ctx)
		}
	}
}

func TestASessionInNoRoomIsToldNothingOfItsPluginsAge(t *testing.T) {
	v := pluginAgeHook(t, "0.11.44", "0.12.0", false)
	if msg, ctx := systemMessage(v), hookContext(v); msg != "" || strings.Contains(ctx, "too old") {
		t.Errorf("a session in no room was told %q, context %q", msg, ctx)
	}
}

func TestASessionWhosePluginIsTooOldSaysSoAtItsStartWithHowToUpdate(t *testing.T) {
	v := pluginAgeHook(t, "0.11.44", "0.12.0", true)
	msg, ctx := systemMessage(v), hookContext(v)
	for _, want := range []string{"0.11.44", "too old to share anything", "0.12.0 or newer", "claude plugin update cogmer@blue-rocket"} {
		if !strings.Contains(msg, want) {
			t.Errorf("the line shown lacks %q: %q", want, msg)
		}
		if !strings.Contains(ctx, want) {
			t.Errorf("the model's context lacks %q: %q", want, ctx)
		}
	}
}

// The file the daemon keeps is read by the session-start hook of every release from the first one on,
// so its name and form are permanent: plugin-minimum in the state directory, one line of dotted numbers
// and a newline, readable by the user alone (D-504).
func TestThePluginMinimumFileKeepsItsNameAndForm(t *testing.T) {
	home := t.TempDir()
	writePluginMinimum(home, "0.12.0")
	path := filepath.Join(home, "plugin-minimum")
	b, err := os.ReadFile(path)
	if err != nil || string(b) != "0.12.0\n" {
		t.Fatalf("the file holds %q, %v", b, err)
	}
	if fi, err := os.Stat(path); err != nil || (modesMeanSomething() && fi.Mode().Perm() != 0o600) {
		t.Errorf("the file's mode is %v, %v", fi.Mode(), err)
	}
	for _, line := range []string{"0.12.0", "0.12.0\n\n", " 0.12.0 \n"} {
		if err := os.WriteFile(path, []byte(line), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := readPluginMinimum(home); got != "0.12.0" {
			t.Errorf("%q read as %q", line, got)
		}
	}
}

func hookContext(v map[string]any) string {
	h, _ := v["hookSpecificOutput"].(map[string]any)
	s, _ := h["additionalContext"].(string)
	return s
}

// The session-start hook reads plugin-minimum as it is and never waits for the daemon to write it: with
// no daemon answering, a session in a room whose plugin is too old starts as quickly as one whose plugin
// is served, and with no file it starts silent (D-504).
func TestTheTooOldCheckAddsNoWaitToTheSessionStart(t *testing.T) {
	for _, c := range []struct{ minimum, want string }{{"", ""}, {"0.11.44", ""}, {"0.12.0", "too old"}} {
		v := pluginAgeHook(t, "0.11.44", c.minimum, true)
		took := lastPluginAgeHookTook
		if got := systemMessage(v); (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("with plugin-minimum %q the session was shown %q", c.minimum, got)
		}
		if took > oneBoundStart {
			t.Errorf("with plugin-minimum %q the session start took %v", c.minimum, took)
		}
	}
}
