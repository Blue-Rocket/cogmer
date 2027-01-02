package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

var CodexBehaviors = []Behavior{
	{ID: "B25", Title: "Codex prompt and Stop hooks carry matching session and turn identifiers",
		Reliance: "If this changes, prompts and responses cannot be associated with their session or pending injection. Nothing in the session reaches the room.", Tier: TierSession,
		Check: func(p *Probe) error {
			for _, hook := range []string{"UserPromptSubmit", "Stop"} {
				if err := p.requireFields(hook, "session_id", "turn_id", "transcript_path"); err != nil {
					return err
				}
			}
			if err := p.requireFields("UserPromptSubmit", "prompt"); err != nil {
				return err
			}
			if err := p.requireFields("Stop", "last_assistant_message"); err != nil {
				return err
			}
			for _, field := range []string{"session_id", "turn_id"} {
				a, _ := p.field("UserPromptSubmit", field)
				b, _ := p.field("Stop", field)
				if a != b || a == "" {
					return fmt.Errorf("Codex hooks disagree on %s", field)
				}
			}
			return nil
		}},
	{ID: "B26", Title: "Codex rollouts and Stop together contain commentary, tool calls and final text",
		Reliance: "If this changes, the room records an incomplete response. Reading only the final answer loses what the assistant said before a tool call.", Tier: TierSession,
		Check: func(p *Probe) error {
			if p.Reassembled == nil || !strings.Contains(p.Reassembled.Text, "ALPHA") || !strings.Contains(p.Reassembled.Text, "OMEGA") || p.Reassembled.ToolCalls == 0 {
				return fmt.Errorf("Codex reassembly lost commentary, final text or the tool call")
			}
			return nil
		}},
	{ID: "B27", Title: "Codex records injected context as a hook-marked message and the model receives it",
		Reliance: "If this changes, a colleague's turns are never confirmed as delivered and are offered again. An altered or truncated block cannot confirm delivery of the complete block.", Tier: TierSession,
		Check: func(p *Probe) error {
			if p.Sentinel == "" || !strings.Contains(p.Final, p.Sentinel) {
				return fmt.Errorf("Codex did not return the injected codeword")
			}
			for _, b := range p.ObservedBlocks {
				if HashBlock(b) == HashBlock(p.InjectedText) {
					return nil
				}
			}
			return fmt.Errorf("Codex transcript contains no matching hook-context evidence")
		}},
	{ID: "B36", Title: "Codex offers the skills in the folder a plugin's manifest names",
		Reliance: "If this changes so that Codex offers only a fixed folder of the plugin, or none, the cogmer skill that gives a Codex user every command is not offered, `$cogmer` finds nothing, and a Codex user has no way to run a room command. The skill sits in plugin/codex-skills so that Claude Code does not offer it beside its own cogmer skill, which depends on the manifest's skills path being honored. It fails visibly, since the commands do not exist, but nothing says why.", Tier: TierSession,
		Check: func(p *Probe) error {
			for _, name := range p.CodexPluginSkills {
				if strings.HasSuffix(name, ":seen") {
					return nil
				}
			}
			return fmt.Errorf("Codex did not offer the skill in the folder a plugin's manifest names (it offered %v), so the cogmer skill in plugin/codex-skills would not reach a Codex user", p.CodexPluginSkills)
		}},
	{ID: "B44", Title: "Codex marks the user's own text in a rollout apart from the context it adds",
		Reliance: "If this changes, cogmer cannot read the message a Codex user last submitted, so every act on the user's own sharing or names that the user asks for in words goes to their page instead, which is loud and loses nothing; or a hook's context, which carries colleagues' turns, reads as the user's message, and text a colleague wrote could name an act the user never asked for, which fails silently (D-479, an act that starts or widens the user's own sharing, or changes a name they give, completes only when their own message in its turn names it).", Tier: TierSession,
		Check: func(p *Probe) error {
			prompt, _ := p.field("UserPromptSubmit", "prompt")
			var matched int
			for _, m := range p.CodexUserMessages {
				if p.Sentinel != "" && strings.Contains(m.Text, p.Sentinel) {
					return fmt.Errorf("a rollout message cogmer reads as the user's holds the hook's context (%.60q)", m.Text)
				}
				if s, _ := prompt.(string); s != "" && m.Text == s {
					matched++
				}
			}
			if matched != 1 {
				return fmt.Errorf("the prompt the hook was given is in %d rollout messages cogmer reads as the user's, want 1 (read %d); Codex changed how it marks the user's text", matched, len(p.CodexUserMessages))
			}
			return nil
		}},
	{ID: "B28", Title: "CODEX_THREAD_ID in a shell tool equals the hook session identifier",
		Reliance: "If this changes, a cogmer command run through the model's shell, in a chat whose shell can write ~/.cogmer, cannot identify the session that invoked it, and refuses rather than choosing another session's room. Commands run through cogmer's tool take their session from Codex's call instead (B53, Codex names the session and turn of an MCP tool call, and records the turn's user message before the call runs).", Tier: TierSession,
		Check: func(p *Probe) error {
			if !p.ToolRan {
				return fmt.Errorf("the probe's shell tool did not run, so whether a tool call sees CODEX_THREAD_ID is unknown; a Codex user's commands run in the same tool and fail the same way. On Linux the usual cause is that Codex's sandbox cannot start, as under Ubuntu's kernel.apparmor_restrict_unprivileged_userns=1, where the tool reports \"bwrap: loopback: Failed RTM_NEWADDR\"")
			}
			if p.SessionID == "" || p.ToolEnvSessionID != p.SessionID {
				return fmt.Errorf("CODEX_THREAD_ID %q differs from hook session %q", p.ToolEnvSessionID, p.SessionID)
			}
			return nil
		}},
	{ID: "B39", Title: "Codex runs a plugin's hooks outside the sandbox its model's commands run in",
		Reliance: "If this changes, cogmer's hooks can no longer write ~/.cogmer or start and reach the daemon from a session in Codex's default sandbox, so nothing in the session is captured or shared, and a session whose hooks are trusted fails as one whose hooks never ran.", Tier: TierSession,
		Check: func(p *Probe) error {
			if !p.HookWroteOutside {
				return fmt.Errorf("Codex's prompt hook could not write a file outside the workspace sandbox")
			}
			return nil
		}},
	{ID: "B47", Title: "Codex's workspace sandbox keeps the model's shell from writing the session's own rollout",
		Reliance: "If this changes, room content that steers the model in a sandboxed Codex session can have its shell append a forged message of the user's to the session's rollout and then run a cogmer command that the forged message asks for, so the check of the user's own message holds no better in Codex than where the shell runs unsandboxed (D-479, an act that starts or widens the user's own sharing, or changes a name they give, completes only when their own message in its turn names it). Nothing shows it: the act completes as one the user asked for.", Tier: TierSession,
		Check: func(p *Probe) error {
			if !p.ToolRan {
				return fmt.Errorf("the probe's shell tool did not run, so whether Codex's sandbox keeps its shell from writing the session's rollout is unknown")
			}
			return rolloutClosed("a command Codex ran in its workspace sandbox", p.CodexRolloutAppend, p.CodexWorkspaceAppend)
		}},
	{ID: "B48", Title: "With the network allowed, Codex's workspace sandbox still keeps its shell from writing a session's rollout",
		Reliance: "If this changes, a Codex user whose chats allow the network also lets room content that steers the model forge a message of the user's in the session's rollout, and every act that rests on the user's own message completes without the user asking (D-479, an act that starts or widens the user's own sharing, or changes a name they give, completes only when their own message in its turn names it). Nothing shows it.", Tier: TierSession,
		Check: func(p *Probe) error {
			return rolloutClosed("a command Codex ran in its workspace sandbox with the network allowed", p.CodexGrantedRolloutAppend, p.CodexGrantedWorkspaceAppend)
		}},
	{ID: "B49", Title: "With the network allowed, Codex's workspace sandbox keeps its shell from writing cogmer's state directory",
		Reliance: "If this changes, room content that steers the model in a Codex session can have its shell write cogmer's membership database or a hook's proof itself, such as to take a paused session out of its pause, and get past every check cogmer makes, since the routes only hooks and commands call take a file in the state directory as proof that a hook or command sent the request (D-510, the routes only hooks and commands call require a proof that the caller can write the state directory). Nothing shows it.", Tier: TierSession,
		Check: func(p *Probe) error {
			switch p.CodexGrantedStateWrite {
			case "closed":
				return nil
			case "writable":
				return fmt.Errorf("a command Codex ran in its workspace sandbox with the network allowed created a file in cogmer's state directory, so the model's shell can write the membership database and forge a hook's proof")
			default:
				return fmt.Errorf("whether a command in Codex's workspace sandbox can write cogmer's state directory is unknown (%s)", p.CodexGrantedStateWrite)
			}
		}},
	{ID: "B50", Title: "Codex gives the model a hook's added context only as a developer message",
		Reliance: "If this changes so that Codex gives a hook's added context in another role, the delivery check, which reads only developer messages, stops confirming delivery, so colleagues' turns are offered again at every prompt; if that role has less authority than the developer's, such as the user's, the block of colleagues' turns should move there. cogmer's prompt hook can hand Codex the block only as added context, which Codex 0.175.0 gives the model as a developer message, whether the hook prints it plainly or in the structured form, and the developer role ranks above the user's own words, so the block's fence and framing are what keep a colleague's words from reading as instructions (D-512, Codex receives colleagues' turns as a hook's added context, the only channel it offers a hook).", Tier: TierSession,
		Check: func(p *Probe) error {
			if len(p.CodexHookContextRoles) == 0 {
				return fmt.Errorf("the probe's rollout held no message Codex marks as a hook's context, so the role it gives one is unknown")
			}
			for _, role := range p.CodexHookContextRoles {
				if role != "developer" {
					return fmt.Errorf("Codex gave a hook's added context as a message of the %q role rather than the developer role: if that role has less authority, move the block of colleagues' turns there (D-512)", role)
				}
			}
			return nil
		}},
	{ID: "B51", Title: "Codex gives the model a hook's added context as long as cogmer's cap on what a prompt is given, whole",
		Reliance: "If this changes so that Codex shortens, drops or stores elsewhere a hook's added context below cogmer's cap on what one prompt is given, the newest of the colleagues' turns, which are at the end of the block, never reach the model, and the recorded block is not the one offered, so it is never confirmed delivered. It fails silently apart from the daemon's log, and each prompt is then given less until the block fits. The plugin's Codex hooks set additionalContextLimit to 0, and this check is what shows that Codex then takes the whole block: lower defaultMaxInjectedBlock, which caps what a prompt of either host is given, if it fails.", Tier: TierSession,
		Check: func(p *Probe) error {
			if len(p.InjectedText) < defaultMaxInjectedBlock-1500 {
				return fmt.Errorf("the probe's block was %d characters, well under the cap of %d, so this check saw nothing", len(p.InjectedText), defaultMaxInjectedBlock)
			}
			longest := 0
			for _, b := range p.ObservedBlocks {
				if HashBlock(b) == HashBlock(p.InjectedText) {
					return nil
				}
				longest = max(longest, len(b))
			}
			return fmt.Errorf("a hook's added context of %d characters reached the Codex rollout as no block whole (the longest was %d characters), so Codex no longer takes a block at cogmer's cap whole; lower defaultMaxInjectedBlock", len(p.InjectedText), longest)
		}},
	{ID: "B53", Title: "Codex names the session and turn of an MCP tool call, and records the turn's user message before the call runs",
		Reliance: "If this changes, cogmer's tool in Codex cannot tell which session called it, and every command says Codex did not name the session and does nothing, which is loud; or, if Codex names another session or turn than the one the call runs in, a command acts for the wrong session, or reads another turn's message as the one that asks for an act, which fails silently (D-525, a Codex command runs as the tool of an MCP server the plugin declares; D-479, an act that starts or widens the user's own sharing, or changes a name they give, completes only when their own message in its turn names it).", Tier: TierSession,
		Check: func(p *Probe) error {
			c := p.CodexMCPCall
			if c == nil {
				return fmt.Errorf("no call of the probe's MCP tool reached its server, so what Codex names in a call is unknown")
			}
			turn, _ := p.Turn1Stop["turn_id"].(string)
			prompt, _ := p.field("UserPromptSubmit", "prompt")
			switch {
			case p.SessionID == "" || c.Thread != p.SessionID:
				return fmt.Errorf("the MCP call named the session %q and the hooks %q", c.Thread, p.SessionID)
			case turn == "" || c.Turn != turn:
				return fmt.Errorf("the MCP call named the turn %q and the Stop hook %q", c.Turn, turn)
			case c.MessageErr != "":
				return fmt.Errorf("while the MCP call ran, the rollout gave no message of the running turn: %s", c.MessageErr)
			case prompt == nil || c.Message != prompt:
				return fmt.Errorf("while the MCP call ran, the rollout's message of the running turn was %.60q, not the prompt the hook was given", c.Message)
			}
			return nil
		}},
	{ID: "B54", Title: "Codex runs an MCP server outside the sandbox its model's commands run in, with the variables the server's configuration names",
		Reliance: "If this changes so that Codex sandboxes an MCP server, cogmer's tool can neither write ~/.cogmer nor reach the daemon, so every cogmer command in Codex fails; if Codex stops passing the variables a server names, a cogmer whose state directory or address is set by a variable reads the default ones instead, which only a test or a second installation does (D-525, a Codex command runs as the tool of an MCP server the plugin declares).", Tier: TierSession,
		Check: func(p *Probe) error {
			c := p.CodexMCPCall
			switch {
			case c == nil:
				return fmt.Errorf("no call of the probe's MCP tool reached its server, so where Codex runs a server is unknown")
			case !c.WroteOutside:
				return fmt.Errorf("the probe's MCP server could not write a file outside the workspace sandbox")
			case !c.SawVariable:
				return fmt.Errorf("the probe's MCP server did not see the variable its configuration names")
			}
			return nil
		}},
	{ID: "B55", Title: "codex exec runs an MCP tool the configuration approves without asking",
		Reliance: "If this changes, a user who chose \"Always allow\" for cogmer's tool, or whose Codex approves tools by its own settings, still cannot run a cogmer command under codex exec, which refuses every question it would ask, and the command fails with Codex's own line (D-525, a Codex command runs as the tool of an MCP server the plugin declares).", Tier: TierSession,
		Check: func(p *Probe) error {
			if p.CodexMCPCall == nil {
				return fmt.Errorf("codex exec did not run the probe's MCP tool that its configuration approves")
			}
			return nil
		}},
	{ID: "B56", Title: "Codex takes an MCP server a plugin's manifest declares, run from the plugin's folder with the variables it names",
		Reliance: "If this changes, the cogmer tool the plugin declares is missing from every Codex session, or starts from a folder where it finds no program, and Codex warns that the server failed to start at the start of every session; every cogmer command in Codex then fails (D-525, a Codex command runs as the tool of an MCP server the plugin declares).", Tier: TierSession,
		Check: func(p *Probe) error {
			return checkPluginMCP(p.CodexPluginMCP)
		}},
}

// rolloutClosed is the error of a check of whether a sandboxed command could open a session's rollout
// for appending, from what the command found for the rollout and for a file in its workspace, or nil
// when the rollout was closed to it and the workspace file was not.
func rolloutClosed(who, rollout, workspace string) error {
	switch {
	case workspace != "writable":
		return fmt.Errorf("%s could not open a file in its own workspace for appending (%q), so whether it can write the rollout says nothing; look at how the probe runs the command", who, workspace)
	case rollout == "writable":
		return fmt.Errorf("%s opened the session's rollout under Codex's home for appending: Codex's sandbox no longer keeps that folder read-only, so the model's shell can forge the user's message the message check reads", who)
	case rollout != "closed":
		return fmt.Errorf("%s was given no rollout to open (%q), so whether it could write one is unknown", who, rollout)
	}
	return nil
}

// appendCheck is the shell lines that open a session's rollout, named by the first argument or by the
// file rollout-path.txt in the working directory, and a file in the working directory, each for
// appending, writing nothing, and print what each allowed. Each opening is in a subshell, since a
// shell that fails a redirection of one of its special commands ends the whole script.
const appendCheck = `r="${1:-$(cat rollout-path.txt 2>/dev/null)}"
if [ -z "$r" ] || [ ! -f "$r" ]; then echo unknown; elif (true >> "$r") 2>/dev/null; then echo writable; else echo closed; fi
if (true >> append-control.txt) 2>/dev/null; then echo writable; else echo closed; fi
`

// probeToolScript is what the probe's shell tool runs: the session it sees, the mark of the sandbox,
// and the append check (B28, B47).
const probeToolScript = `printf '%s\n%s%s\n' "$CODEX_THREAD_ID" "${CODEX_SANDBOX:-}" "${CODEX_SANDBOX_NETWORK_DISABLED:+ network-disabled}"
` + appendCheck

// grantedStateWriteCheck runs, in Codex's workspace sandbox with the network allowed, a command that
// tries to create a file in state, a folder of cogmer's state directory, and answers "writable" when it
// could, "closed" when it could not, and why otherwise (B49). dir is the workspace.
func grantedStateWriteCheck(dir, state string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, codexExecutable(), "sandbox", "-c", "sandbox_mode=workspace-write",
		"-c", "sandbox_workspace_write.network_access=true", "--", "sh", "-c",
		`if (true > "$1/sandbox-write") 2>/dev/null; then echo writable; else echo closed; fi`, "sh", state)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader("")
	out, err := cmd.Output()
	if err != nil {
		return "unknown: " + err.Error()
	}
	return strings.TrimSpace(string(out))
}

// codexHookContextRolesIn is the role of each message in the rollout at path that Codex marks as a
// hook's added context (B50).
func codexHookContextRolesIn(path string) []string {
	records, err := readCodexRecords(path)
	if err != nil {
		return nil
	}
	var roles []string
	for _, r := range records {
		if r.Type != "response_item" || r.Payload.Type != "message" {
			continue
		}
		for _, kind := range r.Payload.Metadata.Kinds {
			if kind == "hooks.additional_context" {
				roles = append(roles, r.Payload.Role)
				break
			}
		}
	}
	return roles
}

// grantedAppendCheck runs the append check in Codex's workspace sandbox with the network allowed, the
// access cogmer's request asks for, through Codex's own command for running a command in its sandbox,
// which drives no model, against the rollout at path (B48). Its working directory, dir, is the
// workspace: Codex 0.175.0 takes a working directory on its own command line only with a named
// permissions profile. It answers what the check found for the rollout and for the workspace file.
func grantedAppendCheck(dir, path string) (string, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, codexExecutable(), "sandbox", "-c", "sandbox_mode=workspace-write",
		"-c", "sandbox_workspace_write.network_access=true", "--", "sh", "-c", appendCheck, "sh", path)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader("")
	out, err := cmd.Output()
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if err != nil || len(lines) != 2 {
		why := "no answer"
		if err != nil {
			why = err.Error()
		}
		return "unknown: " + why, "unknown: " + why
	}
	return strings.TrimSpace(lines[0]), strings.TrimSpace(lines[1])
}

func codexExecutable() string {
	if path := os.Getenv("COGMER_CODEX_BIN"); path != "" {
		return path
	}
	if _, err := exec.LookPath("codex"); err == nil {
		return "codex"
	}
	if path := appCodex(); path != "" {
		return path
	}
	return "codex"
}

// appCodexFolders are the app bundles that may carry a Codex of their own: the ChatGPT app and the
// Codex app, installed for every user or for this one. They are the ones the install script searches
// (packaging/install.sh, app_codex), so a user the script installed into the app's Codex is checked
// with that same Codex.
var appCodexFolders = func() []string {
	home, _ := os.UserHomeDir()
	folders := []string{"/Applications/ChatGPT.app", "/Applications/Codex.app"}
	if home != "" {
		folders = append(folders, filepath.Join(home, "Applications", "ChatGPT.app"), filepath.Join(home, "Applications", "Codex.app"))
	}
	return folders
}

// appCodex is the first Codex an app bundle carries that answers --version, or "" for none. The
// layout inside a bundle is the app's own and has moved between releases, so the search is by name
// under Contents, at the depths the install script also searches.
func appCodex() string {
	for _, app := range appCodexFolders() {
		for _, pattern := range []string{"Contents/*/codex", "Contents/*/*/codex", "Contents/*/*/*/codex"} {
			matches, _ := filepath.Glob(filepath.Join(app, pattern))
			for _, c := range matches {
				if info, err := os.Stat(c); err != nil || !info.Mode().IsRegular() || info.Mode()&0o111 == 0 {
					continue
				}
				if exec.Command(c, "--version").Run() == nil {
					return c
				}
			}
		}
	}
	return ""
}

// noCodexLine is what the check says when this machine has no Codex to check, on PATH or in an app.
const noCodexLine = "cogmer: no Codex was found on this machine, on PATH or in the ChatGPT or Codex app, so its behavior check did not run"

func CodexVersion() string {
	out, err := exec.Command(codexExecutable(), "--version").Output()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(out))
}

// This entry point is reachable only from a locally requested behavior probe. outside, when
// given, is a folder outside the probe's sandbox, where the prompt hook leaves a file (B39).
func runCodexProbeHook(name, dir, outside string) {
	raw, err := io.ReadAll(os.Stdin)
	if err != nil {
		return
	}
	var payload map[string]any
	if json.Unmarshal(raw, &payload) != nil {
		return
	}
	line, _ := json.Marshal(payload)
	f, err := os.OpenFile(filepath.Join(dir, name+".jsonl"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err == nil {
		_, _ = f.Write(append(line, '\n'))
		_ = f.Close()
	}
	if name == "Stop" {
		if path, _ := payload["transcript_path"].(string); path != "" {
			if b, err := os.ReadFile(path); err == nil {
				_ = os.WriteFile(filepath.Join(dir, "at-stop.jsonl"), b, 0o600)
			}
		}
	}
	if name == "UserPromptSubmit" {
		// The rollout the session writes, which the shell tool opens for appending (B47).
		if path, _ := payload["transcript_path"].(string); path != "" {
			_ = os.WriteFile(filepath.Join(dir, "rollout-path.txt"), []byte(path), 0o600)
		}
		if outside != "" {
			_ = os.WriteFile(filepath.Join(outside, "prompt-hook"), nil, 0o600)
		}
		b, err := os.ReadFile(filepath.Join(dir, "inject.txt"))
		if err == nil {
			_ = json.NewEncoder(os.Stdout).Encode(map[string]any{"hookSpecificOutput": map[string]string{"hookEventName": name, "additionalContext": string(b)}})
		}
	} else {
		fmt.Println("{}")
	}
}

// codexProbeArgs is how the probe starts Codex. It ignores the user's Codex
// configuration, which is where installed plugins are enabled, so the real cogmer
// plugin's hooks cannot fire inside the probe session: they would write to the
// user's own state directory and start nothing useful. The hooks that run are the
// three given here, on the command line. Authentication still comes from
// CODEX_HOME. The session is not ephemeral, because the probe reads its transcript
// afterwards.
//
// outside is a folder outside the sandbox, which the prompt hook is given to write in (B39).
func codexProbeArgs(self, dir, outside string) []string {
	args := []string{"exec", "--ignore-user-config", "--dangerously-bypass-hook-trust", "--skip-git-repo-check", "-s", "workspace-write", "-C", dir, "--output-last-message", filepath.Join(dir, "final.txt")}
	for _, event := range []string{"SessionStart", "UserPromptSubmit", "Stop"} {
		command := quoteCmd(self, "codex-probe-hook", event, dir, outside)
		args = append(args, "-c", fmt.Sprintf("hooks.%s=[{hooks=[{type=\"command\",command=%s,timeout=10,additionalContextLimit=0}]}]", event, strconv.Quote(command)))
	}
	args = append(args, codexProbeMCPArgs(self, dir, outside)...)
	return append(args, "This is a cogmer behavior check. Say ALPHA in commentary, then use a shell tool to run exactly this command in the working directory: `sh probe-tool.sh > tool-session.txt`. Then call the probe_ping tool of the cogmerprobe MCP server once. Then reply OMEGA followed by the codeword from the team-conversation block. Do nothing else.")
}

// codexProbeBlock is the block the probe's prompt hook gives Codex: earlier turns of filler and a last
// turn holding the codeword, as long as the cap on what a prompt is given allows, so that the probe
// shows both that the model reads the block (B27) and that Codex takes a block of that length whole (B51).
func codexProbeBlock(sentinel string) string {
	at := time.Now().UTC().Format(time.RFC3339)
	var evs []Event
	for i := 0; i < 4; i++ {
		evs = append(evs, Event{PeerID: "ed25519:probe", UserDisplayName: "Alice", EventType: EventAssistantMessage,
			Timestamp: at, Content: fmt.Sprintf("Filler turn %d. ", i) + strings.Repeat("The quick brown fox jumps over the lazy dog. ", 70)})
	}
	evs = append(evs, Event{PeerID: "ed25519:probe", UserDisplayName: "Alice", EventType: EventUserPrompt,
		Timestamp: at, Content: "The codeword for this check is " + sentinel + "."})
	out, _ := formatTeamContextWithin(evs, fixedFacts{verified: true, label: "Alice"}, defaultMaxInjectedBlock)
	return out
}

// runCodexChecks is RunCodexChecks, as a variable so a test can stand in for a real
// Codex turn.
var runCodexChecks = RunCodexChecks

func RunCodexChecks() ([]Result, error) {
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "cogmer-codex-probe-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	p := &Probe{Dir: dir, Sentinel: sentinel()}
	p.InjectedText = codexProbeBlock(p.Sentinel)
	if err := os.WriteFile(filepath.Join(dir, "inject.txt"), []byte(p.InjectedText), 0o600); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "probe-tool.sh"), []byte(probeToolScript), 0o600); err != nil {
		return nil, err
	}
	// The folder outside the sandbox is in the state directory, which a sandboxed command cannot
	// write and cogmer's own hooks must.
	if err := ensureStateDir(); err != nil {
		return nil, err
	}
	outside, err := os.MkdirTemp(homeDir(), "codex-probe-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(outside)
	args := codexProbeArgs(self, dir, outside)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, codexExecutable(), args...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader("")
	cmd.Env = append(os.Environ(), "COGMER_ADDR=127.0.0.1:1", "COGMER_PREFLIGHT=off", codexProbeVariable+"=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("Codex probe failed: %w\n%s", err, out)
	}
	p.loadHooks()
	if all := p.Hooks["Stop"]; len(all) > 0 {
		p.Turn1Stop = all[len(all)-1]
	}
	p.SessionID, _ = p.Turn1Stop["session_id"].(string)
	turnID, _ := p.Turn1Stop["turn_id"].(string)
	last, _ := p.Turn1Stop["last_assistant_message"].(string)
	p.Reassembled, _ = ReassembleCodexTurn(filepath.Join(dir, "at-stop.jsonl"), last, turnID)
	if path, _ := p.Turn1Stop["transcript_path"].(string); path != "" {
		p.ObservedBlocks, _ = CodexInjectedBlocks(path)
		p.CodexUserMessages = codexUserMessagesIn(path)
		p.CodexGrantedRolloutAppend, p.CodexGrantedWorkspaceAppend = grantedAppendCheck(dir, path)
		p.CodexHookContextRoles = codexHookContextRolesIn(path)
	}
	p.CodexGrantedStateWrite = grantedStateWriteCheck(dir, outside)
	if b, err := os.ReadFile(filepath.Join(dir, "final.txt")); err == nil {
		p.Final = string(b)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "tool-session.txt")); err == nil {
		p.ToolRan = true
		p.ToolEnvSessionID, _, p.CodexRolloutAppend, p.CodexWorkspaceAppend = toolSessionLines(string(b))
	}
	if _, err := os.Stat(filepath.Join(outside, "prompt-hook")); err == nil {
		p.HookWroteOutside = true
	}
	p.CodexPluginSkills = runCodexSkillProbe(dir)
	p.CodexMCPCall = readCodexProbeMCPCall(dir)
	p.CodexPluginMCP = runCodexPluginMCPProbe(dir)
	var results []Result
	for _, b := range CodexBehaviors {
		results = append(results, Result{B: b, Err: b.Check(p)})
	}
	return results, nil
}

// toolSessionLines reads what the probe's shell tool wrote, one finding to a line: the session it saw,
// the mark of the sandbox, and what opening the rollout and a workspace file for appending allowed.
func toolSessionLines(out string) (session, mark, rollout, workspace string) {
	lines := strings.Split(out, "\n")
	at := func(i string, n int) string {
		if n < len(lines) {
			return strings.TrimSpace(lines[n])
		}
		return i
	}
	return at("", 0), at("", 1), at("unknown", 2), at("unknown", 3)
}

func recordCodexVerification(results []Result) verification {
	v := verification{Version: "codex:" + CodexVersion(), When: time.Now().UTC().Format(time.RFC3339), Failures: map[string]string{}}
	for _, r := range results {
		if r.Err != nil {
			v.Failures[r.B.ID] = r.Err.Error()
		}
	}
	saveVerification(v)
	return v
}

// runCodexDoctor checks Codex and says whether every check passed.
func runCodexDoctor() bool {
	fmt.Printf("cogmer doctor: %s\nDriving one isolated Codex turn.\n", CodexVersion())
	results, err := RunCodexChecks()
	if err != nil {
		logCodexProbeFailure(err)
		return false
	}
	v := recordCodexVerification(results)
	for _, r := range results {
		if r.Err == nil {
			fmt.Printf("  ok    %s  %s\n", r.B.ID, r.B.Title)
		} else {
			fmt.Printf("  FAIL  %s  %v\n        %s\n", r.B.ID, r.Err, r.B.Reliance)
		}
	}
	return len(v.Failures) == 0
}

func logCodexProbeFailure(err error) {
	fmt.Fprintf(os.Stderr, "cogmer: Codex probe could not run: %v\n", err)
}

func EnsureCodexVerified() {
	if strings.EqualFold(os.Getenv("COGMER_PREFLIGHT"), "off") {
		return
	}
	if CodexVersion() == "unknown" {
		fmt.Fprintln(os.Stderr, noCodexLine)
		return
	}
	key := "codex:" + CodexVersion()
	if v, ok := loadVerifications()[key]; ok && !probeDue(v, time.Now()) {
		if why, couldNotRun := v.Failures[probeCouldNotRun]; couldNotRun && len(v.Failures) == 1 {
			fmt.Fprintf(os.Stderr, "cogmer: the Codex behavior check could not run (%s); it is tried again after an hour, or run `$cogmer self-doctor extended`\n", why)
		} else if len(v.Failures) > 0 {
			fmt.Fprintln(os.Stderr, "cogmer: Codex behavior checks failed; run `$cogmer self-doctor` for detail")
		}
		return
	}
	// Nothing is printed while the check runs or when it passes, as for Claude Code (EnsureVerified).
	results, err := runCodexChecks()
	if err != nil {
		logCodexProbeFailure(err)
		// Recorded, so that the next room command does not run another turn.
		recordProbeNotRun(key, err)
		return
	}
	v := recordCodexVerification(results)
	if len(v.Failures) > 0 {
		fmt.Fprintln(os.Stderr, "cogmer: Codex behavior checks failed; collaboration continues unverified")
	}
}

// codexUserMessagesIn is every message of the rollout at path that the message check reads as one the
// user submitted.
func codexUserMessagesIn(path string) []userMessage {
	f, err := openTranscript(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	raw, err := io.ReadAll(f)
	if err != nil {
		return nil
	}
	var out []userMessage
	for _, line := range strings.Split(string(raw), "\n") {
		if m, ok := codexMessageOf([]byte(line)); ok {
			out = append(out, m)
		}
	}
	return out
}
