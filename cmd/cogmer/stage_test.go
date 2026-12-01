package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// A release is installed and tested from the staging repository before it reaches
// anybody (D-292). The plugin a tester installs from there must download from the
// staging repository's releases, or the test downloads nothing and proves nothing, and
// make its users on cogmer's staging service, cogmer.dev, or the test makes users on
// cogmer.ai (D-368). Everything else in it must be the release commit's, or the test is of something
// other than what is released. scripts/publish.sh reads where to publish from the
// commit, so the same check says each commit publishes where its plugin downloads.
func TestTheStagingCommitChangesOnlyWhereThePluginDownloadsAndItsDomain(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	if err := exec.Command("git", "-C", "../..", "rev-parse", "--verify", "HEAD").Run(); err != nil {
		t.Skip("not a git checkout with a commit")
	}
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = "../.."
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.invalid",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.invalid")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}

	// The suite also runs on a staging commit, when the push hook checks it, and the
	// release commit is then its parent.
	release := run("git", "rev-parse", "HEAD")
	if strings.HasPrefix(run("scripts/publish.sh", "--where", release), "Blue-Rocket/cogmer-staging ") {
		release = run("git", "rev-parse", release+"^")
	}
	staged := run("scripts/stage.sh", "--commit-only", release)
	if got := run("git", "rev-parse", staged+"^"); got != release {
		t.Errorf("the staging commit's parent is %s, not the release commit", got)
	}
	if changed := run("git", "diff", "--name-only", release, staged); changed != "plugin/release-url.txt\nplugin/service-domain.txt" {
		t.Errorf("the staging commit changes %q; it must change plugin/release-url.txt and plugin/service-domain.txt alone", changed)
	}
	if got := run("git", "show", staged+":plugin/service-domain.txt"); got != "cogmer.dev" {
		t.Errorf("the staging commit names the domain %q, not cogmer.dev", got)
	}
	if raw, err := os.ReadFile("../../plugin/service-domain.txt"); err != nil || strings.TrimSpace(string(raw)) != defaultDomain {
		t.Errorf("the plugin names the domain %q, not %s: %v", raw, defaultDomain, err)
	}
	if got, want := run("scripts/publish.sh", "--where", staged), "Blue-Rocket/cogmer-staging "; !strings.HasPrefix(got, want) {
		t.Errorf("publish.sh would publish the staging commit to %q, not the staging repository", got)
	}
	if got, want := run("scripts/publish.sh", "--where", release), "Blue-Rocket/cogmer "; !strings.HasPrefix(got, want) {
		t.Errorf("publish.sh would publish the release commit to %q, not Blue-Rocket/cogmer", got)
	}
}
