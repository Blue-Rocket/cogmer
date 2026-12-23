package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A cloud session, and a user's own computer, reads the newest release's version from its domain and
// says when its plugin is older (D-455, a cloud session or a user's own computer says when its plugin
// is older than the newest release, read from a document its domain publishes).

func TestTheReleaseDocumentIsReadAtIdOfTheDomain(t *testing.T) {
	if got := releaseDocURL("cogmer.ai"); got != "https://id.cogmer.ai/release.json" {
		t.Errorf("the document is read at %s", got)
	}
}

func TestTheReleaseDocumentNamesAVersionOfDottedNumbers(t *testing.T) {
	for body, want := range map[string]string{
		`{"version":"0.11.2"}`:                       "0.11.2",
		`{"version":"1.0","published":"2026-12-02"}`: "1.0",
	} {
		if got, err := parseReleaseDoc([]byte(body)); err != nil || got != want {
			t.Errorf("%s read as %q, %v", body, got, err)
		}
	}
	for _, body := range []string{`{"version":"v0.11.2"}`, `{"version":""}`, `{}`, `0.11.2`, `{"version":"0.11.2-rc1"}`} {
		if got, err := parseReleaseDoc([]byte(body)); err == nil {
			t.Errorf("%s was read as %q", body, got)
		}
	}
}

func TestACloudSessionSaysWhenItsPluginIsOlderThanTheNewestRelease(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"version":"0.11.4"}`))
	}))
	t.Cleanup(srv.Close)
	real := version
	version = "0.11.2"
	t.Cleanup(func() { version = real })
	d := &Daemon{home: t.TempDir()}
	if st := d.releaseState(); st.Outdated || st.Newest != "" {
		t.Errorf("before any read the state is %+v", st)
	}
	if err := d.fetchNewestRelease(context.Background(), srv.Client(), srv.URL); err != nil {
		t.Fatal(err)
	}
	if st := d.releaseState(); !st.Outdated || st.Newest != "0.11.4" || st.Version != "0.11.2" {
		t.Errorf("the state is %+v", st)
	}
	text := strings.Join(strings.Fields(outdatedPluginText("0.11.2", "0.11.4", "", true)), " ")
	for _, want := range []string{"plugin is 0.11.2", "newest release is 0.11.4", "Settings, Customize, Plugins", "Check for updates"} {
		if !strings.Contains(text, want) {
			t.Errorf("the status lacks %q: %q", want, text)
		}
	}
	for _, plugin := range []string{"0.11.4", "0.12.0", "dev"} {
		if got := outdatedPluginText(plugin, "0.11.4", "", true); got != "" {
			t.Errorf("a plugin of %s is called out of date: %q", plugin, got)
		}
	}
}

func TestAReleaseDocumentThatDoesNotReadChangesNothing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/long" {
			_, _ = w.Write([]byte(`{"version":"0.11.4","pad":"` + strings.Repeat("x", maxReleaseDoc) + `"}`))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	d := &Daemon{}
	d.newest.set("0.11.3")
	for _, path := range []string{"/missing", "/long"} {
		if err := d.fetchNewestRelease(context.Background(), srv.Client(), srv.URL+path); err == nil {
			t.Errorf("%s was taken", path)
		}
	}
	if got := d.newest.get(); got != "0.11.3" {
		t.Errorf("a document that did not read left %q", got)
	}
}

// On a user's own computer whose plugin is older, /release gives the prompt that updates a plugin
// installed from a folder, from the repository the plugin names, and the status gives the page's
// button and the host's own commands for a plugin installed in a terminal. A cloud session's gives
// no prompt, since its plugin is its Claude account's.
func TestAUsersOwnComputerSaysHowToUpdateAnOlderPlugin(t *testing.T) {
	real := version
	version = "0.11.2"
	t.Cleanup(func() { version = real })
	t.Setenv(distributionVar, "Blue-Rocket/cogmer-staging")
	computer := &Daemon{home: t.TempDir()}
	computer.newest.set("0.11.4")
	st := computer.releaseState()
	if !st.Outdated || st.Update == "" {
		t.Fatalf("the state is %+v", st)
	}
	for _, want := range []string{"Update the cogmer plugin", "https://codeload.github.com/Blue-Rocket/cogmer-staging/tar.gz/refs/heads/main",
		`plugin marketplace update blue-rocket`, `plugin update cogmer@blue-rocket`, "stop: do not try another way"} {
		if !strings.Contains(st.Update, want) {
			t.Errorf("the update prompt lacks %q:\n%s", want, st.Update)
		}
	}
	// A plugin the install script put in the Codex an app carries is updated by running the script's
	// line again (D-456, a user of the ChatGPT or Codex app alone installs cogmer from a terminal with
	// the app's Codex).
	reinstall := "curl -fsSL https://raw.githubusercontent.com/Blue-Rocket/cogmer-staging/main/install.sh | sh"
	if st.Reinstall != reinstall {
		t.Errorf("the line to run again is %q, want %q", st.Reinstall, reinstall)
	}
	computer.newest.set("0.11.2")
	if st := computer.releaseState(); st.Outdated || st.Update != "" || st.Reinstall != "" {
		t.Errorf("a plugin that is the newest release is given an update: %+v", st)
	}
	task := &Daemon{home: t.TempDir(), cloud: &cloudSession{}}
	task.newest.set("0.11.4")
	if st := task.releaseState(); !st.Outdated || st.Update != "" || st.Reinstall != "" {
		t.Errorf("a cloud session's state is %+v", st)
	}
	text := strings.Join(strings.Fields(outdatedPluginText("0.11.2", "0.11.4", reinstall, false)), " ")
	for _, want := range []string{reinstall, "ChatGPT or Codex app", "cogmer on this computer is 0.11.2", "newest release is 0.11.4", "press Update cogmer",
		"http://" + addr() + "/", "claude plugin marketplace update blue-rocket", "claude plugin update cogmer@blue-rocket", "codex plugin marketplace upgrade blue-rocket"} {
		if !strings.Contains(text, want) {
			t.Errorf("the status lacks %q: %q", want, text)
		}
	}
	if strings.Contains(text, "claude.ai") {
		t.Errorf("a computer's status sends the user to claude.ai: %q", text)
	}
	// Codex trusts a plugin's hooks for the installed folder as a whole, so every update drops the
	// trust, and the status says so wherever it tells a Codex user how to update.
	if !strings.Contains(text, codexHooksAgain) || st.Retrust != codexHooksAgain {
		t.Errorf("the status or the state does not say Codex asks to trust the hooks again: %q, %+v", text, st)
	}
}

// The update command downloads the newest release's archive with no git, replaces the folder only
// once the download is whole, runs the Claude Code that runs the session, and updates the
// marketplace and the plugin without adding either or opening a session (D-454, Claude's desktop app
// installs cogmer from a prompt that a start page's button fills in a new Code tab session). A name
// that is not a repository's gives no command.
func TestTheUpdateCommandUpdatesTheFolderWithNoGit(t *testing.T) {
	update := updateCommand("Blue-Rocket/cogmer-plugin")
	for _, want := range []string{
		`d="$HOME/.cogmer-plugin"`,
		`curl -fsSL https://codeload.github.com/Blue-Rocket/cogmer-plugin/tar.gz/refs/heads/main | tar xz -C "$d.new" --strip-components=1`,
		`rm -rf "$d" && mv "$d.new" "$d"`,
		`c="$(ps -o comm= -p $PPID)"`,
		`"$c" plugin marketplace update blue-rocket && "$c" plugin update cogmer@blue-rocket`,
	} {
		if !strings.Contains(update, want) {
			t.Errorf("the update command lacks %q:\n%s", want, update)
		}
	}
	if strings.Contains(update, "git ") || strings.Contains(update, "Application Support") || strings.Contains(update, "marketplace add") || strings.Contains(update, "open ") {
		t.Errorf("the update command runs git, names the app's copy of Claude Code, adds a marketplace or opens a session:\n%s", update)
	}
	if i, j := strings.Index(update, "curl"), strings.Index(update, `mv "$d.new" "$d"`); i < 0 || j < i {
		t.Errorf("the folder is replaced before the download:\n%s", update)
	}
	for _, bad := range []string{"", "cogmer", "Blue-Rocket/cogmer-plugin; rm -rf ~", "a/b/c"} {
		if got := updatePrompt(bad); got != "" {
			t.Errorf("%q gave a prompt: %q", bad, got)
		}
	}
}

// The daemon's own page shows the update and its button, which opens a new Claude Code session in
// Claude's desktop app with the prompt filled in, and the page on a hosted machine does not ask.
func TestTheDaemonsPageOffersTheUpdateButton(t *testing.T) {
	page := string(uiPage)
	for _, want := range []string{`<div id="update" hidden></div>`, "if(VIEW) return;", "post('/release',{})",
		"'claude://code/new?q='+encodeURIComponent(st.update)", "Update cogmer", "claude plugin update cogmer@blue-rocket", "codex plugin marketplace upgrade blue-rocket", "pre(st.reinstall)", "p(st.retrust)"} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
}
