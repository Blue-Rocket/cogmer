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
	"strings"
	"sync"
	"time"
)

// A cloud session runs the plugin its user's Claude account last synced, which can be older than
// the newest release, so its daemon reads the newest release's version from a small document its
// user's domain publishes, and /cogmer:self-status and the session's page say when the plugin is
// older, with where the user updates it (D-395, a cloud session says when its plugin is older than
// the newest release, read from a document its domain publishes).

// releaseDocPath is the document's path on the host id.<domain>, the host the cloud session also
// fetches its user's records from, so that one allowlist entry for the domain's names covers it.
const releaseDocPath = "/release.json"

// releaseCheckEvery is how often a cloud session's daemon reads the document.
const releaseCheckEvery = 6 * time.Hour

// maxReleaseDoc bounds the document, which is one short field.
const maxReleaseDoc = 4 << 10

// releaseDoc is the document: {"version": "0.11.2"}, the newest release's version as dotted
// numbers. Any other field is read past, so that a field added later breaks no daemon.
type releaseDoc struct {
	Version string `json:"version"`
}

// releaseDocURL is where this daemon reads the document: id.<domain>, another address named by
// COGMER_RELEASE_DOC_URL, or nowhere when COGMER_RELEASE_CHECK is off.
func releaseDocURL(domain string) string {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("COGMER_RELEASE_CHECK")), "off") {
		return ""
	}
	if v := strings.TrimSpace(os.Getenv("COGMER_RELEASE_DOC_URL")); v != "" {
		return v
	}
	return "https://id." + domain + releaseDocPath
}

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
	client := &http.Client{Timeout: 15 * time.Second}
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
// the newest release's, and whether the first is older.
type releaseState struct {
	Version  string `json:"version"`
	Newest   string `json:"newest,omitempty"`
	Outdated bool   `json:"outdated,omitempty"`
}

func (d *Daemon) releaseState() releaseState {
	st := releaseState{Version: version, Newest: d.newest.get()}
	st.Outdated = st.Newest != "" && pluginOlderThan(st.Version, st.Newest)
	return st
}

// pluginOlderThan says whether version have is older than newest, both dotted numbers.
func pluginOlderThan(have, newest string) bool {
	a, b := versionNumbers(have), versionNumbers(newest)
	return a != nil && b != nil && versionLess(a, b)
}

func (d *Daemon) handleRelease(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, d.releaseState())
}

// outdatedPluginText is what /cogmer:self-status says in a cloud session whose plugin is older than
// the newest release, or "" when it is not or nothing is known.
func outdatedPluginText(plugin, newest string) string {
	if !pluginOlderThan(plugin, newest) {
		return ""
	}
	return fmt.Sprintf("This cloud session's cogmer plugin is %s, and the newest release is %s. Your Claude account's copy\n"+
		"of the plugin has not updated. On claude.ai, under Settings, Customize, Plugins, open Manage marketplaces\n"+
		"and choose Check for updates on cogmer's marketplace; a task started after that runs %s.\n", plugin, newest, newest)
}

// writeOutdatedPlugin asks a cloud session's daemon for the newest release's version and says when
// the plugin that ran this command is older.
func writeOutdatedPlugin(w io.Writer) {
	if !inCloudContainer() {
		return
	}
	var st releaseState
	if err := postLocalWithin("/release", struct{}{}, &st, 2*time.Second); err != nil || st.Newest == "" {
		return
	}
	if text := outdatedPluginText(firstNonEmpty(pluginVersion(), version), st.Newest); text != "" {
		fmt.Fprintf(w, "\n%s", text)
	}
}
