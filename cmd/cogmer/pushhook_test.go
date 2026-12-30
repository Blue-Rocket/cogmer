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
// sending decisions the decision-consistency skill has not checked, against a repository
// made for the test, as Claude Code would run it before a Bash command.

// pushHookRepo is a clone whose remote-tracking ref holds one decision, with a worktree
// on a branch that changes it. It returns the clone and the worktree.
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
	pushHookGit(t, clone, "update-ref", "refs/remotes/origin/main", "HEAD")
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
		{wt, "git push origin topic"},
		{clone, "cd " + wt + " && git push origin topic"},
		{elsewhere, "cd '" + wt + "'; git push"},
		{elsewhere, "git -C " + wt + " push origin topic"},
	} {
		reason := runPushHook(t, c.cwd, c.command)
		if !strings.Contains(reason, "docs/decisions/D-001-one.md") || !strings.Contains(reason, wt) {
			t.Errorf("from %s, %q was not held back for the worktree's changed decision: %q", c.cwd, c.command, reason)
		}
	}
	if reason := runPushHook(t, clone, "git push origin main"); reason != "" {
		t.Errorf("a push from the clone, whose decisions a remote ref holds, was held back: %q", reason)
	}
	if reason := runPushHook(t, wt, "git status"); reason != "" {
		t.Errorf("a command that is not a push was held back: %q", reason)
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
	if strings.Contains(runPushHook(t, wt, "git push"), "areas.md") {
		t.Error("the hook asked for a check of areas.md, which holds no decision")
	}
	pushHookWrite(t, wt, "docs/decisions/index.md", "an index\n")
	pushHookCommit(t, wt, "change the index")
	if strings.Contains(runPushHook(t, wt, "git push"), "index.md") {
		t.Error("the hook asked for a check of index.md, which holds no decision")
	}

	recordDecisionCheck(t, clone, wt, "docs/decisions/D-001-one.md")
	if reason := runPushHook(t, wt, "git push"); reason != "" {
		t.Errorf("a push of a decision the check has read was held back: %q", reason)
	}

	pushHookWrite(t, wt, "README.md", "not a decision\n")
	pushHookCommit(t, wt, "change something else")
	if reason := runPushHook(t, wt, "git push"); reason != "" {
		t.Errorf("a commit that leaves the decision's text unchanged lost its check: %q", reason)
	}

	pushHookWrite(t, wt, "docs/decisions/D-002-two.md", "two\n")
	pushHookCommit(t, wt, "add a decision")
	reason := runPushHook(t, wt, "git push")
	if !strings.Contains(reason, "D-002-two.md") {
		t.Errorf("a decision added after the check was not held back: %q", reason)
	}
	if strings.Contains(reason, "D-001-one.md") {
		t.Errorf("a decision whose text the check has read was asked for again: %q", reason)
	}
	recordDecisionCheck(t, clone, wt, "docs/decisions/D-002-two.md")
	if reason := runPushHook(t, wt, "git push"); reason != "" {
		t.Errorf("a push of decisions the check has read was held back: %q", reason)
	}

	pushHookWrite(t, wt, "docs/decisions/D-001-one.md", "one, changed again\n")
	pushHookCommit(t, wt, "edit a decision after its check")
	reason = runPushHook(t, wt, "git push")
	if !strings.Contains(reason, "D-001-one.md") {
		t.Errorf("a decision edited after its check was not held back: %q", reason)
	}
	if strings.Contains(reason, "D-002-two.md") {
		t.Errorf("a decision whose text the check has read was asked for again: %q", reason)
	}
}

func TestThePushHookLooksOnlyAtCommitsNoRemoteRefHolds(t *testing.T) {
	_, wt := pushHookRepo(t)
	// A branch pushed earlier holds the change, while the remote's main lags behind it,
	// as it does on a clone that pushes branches and seldom fetches.
	pushHookGit(t, wt, "update-ref", "refs/remotes/origin/topic", "HEAD")
	if reason := runPushHook(t, wt, "git push"); reason != "" {
		t.Errorf("decisions a remote-tracking ref already holds were held back: %q", reason)
	}
	pushHookWrite(t, wt, "notes.txt", "x\n")
	pushHookCommit(t, wt, "a branch whose own commits change no decision")
	if reason := runPushHook(t, wt, "git push"); reason != "" {
		t.Errorf("a branch whose own commits change no decision was held back: %q", reason)
	}
}
