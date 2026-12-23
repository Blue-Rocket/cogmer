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
// is older, with how the user updates it (D-455, a cloud session or a user's own computer
// says when its plugin is older than the newest release, read from a document its domain publishes).

// releaseDocPath is the document's path on the host id.<domain>, the host the cloud session also
// fetches its user's records from, so that one allowlist entry for the domain's names covers it.
const releaseDocPath = "/release.json"

// releaseCheckEvery is how often a daemon reads the document.
const releaseCheckEvery = 6 * time.Hour

// maxReleaseDoc bounds the document, which is one short field.
const maxReleaseDoc = 4 << 10

// releaseDoc is the document: {"version": "0.11.2"}, the newest release's version as dotted
// numbers. Any other field is read past, so that a field added later breaks no daemon.
type releaseDoc struct {
	Version string `json:"version"`
}

// releaseDocURL is where this daemon reads the document: id.<domain>, its user's domain's (D-401,
// a daemon reaches its user's domain only at names under it).
func releaseDocURL(domain string) string { return idBase(domain) + releaseDocPath }

// parseReleaseDoc reads the document and refuses a version that is not dotted numbers.
func parseReleaseDoc(body []byte) (string, error) {
	var doc releaseDoc
	if err := json.Unmarshal(body, &doc); err != nil {
		return "", fmt.Errorf("not a release document: %w", err)
	}
	if versionNumbers(doc.Version) == nil {
		return "", fmt.Errorf("the release document names the version %q, which is not dotted numbers", doc.Version)
	}
	return doc.Version, nil
}

// newestRelease is the newest release's version as the daemon last read it.
type newestRelease struct {
	mu      sync.Mutex
	version string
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
	v, err := parseReleaseDoc(body)
	if err != nil {
		return err
	}
	d.newest.set(v)
	return nil
}

// RunReleaseCheck reads the document now and every releaseCheckEvery. A failure is logged, and
// the session then says nothing about its plugin's age.
func (d *Daemon) RunReleaseCheck(ctx context.Context, url string, every time.Duration) {
	client := egressClient(15 * time.Second)
	for {
		if err := d.fetchNewestRelease(ctx, client, url); err != nil && ctx.Err() == nil {
			log.Printf("release: reading the newest release's version: %v", err)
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
// "Update cogmer" button fills in a new Claude Code session, and Reinstall is the install script's
// line, which updates a plugin the script put in the Codex the ChatGPT or Codex app carries when it
// is run again (D-456, a user of the ChatGPT or Codex app alone installs cogmer from a terminal with
// the app's Codex).
type releaseState struct {
	Version    string `json:"version"`
	Newest     string `json:"newest,omitempty"`
	Outdated   bool   `json:"outdated,omitempty"`
	Update     string `json:"update,omitempty"`
	Reinstall  string `json:"reinstall,omitempty"`
	Retrust    string `json:"retrust,omitempty"`
	CodexHooks string `json:"codexHooks,omitempty"`
}

func (d *Daemon) releaseState() releaseState {
	st := releaseState{Version: version, Newest: d.newest.get()}
	st.Outdated = st.Newest != "" && pluginOlderThan(st.Version, st.Newest)
	if st.Outdated && !d.isTask() {
		st.Update = updatePrompt(os.Getenv(distributionVar))
		st.Reinstall = installLine(os.Getenv(distributionVar))
		st.Retrust = codexHooksAgain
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
// download is whole, and finds the Claude Code that runs the session as its shell's parent process;
// that Claude Code then updates the marketplace and the plugin. It is "" when repo is not a
// repository's name.
func updateCommand(repo string) string {
	if !distributionRepo.MatchString(repo) {
		return ""
	}
	return `d="$HOME/.cogmer-plugin" && rm -rf "$d.new" && mkdir -p "$d.new" && ` +
		`curl -fsSL https://codeload.github.com/` + repo + `/tar.gz/refs/heads/main | tar xz -C "$d.new" --strip-components=1 && ` +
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
	return "Update the cogmer plugin on this computer. Run this one command in your shell as it is written, " +
		"without changing it, and tell me what it printed. If it fails, tell me what it said and stop: do " +
		"not try another way.\n\n" + cmd + "\n\n" +
		"It downloads cogmer's newest release from GitHub into ~/.cogmer-plugin, and updates it with Claude Code's own " +
		"plugin commands. A session started after it runs the new release.\n"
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
// release, or "" when it is not or nothing is known: in a cloud session, where on claude.ai the user
// updates the account's copy; on a user's own computer, the page's "Update cogmer" button for a
// plugin installed from Claude's desktop app and the host's own commands for one installed from
// GitHub, since the daemon cannot tell the two apart, and, when reinstall is not "", that line to run
// again for a plugin installed in the Codex an app carries.
func outdatedPluginText(plugin, newest, reinstall string, cloud bool) string {
	if !pluginOlderThan(plugin, newest) {
		return ""
	}
	if cloud {
		return fmt.Sprintf("This cloud session's cogmer plugin is %s, and the newest release is %s. Your Claude account's copy\n"+
			"of the plugin has not updated. On claude.ai, under Settings, Customize, Plugins, open Manage marketplaces\n"+
			"and choose Check for updates on cogmer's marketplace; a task started after that runs %s.\n", plugin, newest, newest)
	}
	return fmt.Sprintf("cogmer on this computer is %s, and the newest release is %s. If you installed cogmer from\n"+
		"Claude's desktop app, press Update cogmer on this computer's cogmer page, http://%s/. If you\n"+
		"installed it in Claude Code in a terminal, run `claude plugin marketplace update %s` and then\n"+
		"`claude plugin update %s`, and in Codex in a terminal, `codex plugin marketplace upgrade %s`.\n"+
		"A session started after that runs %s.\n", plugin, newest, addr(), folderMarketplace, folderPlugin, folderMarketplace, newest) + reinstallText(reinstall) + codexHooksAgain + "\n"
}

// codexHooksAgain is what the status and the page say to a user who updates cogmer in Codex. Codex
// trusts a plugin's hooks for the installed folder as a whole, and every release changes files in it,
// so every update drops the trust and Codex asks again.
const codexHooksAgain = "If you update cogmer in Codex, Codex then asks you to trust cogmer's hooks again: Settings, then Hooks, in the app, or /hooks in the CLI."

// reinstallText is the status's line for a plugin installed in the Codex the ChatGPT or Codex app
// carries, or "" when there is no line to give.
func reinstallText(line string) string {
	if line == "" {
		return ""
	}
	return "If you installed cogmer in the Codex that the ChatGPT or Codex app carries, run this again in a\n" +
		"terminal: " + line + "\n"
}

// writeOutdatedPlugin asks the daemon for the newest release's version and says when the plugin
// that ran this command is older.
func writeOutdatedPlugin(w io.Writer) {
	var st releaseState
	if err := postLocalWithin("/release", struct{}{}, &st, 2*time.Second); err != nil || st.Newest == "" {
		return
	}
	if text := outdatedPluginText(firstNonEmpty(pluginVersion(), version), st.Newest, st.Reinstall, inCloudContainer()); text != "" {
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
	return "No Codex session has run cogmer's hooks since cogmer " + installed + " was installed in Codex, so Codex sessions " +
		"capture and share nothing. Codex asks you to trust a plugin's hooks again after each update: trust cogmer's in " +
		"Settings, then Hooks, in the app, or with /hooks in the CLI, and start a new session."
}

// writeCodexHooksNotice is the status's line when no Codex hook of the installed version has run.
func writeCodexHooksNotice(w io.Writer) {
	if text := codexHooksNotice(homeDir()); text != "" {
		fmt.Fprintf(w, "\n%s\n", text)
	}
}
