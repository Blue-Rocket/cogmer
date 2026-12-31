package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// A cloud session runs the plugin its user's Claude account last synced, and a computer whose plugin
// was installed from a folder receives a release only when the folder is replaced, so either can run
// a plugin older than the newest release. Their daemons read the newest release's version from a
// small document the user's domain publishes, as every daemon does (D-365, a daemon's behavior never
// depends on whether it is hosted), and /cogmer:self-status and the daemon's page say when the plugin
// is older, with how the user updates it (D-455, every daemon reads the newest release's version from its domain, and a cloud session or a user's own computer says when its plugin is older).

// releaseDocPath is the document's path on the host id.<domain>, the host the cloud session also
// fetches its user's records from, so that one allowlist entry for the domain's names covers it.
const releaseDocPath = "/release.json"

// releaseCheckEvery is how often a daemon reads the document.
const releaseCheckEvery = 6 * time.Hour

// maxReleaseDoc bounds the document, which is a few short fields.
const maxReleaseDoc = 4 << 10

// releaseDoc is the document: the newest release's version as dotted numbers, and the distribution
// the domain's users install from, the repository they add as their marketplace and the address of
// the install script at its root (D-468, each domain publishes the distribution its users install
// from beside the newest release's version), such as {"version": "0.11.2", "marketplace":
// "Blue-Rocket/cogmer-plugin", "installer":
// "https://raw.githubusercontent.com/Blue-Rocket/cogmer-plugin/main/install.sh"}. Any other field is
// read past, so that a field added later breaks no daemon, and a daemon that reads only the version
// reads a document that names a distribution as it reads one that does not.
type releaseDoc struct {
	Version     string `json:"version"`
	Marketplace string `json:"marketplace"`
	Installer   string `json:"installer"`
}

// distribution is the distribution a domain's release document names, or none.
type distribution struct {
	Marketplace string
	Installer   string
}

// releaseDocURL is where this daemon reads the document: id.<domain>, its user's domain's (D-401,
// a daemon reaches its user's domain only at names under it).
func releaseDocURL(domain string) string { return idBase(domain) + releaseDocPath }

// parseReleaseDoc reads the document and refuses a version that is not dotted numbers. The
// distribution is taken only when releaseDistribution takes it, and a document whose distribution
// is not taken still gives its version, so that a domain whose document names none, or names one
// wrong, still says when a plugin is older.
func parseReleaseDoc(body []byte) (string, distribution, error) {
	var doc releaseDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return "", distribution{}, fmt.Errorf("not a release document: %w", err)
	}
	// Go's decoding matches a field's name in any case, and a page's JSON.parse only its exact name,
	// so the distribution is read again by exact names, so that the daemon's pages and the pages that
	// read the document themselves name the same one.
	var exact map[string]json.RawMessage
	_ = json.Unmarshal(body, &exact)
	doc.Marketplace, doc.Installer = "", ""
	_ = json.Unmarshal(exact["marketplace"], &doc.Marketplace)
	_ = json.Unmarshal(exact["installer"], &doc.Installer)
	if versionNumbers(doc.Version) == nil {
		return "", distribution{}, fmt.Errorf("the release document names the version %q, which is not dotted numbers", doc.Version)
	}
	dist, _ := releaseDistribution(doc.Marketplace, doc.Installer)
	return doc.Version, dist, nil
}

// releaseDistribution takes a distribution only when its marketplace is a GitHub repository written
// as owner/name, whose name is not dots alone, and its installer is the address of the install
// script at the root of that repository's main branch on GitHub's raw file host (D-427, the install
// script is published at the root of the distribution repository with each release). A page shows
// the installer as a line its user runs in a terminal, so nothing else is taken from the document.
// The pages that read the document themselves check it the same way (web/view/distribution.js).
func releaseDistribution(marketplace, installer string) (distribution, bool) {
	name := marketplace[strings.Index(marketplace, "/")+1:]
	if !distributionRepo.MatchString(marketplace) || name == "." || name == ".." {
		return distribution{}, false
	}
	if installer != "https://raw.githubusercontent.com/"+marketplace+"/main/install.sh" {
		return distribution{}, false
	}
	return distribution{Marketplace: marketplace, Installer: installer}, true
}

// newestRelease is the newest release's version and the domain's distribution as the daemon last
// read them.
type newestRelease struct {
	mu      sync.Mutex
	version string
	dist    distribution
	minimum string
}

func (n *newestRelease) setMinimum(v string) {
	n.mu.Lock()
	n.minimum = v
	n.mu.Unlock()
}

func (n *newestRelease) getMinimum() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.minimum
}

func (n *newestRelease) set(v string) {
	n.mu.Lock()
	n.version = v
	n.mu.Unlock()
}

func (n *newestRelease) get() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.version
}

func (n *newestRelease) setDistribution(d distribution) {
	n.mu.Lock()
	n.dist = d
	n.mu.Unlock()
}

func (n *newestRelease) distribution() distribution {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.dist
}

// fetchNewestRelease reads the document once.
func (d *Daemon) fetchNewestRelease(ctx context.Context, client *http.Client, url string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %s", url, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxReleaseDoc+1))
	if err != nil {
		return err
	}
	if len(body) > maxReleaseDoc {
		return errors.New("the release document is longer than it can be")
	}
	v, dist, err := parseReleaseDoc(body)
	if err != nil {
		return err
	}
	d.newest.set(v)
	d.newest.setDistribution(dist)
	min := parseMinimumPlugin(body)
	d.newest.setMinimum(min)
	d.settlePluginMinimum(true, min)
	return nil
}

// RunReleaseCheck reads the document now and every releaseCheckEvery. A failure is logged, and
// the session then says nothing about its plugin's age.
func (d *Daemon) RunReleaseCheck(ctx context.Context, url string, every time.Duration) {
	client := egressClient(15 * time.Second)
	for {
		if err := d.fetchNewestRelease(ctx, client, url); err != nil && ctx.Err() == nil {
			log.Printf("release: reading the newest release's version: %v", err)
			d.settlePluginMinimum(false, "")
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(every):
		}
	}
}

// releaseState is what /release answers: the version of the plugin's program this daemon runs,
// the newest release's, and whether the first is older. On a user's own computer whose plugin is
// older, Update is the prompt that updates a plugin installed from a folder, which the page's
// "Update cogmer" button fills in a new Claude Code session, Reinstall is the install script's
// line, which updates a plugin the script put in the Codex the ChatGPT or Codex app carries when it
// is run again (D-456, a user of the ChatGPT or Codex app alone installs cogmer from a terminal with
// the app's Codex), and Copies is each host's copy of the plugin that a command recorded and that is
// older than the newest release, with its way to update.
type releaseState struct {
	Version    string       `json:"version"`
	Newest     string       `json:"newest,omitempty"`
	Outdated   bool         `json:"outdated,omitempty"`
	Update     string       `json:"update,omitempty"`
	Reinstall  string       `json:"reinstall,omitempty"`
	Copies     []pluginCopy `json:"copies,omitempty"`
	CodexHooks string       `json:"codexHooks,omitempty"`
	// Minimum is the oldest plugin the program or the domain serves, and TooOld says that this
	// program's own version is older than it, as in a cloud session whose plugin the domain no longer
	// serves (D-504).
	Minimum string `json:"minimum,omitempty"`
	TooOld  bool   `json:"tooOld,omitempty"`
}

func (d *Daemon) releaseState() releaseState {
	st := releaseState{Version: version, Newest: d.newest.get()}
	st.Outdated = st.Newest != "" && pluginOlderThan(st.Version, st.Newest)
	st.Minimum = newerVersion(oldestPluginServed, d.newest.getMinimum())
	st.TooOld = st.Minimum != "" && pluginOlderThan(st.Version, st.Minimum)
	if st.Newest != "" && !d.isTask() {
		update, reinstall := updatePrompt(os.Getenv(distributionVar)), installLine(os.Getenv(distributionVar))
		st.Copies = outdatedCopies(d.homeDirectory(), st.Newest, update, reinstall)
		for i := range st.Copies {
			st.Copies[i].TooOld = st.Minimum != "" && pluginOlderThan(st.Copies[i].Version, st.Minimum)
		}
		if st.Outdated || len(st.Copies) > 0 {
			st.Update, st.Reinstall = update, reinstall
		}
	}
	if !d.isTask() {
		st.CodexHooks = codexHooksNotice(d.homeDirectory())
	}
	return st
}

// folderMarketplace and folderPlugin are the names the distribution repository's marketplace manifest
// and plugin manifest declare, the same for a folder install as for one from GitHub (D-190, the
// repository carries the marketplace manifest beside the plugin it lists).
const (
	folderMarketplace = "blue-rocket"
	folderPlugin      = "cogmer@" + folderMarketplace
)

// updateCommand is the one shell command that updates a plugin installed from a folder (D-454,
// Claude's desktop app installs cogmer from a prompt that a start page's button fills in a new Code
// tab session). As the start page's install command does, it downloads the archive of repo's main
// branch from GitHub into ~/.cogmer-plugin.new, puts it in place of ~/.cogmer-plugin only once the
// download is whole, after it leaves in the plugin folder the file that names this route, and finds
// the Claude Code that runs the session as its shell's parent process; that Claude Code then updates
// the marketplace and the plugin. It is "" when repo is not a
// repository's name.
func updateCommand(repo string) string {
	if !distributionRepo.MatchString(repo) {
		return ""
	}
	return `d="$HOME/.cogmer-plugin" && rm -rf "$d.new" && mkdir -p "$d.new" && ` +
		`curl -fsSL https://codeload.github.com/` + repo + `/tar.gz/refs/heads/main | tar xz -C "$d.new" --strip-components=1 && ` +
		`printf '` + routeDesktop + `\n' > "$d.new/plugin/` + routeFile + `" && ` +
		`rm -rf "$d" && mv "$d.new" "$d" && c="$(ps -o comm= -p $PPID)" && ` +
		`"$c" plugin marketplace update ` + folderMarketplace + ` && "$c" plugin update ` + folderPlugin
}

// updatePrompt is the prompt around updateCommand that the daemon's page fills in a new Claude Code
// session: the one command, to run unchanged, and to stop if it fails, so that the session runs that
// command and tries no other way. It is "" when repo is not a repository's name.
func updatePrompt(repo string) string {
	cmd := updateCommand(repo)
	if cmd == "" {
		return ""
	}
	return "Update cogmer on this computer. Run this one command as it is written and tell me what it printed. " +
		"If it fails, tell me what it said and stop.\n\n" + cmd + "\n"
}

// pluginOlderThan says whether version have is older than newest, both dotted numbers.
func pluginOlderThan(have, newest string) bool {
	a, b := versionNumbers(have), versionNumbers(newest)
	return a != nil && b != nil && versionLess(a, b)
}

func (d *Daemon) handleRelease(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, d.releaseState())
}

// outdatedPluginText is what /cogmer:self-status says when the plugin is older than the newest
// release, or "" when it is not or nothing is known. It speaks of the copy of the plugin that ran the
// command: in a cloud session the Claude account's copy, which the user updates on claude.ai, and on
// a user's own computer the host's copy, with step, the way to update that matches where that copy
// updates from.
func outdatedPluginText(plugin, newest string, step *updateStep, cloud bool) string {
	if !pluginOlderThan(plugin, newest) {
		return ""
	}
	if cloud {
		return fmt.Sprintf("This cloud session's cogmer is %s, and %s is out. To update your Claude account's copy, on\n"+
			"claude.ai open Settings, then Customize, then Plugins, open Manage marketplaces, and choose Check for\n"+
			"updates on cogmer's marketplace. A session started after that has %s.\n", plugin, newest, newest)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "This session's cogmer is %s, and %s is out.\n", plugin, newest)
	if step != nil {
		b.WriteString(step.Say + "\n")
		for _, line := range strings.Split(step.Run, "\n") {
			if line != "" {
				b.WriteString("  " + line + "\n")
			}
		}
		if step.Then != "" {
			b.WriteString(step.Then + "\n")
		}
	}
	return b.String()
}

// writeOutdatedPlugin asks the daemon for the newest release's version and says when the plugin
// that ran this command is older.
func writeOutdatedPlugin(w io.Writer) {
	var st releaseState
	if err := postLocalWithin("/release", struct{}{}, &st, 2*time.Second); err != nil || st.Newest == "" {
		return
	}
	host := ""
	if h, err := currentHost(); err == nil && h != nil {
		host = h.Name()
	}
	route := copyRoute(host, strings.TrimSpace(os.Getenv("CLAUDE_PLUGIN_ROOT")))
	step := updateStepFor(route, st.Update, st.Reinstall, addr(), false)
	if text := outdatedPluginText(firstNonEmpty(pluginVersion(), version), st.Newest, step, inCloudContainer()); text != "" {
		fmt.Fprintf(w, "\n%s", text)
	}
}

// codexInstalledFile is the file in the state directory where a Codex command records the version of
// the plugin it ran from, and codex-hooks/ holds a mark for each Codex session whose hooks ran, holding
// the version of the plugin those hooks ran from (D-433, a Codex command tells a session whose cogmer
// hooks have not run by a mark its prompt hook leaves).
const codexInstalledFile = "codex-installed"

// codexHooksNotice says, or is "", that no Codex hook of the version a Codex command last ran from has
// run. Codex trusts a plugin's hooks for its installed folder as a whole, so an update drops the trust
// until the user gives it again, and every Codex session meanwhile shares nothing. Codex's source shows
// it in codex-rs/hooks/src/engine/plugin_fingerprint.rs, and the Mac mini showed it on an update from
// 0.11.23 to 0.11.24; no probe checks it, since a probe cannot trust hooks without the user. The signal is
// cogmer's own: a user who has run no Codex command has no record and is told nothing, and the notice
// clears once a hook of that version or a newer one marks its session.
func codexHooksNotice(home string) string {
	b, err := os.ReadFile(filepath.Join(home, codexInstalledFile))
	installed := strings.TrimSpace(string(b))
	want := versionNumbers(installed)
	if err != nil || want == nil {
		return ""
	}
	entries, _ := os.ReadDir(filepath.Join(home, "codex-hooks"))
	for _, e := range entries {
		m, err := os.ReadFile(filepath.Join(home, "codex-hooks", e.Name()))
		if err != nil {
			continue
		}
		if have := versionNumbers(strings.TrimSpace(string(m))); have != nil && !versionLess(have, want) {
			return ""
		}
	}
	return "Codex sessions on this computer aren't sharing yet. Trust cogmer's hooks in Codex, under Settings, then " +
		"Hooks, in the app, or with /hooks in the CLI, then start a new session."
}

// writeCodexHooksNotice is the status's line when no Codex hook of the installed version has run.
func writeCodexHooksNotice(w io.Writer) {
	if text := codexHooksNotice(homeDir()); text != "" {
		fmt.Fprintf(w, "\n%s\n", text)
	}
}
