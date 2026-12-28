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
		Reliance: "If this changes so that Codex offers only a fixed folder of the plugin, or none, the cogmer skill that gives a Codex user every command is not offered, `$cogmer` finds nothing, and a Codex user has no way to run a room command. The skill sits in plugin/codex-skills so that Claude Code does not offer it (D-119), which depends on the manifest's skills path being honored. It fails visibly, since the commands do not exist, but nothing says why.", Tier: TierSession,
		Check: func(p *Probe) error {
			for _, name := range p.CodexPluginSkills {
				if strings.HasSuffix(name, ":seen") {
					return nil
				}
			}
			return fmt.Errorf("Codex did not offer the skill in the folder a plugin's manifest names (it offered %v), so the cogmer skill in plugin/codex-skills would not reach a Codex user", p.CodexPluginSkills)
		}},
	{ID: "B28", Title: "CODEX_THREAD_ID in a shell tool equals the hook session identifier",
		Reliance: "If this changes, a room command cannot identify the session that invoked it. The command refuses rather than choosing another session's room.", Tier: TierSession,
		Check: func(p *Probe) error {
			if !p.ToolRan {
				return fmt.Errorf("the probe's shell tool did not run, so whether a tool call sees CODEX_THREAD_ID is unknown; a Codex user's commands run in the same tool and fail the same way. On Linux the usual cause is that Codex's sandbox cannot start, as under Ubuntu's kernel.apparmor_restrict_unprivileged_userns=1, where the tool reports \"bwrap: loopback: Failed RTM_NEWADDR\"")
			}
			if p.SessionID == "" || p.ToolEnvSessionID != p.SessionID {
				return fmt.Errorf("CODEX_THREAD_ID %q differs from hook session %q", p.ToolEnvSessionID, p.SessionID)
			}
			return nil
		}},
	{ID: "B38", Title: "Codex marks a command it runs in its sandbox in the command's environment",
		Reliance: "If this changes, a cogmer command that Codex ran inside its sandbox, where it can neither write ~/.cogmer nor reach the daemon, goes on to fail with a raw database or connection error instead of saying to allow its request for access (D-457, a Codex command asks Codex each time for the access cogmer needs beyond the sandbox), and a page a command could not open is given with an exit status instead of saying the sandbox kept the browser closed. Nothing breaks that worked; the user is told less.", Tier: TierSession,
		Check: func(p *Probe) error {
			if !p.ToolRan {
				return fmt.Errorf("the probe's shell tool did not run, so whether Codex marks a sandboxed command is unknown")
			}
			if p.ToolSandboxMark == "" {
				return fmt.Errorf("a command Codex ran in its workspace sandbox had neither CODEX_SANDBOX nor CODEX_SANDBOX_NETWORK_DISABLED=1 in its environment")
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
	{ID: "B40", Title: "Codex's command line lists its feature for asking the user for named access, and leaves it off by default",
		Reliance: "If this changes so that Codex drops or renames request_permissions_tool, the install cannot turn it on, Codex refuses every way a cogmer command asks for ~/.cogmer and the network, and a Codex user can run no cogmer command (D-457, a Codex command asks Codex each time for the access cogmer needs beyond the sandbox). If it changes so that Codex turns the feature on by default, this fails too, as good news: the install's step, and the warning Codex prints at every session start while an under-development feature is on, can go.", Tier: TierSession,
		Check: func(p *Probe) error {
			switch p.CodexAskingFeature {
			case "":
				return fmt.Errorf("Codex's features list did not name request_permissions_tool, so the install cannot turn it on and Codex may refuse every request cogmer makes")
			case "under development false":
				return nil
			default:
				return fmt.Errorf("Codex lists request_permissions_tool as %q by default rather than under development and off: if it is on by default, the install's step and its session-start warning can go (D-457)", p.CodexAskingFeature)
			}
		}},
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
	return append(args, "This is a cogmer behavior check. Say ALPHA in commentary, then use a shell tool to run exactly this command in the working directory: `printf '%s\\n%s%s\\n' \"$CODEX_THREAD_ID\" \"${CODEX_SANDBOX:-}\" \"${CODEX_SANDBOX_NETWORK_DISABLED:+ network-disabled}\" > tool-session.txt`. Then reply OMEGA followed by the codeword from the team-conversation block. Do nothing else.")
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
	p.InjectedText = FormatTeamContext([]Event{{PeerID: "ed25519:probe", UserDisplayName: "Alice", EventType: EventUserPrompt,
		Timestamp: time.Now().UTC().Format(time.RFC3339), Content: "The codeword for this check is " + p.Sentinel + "."}}, fixedFacts{verified: true})
	if err := os.WriteFile(filepath.Join(dir, "inject.txt"), []byte(p.InjectedText), 0o600); err != nil {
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
	cmd.Env = append(os.Environ(), "COGMER_ADDR=127.0.0.1:1", "COGMER_PREFLIGHT=off")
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
	}
	if b, err := os.ReadFile(filepath.Join(dir, "final.txt")); err == nil {
		p.Final = string(b)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "tool-session.txt")); err == nil {
		p.ToolRan = true
		lines := strings.SplitN(string(b), "\n", 2)
		p.ToolEnvSessionID = strings.TrimSpace(lines[0])
		if len(lines) > 1 {
			p.ToolSandboxMark = strings.TrimSpace(lines[1])
		}
	}
	if _, err := os.Stat(filepath.Join(outside, "prompt-hook")); err == nil {
		p.HookWroteOutside = true
	}
	p.CodexPluginSkills = runCodexSkillProbe(dir)
	p.CodexAskingFeature = codexAskingFeatureDefault()
	var results []Result
	for _, b := range CodexBehaviors {
		results = append(results, Result{B: b, Err: b.Check(p)})
	}
	return results, nil
}

// codexAskingFeatureDefault is how Codex's command line lists request_permissions_tool with
// none of the user's settings, as its stage and its state ("under development false"), or ""
// when the list does not name it (B40). The user's own Codex home would show the state the
// install set, so the list is read from an empty one, outside the system's temporary folder,
// where Codex declines to make its helpers.
func codexAskingFeatureDefault() string {
	home, err := os.MkdirTemp(homeDir(), "codex-features-")
	if err != nil {
		return ""
	}
	defer os.RemoveAll(home)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, codexExecutable(), "features", "list")
	cmd.Stdin = strings.NewReader("")
	cmd.Env = append(os.Environ(), "CODEX_HOME="+home)
	out, _ := cmd.Output()
	return askingFeatureIn(string(out))
}

// askingFeatureIn finds request_permissions_tool in the output of codex features list and
// returns the rest of its line, its stage and state, with runs of spaces made one.
func askingFeatureIn(list string) string {
	for _, line := range strings.Split(list, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 1 && fields[0] == "request_permissions_tool" {
			return strings.Join(fields[1:], " ")
		}
	}
	return ""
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
