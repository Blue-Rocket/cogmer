package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// A release is published as one commit of a distribution repository, the plugin with its builds
// (D-392), and tested first from the staging repository (D-292). The staging plugin must differ from
// the released one only in the repository it names and the domain its users belong to, or the test
// is of something other than what is released, and each must carry the builds its checksums.txt
// names. These run the two scripts on a commit made for the test, whose checksums.txt names builds
// made for the test, and push nothing.
func TestThePublishedPluginIsTheCommitsPluginWithItsBuildsAndStagingChangesTwoFiles(t *testing.T) {
	for _, tool := range []string{"bash", "git", "tar", "gzip"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s", tool)
		}
	}
	if err := exec.Command("git", "-C", "../..", "rev-parse", "--verify", "HEAD").Run(); err != nil {
		t.Skip("not a git checkout with a commit")
	}
	env := append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.invalid",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.invalid")
	run := func(stdin string, args ...string) string {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = "../.."
		cmd.Env = env
		cmd.Stdin = strings.NewReader(stdin)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}

	// The working tree's plugin and manifests, with five builds and the checksums.txt that names
	// them, in a commit on top of HEAD that nothing points at.
	builds := t.TempDir()
	var sums strings.Builder
	for _, name := range []string{"cogmer_darwin_amd64", "cogmer_darwin_arm64", "cogmer_linux_amd64", "cogmer_linux_arm64", "cogmer_windows_amd64.exe"} {
		gz := []byte("compressed " + name)
		writeFile(t, filepath.Join(builds, name+".gz"), gz)
		a, b := sha256.Sum256(gz), sha256.Sum256([]byte("program "+name))
		sums.WriteString(hex.EncodeToString(a[:]) + "  " + name + ".gz\n" + hex.EncodeToString(b[:]) + "  " + name + "\n")
	}
	blob := run(sums.String(), "git", "hash-object", "-w", "--stdin")
	index := filepath.Join(t.TempDir(), "index")
	env = append(env, "GIT_INDEX_FILE="+index)
	run("", "git", "read-tree", "HEAD")
	run("", "git", "add", "-A", "--", "plugin", ".claude-plugin", ".agents")
	run("", "git", "update-index", "--cacheinfo", "100644,"+blob+",plugin/checksums.txt")
	tree := run("", "git", "write-tree")
	env = env[:len(env)-1]
	commit := run("", "git", "commit-tree", tree, "-p", "HEAD", "-m", "a release for the test")

	released, staged := filepath.Join(t.TempDir(), "released"), filepath.Join(t.TempDir(), "staged")
	run("", "scripts/publish.sh", "--builds", builds, "--tree", released, commit)
	run("", "scripts/stage.sh", "--builds", builds, "--tree", staged, commit)

	// The released plugin is the commit's plugin, file for file, with the builds beside it.
	files := func(root string) map[string]string {
		out := map[string]string{}
		_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
			if err == nil && !info.IsDir() && !strings.Contains(p, string(filepath.Separator)+".git"+string(filepath.Separator)) {
				rel, _ := filepath.Rel(root, p)
				b, _ := os.ReadFile(p)
				out[filepath.ToSlash(rel)] = string(b)
			}
			return nil
		})
		return out
	}
	rel, stg := files(released), files(staged)
	for _, path := range strings.Split(run("", "git", "ls-tree", "-r", "--name-only", commit, "plugin", ".claude-plugin", ".agents"), "\n") {
		if want := run("", "git", "show", commit+":"+path); strings.TrimSpace(rel[path]) != want {
			t.Errorf("the published %s is not the commit's", path)
		}
	}
	for _, name := range []string{"cogmer_linux_amd64.gz", "cogmer_windows_amd64.exe.gz"} {
		if rel["plugin/builds/"+name] != "compressed "+strings.TrimSuffix(name, ".gz") {
			t.Errorf("the published plugin lacks the build %s", name)
		}
	}
	if !strings.Contains(rel["README.md"], commit) {
		t.Error("the published README does not name the commit it was built from")
	}
	// The repository is a marketplace that users add directly, so its manifest lists the plugin at
	// the tree's own plugin directory (D-393, a release is published as the one commit of a
	// distribution repository).
	var market struct {
		Name    string `json:"name"`
		Plugins []struct {
			Name   string `json:"name"`
			Source string `json:"source"`
		} `json:"plugins"`
	}
	if err := json.Unmarshal([]byte(rel[".claude-plugin/marketplace.json"]), &market); err != nil {
		t.Fatalf("the published marketplace manifest: %v", err)
	}
	if market.Name != "blue-rocket" || len(market.Plugins) != 1 || market.Plugins[0].Name != "cogmer" || market.Plugins[0].Source != "./plugin" {
		t.Errorf("the published marketplace manifest lists %+v", market)
	}

	// Staging changes two files and nothing else.
	var changed []string
	for path, body := range rel {
		if stg[path] != body {
			changed = append(changed, path)
		}
	}
	for path := range stg {
		if _, ok := rel[path]; !ok {
			changed = append(changed, path)
		}
	}
	sort.Strings(changed)
	if got := strings.Join(changed, " "); got != "plugin/distribution.txt plugin/service-domain.txt" {
		t.Errorf("staging changes %q; it must change plugin/distribution.txt and plugin/service-domain.txt alone", got)
	}
	if got := strings.TrimSpace(stg["plugin/service-domain.txt"]); got != "cogmer.dev" {
		t.Errorf("the staged plugin names the domain %q, not cogmer.dev", got)
	}
	if !strings.HasSuffix(strings.TrimSpace(stg["plugin/distribution.txt"]), "\nBlue-Rocket/cogmer-staging") {
		t.Errorf("the staged plugin names the repository %q", stg["plugin/distribution.txt"])
	}
	if raw, err := os.ReadFile("../../plugin/service-domain.txt"); err != nil || strings.TrimSpace(string(raw)) != defaultDomain {
		t.Errorf("the plugin names the domain %q, not %s: %v", raw, defaultDomain, err)
	}
	if got := run("", "scripts/publish.sh", "--where", commit); !strings.HasPrefix(got, "Blue-Rocket/cogmer-plugin ") {
		t.Errorf("publish.sh would publish the release to %q, not the repository plugin/distribution.txt names", got)
	}

	// A build that does not match its hash publishes nothing.
	writeFile(t, filepath.Join(builds, "cogmer_linux_amd64.gz"), []byte("something else"))
	cmd := exec.Command("scripts/publish.sh", "--builds", builds, "--tree", filepath.Join(t.TempDir(), "bad"), commit)
	cmd.Dir, cmd.Env = "../..", env
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "does not match its hash") {
		t.Errorf("a build that does not match its hash was published: %v\n%s", err, out)
	}
}
