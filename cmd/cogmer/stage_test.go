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
// (D-392) and the install script at its root (D-427), and tested first from the staging repository
// (D-292). What is staged must differ from what is released only in the repository it names, the
// domain its users belong to and that domain's start page, or the test is of something other than
// what is released, and each must carry the builds its checksums.txt names. These run the two
// scripts on a commit made for the test, whose checksums.txt names builds made for the test, and
// push nothing.
func TestThePublishedPluginIsTheCommitsPluginWithItsBuildsAndStagingChangesOnlyWhatNamesItsRepositoryAndDomain(t *testing.T) {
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
	// them, in a commit on top of HEAD that nothing points at. Each build is a small Go program made
	// by the toolchain go.mod pins, since publish.sh refuses a build any other compiler made.
	names := []string{"cogmer_darwin_amd64", "cogmer_darwin_arm64", "cogmer_linux_amd64", "cogmer_linux_arm64", "cogmer_windows_amd64.exe"}
	program := pinnedProgram(t)
	release := func(program []byte) (builds, commit string) {
		t.Helper()
		builds = t.TempDir()
		var sums strings.Builder
		for _, name := range names {
			gz := gzipped(t, program)
			writeFile(t, filepath.Join(builds, name+".gz"), gz)
			a, b := sha256.Sum256(gz), sha256.Sum256(program)
			sums.WriteString(hex.EncodeToString(a[:]) + "  " + name + ".gz\n" + hex.EncodeToString(b[:]) + "  " + name + "\n")
		}
		blob := run(sums.String(), "git", "hash-object", "-w", "--stdin")
		index := filepath.Join(t.TempDir(), "index")
		env = append(env, "GIT_INDEX_FILE="+index)
		run("", "git", "read-tree", "HEAD")
		run("", "git", "add", "-A", "--", "plugin", ".claude-plugin", ".agents", "packaging")
		run("", "git", "update-index", "--cacheinfo", "100644,"+blob+",plugin/checksums.txt")
		tree := run("", "git", "write-tree")
		env = env[:len(env)-1]
		return builds, run("", "git", "commit-tree", tree, "-p", "HEAD", "-m", "a release for the test")
	}
	builds, commit := release(program)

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
		want, _ := os.ReadFile(filepath.Join(builds, name))
		if rel["plugin/builds/"+name] != string(want) {
			t.Errorf("the published plugin lacks the build %s", name)
		}
	}
	// The released install script is the commit's, which names the distribution repository and the
	// start page of the domain the plugin names, so publishing changes nothing in it.
	if want := run("", "git", "show", commit+":packaging/install.sh"); strings.TrimSpace(rel["install.sh"]) != want {
		t.Error("the published install.sh is not the commit's packaging/install.sh")
	}
	if info, err := os.Stat(filepath.Join(released, "install.sh")); err != nil || info.Mode().Perm()&0o111 == 0 {
		t.Errorf("the published install.sh is not executable: %v", err)
	}
	if !strings.Contains(rel["README.md"], "https://raw.githubusercontent.com/Blue-Rocket/cogmer-plugin/main/install.sh | sh") {
		t.Errorf("the published README does not give the install line for its own install.sh:\n%s", rel["README.md"])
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
	if got := strings.Join(changed, " "); got != "README.md install.sh plugin/distribution.txt plugin/service-domain.txt" {
		t.Errorf("staging changes %q; it must change README.md, install.sh, plugin/distribution.txt and plugin/service-domain.txt alone", got)
	}
	// The staged install script differs from the released one in the two lines that name the
	// repository and the start page, so that its install line installs the staged plugin.
	relLines, stgLines := strings.Split(rel["install.sh"], "\n"), strings.Split(stg["install.sh"], "\n")
	var differ []string
	for i := range relLines {
		if i < len(stgLines) && relLines[i] != stgLines[i] {
			differ = append(differ, stgLines[i])
		}
	}
	if len(relLines) != len(stgLines) || strings.Join(differ, " ") != "marketplace=Blue-Rocket/cogmer-staging start_page=https://cogmer.dev/start" {
		t.Errorf("the staged install.sh differs from the released one in %q; it must name Blue-Rocket/cogmer-staging and https://cogmer.dev/start and change nothing else", differ)
	}
	if !strings.Contains(stg["README.md"], "https://raw.githubusercontent.com/Blue-Rocket/cogmer-staging/main/install.sh | sh") {
		t.Errorf("the staged README does not give the install line for the staged install.sh:\n%s", stg["README.md"])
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

	// A build that matches its hash and that the pinned toolchain did not make publishes nothing.
	other, otherCommit := release([]byte("not a program a Go toolchain made"))
	cmd = exec.Command("scripts/publish.sh", "--builds", other, "--tree", filepath.Join(t.TempDir(), "other"), otherCommit)
	cmd.Dir, cmd.Env = "../..", env
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "not the "+pinnedToolchain(t)+" go.mod pins") {
		t.Errorf("a build the pinned toolchain did not make was published: %v\n%s", err, out)
	}
}

// pinnedToolchain is the Go toolchain go.mod pins, such as go1.27.4.
func pinnedToolchain(t *testing.T) string {
	t.Helper()
	for _, line := range strings.Split(string(mustRead(t, "../../go.mod")), "\n") {
		if f := strings.Fields(line); len(f) == 2 && f[0] == "toolchain" {
			return f[1]
		}
	}
	t.Fatal("go.mod pins no toolchain")
	return ""
}

// pinnedProgram builds a small Go program with the toolchain go.mod pins, which go fetches once
// when the machine lacks it, and returns the program's bytes.
func pinnedProgram(t *testing.T) []byte {
	t.Helper()
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "go.mod"), []byte("module example.invalid/pinned\n\ngo 1.21\n"))
	writeFile(t, filepath.Join(dir, "main.go"), []byte("package main\n\nfunc main() {}\n"))
	out := filepath.Join(dir, "program")
	// The program's directory is in no repository of ours, so -buildvcs=false keeps go from
	// stamping it from whatever repository a directory above the temporary one may hold.
	cmd := exec.Command("go", "build", "-buildvcs=false", "-o", out, ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOTOOLCHAIN="+pinnedToolchain(t), "CGO_ENABLED=0", "GOFLAGS=")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("building with %s: %v\n%s", pinnedToolchain(t), err, b)
	}
	return mustRead(t, out)
}

// stage.sh pushes only the head of origin's staging branch and publish.sh only the head of
// origin's main, read from origin, so that staging never tests, and production never receives, a
// commit that is not what its servers build. These run copies of the two scripts in a clone of a
// bare repository made for the test, whose origin is that repository, with no builds, so that a
// commit the check accepts stops at the missing builds and nothing is pushed.
func TestAReleaseIsPublishedOnlyFromTheHeadOfOriginsBranch(t *testing.T) {
	for _, tool := range []string{"bash", "git"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("no %s", tool)
		}
	}
	dir := t.TempDir()
	origin, work := filepath.Join(dir, "origin.git"), filepath.Join(dir, "work")
	env := append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.invalid",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.invalid")
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env = work, env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if out, err := exec.Command("git", "init", "-q", "--bare", "-b", "main", origin).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	if out, err := exec.Command("git", "init", "-q", "-b", "main", work).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	git("remote", "add", "origin", origin)
	for _, path := range []string{"scripts/publish.sh", "scripts/stage.sh", "plugin/VERSION", "plugin/distribution.txt", "plugin/service-domain.txt", "go.mod"} {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(work, path)), 0o755); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(work, path), mustRead(t, filepath.Join("../..", path)))
	}
	for _, script := range []string{"scripts/publish.sh", "scripts/stage.sh"} {
		if err := os.Chmod(filepath.Join(work, script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	git("add", "-A")
	git("commit", "-q", "-m", "a release for the test")
	released := git("rev-parse", "HEAD")
	git("push", "-q", "origin", "main", "main:staging")
	git("commit", "-q", "--allow-empty", "-m", "a commit pushed to neither branch")
	unpushed := git("rev-parse", "HEAD")

	refused := func(script, commit, branch string) {
		t.Helper()
		cmd := exec.Command(filepath.Join(work, script), commit)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "is not the head of origin's "+branch) {
			t.Errorf("%s took %s, which is not the head of origin's %s: %v\n%s", script, commit[:12], branch, err, out)
		}
	}
	accepted := func(script, commit string) {
		t.Helper()
		cmd := exec.Command(filepath.Join(work, script), commit)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), "no dist/builds") {
			t.Errorf("%s did not take %s to its builds: %v\n%s", script, commit[:12], err, out)
		}
	}

	// The local main is at the unpushed commit, which neither script takes.
	refused("scripts/publish.sh", unpushed, "main")
	refused("scripts/stage.sh", unpushed, "staging")
	accepted("scripts/publish.sh", released)
	accepted("scripts/stage.sh", released)

	// Once main moves on, publish.sh takes its new head and refuses the old one, and stage.sh
	// still takes only staging's.
	git("push", "-q", "origin", "main")
	accepted("scripts/publish.sh", unpushed)
	refused("scripts/publish.sh", released, "main")
	refused("scripts/stage.sh", unpushed, "staging")
	accepted("scripts/stage.sh", released)
}
