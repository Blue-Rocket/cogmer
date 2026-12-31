package main

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
)

// An update notice gives the one way to update the copy of the plugin it speaks of, the way that
// matches where that copy updates from (D-455, every daemon reads the newest release's version from its domain, and a cloud session or a user's own computer says when its plugin is older). The scripts cogmer writes to install from a downloaded
// folder, the desktop app's install command, its Update command and the install script for the Codex
// an app carries, leave a file naming the route in the plugin folder before they hand it to the host,
// which copies it into its install. A copy with no such file came through its host's own marketplace
// from GitHub.

// Routes a copy of the plugin updates by.
const (
	routeDesktop  = "desktop"   // the folder Claude's desktop app's install button downloaded
	routeClaude   = "claude"    // Claude Code's marketplace from GitHub
	routeCodex    = "codex"     // Codex's marketplace from GitHub, with a codex command
	routeCodexApp = "codex-app" // the folder the install script downloaded for the Codex an app carries
)

// routeFile is the file in the plugin folder that names its route, written at install by the scripts
// that install from a folder and published in no release.
const routeFile = "install-route"

// copyRoute is the route of the copy of the plugin at pluginRoot that host runs: the one its route
// file names, or else its host's own marketplace, or "" for no host.
func copyRoute(host, pluginRoot string) string {
	if b, err := os.ReadFile(filepath.Join(pluginRoot, routeFile)); err == nil {
		switch r := strings.TrimSpace(string(b)); r {
		case routeDesktop, routeCodexApp:
			return r
		}
	}
	switch host {
	case "codex":
		return routeCodex
	case "claude":
		return routeClaude
	}
	return ""
}

// copyRecord is the file in the state directory where a command records the copy of the plugin it
// ran from, for the daemon's page, which belongs to no host: its version, then its route.
func copyRecord(host string) string { return host + "-copy" }

// recordCopy records the version and route of the copy of the plugin a command of host ran from,
// when the state directory exists. A failure records nothing and changes nothing else.
func recordCopy(stateDir, host, pluginRoot string) {
	if host == "" || pluginRoot == "" {
		return
	}
	if _, err := os.Stat(stateDir); err != nil {
		return
	}
	b, err := os.ReadFile(filepath.Join(pluginRoot, "VERSION"))
	v := strings.TrimSpace(string(b))
	if err != nil || versionNumbers(v) == nil {
		return
	}
	body := v + "\n" + copyRoute(host, pluginRoot) + "\n"
	path := filepath.Join(stateDir, copyRecord(host))
	if old, err := os.ReadFile(path); err == nil && string(old) == body {
		return
	}
	_ = os.WriteFile(path, []byte(body), 0o600)
}

// readCopy is the version and route a command of host last recorded, each "" when none is.
func readCopy(stateDir, host string) (version, route string) {
	f, err := os.Open(filepath.Join(stateDir, copyRecord(host)))
	if err != nil {
		return "", ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	if sc.Scan() {
		version = strings.TrimSpace(sc.Text())
	}
	if sc.Scan() {
		route = strings.TrimSpace(sc.Text())
	}
	if versionNumbers(version) == nil {
		return "", ""
	}
	return version, route
}

// updateStep is one way to update, as the page shows it: what to do, a command to run when there is
// one, and what the user is asked afterwards.
type updateStep struct {
	Route string `json:"route"`
	Say   string `json:"say"`
	Run   string `json:"run,omitempty"`
	Then  string `json:"then,omitempty"`
}

// retrustCodexCLI and retrustCodexApp are what Codex asks after any update of cogmer in it: Codex
// trusts a plugin's hooks for its installed folder as a whole, so every update drops the trust.
const (
	retrustCodexCLI = "Codex then asks you to trust cogmer's hooks again, with /hooks or under Settings, then Hooks, in the app. Then start a new session."
	retrustCodexApp = "Codex then asks you to trust cogmer's hooks again, under Settings, then Hooks. Then start a new session."
)

// updateStep is the way to update a copy whose route is route, or nil when it has none: update is the
// page's prompt for Claude's desktop app and reinstall the install script's line, and a route that
// needs one of them and has none gives nothing. page says whether the step is for the daemon's page,
// where the desktop app's step is the button beside it, or for the status, which names the page's
// address.
func updateStepFor(route, update, reinstall, address string, page bool) *updateStep {
	switch route {
	case routeDesktop:
		if update == "" {
			return nil
		}
		say := "Press Update cogmer on this computer's cogmer page, http://" + address + "/, and send the session it opens."
		if page {
			say = "Press Update cogmer, and send the session it opens."
		}
		return &updateStep{Route: route, Say: say}
	case routeClaude:
		return &updateStep{Route: route, Say: "Run these in a terminal:",
			Run:  "claude plugin marketplace update " + folderMarketplace + "\nclaude plugin update " + folderPlugin,
			Then: "Then start a new session."}
	case routeCodex:
		return &updateStep{Route: route, Say: "Run this in a terminal:",
			Run: "codex plugin marketplace upgrade " + folderMarketplace, Then: retrustCodexCLI}
	case routeCodexApp:
		if reinstall == "" {
			return nil
		}
		return &updateStep{Route: route, Say: "Run this in Terminal:", Run: reinstall, Then: retrustCodexApp}
	}
	return nil
}

// pluginCopy is one host's copy of the plugin on this computer that is older than the newest
// release, as the daemon's page lists it: the host, the copy's version, and the way to update it.
type pluginCopy struct {
	Host    string      `json:"host"`
	Version string      `json:"version"`
	Step    *updateStep `json:"step,omitempty"`
	// TooOld says that the copy is older than the oldest plugin the program or the domain serves, so
	// that it shares nothing until it updates (D-504).
	TooOld bool `json:"tooOld,omitempty"`
}

// outdatedCopies is each host's copy of the plugin that a command last recorded and that is older
// than newest, with the way to update it, as the daemon's page shows it.
func outdatedCopies(stateDir, newest, update, reinstall string) []pluginCopy {
	var copies []pluginCopy
	for _, h := range []struct{ host, name string }{{"claude", "Claude"}, {"codex", "Codex"}} {
		v, route := readCopy(stateDir, h.host)
		if v == "" || !pluginOlderThan(v, newest) {
			continue
		}
		copies = append(copies, pluginCopy{Host: h.name, Version: v, Step: updateStepFor(route, update, reinstall, addr(), true)})
	}
	return copies
}
