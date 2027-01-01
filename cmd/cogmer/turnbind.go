package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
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
	actInvite: {"invite"}, actRevoke: {"remove", "revoke"}, actForget: {"forget"}, actCancelInvite: {"cancel-invite"},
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
	// Codex's code mode can keep the command line in a value with store() and run it from a later call
	// with load(), so the running call may name only the value, and Codex keeps the value from one turn
	// of the session to the next. Such a call is this command's when the latest store before it of a
	// value it loads, in its own turn or an earlier one, keeps a line of this command. What identifies
	// the call does not decide whose message counts: that is the message that began the running call's
	// own turn, as for any other call.
	var loads map[string]bool
	loadTurn := ""
	var loadMsg *userMessage
	for i := len(lines) - 1; i >= 0; i-- {
		if turn == "" && loads == nil && len(lines)-i > recentRecords {
			return userMessage{}, true, errNoPendingCall
		}
		var r rec
		if json.Unmarshal(lines[i], &r) != nil {
			continue
		}
		p := r.Payload
		if turn == "" {
			if r.Type == "event_msg" && p.Type == "task_started" && latestTurn == "" {
				latestTurn = p.TurnID
			}
			if loads != nil {
				// The running call's turn began here, with or without a message of the user's.
				if m, ok := codexMessageOf(lines[i]); ok && p.Metadata.TurnID == loadTurn && loadMsg == nil {
					loadMsg = &m
				}
				if r.Type == "event_msg" && p.Type == "task_started" && p.TurnID == loadTurn && loadMsg == nil {
					return userMessage{}, true, errors.New("the call's turn holds no message of the user's")
				}
			}
			if r.Type == "response_item" && (p.Type == "function_call_output" || p.Type == "custom_tool_call_output") {
				answered[p.CallID] = true
			}
			isCall := r.Type == "response_item" && (p.Type == "function_call" || p.Type == "custom_tool_call")
			if isCall && loads != nil && storesCommand(p.Arguments+" "+p.Input, loads, subs) {
				if loadMsg != nil {
					return *loadMsg, true, nil
				}
				turn = loadTurn
				continue
			}
			if isCall && loads != nil {
				// The latest store of a loaded value decides what it holds, so one that holds no line of
				// this command takes the value out of the search.
				for name := range storedValues(p.Arguments + " " + p.Input) {
					delete(loads, name)
				}
				if len(loads) == 0 {
					return userMessage{}, true, errNoPendingCall
				}
			}
			if isCall && !answered[p.CallID] && loads == nil && !runsCommand(p.Arguments+" "+p.Input, subs) {
				if vs := loadedValues(p.Arguments + " " + p.Input); len(vs) > 0 && p.Metadata.TurnID != "" {
					loads, loadTurn = vs, p.Metadata.TurnID
					if latestTurn != "" && latestTurn != loadTurn {
						return userMessage{}, true, errNoPendingCall
					}
				}
			}
			if isCall && !answered[p.CallID] && loads == nil && runsCommand(p.Arguments+" "+p.Input, subs) {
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

// loadedValuePattern and storedValuePattern find the values a script of Codex's code mode reads with
// load(), by name, and keeps with store(), by name and the literal string it keeps. storedNamePattern
// finds a value kept from a variable, as in store('cmd',cmd), and assignedPattern the literal string a
// variable of the same script was given, as in let cmd=`...`.
var (
	loadedValuePattern = regexp.MustCompile(`(?:^|[^.\w])load\(\s*['"\x60]([^'"\x60]+)['"\x60]\s*\)`)
	storedValuePattern = regexp.MustCompile(`(?:^|[^.\w])store\(\s*['"\x60]([^'"\x60]+)['"\x60]\s*,\s*(\x60[^\x60]*\x60|'[^']*'|"[^"]*")`)
	storedNamePattern  = regexp.MustCompile(`(?:^|[^.\w])store\(\s*['"\x60]([^'"\x60]+)['"\x60]\s*,\s*([A-Za-z_$][\w$]*)\s*\)`)
	assignedPattern    = regexp.MustCompile(`(?:^|[^.\w$])(?:let|const|var)\s+([A-Za-z_$][\w$]*)\s*=\s*(\x60[^\x60]*\x60|'[^']*'|"[^"]*")`)
)

// loadedValues is the names of the values script reads with load().
func loadedValues(script string) map[string]bool {
	var out map[string]bool
	for _, m := range loadedValuePattern.FindAllStringSubmatch(script, -1) {
		if out == nil {
			out = map[string]bool{}
		}
		out[m[1]] = true
	}
	return out
}

// storedValues is each value script keeps with store(), by name: a literal string, or the literal string
// the script gave the variable it keeps, the last kept under a name counting.
func storedValues(script string) map[string]string {
	out := map[string]string{}
	assigned := map[string]string{}
	for _, m := range assignedPattern.FindAllStringSubmatch(script, -1) {
		assigned[m[1]] = m[2]
	}
	for _, m := range storedNamePattern.FindAllStringSubmatch(script, -1) {
		// A variable given no literal string in this script keeps something cogmer cannot read, which
		// holds no line of a command as far as the search goes.
		out[m[1]] = assigned[m[2]]
	}
	for _, m := range storedValuePattern.FindAllStringSubmatch(script, -1) {
		out[m[1]] = m[2]
	}
	return out
}

// storesCommand reports whether script keeps, under one of names, a literal string that holds a line
// of one of subs.
func storesCommand(script string, names map[string]bool, subs []string) bool {
	for name, v := range storedValues(script) {
		if names[name] && runsCommand(v, subs) {
			return true
		}
	}
	return false
}

// --- a command the user typed, as the daemon heard it ---

// typedTTL bounds how long the daemon's word that a session typed a command stands: its shell lines
// run at once.
const typedTTL = 2 * time.Minute

// typedPrompt is a command a session's user typed, as the prompt hook handed it to the daemon.
type typedPrompt struct {
	Command string
	Args    string
	ArgList []string
	// Rest is what the user typed after the command's name on its first line, as typed.
	Rest     string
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
	d.typed[session] = typedPrompt{Command: cmd.name, Args: strings.Join(cmd.args, " "), ArgList: cmd.args, Rest: typedRest(prompt, cmd.name), PromptID: promptID, At: time.Now()}
}

// forgetTyped drops what session typed, once its turn is over or another prompt began.
func (d *Daemon) forgetTyped(session string) {
	d.typedMu.Lock()
	defer d.typedMu.Unlock()
	delete(d.typed, session)
	delete(d.typedTaken, session)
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
	if d.typedTaken == nil {
		d.typedTaken = map[string]typedPrompt{}
	}
	for k, v := range d.typedTaken {
		if time.Since(v.At) > typedTTL {
			delete(d.typedTaken, k)
		}
	}
	d.typedTaken[req.Session] = t
	return map[string]any{"typed": true, "id": msg.ID, "command": t.Command, "args": t.Args}
}

// message is the typed command as the message check reads it, named by the prompt's identifier, which
// the host's record of the same message carries too, so that one message completes one act whichever
// way it is read.
func (t typedPrompt) message() userMessage {
	return userMessage{ID: "claude:prompt:" + t.PromptID, Text: strings.TrimSpace("/cogmer:" + t.Command + " " + t.Args), Command: t.Command}
}

// typedArgsRequest asks what a session's user typed after a command.
type typedArgsRequest struct {
	Session string `json:"session"`
}

// typedArgs answers what session's user typed after the command they typed last, while it stands,
// and spends nothing. A command file passes no argument through its shell line, so that no shell
// reads text the user pasted, such as a link a colleague sent, and the command takes its arguments
// from here instead: the prompt hook hands the daemon the command as typed before the command's
// shell line runs (B33; B45), split on white space and never read by a shell.
func (d *Daemon) typedArgs(req typedArgsRequest) map[string]any {
	d.typedMu.Lock()
	defer d.typedMu.Unlock()
	t, ok := d.typed[req.Session]
	if !ok || time.Since(t.At) > typedTTL {
		return map[string]any{"typed": false}
	}
	args := t.ArgList
	if args == nil {
		args = []string{}
	}
	return map[string]any{"typed": true, "command": t.Command, "args": args, "rest": t.Rest}
}

// typedRest is what prompt holds after the command named name on its first line, with the white
// space around it removed.
func typedRest(prompt, name string) string {
	text := strings.TrimSpace(withoutHostReminders(prompt))
	if i := strings.IndexAny(text, "\r\n"); i >= 0 {
		text = text[:i]
	}
	if i := strings.Index(text, name); i >= 0 {
		return strings.TrimSpace(text[i+len(name):])
	}
	return ""
}

// handleTypedArgs is typedArgs for a command.
func (d *Daemon) handleTypedArgs(w http.ResponseWriter, r *http.Request) {
	var req typedArgsRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	writeJSON(w, d.typedArgs(req))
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

// --- the message check as the daemon makes it ---

// askedInTurn reports whether the user's message in the turn in which session sid runs a call of
// act's command asks for act, naming each of names, as the daemon reads it from the host's own
// record, and whether that message has completed no other act. It spends nothing: the command's own
// check spends the message. The daemon makes it for itself, so that a request cannot tell the daemon
// that the user asked (D-482, a request the user's message did not make is put to the user as a
// question whose safe answer is the easier one). A command a Claude Code user typed, which the host
// records only after the command's shell lines run, counts while the daemon holds what the prompt hook
// handed it.
func (d *Daemon) askedInTurn(sid, act string, names []string) bool {
	_, ok := d.askedMessage(sid, act, names)
	return ok
}

// askedMessage is askedInTurn with the message it read.
func (d *Daemon) askedMessage(sid, act string, names []string) (userMessage, bool) {
	if sid == "" {
		return userMessage{}, false
	}
	name := "claude"
	if strings.HasPrefix(sid, "codex:") {
		name = "codex"
	}
	h, ok := hostByName(name)
	if !ok {
		return userMessage{}, false
	}
	msg, err := turnMessage(h, sid, actSubcommands[act], os.Getenv)
	if err != nil && name == "claude" {
		msg, err = d.typedFor(sid, act, names)
	}
	if err != nil || !askedFor(msg, act, names...) {
		return userMessage{}, false
	}
	return msg, d.members.spentOnlyFor(sid, msg.ID, act)
}

// linkMessageTTL bounds how long the daemon remembers that a message made an invitation link: a
// message asks for nothing once its turn has ended.
const linkMessageTTL = 24 * time.Hour

// useLinkMessage records that the message msgID of session sid made an invitation link, and reports
// false when it already had, so that one message makes at most one link.
func (d *Daemon) useLinkMessage(sid, msgID string) bool {
	d.typedMu.Lock()
	defer d.typedMu.Unlock()
	if d.linkMessages == nil {
		d.linkMessages = map[string]time.Time{}
	}
	for k, at := range d.linkMessages {
		if time.Since(at) > linkMessageTTL {
			delete(d.linkMessages, k)
		}
	}
	key := sid + "\x00" + msgID
	if _, used := d.linkMessages[key]; used {
		return false
	}
	d.linkMessages[key] = time.Now()
	return true
}

// typedFor is the command session sid's user just typed for act, naming names, as the prompt hook
// handed it, whether or not a command's check has taken it, without taking it.
func (d *Daemon) typedFor(sid, act string, names []string) (userMessage, error) {
	d.typedMu.Lock()
	defer d.typedMu.Unlock()
	for _, held := range []map[string]typedPrompt{d.typed, d.typedTaken} {
		if t, ok := held[sid]; ok && time.Since(t.At) <= typedTTL && askedFor(t.message(), act, names...) {
			return t.message(), nil
		}
	}
	return userMessage{}, errNoUserMessage
}
