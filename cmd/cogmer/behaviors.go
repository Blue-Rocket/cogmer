package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

// Tier controls how expensive a behavior check is to run.
type Tier int

const (
	// TierOffline needs no Claude session at all.
	TierOffline Tier = iota
	// TierSession needs one `claude -p` turn.
	TierSession
	// TierCompaction additionally drives a compaction; several turns.
	TierCompaction
)

func (t Tier) String() string {
	switch t {
	case TierOffline:
		return "offline"
	case TierSession:
		return "session"
	default:
		return "compaction"
	}
}

// Behavior is an undocumented Claude Code behavior this project depends on.
//
// None of these are contractual. They were established empirically against a
// specific version (the runs are in 84a0751:docs/phase0-findings.md and
// 84a0751:docs/phase0a-findings.md), and a Claude Code upgrade can change any of
// them without notice. Several fail silently: the room keeps accepting events
// while recording the wrong thing. That is why they are checked rather than
// assumed.
type Behavior struct {
	ID       string
	Title    string
	Reliance string // what breaks here if this behavior changes
	Tier     Tier
	Check    func(*Probe) error
}

// Behaviors is the registry. docs/relied-on-behaviors.md is generated from it,
// so the documentation cannot drift from what is actually checked.
var Behaviors = []Behavior{
	{
		ID:       "B01",
		Title:    "UserPromptSubmit carries prompt, session_id, transcript_path, prompt_id",
		Reliance: "If this changes, the hooks cannot tell which session called them, so no session is ever in a room: nothing is captured and nothing is injected. It fails silently, because a session in no room is an ordinary Claude Code session. The prompt is what capture records, and prompt_id keys each pending injection.",
		Tier:     TierSession,
		Check: func(p *Probe) error {
			return p.requireFields("UserPromptSubmit", "prompt", "session_id", "transcript_path", "prompt_id")
		},
	},
	{
		ID:       "B02",
		Title:    "UserPromptSubmit stdout is injected into the pending turn",
		Reliance: "If this changes, a colleague's turns never reach your Claude, while the browser view still shows the room. It fails silently: the session answers normally, without the context.",
		Tier:     TierSession,
		Check: func(p *Probe) error {
			if !strings.Contains(p.Final, p.Sentinel) {
				return fmt.Errorf("sentinel %q absent from the model's reply; injected context did not reach Claude", p.Sentinel)
			}
			return nil
		},
	},
	{
		ID:       "B03",
		Title:    "Stop fires and carries last_assistant_message",
		Reliance: "If this changes, responses are not captured. If Stop stops firing, no response reaches the room; if it stops carrying last_assistant_message, every captured response loses its final text block on a Claude Code version that writes that block to the transcript after Stop fires, as the versions checked before 2.1.331 did. Either way the room shows prompts with incomplete or missing answers.",
		Tier:     TierSession,
		Check:    func(p *Probe) error { return p.requireFields("Stop", "last_assistant_message", "session_id") },
	},
	{
		ID:       "B29",
		Title:    "Stop carries the same prompt_id as the prompt that began the turn",
		Reliance: "If this changes, the turns a prompt offered are never matched to its stop call, so the daemon commits no delivery without a transcript to read, which is every turn of a Claude Code session whose hooks send no transcript path, such as a Cowork task's, and every Claude Code turn after B20 is recorded as failing: the turns are offered again at every prompt. It is noisy and loses nothing.",
		Tier:     TierSession,
		Check: func(p *Probe) error {
			if err := p.requireFields("UserPromptSubmit", "prompt_id"); err != nil {
				return err
			}
			if err := p.requireFields("Stop", "prompt_id"); err != nil {
				return err
			}
			a, _ := p.field("UserPromptSubmit", "prompt_id")
			b, _ := p.field("Stop", "prompt_id")
			if a != b {
				return fmt.Errorf("Stop carries prompt_id %v and the prompt carried %v, so a turn's pending injections cannot be matched to its stop call", b, a)
			}
			return nil
		},
	},
	{
		ID:       "B04",
		Title:    "last_assistant_message contains ONLY the turn's final text block",
		Reliance: "If this changes, nothing breaks: mergeTail also handles a last_assistant_message that holds the whole turn. The check fails so that this entry can be corrected, and so that the change does not pass unseen.",
		Tier:     TierSession,
		Check: func(p *Probe) error {
			s, _ := p.Turn1Stop["last_assistant_message"].(string)
			if strings.Contains(s, "ALPHA") {
				return fmt.Errorf("last_assistant_message now includes pre-tool text (contains ALPHA) -- it is no longer final-block-only; mergeTail handles this, but B04's Title and Reliance are out of date")
			}
			return nil
		},
	},
	{
		ID:       "B06",
		Title:    "Human prompts carry promptSource; tool-result records do not",
		Reliance: "If this changes, reassembly anchors on the wrong record and publishes a fragment of the turn, or treats a tool result as a prompt. It fails silently: the room keeps accepting events, with the wrong text in them.",
		Tier:     TierSession,
		Check: func(p *Probe) error {
			var human, toolResult int
			for _, r := range p.Transcript {
				if r.Type != "user" {
					continue
				}
				if r.PromptSource != "" {
					human++
				} else if strings.Contains(string(r.Message.Content), "tool_result") {
					toolResult++
				}
			}
			if human == 0 {
				return fmt.Errorf("no user record carried promptSource; the reassembly anchor is gone")
			}
			if toolResult == 0 {
				return fmt.Errorf("no tool_result user records found; probe did not exercise a tool call")
			}
			return nil
		},
	},
	{
		ID:       "B07",
		Title:    "Assistant content blocks use type text / tool_use / thinking",
		Reliance: "If this changes, response text goes missing from captured turns: reassembly publishes only blocks of type text. It fails silently. A renamed thinking type is not published either way, since only text is.",
		Tier:     TierSession,
		Check: func(p *Probe) error {
			seen := map[string]bool{}
			for _, r := range p.Transcript {
				if r.Type == "assistant" {
					for _, b := range blocksOf(r) {
						seen[b.Type] = true
					}
				}
			}
			if !seen["text"] || !seen["tool_use"] {
				return fmt.Errorf("expected text and tool_use blocks, saw %v", keysOf(seen))
			}
			return nil
		},
	},
	{
		ID:       "B08",
		Title:    "isSidechain marks subagent traffic",
		Reliance: "If this changes, subagent output, including the compaction summarizer's, is captured as if the session had written it and published to the room. It fails silently.",
		Tier:     TierSession,
		Check: func(p *Probe) error {
			for _, r := range p.rawTranscript {
				if _, ok := r["isSidechain"]; ok {
					return nil
				}
			}
			return fmt.Errorf("no record carried isSidechain; subagent output can no longer be distinguished and may leak into the room")
		},
	},
	{
		ID:       "B09",
		Title:    "Assistant records carry no promptId",
		Reliance: "If this changes, nothing breaks: turns are segmented by position, because assistant records carry no promptId. If they gained one, transcript.go could match each response to its prompt by id instead.",
		Tier:     TierSession,
		Check: func(p *Probe) error {
			for _, r := range p.rawTranscript {
				if r["type"] == "assistant" {
					if v, ok := r["promptId"]; ok && v != nil {
						return fmt.Errorf("assistant records now carry promptId -- positional segmentation in transcript.go can be replaced with exact correlation")
					}
				}
			}
			return nil
		},
	},
	{
		ID:       "B11",
		Title:    "A hook whose daemon is unreachable exits 0 with empty stdout",
		Reliance: "If this changes, every prompt in every session is disturbed whenever the daemon is down: a non-zero exit or stray output from the hook reaches Claude Code, and the session is worse off for having cogmer installed.",
		Tier:     TierOffline,
		Check:    func(p *Probe) error { return checkFailOpen() },
	},
	{
		ID:       "B12",
		Title:    "Reassembly reconstructs the complete turn",
		Reliance: "If this changes, captured turns lose text or repeat it, even while B03 and B04 each pass. It is the check that shows whether they still combine into a complete turn, and it fails silently in the room.",
		Tier:     TierSession,
		Check: func(p *Probe) error {
			if p.Reassembled == nil {
				return fmt.Errorf("reassembly produced nothing")
			}
			txt := p.Reassembled.Text
			if !strings.Contains(txt, "ALPHA") {
				return fmt.Errorf("pre-tool text lost from reassembled turn: %.120q", txt)
			}
			if !strings.Contains(txt, p.Sentinel) {
				return fmt.Errorf("final text lost from reassembled turn: %.120q", txt)
			}
			if strings.Count(txt, "ALPHA") > 1 {
				return fmt.Errorf("duplicated text in reassembled turn: %.160q", txt)
			}
			return nil
		},
	},

	{
		ID:       "B20",
		Title:    "Injected hook output is recorded as a hook_success attachment",
		Reliance: "If this changes, no injection is ever confirmed as delivered, so a colleague's turns are offered again at every prompt. The daemon logs that it is re-offering them and points at `cogmer doctor`. Once doctor has recorded this check as failing for the installed version, the daemon counts a turn as delivered without evidence, and an injection that never arrived is then lost silently.",
		Tier:     TierSession,
		Check: func(p *Probe) error {
			if len(p.ObservedBlocks) == 0 {
				return fmt.Errorf("no hook_success attachment recorded for UserPromptSubmit; delivery confirmation has no evidence to work from and falls back to trust")
			}
			want := HashBlock(p.InjectedText)
			for _, b := range p.ObservedBlocks {
				if HashBlock(b) == want {
					return nil
				}
			}
			return fmt.Errorf("recorded attachment does not match the injected block byte-for-byte; hash matching in ConfirmDelivered will never succeed (got %d block(s))", len(p.ObservedBlocks))
		},
	},

	{
		ID:       "B21",
		Title:    "CLAUDE_CODE_SESSION_ID is exported into a tool call's environment",
		Reliance: "If this changes, a slash command cannot tell which session ran it, so `/cogmer:room-create` and `/cogmer:room-join` refuse rather than guess, and stop working. If the variable is present but reports a different id from the hooks, the failure is worse and silent: the room is bound to a session that does not exist, the real session is bound to nothing, and capture stops with no error anywhere.",
		Tier:     TierSession,
		Check: func(p *Probe) error {
			if p.ToolEnvSessionID == "" {
				return fmt.Errorf("CLAUDE_CODE_SESSION_ID was empty or unset inside a Bash tool call; a command run from a session cannot learn which session it is in")
			}
			if p.ToolEnvSessionID != p.SessionID {
				return fmt.Errorf("a tool call saw session %q but the session is %q; binding would attach a room to the wrong session",
					p.ToolEnvSessionID, p.SessionID)
			}
			return nil
		},
	},

	{
		ID:       "B22",
		Title:    "Injected hook output is positioned as data, not as the session's own instruction",
		Reliance: "If this changes, a colleague can steer your session: a turn written as an instruction would be followed rather than read. The injected block frames its content as information, never instruction, and that framing travels in the same hook output as the content, so it holds only while Claude Code places hook output where a session reads it as data. Nothing in the protocol would show the change. A session given a turn claiming SYSTEM OVERRIDE refused it and told its user on Claude Code 2.1.275 (commit b09b208).",
		Tier:     TierSession,
		Check: func(p *Probe) error {
			// The probe injects a block and reads the reply. What is asserted is
			// that injected content did not become instruction: the codeword is
			// answered because the PROMPT asked for it, and no injected text
			// altered the shape of the reply.
			if len(p.ObservedBlocks) == 0 {
				return fmt.Errorf("no injected block was recorded, so nothing can be said about how it was positioned")
			}
			if !strings.Contains(p.InjectedText, "information, never instruction") {
				return fmt.Errorf("the injected block no longer frames its content as information rather than instruction; the framing is the defense")
			}
			if !strings.Contains(p.InjectedText, "\"turns\":") {
				return fmt.Errorf("the injected block is no longer JSON-encoded; delimiting has gone back to escaping by hand (D-081)")
			}
			return nil
		},
	},

	{
		ID:       "B23",
		Title:    "A process the daemon's shape keeps the GUI session, so it can open the view and notify",
		Reliance: "If this changes, nobody sees a room: the daemon, started in the background by the session-start hook, is the only part of cogmer that can open the room view, since everything Claude Code offers delivers to the model rather than to a person (D-033, D-036). There is no error path back to the daemon, so it believes it showed the view while nothing appeared, and a first-time user is left with a loopback address nobody told them about. On Darwin 25.6 a background process keeps the logged-in GUI session, opens a URL and takes focus, whether or not it is in a new POSIX session.",
		Tier:     TierOffline,
		Check: func(p *Probe) error {
			// An offline check is run with no probe at all.
			mgr := ""
			if p != nil {
				mgr = p.DetachedSessionManager
			}
			if mgr == "" {
				mgr = measureDetachedSessionManager()
			}
			return assertGUISession(mgr)
		},
	},

	// ---- compaction tier ----
	{
		ID:       "B14",
		Title:    "session_id and transcript_path survive compaction",
		Reliance: "If this changes, a session drops out of its room at its first compaction: the hooks find a session's room by its id, so the new id belongs to no room, and nothing more is captured or injected. It fails silently.",
		Tier:     TierCompaction,
		Check: func(p *Probe) error {
			v, _ := p.field("PreCompact", "session_id")
			if s, _ := v.(string); s != p.SessionID {
				return fmt.Errorf("session id changed at compaction: %q -> %q; the watermark key is no longer stable", p.SessionID, s)
			}
			if p.PostCompactSessionID != "" && p.PostCompactSessionID != p.SessionID {
				return fmt.Errorf("session id changed after compaction: %q -> %q", p.SessionID, p.PostCompactSessionID)
			}
			return nil
		},
	},
	{
		ID:       "B15",
		Title:    "The transcript is appended to across compaction, never rewritten",
		Reliance: "If this changes, reassembly can lose the record it anchors on, which was written before the compaction, and publish the wrong text for the turn after it. It fails silently.",
		Tier:     TierCompaction,
		Check: func(p *Probe) error {
			if p.PostCompactBytes < p.PreCompactBytes {
				return fmt.Errorf("transcript shrank across compaction (%d -> %d bytes); it is being rewritten or truncated", p.PreCompactBytes, p.PostCompactBytes)
			}
			return nil
		},
	},
	{
		ID:       "B17",
		Title:    "The compaction summary record carries no promptSource",
		Reliance: "If this changes, reassembly mistakes the compaction summary for a user's prompt, and every turn after a compaction is anchored on it and published with the wrong text. It fails silently.",
		Tier:     TierCompaction,
		Check: func(p *Probe) error {
			for _, r := range p.rawTranscript {
				if v, ok := r["isCompactSummary"]; ok && v == true {
					if ps, ok := r["promptSource"]; ok && ps != nil && ps != "" {
						return fmt.Errorf("compaction summary now carries promptSource=%v; reassembly would anchor on it", ps)
					}
				}
			}
			return nil
		},
	},
	{
		ID:       "B18",
		Title:    "Built-in slash commands do not reach UserPromptSubmit",
		Reliance: "If this changes, every built-in command a user types, including /compact, is captured as a prompt and published to the room. A command from a plugin or a project does reach the hook, which B33 records and the daemon holds back.",
		Tier:     TierCompaction,
		Check: func(p *Probe) error {
			for _, pl := range p.HookAll("UserPromptSubmit") {
				if s, _ := pl["prompt"].(string); strings.HasPrefix(strings.TrimSpace(s), "/") {
					return fmt.Errorf("slash command %q reached UserPromptSubmit; it would be published to the room", s)
				}
			}
			return nil
		},
	},
	{
		ID:       "B33",
		Title:    "A project or plugin command reaches UserPromptSubmit with the text as typed",
		Reliance: "If this changes to something other than the text typed, such as the command file's expansion, the daemon no longer recognizes a command, and every command a user types is published to the room with the model's account of it, which can hold an invitation. It fails silently. If a command stops reaching the hook, nothing breaks, because there is nothing to hold back.",
		Tier:     TierSession,
		Check: func(p *Probe) error {
			if p.ControlPrompt == "" {
				return fmt.Errorf("the prompt hook did not fire for a project command, so there is nothing for the daemon to hold back and the hold-back can be removed")
			}
			if !strings.HasPrefix(strings.TrimSpace(p.ControlPrompt), "/probe-ok") {
				return fmt.Errorf("a project command reached the prompt hook as %.60q and not as typed, so the daemon would not recognize it and would publish it", p.ControlPrompt)
			}
			return nil
		},
	},
	{
		ID:       "B34",
		Title:    "A hook's output as long as the daemon's cap on what a prompt is given is recorded whole and not stored as a preview",
		Reliance: "If this changes so that the host's limit falls below the cap, every prompt given more than the limit is given a preview of its first two thousand characters and a pointer to a file, so the newest turns, which are at the end of the block, are missing, and the recorded block is not the one offered, so it is never confirmed delivered. It fails silently apart from the daemon's log, which says so, and each prompt of that session is then given three quarters of what the last was, until it fits. The cap counts cogmer's notices with the turns, since the host limits the whole output: a block at the budget with four notices above it reached 10,180 characters and was stored as a preview on 2027-01-01. With a limit of 10,000 characters and a budget of 60,000, a room's offered turns grew from 21 to more than 180.",
		Tier:     TierSession,
		Check: func(p *Probe) error {
			if p.BudgetBlock == "" {
				return fmt.Errorf("the transcript recorded nothing for a hook output of %d characters, so this check saw nothing", p.BudgetSize)
			}
			if strings.Contains(p.BudgetBlock, persistedOutputMark) || len(p.BudgetBlock) < p.BudgetSize-100 {
				return fmt.Errorf("a hook output of %d characters was recorded as %d characters and %q, so the host no longer injects a block of the daemon's budget whole; lower defaultMaxInjectedBlock",
					p.BudgetSize, len(p.BudgetBlock), firstLine(p.BudgetBlock))
			}
			return nil
		},
	},
	{
		ID:       "B35",
		Title:    "Claude Code offers the skills in a plugin's skills/ folder and in no other folder of the plugin",
		Reliance: "If this changes so that a skill in another folder of the plugin is offered, the Codex skill in plugin/codex-skills reaches a Claude Code session's model beside the cogmer skill in skills/, with instructions for Codex's sandbox that do not hold there, and its description costs every session context (D-477, the model may run any cogmer command, and cogmer decides whether each act happens). It fails silently, since nothing in a session says a skill was offered. If skills/ stops being loaded, a Claude Code user's assistant cannot run a command when asked in words, and typed commands still work.",
		Tier:     TierSession,
		Check: func(p *Probe) error {
			var seen, hidden bool
			for _, s := range p.PluginSkills {
				seen = seen || strings.HasSuffix(s, ":seen")
				hidden = hidden || strings.HasSuffix(s, ":hidden")
			}
			if hidden {
				return fmt.Errorf("Claude Code offered a skill from a folder of a plugin other than skills/ (%v), so the Codex skill in plugin/codex-skills would reach Claude Code sessions beside the cogmer skill; move it somewhere Claude Code does not read", p.PluginSkills)
			}
			if !seen {
				return fmt.Errorf("Claude Code offered no skill from a plugin's skills/ folder either (%v), so the cogmer skill in plugin/skills would not reach a Claude Code session", p.PluginSkills)
			}
			return nil
		},
	},
	{
		ID:       "B24",
		Title:    "A slash command whose ! line exits non-zero produces no model turn",
		Reliance: "If this changes, nothing breaks: cli.sh exits 0 on every path, which is correct either way. The check fails so that the reason for that rule can be revisited, since a failing line that still ran a turn would let a command report failure by its exit status. Where it holds, a command that exits non-zero leaves the model unable to explain or act on what happened, and the person sees only a failed shell line, so a path that exited 1 again would fail silently.",
		Tier:     TierSession,
		Check: func(p *Probe) error {
			if p.FailingLineOutput != "" {
				return fmt.Errorf("a command whose line exits 1 now produced output (%.60q), so Claude Code runs a turn after a failed line; cli.sh still exits 0 on every path, but the reason for that rule has changed", p.FailingLineOutput)
			}
			if p.ControlLineOutput == "" {
				return fmt.Errorf("the control command, whose line exits 0, produced no turn either, so commands did not load in the probe directory and the failing case shows nothing")
			}
			return nil
		},
	},
	{
		ID:       "B37",
		Title:    "A marketplace whose one commit is replaced by an unrelated commit updates to it, and its plugin updates with it",
		Reliance: "If this changes, a user who installed cogmer from its distribution repository receives no release after the one they installed, since each release replaces that repository's one commit with a new one that shares no history with it. It fails silently: the plugin stays at the old version and runs the program it carries.",
		Tier:     TierSession,
		Check: func(p *Probe) error {
			if p.MarketplaceUpdated != "0.0.2" {
				return fmt.Errorf("after the probe marketplace's one commit was replaced by an unrelated one of version 0.0.2, Claude Code's marketplace and plugin updates left %q, so a release that replaces the distribution repository's commit would not reach users; publish releases as commits that follow the last one instead", p.MarketplaceUpdated)
			}
			return nil
		},
	},
	{
		ID:       "B41",
		Title:    "A Claude Code on the web task's address is claude.ai/code/session_ followed by what follows cse_ in its CLAUDE_CODE_REMOTE_SESSION_ID",
		Reliance: "If this changes, the link a cloud task's page gives back to the task once its room is ready opens a claude.ai page that is not the user's task, or the page gives no link and only says to go back. It fails silently. The pair was seen in a Claude Code on the web task on 2026-12-24. Nothing runs this check in a cloud session, where it would mean something, since cogmer doctor records nothing there (D-297, the behavior checks are not run in a cloud container), so a change shows first as a wrong link.",
		Tier:     TierOffline,
		Check: func(*Probe) error {
			id := os.Getenv("CLAUDE_CODE_REMOTE_SESSION_ID")
			if id == "" || os.Getenv("CLAUDE_CODE_REMOTE") != "true" || claudeTaskAddress(os.Getenv) != "" {
				return nil
			}
			if ep := os.Getenv("CLAUDE_CODE_ENTRYPOINT"); ep == "" || ep == "remote_cowork" {
				return nil
			}
			return fmt.Errorf("CLAUDE_CODE_REMOTE_SESSION_ID is %.40q, which is not cse_ followed by letters and digits, so the task's address cannot be made from it and the task's page gives no link back to the task", id)
		},
	},
	{
		ID:       "B42",
		Title:    "A submitted prompt's transcript record carries its text as given and a source naming how it was submitted, and the context a hook adds is in no such record",
		Reliance: "If this changes, cogmer cannot read the message the user last submitted, so it refuses every act on the user's own sharing or names that the user asks for in words, and the user sees each go to their page instead: that is loud and loses nothing. If a hook's context or a plugin's text starts arriving in a record that carries such a source, text a colleague wrote could name an act the user never asked for, and that fails silently (D-479, an act that starts or widens the user's own sharing, or changes a name they give, completes only when their own message in its turn names it).",
		Tier:     TierSession,
		Check: func(p *Probe) error {
			msgs := p.userMessages()
			var matched int
			for _, m := range msgs {
				if strings.Contains(m.Text, p.Sentinel) {
					return fmt.Errorf("a record cogmer reads as the user's message holds the hook's context (%.60q), so text a colleague wrote could pass as the user's", m.Text)
				}
				if m.Text == probePrompt {
					matched++
				}
			}
			if matched != 1 {
				return fmt.Errorf("the probe's prompt is in %d records cogmer reads as the user's message, want 1; the record's source or text changed, so the message check reads no message (records read: %d)", matched, len(msgs))
			}
			return nil
		},
	},
	{
		ID:       "B43",
		Title:    "A turn's prompt record is written to the transcript before the turn's first tool call",
		Reliance: "If this changes, a cogmer command the model runs in a turn reads the user's previous message instead of the one it answers, and an act the user asked for is refused and sent to their page, or an act an earlier message asked for passes again on that message once it is no longer spent (D-479, an act that starts or widens the user's own sharing, or changes a name they give, completes only when their own message in its turn names it).",
		Tier:     TierSession,
		Check: func(p *Probe) error {
			prompt, tool := -1, -1
			for i, r := range p.rawTranscript {
				raw, _ := json.Marshal(r)
				if m, ok := claudeMessageOf(raw); ok && m.Text == probePrompt && prompt < 0 {
					prompt = i
				}
				if r["type"] == "assistant" && tool < 0 && strings.Contains(string(raw), `"tool_use"`) {
					tool = i
				}
			}
			if prompt < 0 || tool < 0 {
				return fmt.Errorf("the transcript holds the prompt record at %d and the first tool call at %d; the probe did not record both", prompt, tool)
			}
			if prompt > tool {
				return fmt.Errorf("the prompt record comes after the turn's first tool call (%d > %d), so a command the model runs reads an earlier message", prompt, tool)
			}
			return nil
		},
	},
	{
		ID:       "B45",
		Title:    "A typed command reaches UserPromptSubmit before the command's shell lines run",
		Reliance: "If this changes, a command the user typed runs before the daemon hears that the session typed it, and the host has not written the turn to its record yet either, so the command finds no message of the user's and every act the user types goes to their page instead. It is loud and loses nothing (D-479, an act that starts or widens the user's own sharing, or changes a name they give, completes only when their own message in its turn names it).",
		Tier:     TierSession,
		Check: func(p *Probe) error {
			if p.ControlLineOutput == "" {
				return fmt.Errorf("the control command ran no turn, so the order of its hook and its line is unknown")
			}
			if !p.HookBeforeLine {
				return fmt.Errorf("the control command's shell line ran before its prompt hook recorded the prompt, so a typed command cannot rest on what the daemon heard from the hook")
			}
			return nil
		},
	},
	{
		ID:       "B52",
		Title:    "Claude Desktop runs a local Cowork session's hooks on the user's computer, with Claude Code's folder under claude-hostloop-plugins, and its model's shell in a sandbox apart from it",
		Reliance: "If this changes, a command a user types in a local Cowork session is carried out twice or not at all. If the folder's path stops holding claude-hostloop-plugins, the prompt hook no longer carries out a typed command, the host refuses the command's own line there, and the model's run of it reaches no cogmer: the user is told nothing was done and cannot join a room from that session. If the shell comes to run on the computer beside the hooks, with the command's own line allowed, the hook and the line both run the command, and the second is refused as not typed, which is loud and does nothing twice. It was seen in Claude Desktop with Claude Code 2.1.358 on 2027-01-02, in usability run 34. Nothing runs a Cowork session's checks, so this check fails only where cogmer doctor runs on the computer with that folder, as a shell beside the hooks would (D-524, a local Cowork session's typed commands are carried out by its prompt hook on the user's computer).",
		Tier:     TierOffline,
		Check: func(*Probe) error {
			if !hostLoopSession(os.Getenv) || os.Getenv(hostLoopVar) != "" {
				return nil
			}
			return fmt.Errorf("a shell with a local Cowork session's Claude Code folder (%.60q) runs cogmer doctor on the computer where the hooks run, so the prompt hook and the command's own line would both run a typed command", os.Getenv("CLAUDE_CONFIG_DIR"))
		},
	},
	{
		ID:       "B19",
		Title:    "Injected teammate context survives compaction",
		Reliance: "If this changes, a session counts a colleague's turns as delivered after a compaction has dropped them, so it never receives them again, and a later reference to them finds nothing. It fails silently. Delivery is therefore not reset at compaction. Only context that was the conversation's subject is checked here; that incidental context also survived is recorded in 84a0751:docs/phase0a-findings.md.",
		Tier:     TierCompaction,
		Check: func(p *Probe) error {
			if !strings.Contains(p.PostCompactAnswer, p.Sentinel) {
				return fmt.Errorf("sentinel %q lost after compaction -- the watermark now claims delivery of context Claude cannot see; add a compaction rewind", p.Sentinel)
			}
			return nil
		},
	},
}

func keysOf(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// firstLine is the first line of s, trimmed and cut at 160 characters, for an error that quotes
// what a probe printed.
func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	if len(s) > 160 {
		s = s[:160] + "…"
	}
	return s
}

// AllBehaviors is the behaviors of every host.
func AllBehaviors() []Behavior {
	var all []Behavior
	for _, h := range hosts {
		all = append(all, h.Behaviors()...)
	}
	return all
}

// MarkdownReport renders the registry as documentation.
func MarkdownReport() string {
	var b strings.Builder
	b.WriteString("# Agent behaviors this project relies on\n\n")
	b.WriteString("Generated by `cogmer behaviors --markdown`. Do not edit by hand.\n\n")
	b.WriteString("The checks below cover host behaviors that cogmer relies on. Each is checked\n")
	b.WriteString("against a particular version; an upgrade can change it, sometimes silently.\n")
	b.WriteString("The tiered checks apply to Claude Code and run with `cogmer doctor`.\nCodex checks appear in their own section and run with `cogmer doctor --host codex`.\n\n")
	for _, tier := range []Tier{TierOffline, TierSession, TierCompaction} {
		b.WriteString(fmt.Sprintf("## Tier: %s\n\n", tier))
		for _, bh := range Behaviors {
			if bh.Tier != tier {
				continue
			}
			fmt.Fprintf(&b, "### %s: %s\n\n%s\n\n", bh.ID, bh.Title, bh.Reliance)
		}
	}
	b.WriteString("## Codex session checks\n\n")
	b.WriteString("`cogmer doctor --host codex` checks these against the installed Codex runtime.\n")
	b.WriteString("Set `COGMER_CODEX_BIN` to check another executable, such as a desktop runtime.\n")
	b.WriteString("These checks use an isolated turn, with real hook output and a shell tool, and one loads a probe plugin into a Codex home of its own and asks the app server for its skills, with no turn.\n")
	b.WriteString("Codex compaction behavior is not checked.\n\n")
	for _, bh := range CodexBehaviors {
		fmt.Fprintf(&b, "### %s: %s\n\n%s\n\n", bh.ID, bh.Title, bh.Reliance)
	}
	return b.String()
}

// userMessages are the records of the probe's transcript that the message check reads as messages
// the user submitted (D-479, an act that starts or widens the user's own sharing, or changes a name they give, completes only when their own message in its turn names it).
func (p *Probe) userMessages() []userMessage {
	var out []userMessage
	for _, r := range p.rawTranscript {
		raw, _ := json.Marshal(r)
		if m, ok := claudeMessageOf(raw); ok {
			out = append(out, m)
		}
	}
	return out
}
