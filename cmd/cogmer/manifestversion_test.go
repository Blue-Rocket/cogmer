package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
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
	for _, doc := range []string{"../../README.md", "../../plugin/README.md", "../../Shared Claude Sessions.md"} {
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
	// The pages served at every domain name the marketplace their domain publishes, and write in
	// none (D-468, each domain publishes the distribution its users install from beside the newest release's version).
	for _, page := range []string{"../../web/sign/cloud.js", "../../web/sign/link.js", "../../web/hosted/hosted.js", "../../web/hosted/machines.js", "../../web/view/distribution.js"} {
		b, err := os.ReadFile(page)
		if err != nil {
			t.Fatal(err)
		}
		if m := regexp.MustCompile(`Blue-Rocket/[A-Za-z0-9_.-]+`).FindString(string(b)); m != "" {
			t.Errorf("%s writes in the repository %s", page, m)
		}
	}
}

// The test root's key is derived from the source, and a release built with the testroot tag would
// carry it as a root key, so scripts/release.sh refuses to build when GOFLAGS names the tag and
// checks each program it built for it.
func TestTheReleaseScriptRefusesTheTestRootTag(t *testing.T) {
	script, err := os.ReadFile("../../scripts/release.sh")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(script), `go version -m "dist/programs/$name" | grep -q testroot`) {
		t.Error("scripts/release.sh does not check each program it builds for the testroot tag")
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "scripts", "release.sh"), script, 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", filepath.Join(dir, "scripts", "release.sh"), "0.0.0")
	cmd.Env = append(os.Environ(), "GOFLAGS=-tags=testroot")
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "testroot") {
		t.Errorf("release.sh with GOFLAGS naming testroot exited %v:\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(dir, "dist")); err == nil {
		t.Error("release.sh began a build before refusing the testroot tag")
	}
}

// scripts/release.sh builds only with the toolchain go.mod pins, read from go.mod itself so the two
// cannot name different versions, and sets GOTOOLCHAIN to it so that the caller's environment
// cannot choose another. It refuses before building anything when go reports another version.
func TestTheReleaseScriptBuildsOnlyWithThePinnedToolchain(t *testing.T) {
	script, err := os.ReadFile("../../scripts/release.sh")
	if err != nil {
		t.Fatal(err)
	}
	pinned := pinnedToolchain(t)
	release := func(goVersion string) (string, bool) {
		t.Helper()
		dir := t.TempDir()
		writeFile(t, filepath.Join(dir, "go.mod"), mustRead(t, "../../go.mod"))
		if err := os.MkdirAll(filepath.Join(dir, "scripts"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := writeExecutable(filepath.Join(dir, "scripts", "release.sh"), script, 0o755); err != nil {
			t.Fatal(err)
		}
		// A stand-in go that reports goVersion, or the GOTOOLCHAIN the script set, and builds nothing.
		bin := t.TempDir()
		standInProgram(t, bin, "go", `case "$1" in
env) echo ;;
version) echo "go version ${GO_REPORTS:-$GOTOOLCHAIN} linux/amd64" ;;
*) echo "stand-in go: $*" >&2; exit 1 ;;
esac`, "")
		cmd := exec.Command("bash", filepath.Join(dir, "scripts", "release.sh"), "0.0.0")
		cmd.Env = append(os.Environ(), "PATH="+pathWith(bin), "GO_REPORTS="+goVersion, "GOTOOLCHAIN=local")
		out, _ := cmd.CombinedOutput()
		_, statErr := os.Stat(filepath.Join(dir, "dist"))
		return string(out), statErr == nil
	}
	out, built := release("go1.0.0")
	if !strings.Contains(out, "not the "+pinned+" that go.mod pins") || built {
		t.Errorf("release.sh with go reporting go1.0.0 began a build or did not say why it refused:\n%s", out)
	}
	out, built = release("")
	if strings.Contains(out, "go.mod pins") || !built {
		t.Errorf("release.sh did not set GOTOOLCHAIN to the pinned %s over the caller's GOTOOLCHAIN=local:\n%s", pinned, out)
	}
}

// A user or a reviewer checks a release by rebuilding it from its commit and comparing the hashes
// in plugin/checksums.txt, so scripts/build-program.sh, which release.sh builds each target with,
// has to make the same bytes wherever the source is. This builds linux/amd64 from the repository,
// whose version control a build would otherwise stamp into the program, and from a copy of the
// packages the program is built from in another directory with no version control, and compares
// the two programs.
func TestAReleaseProgramBuiltInTwoDirectoriesHasTheSameBytes(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the program twice, which takes about 40s with a cold build cache")
	}
	root, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	list := exec.Command("go", "list", "-deps", "-f", "{{if .Module}}{{if .Module.Main}}{{.Dir}}{{end}}{{end}}", "./cmd/cogmer")
	list.Dir = root
	dirs, err := list.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	elsewhere := t.TempDir()
	for _, f := range []string{"go.mod", "go.sum", "scripts/build-program.sh"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(elsewhere, f)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := writeExecutable(filepath.Join(elsewhere, f), mustRead(t, filepath.Join(root, f)), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range strings.Fields(string(dirs)) {
		rel, err := filepath.Rel(root, dir)
		if err != nil || strings.HasPrefix(rel, "..") {
			t.Fatalf("package directory %s is outside the repository", dir)
		}
		if err := os.CopyFS(filepath.Join(elsewhere, rel), os.DirFS(dir)); err != nil {
			t.Fatalf("copying %s: %v", rel, err)
		}
	}
	build := func(tree, out string) []byte {
		t.Helper()
		cmd := exec.Command("bash", filepath.Join(tree, "scripts", "build-program.sh"), "0.0.0", "linux", "amd64", out)
		cmd.Dir = tree
		cmd.Env = append(os.Environ(), "GOFLAGS=")
		if b, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("scripts/build-program.sh in %s: %v\n%s", tree, err, b)
		}
		return mustRead(t, out)
	}
	out := t.TempDir()
	a := build(root, filepath.Join(out, "a"))
	b := build(elsewhere, filepath.Join(out, "b"))
	if !bytes.Equal(a, b) {
		t.Errorf("scripts/build-program.sh made %d bytes in %s and %d different bytes in %s; something in the build depends on the directory or its version control, and no rebuild elsewhere can match plugin/checksums.txt",
			len(a), root, len(b), elsewhere)
	}
}
