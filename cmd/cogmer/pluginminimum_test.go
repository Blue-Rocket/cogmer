package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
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

// pluginAgeHook runs Claude Code's session-start hook of a plugin of version have, with a state
// directory whose plugin-minimum holds minimum, or none when minimum is "". The stand-in program runs
// the real program for `cogmer notice`, so that the line is the program's own, and does nothing else,
// so that no daemon starts.
func pluginAgeHook(t *testing.T, have, minimum string) map[string]any {
	t.Helper()
	real := buildVersion(t, t.TempDir(), "0.12.1")
	bin := standInProgram(t, t.TempDir(), "cogmer",
		`case "$1" in version) echo 0.12.1;; notice) exec "`+real+`" "$@";; esac`, "echo 0.12.1")
	root, _ := cliHarness(t)
	src, err := os.ReadFile("../../plugin/hooks-handlers/session-start.sh")
	if err != nil {
		t.Fatal(err)
	}
	if err := writeExecutable(filepath.Join(root, "hooks-handlers", "session-start.sh"), src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "VERSION"), []byte(have+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	if minimum != "" {
		if err := os.WriteFile(filepath.Join(home, pluginMinimumFile), []byte(minimum+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return startHookInWith(t, root, home, bin, []string{"COGMER_DISTRIBUTION=Blue-Rocket/cogmer-plugin"})
}

func TestASessionWhosePluginIsServedIsToldNothingOfItsAge(t *testing.T) {
	for _, minimum := range []string{"", "0.11.44", "0.11.40", "not a version"} {
		v := pluginAgeHook(t, "0.11.44", minimum)
		ctx := hookContext(v)
		if msg := systemMessage(v); msg != "" || strings.Contains(ctx, "too old") {
			t.Errorf("with plugin-minimum %q a served plugin's session was told %q, context %q", minimum, msg, ctx)
		}
	}
}

func TestASessionWhosePluginIsTooOldSaysSoAtItsStartWithHowToUpdate(t *testing.T) {
	v := pluginAgeHook(t, "0.11.44", "0.12.0")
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

func hookContext(v map[string]any) string {
	h, _ := v["hookSpecificOutput"].(map[string]any)
	s, _ := h["additionalContext"].(string)
	return s
}
