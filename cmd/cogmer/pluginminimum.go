package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// A plugin older than the oldest one its program or its domain still serves shares nothing, since
// its hooks fail open, and the user is told so at the start of each session and on their pages, with
// how to update (D-504, a program or a domain names the oldest plugin it serves, and a session whose
// plugin is older says so when it starts). The program names the oldest plugin it serves in
// oldestPluginServed, the domain names one in its release document's minimumPlugin, and the daemon
// keeps the newer of the two in the state directory's plugin-minimum file, which the session-start
// hook of every release compares with its own plugin's version, so that a session whose plugin is
// current runs nothing more for it.

// oldestPluginServed is the oldest plugin this program serves, as dotted numbers, or "" while it serves
// the plugin of every release it is tested against (D-269, the program serves the plugin of each of the
// last three releases). A release that has to break what an older plugin calls sets it to its own
// version.
var oldestPluginServed = ""

// pluginMinimumFile is the file in the state directory that holds the oldest plugin served, which the
// session-start hook reads.
const pluginMinimumFile = "plugin-minimum"

// parseMinimumPlugin is the oldest plugin the release document names, by the exact name
// minimumPlugin, or "" when it names none or names something other than dotted numbers.
func parseMinimumPlugin(body []byte) string {
	var exact map[string]json.RawMessage
	if json.Unmarshal(body, &exact) != nil {
		return ""
	}
	var v string
	if json.Unmarshal(exact["minimumPlugin"], &v) != nil || versionNumbers(v) == nil {
		return ""
	}
	return v
}

// newerVersion is the newer of two versions, either of which may be "".
func newerVersion(a, b string) string {
	switch {
	case versionNumbers(a) == nil:
		if versionNumbers(b) == nil {
			return ""
		}
		return b
	case versionNumbers(b) == nil:
		return a
	case versionLess(versionNumbers(a), versionNumbers(b)):
		return b
	}
	return a
}

// readPluginMinimum is the oldest plugin served, as the state directory holds it, or "".
func readPluginMinimum(stateDir string) string {
	b, err := os.ReadFile(filepath.Join(stateDir, pluginMinimumFile))
	if v := strings.TrimSpace(string(b)); err == nil && versionNumbers(v) != nil {
		return v
	}
	return ""
}

// writePluginMinimum keeps v as the oldest plugin served, and removes the file when v is "", so that a
// hook on a machine where nothing is too old finds no file.
func writePluginMinimum(stateDir, v string) {
	path := filepath.Join(stateDir, pluginMinimumFile)
	if v == "" {
		_ = os.Remove(path)
		return
	}
	if readPluginMinimum(stateDir) == v {
		return
	}
	if _, err := os.Stat(stateDir); err != nil {
		return
	}
	_ = os.WriteFile(path, []byte(v+"\n"), 0o600)
}

// settlePluginMinimum keeps the newer of the program's oldest plugin and the domain's. read says
// whether the domain's document was read: when it was not, the file keeps what the domain last said,
// raised to the program's own when that is newer.
func (d *Daemon) settlePluginMinimum(read bool, fromDomain string) {
	home := d.homeDirectory()
	if !read {
		fromDomain = readPluginMinimum(home)
	}
	writePluginMinimum(home, newerVersion(oldestPluginServed, fromDomain))
}

// pluginTooOldText is the one line a session whose plugin is older than minimum shows its user, or ""
// when it is not. In a cloud session the way to update is the Claude account's, and on a computer it is
// the one that matches where the copy of the plugin updates from, written on one line.
func pluginTooOldText(plugin, minimum string, step *updateStep, cloud bool) string {
	if !pluginOlderThan(plugin, minimum) {
		return ""
	}
	lead := fmt.Sprintf("This session's cogmer is %s, which is too old to share anything: %s or newer is needed.", plugin, minimum)
	if cloud {
		return lead + " To update your Claude account's copy, on claude.ai open Settings, then Customize, then Plugins, " +
			"open Manage marketplaces, and choose Check for updates on cogmer's marketplace. Then start a new session."
	}
	if step == nil {
		return lead
	}
	line := lead + " " + step.Say
	var runs []string
	for _, r := range strings.Split(step.Run, "\n") {
		if r = strings.TrimSpace(r); r != "" {
			runs = append(runs, r)
		}
	}
	if len(runs) > 0 {
		line += " " + strings.Join(runs, ", then ") + "."
	}
	if step.Then != "" {
		line += " " + step.Then
	}
	return line
}

// pluginTooOldNotice is `cogmer notice --plugin`, which the session-start hook runs when the state
// directory's oldest plugin served is newer than the hook's own plugin: the line for the plugin that
// ran it, or "" when it is not too old.
func pluginTooOldNotice() string {
	minimum := readPluginMinimum(homeDir())
	plugin := pluginVersion()
	if minimum == "" || plugin == "" {
		return ""
	}
	host := ""
	if h, err := currentHost(); err == nil && h != nil {
		host = h.Name()
	}
	repo := os.Getenv(distributionVar)
	route := copyRoute(host, strings.TrimSpace(os.Getenv("CLAUDE_PLUGIN_ROOT")))
	step := updateStepFor(route, updatePrompt(repo), installLine(repo), addr(), false)
	return pluginTooOldText(plugin, minimum, step, inCloudContainer())
}
