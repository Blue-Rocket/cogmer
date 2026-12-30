package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// These tests run .claude/hooks/decisions-before-push.sh, the hook that holds back a push
// to staging or main sending decisions the decision-consistency skill has not checked,
// against a repository made for the test, as Claude Code would run it before a Bash
// command. The tests of .githooks/pre-push, which holds back a push to staging or main
// whose tree the whole suite has not passed, are at the end.

// pushHookRepo is a clone whose remote-tracking refs for main and staging hold one
// decision, with a worktree on a branch that changes it. It returns the clone and the
// worktree.
func pushHookRepo(t *testing.T) (clone, wt string) {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3 on this machine, so the hook lets every push through")
	}
	dir := t.TempDir()
	clone, wt = filepath.Join(dir, "clone"), filepath.Join(dir, "wt")
	pushHookGit(t, "", "init", "-q", "-b", "main", clone)
	pushHookWrite(t, clone, "docs/decisions/D-001-one.md", "one\n")
	pushHookWrite(t, clone, "docs/decisions/areas.md", "areas\n")
	pushHookCommit(t, clone, "first")
	pushHookGit(t, clone, "remote", "add", "origin", filepath.Join(dir, "nowhere"))
	pushHookGit(t, clone, "update-ref", "refs/remotes/origin/main", "HEAD")
	pushHookGit(t, clone, "update-ref", "refs/remotes/origin/staging", "HEAD")
	pushHookGit(t, clone, "worktree", "add", "-q", "-b", "topic", wt)
	pushHookWrite(t, wt, "docs/decisions/D-001-one.md", "one, changed\n")
	pushHookCommit(t, wt, "change a decision")
	return clone, wt
}

// pushHookGit runs git with none of the GIT_ variables a git hook that runs the suite
// would hand it, so that it acts on the repository it is pointed at.
func pushHookGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(pushHookEnv(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.com",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.com")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func pushHookEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") && !strings.HasPrefix(kv, "CLAUDE_PROJECT_DIR=") {
			env = append(env, kv)
		}
	}
	return env
}

func pushHookWrite(t *testing.T, dir, name, body string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func pushHookCommit(t *testing.T, dir, msg string) {
	t.Helper()
	pushHookGit(t, dir, "add", "-A")
	pushHookGit(t, dir, "commit", "-q", "-m", msg)
}

// runPushHook gives the hook a Bash command run from cwd, and returns the reason it
// refused the command, or "" when it let the command through.
func runPushHook(t *testing.T, cwd, command string) string {
	t.Helper()
	input, _ := json.Marshal(map[string]any{
		"cwd": cwd, "hook_event_name": "PreToolUse", "tool_name": "Bash",
		"tool_input": map[string]string{"command": command},
	})
	hook, err := filepath.Abs("../../.claude/hooks/decisions-before-push.sh")
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", hook)
	cmd.Dir = t.TempDir()
	cmd.Env = pushHookEnv()
	cmd.Stdin = strings.NewReader(string(input))
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("the hook failed on %q, where it must let the command through: %v", command, err)
	}
	if len(out) == 0 {
		return ""
	}
	var got struct {
		HookSpecificOutput struct {
			PermissionDecision       string `json:"permissionDecision"`
			PermissionDecisionReason string `json:"permissionDecisionReason"`
		} `json:"hookSpecificOutput"`
	}
	if err := json.Unmarshal(out, &got); err != nil || got.HookSpecificOutput.PermissionDecision != "deny" {
		t.Fatalf("the hook wrote %q, which is neither nothing nor a refusal", out)
	}
	return got.HookSpecificOutput.PermissionDecisionReason
}

func TestThePushHookChecksTheRepositoryThePushRunsIn(t *testing.T) {
	clone, wt := pushHookRepo(t)
	elsewhere := t.TempDir()

	for _, c := range []struct{ cwd, command string }{
		{wt, "git push origin topic:staging"},
		{clone, "cd " + wt + " && git push origin HEAD:staging"},
		{elsewhere, "cd '" + wt + "'; git push origin HEAD:refs/heads/staging 2>&1 | tail"},
		{elsewhere, "git -C " + wt + " push origin +topic:main"},
	} {
		reason := runPushHook(t, c.cwd, c.command)
		if !strings.Contains(reason, "docs/decisions/D-001-one.md") || !strings.Contains(reason, wt) {
			t.Errorf("from %s, %q was not held back for the worktree's changed decision: %q", c.cwd, c.command, reason)
		}
	}
	if reason := runPushHook(t, clone, "git push origin main"); reason != "" {
		t.Errorf("a push from the clone, whose decisions the remote's main holds, was held back: %q", reason)
	}
	if reason := runPushHook(t, wt, "git status"); reason != "" {
		t.Errorf("a command that is not a push was held back: %q", reason)
	}
}

func TestThePushHookLetsAPushToAnyOtherBranchThrough(t *testing.T) {
	_, wt := pushHookRepo(t)
	for _, command := range []string{
		"git push",
		"git push origin topic",
		"git push -u origin HEAD",
		"git push origin HEAD:refs/heads/topic",
		"git push origin :staging",
		"git commit -q -m x && git push --force-with-lease origin topic",
	} {
		if reason := runPushHook(t, wt, command); reason != "" {
			t.Errorf("%q, which updates no staging or main, was held back for an unchecked decision: %q", command, reason)
		}
	}
}

func TestThePushHookChecksAPushWhoseBranchItTakesFromTheConfiguration(t *testing.T) {
	_, wt := pushHookRepo(t)
	pushHookGit(t, wt, "config", "push.default", "upstream")
	pushHookGit(t, wt, "config", "branch.topic.remote", "origin")
	pushHookGit(t, wt, "config", "branch.topic.merge", "refs/heads/topic")
	if reason := runPushHook(t, wt, "git push"); reason != "" {
		t.Errorf("a bare push to the branch's own upstream was held back: %q", reason)
	}
	pushHookGit(t, wt, "config", "branch.topic.merge", "refs/heads/staging")
	for _, command := range []string{"git push", "git push origin"} {
		if !strings.Contains(runPushHook(t, wt, command), "D-001-one.md") {
			t.Errorf("%q, whose upstream is staging, was not held back", command)
		}
	}
	// A push whose destination cannot be worked out is checked as a push to staging.
	pushHookGit(t, wt, "config", "--unset", "branch.topic.merge")
	for _, command := range []string{"git push", "git push --all origin", "git push origin 'refs/heads/*:refs/heads/*'"} {
		if !strings.Contains(runPushHook(t, wt, command), "D-001-one.md") {
			t.Errorf("%q, whose destination the hook cannot tell, was not held back", command)
		}
	}
}

// recordDecisionCheck records a check of the decision file f at its text in wt, as the
// decision-consistency skill does: under the hash of the text, in the directory every
// worktree of the clone shares.
func recordDecisionCheck(t *testing.T, clone, wt, f string) {
	t.Helper()
	common := filepath.Join(clone, ".git", "decision-consistency")
	if err := os.MkdirAll(common, 0o755); err != nil {
		t.Fatal(err)
	}
	blob := pushHookGit(t, wt, "hash-object", f)
	if err := os.WriteFile(filepath.Join(common, blob), []byte(f+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestThePushHookKeepsACheckWhileTheDecisionsAreUnchanged(t *testing.T) {
	clone, wt := pushHookRepo(t)
	if strings.Contains(runPushHook(t, wt, "git push origin HEAD:staging"), "areas.md") {
		t.Error("the hook asked for a check of areas.md, which holds no decision")
	}
	pushHookWrite(t, wt, "docs/decisions/index.md", "an index\n")
	pushHookCommit(t, wt, "change the index")
	if strings.Contains(runPushHook(t, wt, "git push origin HEAD:staging"), "index.md") {
		t.Error("the hook asked for a check of index.md, which holds no decision")
	}

	recordDecisionCheck(t, clone, wt, "docs/decisions/D-001-one.md")
	if reason := runPushHook(t, wt, "git push origin HEAD:staging"); reason != "" {
		t.Errorf("a push of a decision the check has read was held back: %q", reason)
	}

	pushHookWrite(t, wt, "README.md", "not a decision\n")
	pushHookCommit(t, wt, "change something else")
	if reason := runPushHook(t, wt, "git push origin HEAD:staging"); reason != "" {
		t.Errorf("a commit that leaves the decision's text unchanged lost its check: %q", reason)
	}

	pushHookWrite(t, wt, "docs/decisions/D-002-two.md", "two\n")
	pushHookCommit(t, wt, "add a decision")
	reason := runPushHook(t, wt, "git push origin HEAD:staging")
	if !strings.Contains(reason, "D-002-two.md") {
		t.Errorf("a decision added after the check was not held back: %q", reason)
	}
	if strings.Contains(reason, "D-001-one.md") {
		t.Errorf("a decision whose text the check has read was asked for again: %q", reason)
	}
	recordDecisionCheck(t, clone, wt, "docs/decisions/D-002-two.md")
	if reason := runPushHook(t, wt, "git push origin HEAD:staging"); reason != "" {
		t.Errorf("a push of decisions the check has read was held back: %q", reason)
	}

	pushHookWrite(t, wt, "docs/decisions/D-001-one.md", "one, changed again\n")
	pushHookCommit(t, wt, "edit a decision after its check")
	reason = runPushHook(t, wt, "git push origin HEAD:staging")
	if !strings.Contains(reason, "D-001-one.md") {
		t.Errorf("a decision edited after its check was not held back: %q", reason)
	}
	if strings.Contains(reason, "D-002-two.md") {
		t.Errorf("a decision whose text the check has read was asked for again: %q", reason)
	}
}

func TestThePushHookLooksAtWhatDiffersFromTheRemotesBranch(t *testing.T) {
	_, wt := pushHookRepo(t)
	// The branch is on the remote already, which leaves its decisions unchecked.
	pushHookGit(t, wt, "update-ref", "refs/remotes/origin/topic", "HEAD")
	if !strings.Contains(runPushHook(t, wt, "git push origin HEAD:staging"), "D-001-one.md") {
		t.Error("a decision a feature branch on the remote holds was let into staging unchecked")
	}
	// Once the remote's staging holds the change, a push to staging sends no decision.
	pushHookGit(t, wt, "update-ref", "refs/remotes/origin/staging", "HEAD")
	pushHookWrite(t, wt, "notes.txt", "x\n")
	pushHookCommit(t, wt, "a commit that changes no decision")
	if reason := runPushHook(t, wt, "git push origin HEAD:staging"); reason != "" {
		t.Errorf("a push whose decisions the remote's staging already holds was held back: %q", reason)
	}
	// The remote's main still lacks the change, so a push to main sends it.
	if !strings.Contains(runPushHook(t, wt, "git push origin HEAD:main"), "D-001-one.md") {
		t.Error("a push to main was not held back for a decision main does not hold")
	}
}

func TestThePushHookFetchesAMissingRemoteBranchAndRefusesWithoutIt(t *testing.T) {
	clone, wt := pushHookRepo(t)
	pushHookGit(t, clone, "update-ref", "-d", "refs/remotes/origin/main")
	// The remote cannot be reached, so the fetch leaves the ref missing.
	if reason := runPushHook(t, wt, "git push origin HEAD:main"); !strings.Contains(reason, "origin/main") || !strings.Contains(reason, "fetching") {
		t.Errorf("a push to main with no remote-tracking ref for it, which a fetch could not supply, was not refused for that: %q", reason)
	}
	// A remote that holds main supplies the ref, and the push is checked against it.
	remote := filepath.Join(t.TempDir(), "remote.git")
	pushHookGit(t, "", "init", "-q", "--bare", remote)
	pushHookGit(t, clone, "push", "-q", remote, "main:main")
	pushHookGit(t, clone, "remote", "set-url", "origin", remote)
	reason := runPushHook(t, wt, "git push origin HEAD:main")
	if pushHookGit(t, clone, "rev-parse", "--verify", "--quiet", "refs/remotes/origin/main") == "" {
		t.Error("the hook did not fetch the remote's main")
	}
	if !strings.Contains(reason, "D-001-one.md") {
		t.Errorf("a push to main, once the fetch supplied its ref, was not held back for the unchecked decision: %q", reason)
	}
}

// prePushRepo is a repository with a commit, and a directory holding a stand-in for go
// that records each run in a file and exits with the status in PUSH_TEST_GO_STATUS, so that
// a test can see whether .githooks/pre-push ran the suite and decide whether it passed.
func prePushRepo(t *testing.T) (repo, bin, ran string) {
	t.Helper()
	dir := t.TempDir()
	repo, bin, ran = filepath.Join(dir, "repo"), filepath.Join(dir, "bin"), filepath.Join(dir, "ran")
	pushHookGit(t, "", "init", "-q", "-b", "main", repo)
	pushHookWrite(t, repo, "README.md", "readme\n")
	pushHookCommit(t, repo, "first")
	pushHookWrite(t, bin, "go", "#!/bin/sh\necho \"$*\" >> \"$PUSH_TEST_GO_RAN\"\nexit \"${PUSH_TEST_GO_STATUS:-0}\"\n")
	if err := os.Chmod(filepath.Join(bin, "go"), 0o755); err != nil {
		t.Fatal(err)
	}
	return repo, bin, ran
}

// runPrePush gives .githooks/pre-push the line git would for a push of the repository's
// HEAD to remoteRef, and reports whether it let the push through and whether it ran go.
func runPrePush(t *testing.T, repo, bin, ran, remoteRef, goStatus string) (allowed, ranSuite bool) {
	t.Helper()
	hook, err := filepath.Abs("../../.githooks/pre-push")
	if err != nil {
		t.Fatal(err)
	}
	os.Remove(ran)
	sha := pushHookGit(t, repo, "rev-parse", "HEAD")
	cmd := exec.Command("bash", hook, "origin", "git@example.com:o/r.git")
	cmd.Dir = repo
	cmd.Env = append(pushHookEnv(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"PUSH_TEST_GO_RAN="+ran, "PUSH_TEST_GO_STATUS="+goStatus)
	cmd.Stdin = strings.NewReader("refs/heads/x " + sha + " " + remoteRef + " " + strings.Repeat("0", 40) + "\n")
	out, err := cmd.CombinedOutput()
	if _, ok := err.(*exec.ExitError); err != nil && !ok {
		t.Fatalf("pre-push did not run: %v\n%s", err, out)
	}
	_, statErr := os.Stat(ran)
	return err == nil, statErr == nil
}

func TestThePrePushHookRunsNothingForAPushToAnyOtherBranch(t *testing.T) {
	repo, bin, ran := prePushRepo(t)
	for _, ref := range []string{"refs/heads/topic", "refs/heads/staging-notes", "refs/tags/v1"} {
		allowed, ranSuite := runPrePush(t, repo, bin, ran, ref, "1")
		if !allowed || ranSuite {
			t.Errorf("a push to %s, with no record of the suite passing, was let through %v and ran the suite %v", ref, allowed, ranSuite)
		}
	}
}

func TestThePrePushHookHoldsAPushToStagingOrMainToTheWholeSuite(t *testing.T) {
	for _, ref := range []string{"refs/heads/staging", "refs/heads/main"} {
		repo, bin, ran := prePushRepo(t)
		if allowed, ranSuite := runPrePush(t, repo, bin, ran, ref, "1"); allowed || !ranSuite {
			t.Errorf("a push to %s that no record covers, where the suite fails, was let through %v and ran the suite %v", ref, allowed, ranSuite)
		}
		if allowed, ranSuite := runPrePush(t, repo, bin, ran, ref, "0"); !allowed || !ranSuite {
			t.Errorf("a push to %s that no record covers, where the suite passes, was let through %v and ran the suite %v", ref, allowed, ranSuite)
		}
		// The run that passed recorded the tree, so the next push runs nothing.
		if allowed, ranSuite := runPrePush(t, repo, bin, ran, ref, "1"); !allowed || ranSuite {
			t.Errorf("a push to %s of a tree the suite passed was let through %v and ran the suite %v", ref, allowed, ranSuite)
		}
	}
}
