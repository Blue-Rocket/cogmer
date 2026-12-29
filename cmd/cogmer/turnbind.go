package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
)

// --- binding the user's message to the command's own turn ---
//
// A command takes the user's message only from the turn it runs in, of the session whose host record
// shows it running (D-479, an act that starts or widens the user's own sharing, or changes a name they give, completes only when their own message in its turn names it). When the model runs a command, the host records the tool
// call before the command runs (B43), so the session's record holds that call, still waiting for its
// result, after the message that began the turn. A session identifier the model sets for its command
// names a session whose record holds no such call, and a message from an earlier turn is separated
// from the call by the end of that turn. When the user types a command, its shell lines run before
// the host writes the turn to its record, and after the prompt hook hands the daemon the command
// (B45), so the daemon's word that the session just typed it stands for the record.

// recentRecords bounds how far back a running call of the command is looked for: the host writes the
// call just before the command runs, and only a few records, such as progress notes, come after it.
const recentRecords = 400

// errNoPendingCall is a session whose record holds no tool call of this command still running.
var errNoPendingCall = errors.New("no call of this command is running in this session's record")

// actSubcommands are the program's subcommands that carry out each act, one of which the tool call
// that runs the command names.
var actSubcommands = map[string][]string{
	actCreate: {"create"}, actJoin: {"join"}, actResume: {"resume"}, actLeave: {"leave"},
	actRename: {"rename"}, actName: {"name"}, actLink: {"join", "pair", "link"},
	actInvite: {"invite"}, actRevoke: {"revoke"}, actForget: {"forget"},
}

// runsCommand reports whether a shell command line runs cogmer with one of subs: a word naming cogmer's
// program or one of its command scripts, followed by the subcommand.
func runsCommand(line string, subs []string) bool {
	words := strings.Fields(strings.NewReplacer("'", " ", `"`, " ", ";", " ", "&", " ", "|", " ", "(", " ", ")", " ").Replace(line))
	for i := 0; i+1 < len(words); i++ {
		base := words[i]
		if j := strings.LastIndexAny(base, "/\\"); j >= 0 {
			base = base[j+1:]
		}
		if base != "cli.sh" && base != "codex-cli.sh" && base != "cogmer" {
			continue
		}
		for _, s := range subs {
			if words[i+1] == s {
				return true
			}
		}
	}
	return false
}

// turnMessage is the message that began the turn in which this command runs, in session sid of host
// h, read from the host's own record: the turn must hold a call of this command that is still
// running, and nothing between the message and the call may end the turn or begin another.
func turnMessage(h Host, sid string, subs []string, getenv func(string) string) (userMessage, error) {
	if h == nil || sid == "" {
		return userMessage{}, errNoUserMessage
	}
	var path string
	var err error
	var scan func([][]byte) (userMessage, bool, error)
	switch h.Name() {
	case "claude":
		path, err = claudeTranscriptOf(sid, getenv)
		scan = func(lines [][]byte) (userMessage, bool, error) { return claudeTurnMessage(lines, subs) }
	case "codex":
		path, err = codexRolloutOf(strings.TrimPrefix(sid, "codex:"), getenv)
		scan = func(lines [][]byte) (userMessage, bool, error) { return codexTurnMessage(lines, subs) }
	default:
		return userMessage{}, errNoUserMessage
	}
	if err != nil {
		return userMessage{}, err
	}
	return scanTail(path, scan)
}

// scanTail hands scan the last lines of the record at path, in order, in a window that grows until
// scan is done or the window holds the whole record.
func scanTail(path string, scan func([][]byte) (userMessage, bool, error)) (userMessage, error) {
	f, err := openTranscript(path)
	if err != nil {
		return userMessage{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return userMessage{}, err
	}
	size := fi.Size()
	for window := int64(4 << 20); ; window *= 4 {
		start := size - window
		if start < 0 {
			start = 0
		}
		buf := make([]byte, size-start)
		if _, err := f.ReadAt(buf, start); err != nil && !errors.Is(err, io.EOF) {
			return userMessage{}, err
		}
		all := bytes.Split(buf, []byte("\n"))
		if start > 0 {
			all = all[1:]
		}
		var lines [][]byte
		for _, l := range all {
			if l = bytes.TrimSpace(l); len(l) > 0 {
				lines = append(lines, l)
			}
		}
		msg, done, err := scan(lines)
		if done {
			return msg, err
		}
		if start == 0 {
			return userMessage{}, errNoPendingCall
		}
	}
}

// claudeTurnMessage reads lines, the end of a Claude Code transcript in order, for the turn message:
// done is false while more of the record has to be read.
func claudeTurnMessage(lines [][]byte, subs []string) (msg userMessage, done bool, err error) {
	type rec struct {
		Type         string `json:"type"`
		IsSidechain  bool   `json:"isSidechain"`
		PromptSource string `json:"promptSource"`
		Message      struct {
			StopReason string          `json:"stop_reason"`
			Content    json.RawMessage `json:"content"`
		} `json:"message"`
	}
	type block struct {
		Type      string          `json:"type"`
		ID        string          `json:"id"`
		ToolUseID string          `json:"tool_use_id"`
		Input     json.RawMessage `json:"input"`
	}
	answered := map[string]bool{}
	call := -1
	for i := len(lines) - 1; i >= 0; i-- {
		if call < 0 && len(lines)-i > recentRecords {
			return userMessage{}, true, errNoPendingCall
		}
		var r rec
		if json.Unmarshal(lines[i], &r) != nil || r.IsSidechain {
			continue
		}
		if call < 0 {
			// Anything that ends a turn or begins one, recorded after the call this command is looking
			// for, means that call is from an earlier turn.
			if (r.Type == "assistant" && r.Message.StopReason == "end_turn") || (r.Type == "user" && r.PromptSource != "") {
				return userMessage{}, true, errNoPendingCall
			}
			if _, ok := claudeMessageOf(lines[i]); ok {
				return userMessage{}, true, errNoPendingCall
			}
			// A message's content is a string or a list of blocks, of which only a list holds calls.
			var blocks []block
			_ = json.Unmarshal(r.Message.Content, &blocks)
			for _, c := range blocks {
				if c.Type == "tool_result" {
					answered[c.ToolUseID] = true
				}
				if r.Type == "assistant" && c.Type == "tool_use" && !answered[c.ID] {
					var in struct {
						Command string `json:"command"`
					}
					if json.Unmarshal(c.Input, &in) == nil && runsCommand(in.Command, subs) {
						call = i
					}
				}
			}
			continue
		}
		if r.Type == "assistant" && r.Message.StopReason == "end_turn" {
			return userMessage{}, true, errors.New("the turn the message began has ended")
		}
		if r.Type == "user" && r.PromptSource != "" {
			if m, ok := claudeMessageOf(lines[i]); ok {
				return m, true, nil
			}
			return userMessage{}, true, errors.New("a message that is not the user's began this turn")
		}
		if m, ok := claudeMessageOf(lines[i]); ok {
			return m, true, nil
		}
	}
	return userMessage{}, false, nil
}

// codexTurnMessage reads lines, the end of a Codex rollout in order, for the turn message: the latest
// shell call naming this command that has no output yet, and the user's message of the same turn.
func codexTurnMessage(lines [][]byte, subs []string) (msg userMessage, done bool, err error) {
	type rec struct {
		Type    string `json:"type"`
		Payload struct {
			Type      string `json:"type"`
			CallID    string `json:"call_id"`
			Arguments string `json:"arguments"`
			Input     string `json:"input"`
			TurnID    string `json:"turn_id"`
			Metadata  struct {
				TurnID string `json:"turn_id"`
			} `json:"internal_chat_message_metadata_passthrough"`
		} `json:"payload"`
	}
	answered := map[string]bool{}
	turn, latestTurn := "", ""
	for i := len(lines) - 1; i >= 0; i-- {
		if turn == "" && len(lines)-i > recentRecords {
			return userMessage{}, true, errNoPendingCall
		}
		var r rec
		if json.Unmarshal(lines[i], &r) != nil {
			continue
		}
		p := r.Payload
		if turn == "" {
			if r.Type == "event_msg" && p.Type == "task_started" {
				latestTurn = p.TurnID
			}
			if r.Type == "response_item" && (p.Type == "function_call_output" || p.Type == "custom_tool_call_output") {
				answered[p.CallID] = true
			}
			if r.Type == "response_item" && (p.Type == "function_call" || p.Type == "custom_tool_call") && !answered[p.CallID] &&
				runsCommand(p.Arguments+" "+p.Input, subs) {
				turn = p.Metadata.TurnID
				if turn == "" {
					return userMessage{}, true, errors.New("the call names no turn")
				}
				if latestTurn != "" && latestTurn != turn {
					return userMessage{}, true, errNoPendingCall
				}
			}
			continue
		}
		if r.Type == "event_msg" && p.Type == "task_started" && p.TurnID != "" && p.TurnID != turn {
			return userMessage{}, true, errors.New("the call's turn holds no message of the user's")
		}
		if m, ok := codexMessageOf(lines[i]); ok {
			if p.Metadata.TurnID != turn {
				return userMessage{}, true, errors.New("the user's message is of another turn")
			}
			return m, true, nil
		}
	}
	return userMessage{}, false, nil
}

// --- a command the user typed, as the daemon heard it ---

// typedTTL bounds how long the daemon's word that a session typed a command stands: its shell lines
// run at once.
const typedTTL = 2 * time.Minute

// typedPrompt is a command a session's user typed, as the prompt hook handed it to the daemon.
type typedPrompt struct {
	Command  string
	Args     string
	PromptID string
	At       time.Time
}

// noteTyped records that session typed cmd, from the prompt hook.
func (d *Daemon) noteTyped(session, promptID, prompt string, cmd typedCommand) {
	d.typedMu.Lock()
	defer d.typedMu.Unlock()
	if d.typed == nil {
		d.typed = map[string]typedPrompt{}
	}
	for k, v := range d.typed {
		if time.Since(v.At) > typedTTL {
			delete(d.typed, k)
		}
	}
	d.typed[session] = typedPrompt{Command: cmd.name, Args: strings.Join(cmd.args, " "), PromptID: promptID, At: time.Now()}
}

// forgetTyped drops what session typed, once its turn is over or another prompt began.
func (d *Daemon) forgetTyped(session string) {
	d.typedMu.Lock()
	defer d.typedMu.Unlock()
	delete(d.typed, session)
}

// typedRequest asks whether a session just typed one of commands.
type typedRequest struct {
	Session string   `json:"session"`
	Act     string   `json:"act"`
	Names   []string `json:"names,omitempty"`
}

// takeTyped answers, once, whether the session just typed one of the commands, with the command and
// its arguments, and forgets it, so that a typed command completes one act.
func (d *Daemon) takeTyped(req typedRequest) map[string]any {
	d.typedMu.Lock()
	defer d.typedMu.Unlock()
	t, ok := d.typed[req.Session]
	if !ok || time.Since(t.At) > typedTTL {
		return map[string]any{"typed": false}
	}
	// It is taken only by the act it asks for, naming what that act names, so that a command another
	// session runs cannot use it up.
	msg := t.message()
	if !askedFor(msg, req.Act, req.Names...) {
		return map[string]any{"typed": false}
	}
	delete(d.typed, req.Session)
	return map[string]any{"typed": true, "id": msg.ID, "command": t.Command, "args": t.Args}
}

// message is the typed command as the message check reads it, named by the prompt's identifier, which
// the host's record of the same message carries too, so that one message completes one act whichever
// way it is read.
func (t typedPrompt) message() userMessage {
	return userMessage{ID: "claude:prompt:" + t.PromptID, Text: strings.TrimSpace("/cogmer:" + t.Command + " " + t.Args), Command: t.Command}
}

// handleTyped is takeTyped for a command.
func (d *Daemon) handleTyped(w http.ResponseWriter, r *http.Request) {
	var req typedRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	writeJSON(w, d.takeTyped(req))
}
