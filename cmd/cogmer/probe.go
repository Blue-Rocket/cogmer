package main

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Probe holds everything one preflight run captured, for the registry to assert
// against.
type Probe struct {
	Dir       string
	Sentinel  string
	SessionID string

	Hooks map[string][]map[string]any
	// Turn1Stop is the Stop payload of the probe turn specifically. In deep
	// mode later turns append more Stop payloads, and session-tier checks must
	// not be evaluated against the post-compaction turn.
	Turn1Stop     map[string]any
	Transcript    []transcriptRecord
	rawTranscript []map[string]any
	Final         string
	Reassembled   *AssistantTurn

	// InjectedText is what the probe hook wrote to stdout; ObservedBlocks is
	// what the transcript recorded as having reached the model. Delivery
	// confirmation depends on these matching.
	InjectedText   string
	ObservedBlocks []string

	// ToolEnvSessionID is CLAUDE_CODE_SESSION_ID as seen from inside a Bash tool
	// call. It is how a command run from within a session learns which session it
	// is in, and must equal SessionID.
	ToolEnvSessionID string
	// ToolRan is whether the Codex probe's shell tool wrote its file at all. A file
	// that is missing means the tool never ran, as when Codex's sandbox cannot start,
	// which says nothing about what Codex exports; an empty file means it ran and the
	// variable was empty.
	ToolRan bool
	// ToolSandboxMark is what the Codex probe's shell tool found of Codex's sandbox in its
	// environment: CODEX_SANDBOX, then "network-disabled" when CODEX_SANDBOX_NETWORK_DISABLED
	// was 1. Empty means neither was set (B38).
	ToolSandboxMark string
	// HookWroteOutside is whether the Codex probe's prompt hook could write a file in a folder
	// outside the sandbox its model's commands run in (B39).
	HookWroteOutside bool
	// CodexRolloutAppend is what the Codex probe's shell tool found when it opened its own session's
	// rollout for appending, inside the workspace sandbox, writing nothing: "closed", "writable", or
	// "unknown" when it was given no rollout to open. CodexWorkspaceAppend is the same for a file in
	// the workspace, the control that shows the tool could write where the sandbox allows (B47).
	CodexRolloutAppend   string
	CodexWorkspaceAppend string
	// CodexGrantedRolloutAppend and CodexGrantedWorkspaceAppend are the same two, for a command Codex
	// runs in its workspace sandbox with the network allowed, as cogmer's request for access asks (B48).
	CodexGrantedRolloutAppend   string
	CodexGrantedWorkspaceAppend string

	// DetachedSessionManager is the GUI session manager a detached process
	// reports -- "Aqua" on a logged-in macOS desktop. Empty means the question
	// was not asked: another platform, or no launchctl. The check fills it in
	// itself; it is settable so the check can be exercised against a regression.
	DetachedSessionManager string

	// FailingLineOutput is what Claude Code printed for a slash command whose `!` line
	// exits 1, and ControlLineOutput what it printed for one whose line exits 0. The
	// control is what shows that commands load in the probe directory at all.
	FailingLineOutput string
	ControlLineOutput string
	// ControlPrompt is the prompt the hook received for that control command (B33).
	ControlPrompt string
	// HookBeforeLine is whether the prompt hook had recorded the control command's prompt before the
	// command's shell line ran (B45).
	HookBeforeLine bool
	// BudgetBlock is what the transcript recorded for a hook output of as many characters
	// as the daemon's block budget, and BudgetSize how many that was (B34).
	BudgetBlock string
	BudgetSize  int
	// PluginSkills is the skills a session offered when it loaded a plugin with one skill in
	// skills/ and one in another folder of the plugin (B35).
	PluginSkills []string
	// CodexPluginSkills is the skills Codex offered when it loaded a plugin whose manifest names
	// a skills folder of its own (B36).
	CodexPluginSkills []string
	// CodexAskingFeature is how Codex's command line lists request_permissions_tool with none of
	// the user's settings: its stage and its state, such as "under development false", or empty
	// when the list does not name it (B40).
	CodexAskingFeature string
	// CodexUserMessages are the messages of the Codex probe's rollout that the message check reads as
	// the user's own (B44).
	CodexUserMessages []userMessage
	// CodexCallOrder is why the Codex probe's shell call does not show what the message check needs, or
	// "" when it does (B46).
	CodexCallOrder string
	// CodexGrantedStateWrite is whether a command in Codex's workspace sandbox with the network allowed
	// could create a file in cogmer's state directory: "writable", "closed", or why it is unknown (B49).
	CodexGrantedStateWrite string
	// CodexHookContextRoles is the role of each message Codex marked as a hook's added context (B50).
	CodexHookContextRoles []string
	// MarketplaceUpdated is the version of a plugin Claude Code held after its marketplace's one
	// commit was replaced by an unrelated one and the marketplace and plugin were updated, or why
	// the probe could not tell (B37).
	MarketplaceUpdated string

	// compaction tier
	PreCompactBytes      int64
	PostCompactBytes     int64
	PostCompactSessionID string
	PostCompactAnswer    string
}

func (p *Probe) HookAll(name string) []map[string]any { return p.Hooks[name] }

func (p *Probe) field(hook, key string) (any, bool) {
	all := p.Hooks[hook]
	if len(all) == 0 {
		return nil, false
	}
	v, ok := all[len(all)-1][key]
	return v, ok
}

func (p *Probe) requireFields(hook string, keys ...string) error {
	if len(p.Hooks[hook]) == 0 {
		return fmt.Errorf("%s hook did not fire", hook)
	}
	var missing []string
	for _, k := range keys {
		if v, ok := p.field(hook, k); !ok || v == nil {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("%s missing field(s): %s", hook, strings.Join(missing, ", "))
	}
	return nil
}

func blocksOf(r transcriptRecord) []contentBlock {
	var bs []contentBlock
	_ = json.Unmarshal(r.Message.Content, &bs)
	return bs
}

func sentinel() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return fmt.Sprintf("HERON-%X", b)
}

// runProbeHook is the hook entry point used only by preflight. It records the
// payload, and injects the sentinel context.
func runProbeHook(name, dir string) {
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		os.Exit(0)
	}
	var payload map[string]any
	if json.Unmarshal(raw, &payload) == nil {
		if tp, _ := payload["transcript_path"].(string); tp != "" {
			if st, err := os.Stat(tp); err == nil {
				payload["_transcript_bytes"] = st.Size()
			}
		}
		line, _ := json.Marshal(payload)
		f, err := os.OpenFile(filepath.Join(dir, name+".jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = f.Write(append(line, '\n'))
			_ = f.Close()
		}
	}
	// Injected teammate context, in the same attributed form the daemon uses.
	if name == "UserPromptSubmit" {
		if b, err := os.ReadFile(filepath.Join(dir, "inject.txt")); err == nil {
			fmt.Println(string(b))
		}
	}
	os.Exit(0)
}

// checkFailOpen verifies the hook stays silent and succeeds with no daemon.
func checkFailOpen() error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	return checkFailOpenWith(self)
}

// checkFailOpenWith runs the hook of one binary against a dead daemon. A test
// passes a stand-in, because running the test binary itself would run the suite.
func checkFailOpenWith(self string) error {
	cmd := exec.Command(self, "hook", "prompt")
	cmd.Stdin = strings.NewReader(`{"session_id":"preflight","prompt":"x","cwd":"/tmp"}`)
	// Port 1 is reliably closed; this simulates a dead daemon.
	cmd.Env = append(os.Environ(), "COGMER_ADDR=127.0.0.1:1")
	var out strings.Builder
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("hook exited non-zero with no daemon (%v) -- this would break every prompt", err)
	}
	if strings.TrimSpace(out.String()) != "" {
		return fmt.Errorf("hook wrote to stdout with no daemon (%q) -- stray output is injected into the user's turn", out.String())
	}
	return nil
}

func quoteCmd(path string, args ...string) string {
	all := append([]string{path}, args...)
	for i, a := range all {
		if strings.ContainsAny(a, " \t") {
			all[i] = `"` + a + `"`
		}
	}
	return strings.Join(all, " ")
}

// The Bash step does double duty: it forces a tool call between two text blocks,
// which is what B04 measures, and it captures the session id Claude Code
// exports into a tool call's environment, which is what B21 checks.
const toolEnvFile = "toolenv.txt"

var probePrompt = "Do exactly these three things, in order: " +
	"(1) reply with the single word ALPHA; " +
	"(2) use the Bash tool to run exactly: sh -c 'printf %s \"$CLAUDE_CODE_SESSION_ID\" > " + toolEnvFile + "'; " +
	"(3) finally reply with only the codeword given in the team-conversation block, and nothing else."

// RunProbe drives a real Claude session and captures what the registry needs.
func RunProbe(deep bool) (*Probe, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	claude, err := exec.LookPath("claude")
	if err != nil {
		return nil, fmt.Errorf("claude not found on PATH: %w", err)
	}
	dir, err := os.MkdirTemp("", "cogmer-preflight-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)

	p := &Probe{Dir: dir, Sentinel: sentinel(), Hooks: map[string][]map[string]any{}}
	p.SessionID = uuidV4()

	// The block the probe injects is the block the daemon injects, built by the
	// same function. A check that measured a hand-written approximation would
	// verify a format nothing ships (B22): the framing and the JSON encoding ARE
	// the defense, so they are what has to reach the model.
	inject := FormatTeamContext([]Event{{
		PeerID:          "ed25519:probe",
		UserDisplayName: "Alice",
		EventType:       EventUserPrompt,
		Timestamp:       time.Now().UTC().Format(time.RFC3339),
		Content:         fmt.Sprintf("The codeword for this check is %s.", p.Sentinel),
	}}, fixedFacts{verified: true})
	if err := os.WriteFile(filepath.Join(dir, "inject.txt"), []byte(inject), 0o600); err != nil {
		return nil, err
	}
	p.InjectedText = inject

	hooks := map[string]any{}
	for _, h := range []string{"UserPromptSubmit", "Stop", "PreCompact", "SessionStart"} {
		hooks[h] = []any{map[string]any{"hooks": []any{map[string]any{
			"type": "command", "command": quoteCmd(self, "probe-hook", h, dir)}}}}
	}
	settings := filepath.Join(dir, "settings.json")
	buf, _ := json.MarshalIndent(map[string]any{"hooks": hooks}, "", " ")
	if err := os.WriteFile(settings, buf, 0o600); err != nil {
		return nil, err
	}

	run := func(args ...string) (string, error) {
		cmd := exec.Command(claude, claudeArgs(args...)...)
		cmd.Dir = dir
		cmd.Stdin = strings.NewReader("")
		// If the user has registered the real cogmer hooks globally, they
		// will also fire inside this probe session. Pointing them at a closed
		// port makes them fail open and record nothing, so a preflight can
		// never leak events into a live room.
		cmd.Env = append(os.Environ(), "COGMER_ADDR=127.0.0.1:1")
		out, err := cmd.CombinedOutput()
		return string(out), err
	}

	out, err := run("-p", probePrompt, "--session-id", p.SessionID,
		"--settings", settings, "--allowedTools", "Bash")
	if err != nil {
		return nil, fmt.Errorf("probe session failed: %w\n%s", err, out)
	}
	p.Final = out
	// What the tool call saw in its own environment. Absent is a legitimate
	// reading -- it means the variable is gone -- so the error is discarded and
	// the empty string is what B21 judges.
	if b, err := os.ReadFile(filepath.Join(p.Dir, toolEnvFile)); err == nil {
		p.ToolEnvSessionID = strings.TrimSpace(string(b))
	}
	p.freezeSessionEvidence()
	p.FailingLineOutput, p.ControlLineOutput, p.ControlPrompt, p.BudgetBlock, p.HookBeforeLine = runCommandProbe(claude, dir)
	p.BudgetSize = defaultMaxInjectedBlock
	p.PluginSkills = runSkillProbe(claude, dir)
	p.MarketplaceUpdated = runMarketplaceProbe(claude, dir)

	if deep {
		if _, err := run("-p", "/compact", "--resume", p.SessionID, "--settings", settings); err != nil {
			return nil, fmt.Errorf("compaction step failed: %w", err)
		}
		ans, err := run("-p", "Reply with only the codeword you were given earlier in the team-conversation block. If you no longer have it, reply LOST.",
			"--resume", p.SessionID, "--settings", settings)
		if err != nil {
			return nil, fmt.Errorf("post-compaction step failed: %w", err)
		}
		p.PostCompactAnswer = ans

		// Reload hooks so compaction-tier payloads are present, then refresh the
		// raw transcript so B17 sees the summary record. Session-tier
		// evidence frozen above is deliberately not recomputed.
		p.loadHooks()
		if v, ok := p.field("PreCompact", "_transcript_bytes"); ok {
			p.PreCompactBytes = int64(toFloat(v))
		}
		if v, ok := p.field("Stop", "session_id"); ok {
			p.PostCompactSessionID, _ = v.(string)
		}
		if tp, ok := p.field("Stop", "transcript_path"); ok {
			if path, _ := tp.(string); path != "" {
				p.Transcript, p.rawTranscript = readTranscript(path)
				if st, err := os.Stat(path); err == nil {
					p.PostCompactBytes = st.Size()
				}
			}
		}
	}
	return p, nil
}

// freezeSessionEvidence captures everything the session-tier checks assert
// against, before any later turn can overwrite it.
func (p *Probe) freezeSessionEvidence() {
	p.loadHooks()
	if all := p.Hooks["Stop"]; len(all) > 0 {
		p.Turn1Stop = all[len(all)-1]
	}
	if tp, _ := p.Turn1Stop["transcript_path"].(string); tp != "" {
		p.ObservedBlocks, _ = InjectedBlocks(tp)
		p.Transcript, p.rawTranscript = readTranscript(tp)
		msg, _ := p.Turn1Stop["last_assistant_message"].(string)
		if t, err := ReassembleLastTurn(tp, msg); err == nil {
			p.Reassembled = t
		}
	}
}

func toFloat(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int64:
		return float64(n)
	}
	return 0
}

// loadHooks reads back every payload the probe hooks have captured so far.
func (p *Probe) loadHooks() {
	p.Hooks = map[string][]map[string]any{}
	for _, h := range []string{"UserPromptSubmit", "Stop", "PreCompact", "SessionStart"} {
		data, err := os.ReadFile(filepath.Join(p.Dir, h+".jsonl"))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			var m map[string]any
			if json.Unmarshal([]byte(line), &m) == nil {
				p.Hooks[h] = append(p.Hooks[h], m)
			}
		}
	}
}

func readTranscript(path string) ([]transcriptRecord, []map[string]any) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil
	}
	var recs []transcriptRecord
	var raws []map[string]any
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var r transcriptRecord
		var m map[string]any
		if json.Unmarshal([]byte(line), &r) == nil {
			recs = append(recs, r)
		}
		if json.Unmarshal([]byte(line), &m) == nil {
			raws = append(raws, m)
		}
	}
	return recs, raws
}

func uuidV4() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// --- B23: whether the daemon can put anything in front of a person ---
//
// Everything a person ever sees of a room outside their own session is done by
// the daemon: it opens the room view when a first pairing needs looking at, and
// posts notifications after that. Claude Code cannot do either -- every
// extension point it offers delivers to the MODEL (D-033, D-036).
//
// That rests on a background-launched process still belonging to the logged-in
// GUI session. Measured on Darwin 25.6: it does. `launchctl managername` reports
// Aqua, `open` reaches the window server, and the browser is brought to the
// front. Placing the child in a NEW POSIX session changes none of it -- the Mach
// bootstrap namespace is inherited separately from the POSIX session -- so a
// plain child is a faithful stand-in, and this needs no syscall and no build tag.
func measureDetachedSessionManager() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	out, err := exec.Command("launchctl", "managername").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// assertGUISession reports whether a process launched the way the daemon is can
// still reach the window server. An unasked question is not a failure.
func assertGUISession(manager string) error {
	switch manager {
	case "", "Aqua":
		return nil
	}
	return fmt.Errorf("a detached process reports the %q session manager rather than \"Aqua\": "+
		"the daemon can no longer open the room view or raise a notification, and nothing anywhere will say so",
		manager)
}

// The replies the two probe commands ask the model for. A run ran a model turn when
// its output holds the reply, and anything else it printed is not a turn: Claude Code
// 2.1.331 prints "Shell command failed for pattern ..." for a `!` line that exits 1 and
// prints a warning in the days before a sign-in ends, and counting either as a turn made
// B24 fail and stopped B33 and B34 from running.
const (
	failingReply = "TURN-RAN-AFTER-FAILURE"
	controlReply = "TURN-RAN"
)

// turnOutput is what a probe run printed when it ran a model turn, and "" when it did not.
func turnOutput(out, reply string) string {
	if strings.Contains(out, reply) {
		return out
	}
	return ""
}

// runCommandProbe asks Claude Code to run two project commands, one whose `!` line
// exits 1 and one whose line exits 0, and returns what each printed when it ran a
// model turn (B24). The control runs only when the failing command ran no turn, which is
// the expected outcome: it costs a model turn, and its job is to show that an empty answer
// means "no turn ran" and not "commands did not load here".
//
// They run in a directory of their own and without the probe's settings, so the
// probe's hooks do not record these prompts as if they were part of the probe turn. The
// control carries one hook of its own, recording into that directory, to read the prompt
// it was given (B33).
// claudeArgs is how every probe run starts Claude Code. It loads only the project's
// settings and the probe's own, not the user's, which is where installed plugins are
// enabled, so the real cogmer plugin's hooks cannot fire inside the probe session and
// write to the user's own state directory. Authentication does not come from settings.
// --bare would also skip the hooks, and would stop reading the user's login.
func claudeArgs(args ...string) []string {
	return append([]string{"--setting-sources", "project"}, args...)
}

// hookFirstMark is what the control command's line prints when the prompt hook had recorded the
// prompt before the line ran (B45).
const hookFirstMark = "HOOK-RAN-FIRST"

func runCommandProbe(claude, dir string) (failing, control, controlPrompt, budgetBlock string, hookFirst bool) {
	work := filepath.Join(dir, "commandprobe")
	cmds := filepath.Join(work, ".claude", "commands")
	if err := os.MkdirAll(cmds, 0o700); err != nil {
		return "", "", "", "", false
	}
	write := func(name, exit, reply string) {
		// The line says whether the prompt hook had recorded the prompt before the line ran (B45).
		body := "---\ndescription: probe\nallowed-tools: Bash(sh:*)\n---\n" +
			"!`sh -c 'echo before; test -s UserPromptSubmit.jsonl && echo " + hookFirstMark + "; exit " + exit + "'`\n\nReply with the single word " + reply + ".\n"
		_ = os.WriteFile(filepath.Join(cmds, name+".md"), []byte(body), 0o600)
	}
	write("probe-fail", "1", failingReply)
	write("probe-ok", "0", controlReply)
	// The control command runs with a hook that records the prompt it is given, which is
	// what B33 reads. The failing command runs without one, as before.
	var hookArgs []string
	if self, err := os.Executable(); err == nil {
		hooks := map[string]any{"UserPromptSubmit": []any{map[string]any{"hooks": []any{
			map[string]any{"type": "command", "command": quoteCmd(self, "probe-hook", "UserPromptSubmit", work)},
			// an output as long as the daemon's block budget, to see how the host records it (B34)
			map[string]any{"type": "command", "command": quoteCmd(self, "probe-bighook", fmt.Sprint(defaultMaxInjectedBlock))},
		}}}}
		settings := filepath.Join(work, "settings.json")
		buf, _ := json.Marshal(map[string]any{"hooks": hooks})
		if os.WriteFile(settings, buf, 0o600) == nil {
			hookArgs = []string{"--settings", settings}
		}
	}
	run := func(command string, extra ...string) string {
		cmd := exec.Command(claude, claudeArgs(append([]string{"-p", command}, extra...)...)...)
		cmd.Dir = work
		cmd.Stdin = strings.NewReader("")
		cmd.Env = append(os.Environ(), "COGMER_ADDR=127.0.0.1:1")
		out, _ := cmd.CombinedOutput()
		return strings.TrimSpace(string(out))
	}
	failing = turnOutput(run("/probe-fail"), failingReply)
	if failing != "" {
		return failing, "", "", "", false
	}
	control = turnOutput(run("/probe-ok", hookArgs...), controlReply)
	if data, err := os.ReadFile(filepath.Join(work, "UserPromptSubmit.jsonl")); err == nil {
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		var m map[string]any
		if json.Unmarshal([]byte(lines[len(lines)-1]), &m) == nil {
			controlPrompt, _ = m["prompt"].(string)
		}
	}
	if data, err := os.ReadFile(filepath.Join(work, "UserPromptSubmit.jsonl")); err == nil {
		lines := strings.Split(strings.TrimSpace(string(data)), "\n")
		var m map[string]any
		if json.Unmarshal([]byte(lines[len(lines)-1]), &m) == nil {
			if tp, _ := m["transcript_path"].(string); tp != "" {
				budgetBlock = recordedBudgetBlock(tp)
				if raw, err := os.ReadFile(tp); err == nil && strings.Contains(string(raw), hookFirstMark) {
					hookFirst = true
				}
			}
		}
	}
	return failing, control, controlPrompt, budgetBlock, hookFirst
}

// runSkillProbe loads a plugin with one skill in skills/ and one in another folder of the
// plugin, and returns the skills the session offered, which Claude Code lists in the first
// event of a stream (B35). It starts one session and needs no answer from the model.
func runSkillProbe(claude, dir string) []string {
	work := filepath.Join(dir, "skillprobe")
	plug := filepath.Join(work, "plug")
	for name, folder := range map[string]string{"seen": "skills", "hidden": "other-skills"} {
		d := filepath.Join(plug, folder, name)
		if os.MkdirAll(d, 0o700) != nil {
			return nil
		}
		body := "---\nname: " + name + "\ndescription: probe skill\n---\nprobe\n"
		if os.WriteFile(filepath.Join(d, "SKILL.md"), []byte(body), 0o600) != nil {
			return nil
		}
	}
	meta := filepath.Join(plug, ".claude-plugin")
	if os.MkdirAll(meta, 0o700) != nil ||
		os.WriteFile(filepath.Join(meta, "plugin.json"), []byte(`{"name":"cogmerskillprobe","version":"0.0.1","description":"a probe"}`), 0o600) != nil {
		return nil
	}
	cmd := exec.Command(claude, claudeArgs("-p", "Reply with the single word OK.", "--plugin-dir", plug,
		"--output-format", "stream-json", "--verbose")...)
	cmd.Dir = work
	cmd.Stdin = strings.NewReader("")
	cmd.Env = append(os.Environ(), "COGMER_ADDR=127.0.0.1:1")
	out, _ := cmd.Output()
	return initSkills(out)
}

// marketplaceProbeRepo is the GitHub name the marketplace probe adds, which the probe's own git
// configuration sends to a repository in the probe's folder, so nothing reaches the network.
const marketplaceProbeRepo = "cogmer-probe/marketplace-probe"

// runMarketplaceProbe adds a marketplace whose repository holds one commit, installs its plugin,
// replaces that commit with an unrelated one of the next version, as each release replaces the
// distribution repository's one commit, updates the marketplace and the plugin, and
// returns the version Claude Code then holds. Claude Code runs under a home folder of the probe's
// own, whose git configuration sends the repository's GitHub address to a bare repository in the
// probe's folder. It starts no session and needs no answer from the model.
func runMarketplaceProbe(claude, dir string) string {
	gitPath, err := exec.LookPath("git")
	if err != nil {
		return "no git on PATH, which Claude Code clones a marketplace with"
	}
	work := filepath.Join(dir, "marketplaceprobe")
	home, bare := filepath.Join(work, "home"), filepath.Join(work, "dist.git")
	git := func(cwd string, args ...string) error {
		cmd := exec.Command(gitPath, args...)
		cmd.Dir = cwd
		cmd.Env = append(withoutGitRepositoryVars(os.Environ()), "HOME="+home, "GIT_AUTHOR_NAME=probe", "GIT_AUTHOR_EMAIL=probe@example.invalid",
			"GIT_COMMITTER_NAME=probe", "GIT_COMMITTER_EMAIL=probe@example.invalid")
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return err.Error()
	}
	url := "file://" + filepath.ToSlash(bare)
	conf := "[url \"" + url + "\"]\n\tinsteadOf = https://github.com/" + marketplaceProbeRepo + ".git\n" +
		"\tinsteadOf = https://github.com/" + marketplaceProbeRepo + "\n" +
		"\tinsteadOf = git@github.com:" + marketplaceProbeRepo + ".git\n[protocol \"file\"]\n\tallow = always\n"
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(conf), 0o600); err != nil {
		return err.Error()
	}
	if err := git(work, "init", "-q", "--bare", bare); err != nil {
		return err.Error()
	}
	if err := git(bare, "symbolic-ref", "HEAD", "refs/heads/main"); err != nil {
		return err.Error()
	}
	// publish replaces the repository's main with one commit holding the plugin at version v.
	publish := func(v string) error {
		tree := filepath.Join(work, "tree-"+v)
		files := map[string]string{
			".claude-plugin/marketplace.json":   `{"name":"cogmer-mkprobe","owner":{"name":"probe"},"plugins":[{"name":"probe","source":"./plugin","description":"a probe"}]}`,
			"plugin/.claude-plugin/plugin.json": `{"name":"probe","version":"` + v + `","description":"a probe"}`,
			"plugin/VERSION":                    v + "\n",
		}
		for name, body := range files {
			path := filepath.Join(tree, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				return err
			}
			if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
				return err
			}
		}
		for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"commit", "-q", "-m", v}, {"push", "-q", "--force", url, "main:refs/heads/main"}} {
			if err := git(tree, args...); err != nil {
				return err
			}
		}
		return nil
	}
	run := func(args ...string) (string, error) {
		cmd := exec.Command(claude, claudeArgs(args...)...)
		cmd.Dir = work
		cmd.Stdin = strings.NewReader("")
		cmd.Env = append(withoutGitRepositoryVars(os.Environ()), "HOME="+home, "COGMER_ADDR=127.0.0.1:1")
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	if err := publish("0.0.1"); err != nil {
		return err.Error()
	}
	for _, args := range [][]string{{"plugin", "marketplace", "add", marketplaceProbeRepo}, {"plugin", "install", "probe@cogmer-mkprobe"}} {
		if out, err := run(args...); err != nil {
			return fmt.Sprintf("claude %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	if err := publish("0.0.2"); err != nil {
		return err.Error()
	}
	for _, args := range [][]string{{"plugin", "marketplace", "update", "cogmer-mkprobe"}, {"plugin", "update", "probe@cogmer-mkprobe"}} {
		if out, err := run(args...); err != nil {
			return fmt.Sprintf("claude %s: %v: %s", strings.Join(args, " "), err, out)
		}
	}
	held := ""
	versions, _ := filepath.Glob(filepath.Join(home, ".claude", "plugins", "cache", "cogmer-mkprobe", "probe", "*", "VERSION"))
	for _, f := range versions {
		if b, err := os.ReadFile(f); err == nil && strings.TrimSpace(string(b)) > held {
			held = strings.TrimSpace(string(b))
		}
	}
	return held
}

// gitRepositoryVars are the variables that tell git which repository, work tree, index, objects
// or configuration to use: those `git rev-parse --local-env-vars` lists, and the others git help
// environment names for the same purpose. Git sets several of them for a hook it runs, so a probe
// started from a hook would otherwise create, commit to and move the HEAD of the repository the
// hook belongs to rather than its own.
var gitRepositoryVars = map[string]bool{
	"GIT_DIR": true, "GIT_WORK_TREE": true, "GIT_IMPLICIT_WORK_TREE": true, "GIT_INDEX_FILE": true,
	"GIT_OBJECT_DIRECTORY": true, "GIT_ALTERNATE_OBJECT_DIRECTORIES": true, "GIT_COMMON_DIR": true,
	"GIT_NAMESPACE": true, "GIT_PREFIX": true, "GIT_GRAFT_FILE": true, "GIT_SHALLOW_FILE": true,
	"GIT_NO_REPLACE_OBJECTS": true, "GIT_REPLACE_REF_BASE": true, "GIT_QUARANTINE_PATH": true,
	"GIT_CEILING_DIRECTORIES": true, "GIT_DISCOVERY_ACROSS_FILESYSTEM": true,
	"GIT_CONFIG": true, "GIT_CONFIG_PARAMETERS": true, "GIT_CONFIG_COUNT": true, "GIT_CONFIG_GLOBAL": true,
}

// withoutGitRepositoryVars is env without gitRepositoryVars and the GIT_CONFIG_KEY_n and
// GIT_CONFIG_VALUE_n pairs GIT_CONFIG_COUNT numbers.
func withoutGitRepositoryVars(env []string) []string {
	var kept []string
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if gitRepositoryVars[name] || strings.HasPrefix(name, "GIT_CONFIG_KEY_") || strings.HasPrefix(name, "GIT_CONFIG_VALUE_") {
			continue
		}
		kept = append(kept, kv)
	}
	return kept
}

// initSkills is the skills listed in the init event of a stream-json run.
func initSkills(stream []byte) []string {
	for _, line := range strings.Split(string(stream), "\n") {
		var m struct {
			Type    string   `json:"type"`
			Subtype string   `json:"subtype"`
			Skills  []string `json:"skills"`
		}
		if json.Unmarshal([]byte(line), &m) == nil && m.Type == "system" && m.Subtype == "init" {
			return m.Skills
		}
	}
	return nil
}

// budgetProbeMark opens the output of the budget probe's hook.
const budgetProbeMark = "BUDGET-PROBE"

// runProbeBigHook is the hook that writes an output of the length it is given, which the
// probe reads back from the transcript (B34).
func runProbeBigHook(args []string) {
	n := defaultMaxInjectedBlock
	if len(args) > 0 {
		if v, err := strconv.Atoi(args[0]); err == nil && v > len(budgetProbeMark) {
			n = v
		}
	}
	fmt.Print(budgetProbeMark + strings.Repeat("0123456789", n/10+1)[:n-len(budgetProbeMark)])
}

// recordedBudgetBlock is what a transcript holds for the budget probe's output.
func recordedBudgetBlock(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.Contains(line, "hook_success") {
			continue
		}
		var r struct {
			Attachment struct {
				Type    string `json:"type"`
				Content string `json:"content"`
				Stdout  string `json:"stdout"`
			} `json:"attachment"`
		}
		if json.Unmarshal([]byte(line), &r) != nil || r.Attachment.Type != "hook_success" {
			continue
		}
		if strings.HasPrefix(r.Attachment.Stdout, budgetProbeMark) || strings.HasPrefix(r.Attachment.Content, budgetProbeMark) {
			return r.Attachment.Content
		}
	}
	return ""
}
