package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A cloud session, and a user's own computer, reads the newest release's version from its domain and
// says when its plugin is older (D-455, every daemon reads the newest release's version from its domain, and a cloud session or a user's own computer says when its plugin is older).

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
		if got, _, err := parseReleaseDoc([]byte(body)); err != nil || got != want {
			t.Errorf("%s read as %q, %v", body, got, err)
		}
	}
	for _, body := range []string{`{"version":"v0.11.2"}`, `{"version":""}`, `{}`, `0.11.2`, `{"version":"0.11.2-rc1"}`} {
		if got, _, err := parseReleaseDoc([]byte(body)); err == nil {
			t.Errorf("%s was read as %q", body, got)
		}
	}
}

// The release document names the distribution the domain's users install from beside the version
// (D-468, each domain publishes the distribution its users install from beside the newest release's
// version). A daemon takes it only as a GitHub repository and the install script at its root on
// GitHub's raw file host, since a page shows the installer as a line to run, and a distribution it
// does not take leaves the version read. A daemon released before the distribution was added reads
// the version alone, with the struct it was released with, and reads the same version from the same
// document.
func TestTheReleaseDocumentsDistributionIsTakenOnlyAsARepositoryAndItsInstallScript(t *testing.T) {
	const good = `{"version":"0.11.5","marketplace":"Blue-Rocket/cogmer-staging","installer":"https://raw.githubusercontent.com/Blue-Rocket/cogmer-staging/main/install.sh"}`
	v, dist, err := parseReleaseDoc([]byte(good))
	if err != nil || v != "0.11.5" || dist.Marketplace != "Blue-Rocket/cogmer-staging" || dist.Installer != "https://raw.githubusercontent.com/Blue-Rocket/cogmer-staging/main/install.sh" {
		t.Errorf("the document read as %q, %+v, %v", v, dist, err)
	}
	var older struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal([]byte(good), &older); err != nil || older.Version != v {
		t.Errorf("a daemon reading only the version read %q, %v, and this one %q", older.Version, err, v)
	}
	for _, body := range []string{
		`{"version":"0.11.5","marketplace":"Blue-Rocket/cogmer-staging"}`,
		`{"version":"0.11.5","installer":"https://raw.githubusercontent.com/Blue-Rocket/cogmer-staging/main/install.sh"}`,
		`{"version":"0.11.5","marketplace":"Blue-Rocket/cogmer-staging","installer":"https://raw.githubusercontent.com/Other/repo/main/install.sh"}`,
		`{"version":"0.11.5","marketplace":"Blue-Rocket/cogmer-staging","installer":"https://evil.test/Blue-Rocket/cogmer-staging/main/install.sh"}`,
		`{"version":"0.11.5","marketplace":"Blue-Rocket/cogmer-staging","installer":"http://raw.githubusercontent.com/Blue-Rocket/cogmer-staging/main/install.sh"}`,
		`{"version":"0.11.5","marketplace":"Blue-Rocket/..","installer":"https://raw.githubusercontent.com/Blue-Rocket/../main/install.sh"}`,
		`{"version":"0.11.5","marketplace":"a/b; rm -rf ~","installer":"https://raw.githubusercontent.com/a/b; rm -rf ~/main/install.sh"}`,
		`{"version":"0.11.5","marketplace":"evil.test/a/b","installer":"https://raw.githubusercontent.com/evil.test/a/b/main/install.sh"}`,
		`{"version":"0.11.5","marketplace":["a/b"],"installer":"x"}`,
		`{"version":"0.11.5","Marketplace":"Blue-Rocket/cogmer-staging","Installer":"https://raw.githubusercontent.com/Blue-Rocket/cogmer-staging/main/install.sh"}`,
	} {
		v, dist, err := parseReleaseDoc([]byte(body))
		if dist != (distribution{}) {
			t.Errorf("%s gave the distribution %+v", body, dist)
		}
		if strings.Contains(body, `["a/b"]`) {
			continue
		}
		if err != nil || v != "0.11.5" {
			t.Errorf("%s did not give its version: %q, %v", body, v, err)
		}
	}
}

// The line the machines page copies for another computer comes from the distribution the user's
// domain publishes once the daemon has read it, so that a hosted machine, which has no plugin, gives
// it too, and before that from the repository this machine's plugin names.
// D-437 (the machines page gives the line that installs the plugin from its own distribution repository).
// D-468 (each domain publishes the distribution its users install from beside the newest release's version).
func TestTheMachinesPagesInstallLineComesFromTheDomainsDistribution(t *testing.T) {
	t.Setenv(distributionVar, "Blue-Rocket/cogmer-plugin")
	d := &Daemon{}
	if got := d.domainDistribution().install(); got != "curl -fsSL https://raw.githubusercontent.com/Blue-Rocket/cogmer-plugin/main/install.sh | sh" {
		t.Errorf("before the document is read the line is %q", got)
	}
	d.newest.setDistribution(distribution{Marketplace: "Blue-Rocket/cogmer-staging", Installer: "https://raw.githubusercontent.com/Blue-Rocket/cogmer-staging/main/install.sh"})
	if got := d.domainDistribution().install(); got != "curl -fsSL https://raw.githubusercontent.com/Blue-Rocket/cogmer-staging/main/install.sh | sh" {
		t.Errorf("once the domain's document is read the line is %q", got)
	}
	t.Setenv(distributionVar, "")
	if got := (&Daemon{}).domainDistribution(); got != (distribution{}) {
		t.Errorf("with no document and no plugin the distribution is %+v", got)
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
	text := strings.Join(strings.Fields(outdatedPluginText("0.11.2", "0.11.4", nil, true)), " ")
	for _, want := range []string{"This cloud session's cogmer is 0.11.2, and 0.11.4 is out", "Claude account's copy", "Settings, then Customize, then Plugins", "Check for updates"} {
		if !strings.Contains(text, want) {
			t.Errorf("the status lacks %q: %q", want, text)
		}
	}
	for _, plugin := range []string{"0.11.4", "0.12.0", "dev"} {
		if got := outdatedPluginText(plugin, "0.11.4", nil, true); got != "" {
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
// installed from a folder, from the repository the plugin names, and the install script's line. A
// cloud session's gives neither, since its plugin is its Claude account's.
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
	for _, want := range []string{"Update cogmer on this computer", "as it is written", "and stop",
		"https://codeload.github.com/Blue-Rocket/cogmer-staging/tar.gz/refs/heads/main",
		`plugin marketplace update blue-rocket`, `plugin update cogmer@blue-rocket`} {
		if !strings.Contains(st.Update, want) {
			t.Errorf("the update prompt lacks %q:\n%s", want, st.Update)
		}
	}
	if strings.Contains(st.Update, "It downloads") || strings.Contains(st.Update, "Claude Code's own") {
		t.Errorf("the update prompt explains how the update works:\n%s", st.Update)
	}
	// A plugin the install script put in the Codex an app carries is updated by running the script's
	// line again (D-456, a user of the ChatGPT or Codex app alone installs cogmer from a terminal with
	// the app's Codex).
	reinstall := "curl -fsSL https://raw.githubusercontent.com/Blue-Rocket/cogmer-staging/main/install.sh | sh"
	if st.Reinstall != reinstall {
		t.Errorf("the line to run again is %q, want %q", st.Reinstall, reinstall)
	}
	computer.newest.set("0.11.2")
	if st := computer.releaseState(); st.Outdated || st.Update != "" || st.Reinstall != "" || st.Copies != nil {
		t.Errorf("a plugin that is the newest release is given an update: %+v", st)
	}
	task := &Daemon{home: t.TempDir(), cloud: &cloudSession{}}
	task.newest.set("0.11.4")
	if st := task.releaseState(); !st.Outdated || st.Update != "" || st.Reinstall != "" || st.Copies != nil {
		t.Errorf("a cloud session's state is %+v", st)
	}
}

// pluginFolder makes a copy of the plugin of version, with a route file holding route unless route
// is "".
func pluginFolder(t *testing.T, version, route string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "VERSION"), []byte(version+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if route != "" {
		if err := os.WriteFile(filepath.Join(root, routeFile), []byte(route+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// The status speaks of the copy of the plugin that ran it and gives the one way to update that copy:
// the one its route file names, or with none, its host's own marketplace. Each way says what to do and
// what the user is asked afterwards, and nothing of how cogmer works.
func TestTheStatusGivesTheOneWayToUpdateTheCopyThatRanIt(t *testing.T) {
	const update, reinstall = "PROMPT", "curl -fsSL https://raw.githubusercontent.com/x/y/main/install.sh | sh"
	page := "Press Update cogmer on this computer's cogmer page, http://" + addr() + "/, and send the session it opens."
	for _, c := range []struct {
		name, host, file, route string
		want, not               []string
	}{
		{"a desktop copy", "claude", routeDesktop, routeDesktop, []string{page}, []string{"claude plugin", "codex"}},
		{"a Claude Code copy with no file", "claude", "", routeClaude, []string{"Run these in a terminal:", "claude plugin marketplace update blue-rocket claude plugin update cogmer@blue-rocket", "Then start a new session."}, []string{"Update cogmer", "codex"}},
		{"a Codex copy with no file", "codex", "", routeCodex, []string{"Run this in a terminal:", "codex plugin marketplace upgrade blue-rocket", "trust cogmer's hooks again, with /hooks", "start a new session"}, []string{"curl", "claude plugin"}},
		{"the app's Codex copy", "codex", routeCodexApp, routeCodexApp, []string{"Run this in Terminal:", reinstall, "trust cogmer's hooks again, under Settings, then Hooks", "start a new session"}, []string{"marketplace upgrade", "claude plugin"}},
		{"a route file naming nothing cogmer writes", "claude", "carrier-pigeon", routeClaude, []string{"claude plugin update cogmer@blue-rocket"}, []string{"Update cogmer"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			root := pluginFolder(t, "0.11.2", c.file)
			if got := copyRoute(c.host, root); got != c.route {
				t.Fatalf("the copy's route is %q, want %q", got, c.route)
			}
			text := outdatedPluginText("0.11.2", "0.11.4", updateStepFor(copyRoute(c.host, root), update, reinstall, addr(), false), false)
			flat := strings.Join(strings.Fields(text), " ")
			if !strings.HasPrefix(flat, "This session's cogmer is 0.11.2, and 0.11.4 is out.") {
				t.Errorf("the status does not open with the versions:\n%s", text)
			}
			for _, w := range c.want {
				if !strings.Contains(flat, w) {
					t.Errorf("the status lacks %q:\n%s", w, text)
				}
			}
			for _, w := range append(c.not, "claude.ai", ".cogmer-plugin", "carries", "folder", "copy", "If you installed") {
				if strings.Contains(flat, w) {
					t.Errorf("the status says %q:\n%s", w, text)
				}
			}
		})
	}
	// A way that needs the page's prompt or the script's line, and has none, gives nothing.
	for _, r := range []string{routeDesktop, routeCodexApp} {
		if step := updateStepFor(r, "", "", addr(), false); step != nil {
			t.Errorf("%s with nothing to run gave %+v", r, step)
		}
	}
}

// A command records the version and route of the copy it ran from, for the daemon's page, and only
// when the state directory exists. The page, which belongs to no host, names each host's recorded
// copy that is older than the newest release, each with its version and its one way to update, and no
// copy that is up to date.
func TestThePageNamesEachOutdatedCopyWithItsOneWayToUpdate(t *testing.T) {
	state := t.TempDir()
	recordCopy(state, "claude", pluginFolder(t, "0.11.24", routeDesktop))
	recordCopy(state, "codex", pluginFolder(t, "0.11.23", ""))
	recordCopy(filepath.Join(state, "missing"), "claude", pluginFolder(t, "0.11.24", ""))
	if _, err := os.Stat(filepath.Join(state, "missing")); err == nil {
		t.Error("recording a copy made a state directory")
	}
	copies := outdatedCopies(state, "0.11.25", "PROMPT", "LINE")
	if len(copies) != 2 || copies[0].Host != "Claude" || copies[0].Version != "0.11.24" || copies[1].Host != "Codex" || copies[1].Version != "0.11.23" {
		t.Fatalf("the copies are %+v", copies)
	}
	if s := copies[0].Step; s == nil || s.Route != routeDesktop || s.Say != "Press Update cogmer, and send the session it opens." {
		t.Errorf("Claude's copy is given %+v", s)
	}
	if s := copies[1].Step; s == nil || s.Run != "codex plugin marketplace upgrade blue-rocket" || !strings.Contains(s.Then, "trust cogmer's hooks again") {
		t.Errorf("Codex's copy is given %+v", s)
	}
	recordCopy(state, "codex", pluginFolder(t, "0.11.25", routeCodexApp))
	if v, r := readCopy(state, "codex"); v != "0.11.25" || r != routeCodexApp {
		t.Errorf("the record of Codex's copy reads %q, %q", v, r)
	}
	if copies := outdatedCopies(state, "0.11.25", "PROMPT", "LINE"); len(copies) != 1 || copies[0].Host != "Claude" {
		t.Errorf("an up-to-date copy is named: %+v", copies)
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
		`printf 'desktop\n' > "$d.new/plugin/install-route"`,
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
	// The plugin folder names its route before Claude Code copies it, so that the copy's update notice
	// sends its user back to the page's button.
	if i, j := strings.Index(update, routeFile), strings.Index(update, "plugin update"); i < 0 || j < i {
		t.Errorf("the route file is written after Claude Code updates the plugin, or not at all:\n%s", update)
	}
	for _, bad := range []string{"", "cogmer", "Blue-Rocket/cogmer-plugin; rm -rf ~", "a/b/c"} {
		if got := updatePrompt(bad); got != "" {
			t.Errorf("%q gave a prompt: %q", bad, got)
		}
	}
}

// The daemon's own page shows each way to update the daemon gives, with the button for Claude's
// desktop app, which opens a new Claude Code session there with the prompt filled in, and the page
// on a hosted machine does not ask.
func TestTheDaemonsPageOffersTheUpdateButton(t *testing.T) {
	page := string(uiPage)
	for _, want := range []string{`<div id="update" hidden></div>`, "if(VIEW) return;", "post('/release',{})",
		"'claude://code/new?q='+encodeURIComponent(st.update)", "Update cogmer", "pre(s.run)", "p(s.then)", "p(s.say)", "'cogmer in '+c.host+' is '+c.version", "st.copies", "c.step"} {
		if !strings.Contains(page, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
}
