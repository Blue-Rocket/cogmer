package main

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

// The manifest's version is what Claude Code pins an installed plugin to: a person
// receives a new plugin only when that string moves. Everything else the plugin
// carries rides on that delivery -- the commands, the hooks, and the programs with
// their hashes. So a manifest left at an older version does not look like a stale
// number; it looks like a release nobody receives, and the symptom is a person still
// on the old program with no error anywhere.
//
// scripts/release.sh writes both files from its one argument. This test is what
// catches the other path: a version bumped by hand, in one file, without it.
func TestTheManifestVersionIsTheReleasedVersion(t *testing.T) {
	released, err := os.ReadFile("../../plugin/VERSION")
	if err != nil {
		t.Skipf("plugin/VERSION not readable: %v", err)
	}
	want := strings.TrimSpace(string(released))
	if want == "" {
		t.Fatal("plugin/VERSION is empty; nothing then names the program the plugin carries")
	}

	for _, manifest := range []string{"../../plugin/.claude-plugin/plugin.json", "../../plugin/.codex-plugin/plugin.json"} {
		data, err := os.ReadFile(manifest)
		if err != nil {
			t.Skipf("plugin manifest not readable: %v", err)
		}
		var m struct {
			Version string `json:"version"`
		}
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatalf("parse plugin manifest: %v", err)
		}
		if m.Version != want {
			t.Errorf("plugin manifest says version %q, plugin/VERSION says %q; an installed "+
				"plugin is pinned to the manifest's string, so the release does not reach "+
				"anybody until they agree — rerun scripts/release.sh %s", m.Version, want, want)
		}
	}
}

// A user adds the repository the documents name, and receives releases only if it is the one
// scripts/publish.sh publishes to, which plugin/distribution.txt names (D-393, a release is
// published as the one commit of a distribution repository). Every line that adds cogmer's
// marketplace names that repository.
func TestTheInstallLinesNameTheDistributionRepository(t *testing.T) {
	raw, err := os.ReadFile("../../plugin/distribution.txt")
	if err != nil {
		t.Fatal(err)
	}
	var repo string
	for _, line := range strings.Split(string(raw), "\n") {
		if l := strings.TrimSpace(line); l != "" && !strings.HasPrefix(l, "#") {
			repo = l
			break
		}
	}
	add := regexp.MustCompile(`(?:marketplace add|--marketplace|add the marketplace\s+)\s*` + "`?" + `(Blue-Rocket/[A-Za-z0-9_.-]+)`)
	for _, doc := range []string{"../../README.md", "../../plugin/README.md", "../../Shared Claude Sessions.md", "../../web/sign/cloud.js"} {
		b, err := os.ReadFile(doc)
		if err != nil {
			t.Fatal(err)
		}
		found := add.FindAllStringSubmatch(string(b), -1)
		if len(found) == 0 {
			t.Errorf("%s names no marketplace to add", doc)
		}
		for _, m := range found {
			if m[1] != repo {
				t.Errorf("%s adds the marketplace %s, and releases are published to %s", doc, m[1], repo)
			}
		}
	}
}
