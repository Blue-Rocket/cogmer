package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
)

// --- whether the user's own message asked for an act ---
//
// A session's model may run any cogmer command (D-477, the model may run any cogmer command, and
// cogmer decides whether each act happens). An act that starts or widens the user's own sharing, or
// changes a name they give, completes only when the message that began the command's turn names what
// the act names, and a message completes at most one such act (D-479, an act that starts or widens the user's own sharing, or changes a name they give, completes only when their own message in its turn names it). The message is read from the host's
// own record of the session, never from what the model was given or what cogmer was handed, so text
// a colleague wrote in the room cannot supply it.

// Acts the message check governs, each with the command a user types for it.
const (
	actCreate = "create"
	actJoin   = "join"
	actResume = "resume"
	actLeave  = "leave"
	actRename = "rename"
	actName   = "name"
	actLink   = "link"
	actInvite = "invite"
	actRevoke = "revoke"
	actForget = "forget"
	// actCancelInvite cancels an invitation by link the user made, which narrows who may join and so
	// widens nothing. The command completes it on the user's own message as a name they give does; the
	// room page's Cancel, which any program on the computer can also press, cancels without it, which
	// loses an invitation and admits nobody (D-087, the local API requires a header that a web page
	// cannot send).
	actCancelInvite = "cancel-invite"
	// actAck acknowledges a newcomer to an enclave, which sends them the user's turns held back from
	// them (D-377, in an enclave a guest's turns are held from a newcomer until the guest acknowledges
	// them). Only a click on a page asks for it, and only the passkey completes it, since it widens who
	// reads the room (D-478, an act that changes who may read a room or whom the user knows completes
	// only on the user's passkey or a colleague's own act).
	actAck = "ack"
)

// actCommands are the commands, without the host's prefix, that ask for each act when the user
// types them.
var actCommands = map[string][]string{
	actCreate:       {"room-create"},
	actJoin:         {"room-join"},
	actResume:       {"room-resume"},
	actLeave:        {"room-leave"},
	actRename:       {"peer-rename"},
	actName:         {"self-name"},
	actLink:         {"room-join", "peer-pair"},
	actInvite:       {"room-invite"},
	actRevoke:       {"room-remove", "room-revoke"},
	actForget:       {"peer-forget"},
	actCancelInvite: {"room-cancel-invite"},
}

// commandNames are the commands a user types, without the host's prefix, which are those of the
// plugin's command files (TestEveryCommandFileIsAKnownCommandName). A prompt that begins with the
// prefix and any other word, such as a Codex user's "$cogmer add Sam", is the user's own words.
var commandNames = map[string]bool{
	"start": true, "self-status": true, "self-machines": true, "self-name": true, "self-stop": true,
	"self-restart": true, "self-doctor": true, "peer-list": true, "peer-pair": true, "peer-rename": true,
	"peer-forget": true, "room-create": true, "room-join": true, "room-leave": true, "room-pause": true,
	"room-resume": true, "room-list": true, "room-status": true, "room-log": true, "room-invite": true,
	"room-remove": true, "room-revoke": true, "room-conflicts": true, "room-cancel-invite": true,
}

// actPhrases are the words that ask for an act that names nothing, in the user's own message.
// They are listed in the skill's description too, so that a user can find them. The list only
// rules out a coincidence: room content cannot write into the user's message at all.
var actPhrases = map[string][]string{
	actCreate: {"create a room", "create room", "create a new room", "make a room", "make a new room", "new room",
		"start a room", "start a new room", "set up a room", "open a room"},
	actResume: {"resume sharing", "resume the room", "start sharing again", "share again", "unpause"},
	actLeave:  {"leave the room", "leave this room", "leave room"},
}

// userMessage is the message the user last submitted in a session, as the host recorded it.
type userMessage struct {
	// ID names the record, so that a message completes at most one act.
	ID string
	// Text is what the user submitted, or the command and its arguments when they typed one.
	Text string
	// Command is the command the user typed, without the host's prefix, or empty.
	Command string
}

// errNoUserMessage is a session whose host record holds no message of the user's that cogmer can
// read, which the check treats as a message that asked for nothing.
var errNoUserMessage = errors.New("no message of the user's was found in the host's record of this session")

// sessionIDForm is what a host's session identifier looks like, so that it can be put into a file
// name without naming any other file.
var sessionIDForm = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

// latestUserMessage reads the message the user last submitted in the session sid of host h, from
// the host's own record of the session.
func latestUserMessage(h Host, sid string, getenv func(string) string) (userMessage, error) {
	if h == nil || sid == "" {
		return userMessage{}, errNoUserMessage
	}
	switch h.Name() {
	case "claude":
		return claudeUserMessage(sid, getenv)
	case "codex":
		return codexUserMessage(strings.TrimPrefix(sid, "codex:"), getenv)
	}
	return userMessage{}, errNoUserMessage
}

// hostDirsFile is where the daemon records, from its own environment as the host started it, the
// folders Claude Code and Codex keep their state in, so that a command reads the host's record of the
// user's message from there and not from a folder its own environment names, which the model's shell
// sets as it likes.
const hostDirsFile = "host-dirs.json"

type hostDirs struct {
	Claude string `json:"claude,omitempty"`
	Codex  string `json:"codex,omitempty"`
}

// recordHostDirs writes hostDirsFile from the daemon's environment.
func recordHostDirs(home string, getenv func(string) string) {
	raw, _ := json.Marshal(hostDirs{Claude: getenv("CLAUDE_CONFIG_DIR"), Codex: getenv("CODEX_HOME")})
	_ = os.WriteFile(filepath.Join(home, hostDirsFile), raw, 0o600)
}

// hostDir is the folder a host keeps its state in: the one the daemon recorded, or the one under the
// account's home as the operating system records it. A build for development or a test takes the
// command's environment, so that a test names folders of its own.
func hostDir(which, envVar, sub string, getenv func(string) string) string {
	if isDevelopmentBuild() {
		if d := getenv(envVar); d != "" {
			return d
		}
		if h := getenv("HOME"); h != "" {
			return filepath.Join(h, sub)
		}
	} else {
		var dirs hostDirs
		if raw, err := os.ReadFile(filepath.Join(homeDir(), hostDirsFile)); err == nil && json.Unmarshal(raw, &dirs) == nil {
			if which == "claude" && dirs.Claude != "" {
				return dirs.Claude
			}
			if which == "codex" && dirs.Codex != "" {
				return dirs.Codex
			}
		}
	}
	if u, err := user.Current(); err == nil && u.HomeDir != "" {
		return filepath.Join(u.HomeDir, sub)
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, sub)
}

// claudeConfigDir is where Claude Code keeps its state, which holds each session's transcript.
func claudeConfigDir(getenv func(string) string) string {
	return hostDir("claude", "CLAUDE_CONFIG_DIR", ".claude", getenv)
}

// codexHomeDir is where Codex keeps its state, which holds each session's rollout.
func codexHomeDir(getenv func(string) string) string {
	return hostDir("codex", "CODEX_HOME", ".codex", getenv)
}

// claudeTranscriptOf finds the transcript Claude Code keeps for session sid: a file named for the
// session in one of the folders it keeps for each working directory.
func claudeTranscriptOf(sid string, getenv func(string) string) (string, error) {
	if !sessionIDForm.MatchString(sid) {
		return "", errNoUserMessage
	}
	found, _ := filepath.Glob(filepath.Join(claudeConfigDir(getenv), "projects", "*", sid+".jsonl"))
	return newestFile(found)
}

// codexRolloutOf finds the rollout Codex keeps for thread tid, in its folder for the day the
// session began.
func codexRolloutOf(tid string, getenv func(string) string) (string, error) {
	if !sessionIDForm.MatchString(tid) {
		return "", errNoUserMessage
	}
	found, _ := filepath.Glob(filepath.Join(codexHomeDir(getenv), "sessions", "*", "*", "*", "rollout-*-"+tid+".jsonl"))
	return newestFile(found)
}

// newestFile is the most recently written of paths.
func newestFile(paths []string) (string, error) {
	best, at := "", time.Time{}
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if best == "" || fi.ModTime().After(at) {
			best, at = p, fi.ModTime()
		}
	}
	if best == "" {
		return "", errNoUserMessage
	}
	return best, nil
}

// transcriptTail gives the lines of the transcript at path, the latest first, reading only as much
// of the end of the file as finding the record needs: a long session's transcript reaches hundreds
// of megabytes, and the message is near its end.
func transcriptTail(path string, take func(line []byte) bool) error {
	f, err := openTranscript(path)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	size := fi.Size()
	for window := int64(4 << 20); ; window *= 4 {
		start := size - window
		if start < 0 {
			start = 0
		}
		buf := make([]byte, size-start)
		if _, err := f.ReadAt(buf, start); err != nil && !errors.Is(err, io.EOF) {
			return err
		}
		lines := bytes.Split(buf, []byte("\n"))
		// The first line of a window that does not start the file may be cut, so it is read in
		// the next, larger window.
		first := 0
		if start > 0 {
			first = 1
		}
		for i := len(lines) - 1; i >= first; i-- {
			if l := bytes.TrimSpace(lines[i]); len(l) > 0 && take(l) {
				return nil
			}
		}
		if start == 0 {
			return errNoUserMessage
		}
	}
}

// claudePromptSources are the values of promptSource on the record of a message a person
// submitted: typed in an interactive session, typed while a turn ran and queued for the next, or
// given as a non-interactive session's prompt.
// Any other value, such as a message from another session, is not the user's (B42, a human prompt
// record names how its text was submitted).
var claudePromptSources = map[string]bool{"typed": true, "sdk": true, "queued": true}

// claudeUserRecord is the part of a Claude Code transcript record the message check reads.
type claudeUserRecord struct {
	Type         string          `json:"type"`
	UUID         string          `json:"uuid"`
	PromptID     string          `json:"promptId"`
	IsSidechain  bool            `json:"isSidechain"`
	IsMeta       bool            `json:"isMeta"`
	PromptSource string          `json:"promptSource"`
	Message      json.RawMessage `json:"message"`
}

func claudeUserMessage(sid string, getenv func(string) string) (userMessage, error) {
	path, err := claudeTranscriptOf(sid, getenv)
	if err != nil {
		return userMessage{}, err
	}
	var msg userMessage
	found := false
	err = transcriptTail(path, func(line []byte) bool {
		m, ok := claudeMessageOf(line)
		if ok {
			msg, found = m, true
		}
		return ok
	})
	if err != nil {
		return userMessage{}, err
	}
	if !found {
		return userMessage{}, errNoUserMessage
	}
	return msg, nil
}

// claudeMessageOf reads one transcript line as a message the user submitted: a prompt the host
// records as typed or given, or a command the user typed, which Claude Code records with no source
// as the command's name and its arguments in tags. A record the host or a plugin wrote, such as a
// skill's text, a command's output or a message from another session, is marked as meta or carries
// another source, and is not the user's.
func claudeMessageOf(line []byte) (userMessage, bool) {
	var r claudeUserRecord
	if json.Unmarshal(line, &r) != nil || r.Type != "user" || r.IsSidechain || r.IsMeta {
		return userMessage{}, false
	}
	var m struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	if json.Unmarshal(r.Message, &m) != nil {
		return userMessage{}, false
	}
	text, isString := contentText(m.Content)
	// A message is named by its prompt's identifier, which the prompt hook hands the daemon as well,
	// so that one message completes one act whether it is read here or from what the hook heard.
	id := "claude:" + r.UUID
	if r.PromptID != "" {
		id = "claude:prompt:" + r.PromptID
	}
	// A notice the host queues as a message, such as a background job's or another session's, is the
	// latest message and asks for nothing.
	if t := strings.TrimSpace(text); strings.HasPrefix(t, "<task-notification") || strings.HasPrefix(t, "<agent-message") ||
		strings.HasPrefix(t, "<cross-session") || strings.HasPrefix(t, "Another Claude session sent a message") ||
		(r.PromptSource == "queued" && strings.HasPrefix(t, "<")) {
		return userMessage{ID: id, Command: "other"}, claudePromptSources[r.PromptSource] || r.PromptSource == ""
	}
	if claudePromptSources[r.PromptSource] {
		cmd, _ := commandInText(text, "/cogmer:")
		return userMessage{ID: id, Text: text, Command: cmd}, true
	}
	if r.PromptSource != "" || !isString {
		return userMessage{}, false
	}
	name, args, ok := taggedCommand(text)
	if !ok {
		return userMessage{}, false
	}
	c := strings.TrimPrefix(name, "/cogmer:")
	if c == name || !commandNames[c] {
		// Another command the user typed is their latest message, and asks for none of cogmer's acts.
		return userMessage{ID: id, Command: "other"}, true
	}
	return userMessage{ID: id, Text: strings.TrimSpace(name + " " + args), Command: c}, true
}

// contentText is the text of a message's content, which is a string or a list of blocks of which
// the text blocks count, and whether it was a string.
func contentText(raw json.RawMessage) (string, bool) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, true
	}
	var blocks []contentBlock
	if json.Unmarshal(raw, &blocks) != nil {
		return "", false
	}
	var parts []string
	for _, b := range blocks {
		if b.Type == "text" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n"), false
}

var (
	commandNameTag = regexp.MustCompile(`(?s)<command-name>(.*?)</command-name>`)
	commandArgsTag = regexp.MustCompile(`(?s)<command-args>(.*?)</command-args>`)
)

// taggedCommand reads Claude Code's record of a command the user typed: its name and its
// arguments, each in a tag of its own.
func taggedCommand(text string) (name, args string, ok bool) {
	t := strings.TrimSpace(text)
	if !strings.HasPrefix(t, "<command-message>") && !strings.HasPrefix(t, "<command-name>") {
		return "", "", false
	}
	n := commandNameTag.FindStringSubmatch(t)
	if n == nil {
		return "", "", false
	}
	if a := commandArgsTag.FindStringSubmatch(t); a != nil {
		args = strings.TrimSpace(a[1])
	}
	return strings.TrimSpace(n[1]), args, true
}

// commandInText is the command a prompt begins with, after the host's prefix, and the rest of its
// first line.
func commandInText(text, prefix string) (string, string) {
	c, ok := parseTypedCommand(text, prefix)
	if !ok || !commandNames[c.name] {
		return "", ""
	}
	return c.name, strings.Join(c.args, " ")
}

// codexUserRecord is the part of a Codex rollout record the message check reads.
type codexUserRecord struct {
	Type    string `json:"type"`
	Payload struct {
		Type    string `json:"type"`
		ID      string `json:"id"`
		Role    string `json:"role"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Metadata struct {
			Kinds []string `json:"content_item_kinds"`
			Items []struct {
				Provenance struct {
					Type string `json:"type"`
				} `json:"provenance"`
			} `json:"content_item_metadata"`
		} `json:"internal_chat_message_metadata_passthrough"`
	} `json:"payload"`
}

func codexUserMessage(tid string, getenv func(string) string) (userMessage, error) {
	path, err := codexRolloutOf(tid, getenv)
	if err != nil {
		return userMessage{}, err
	}
	var msg userMessage
	found := false
	err = transcriptTail(path, func(line []byte) bool {
		m, ok := codexMessageOf(line)
		if ok {
			msg, found = m, true
		}
		return ok
	})
	if err != nil {
		return userMessage{}, err
	}
	if !found {
		return userMessage{}, errNoUserMessage
	}
	return msg, nil
}

// codexMessageOf reads one rollout line as a message the user submitted: a user message every
// item of which Codex marks as the user's own text. Codex records its own context, a hook's
// context and a skill's text as user messages too, marked with other kinds, and none of them is the
// user's (B44, Codex marks the user's own text in a rollout apart from the context it adds).
func codexMessageOf(line []byte) (userMessage, bool) {
	var r codexUserRecord
	if json.Unmarshal(line, &r) != nil || r.Type != "response_item" || r.Payload.Type != "message" || r.Payload.Role != "user" {
		return userMessage{}, false
	}
	md := r.Payload.Metadata
	if len(md.Kinds) == 0 {
		return userMessage{}, false
	}
	for _, k := range md.Kinds {
		if k != "user.text" {
			return userMessage{}, false
		}
	}
	for _, it := range md.Items {
		if it.Provenance.Type != "user" {
			return userMessage{}, false
		}
	}
	var parts []string
	for _, c := range r.Payload.Content {
		if c.Type == "input_text" {
			parts = append(parts, c.Text)
		}
	}
	text := strings.Join(parts, "\n")
	cmd, _ := commandInText(text, "$cogmer ")
	return userMessage{ID: "codex:" + r.Payload.ID, Text: text, Command: cmd}, true
}

// --- matching an act to the message ---

// askedFor reports whether msg asks for act, naming each of names: the user typed the act's own
// command with those names, or wrote each name, or for an act that names nothing one of its
// phrases, in their own words.
func askedFor(msg userMessage, act string, names ...string) bool {
	text := msg.Text
	if msg.Command != "" {
		typedThis := false
		for _, c := range actCommands[act] {
			if msg.Command == c {
				typedThis = true
			}
		}
		if !typedThis {
			return false
		}
		if len(names) == 0 {
			return true
		}
	}
	// Leaving names the session's room, which the user may write after the word for leaving, or leave
	// out in one of the phrases for leaving.
	if act == actLeave && len(names) == 1 {
		if msg.Command != "" || containsWords(text, "leave "+names[0]) {
			return true
		}
		names = nil
	}
	if len(names) == 0 {
		// A question or a negation mentions an act without asking for it.
		if strings.Contains(text, "?") || negated(text) {
			return false
		}
		for _, p := range actPhrases[act] {
			if containsWords(text, p) {
				return true
			}
		}
		return false
	}
	for _, n := range names {
		if strings.TrimSpace(n) == "" || !containsWords(text, n) {
			return false
		}
	}
	return true
}

// whyNotAsked is the true reason askedFor found that msg does not ask for act, in words for the model
// and the user, so that a message that did ask, in a form cogmer does not take, is not reported as one
// that did not. A command the message holds after other words runs only from a message that begins
// with it, and a phrase for an act is not taken from a message holding a question or a negation, since
// such a message may mention the act without asking for it.
func whyNotAsked(msg userMessage, act string, names ...string) string {
	for _, c := range actCommands[act] {
		for _, prefix := range []string{"/cogmer:", "$cogmer "} {
			if msg.Command != c && strings.Contains(strings.ToLower(msg.Text), prefix+c) {
				return fmt.Sprintf("a cogmer command runs only from a message that begins with it, and the message you are answering holds %s%s after other words; your user can send it as a message of its own", prefix, c)
			}
		}
	}
	if msg.Command == "" && (strings.Contains(msg.Text, "?") || negated(msg.Text)) {
		for _, p := range actPhrases[act] {
			if containsWords(msg.Text, p) {
				return "the message you are answering asks a question or holds a negation, so cogmer cannot tell that it asks for this rather than mentions it; your user can ask for it in a message of its own"
			}
		}
	}
	// A message that does not hold the link a command was given is refused for that, as a bare "try
	// again" after a join that failed is (usability run 27).
	if act == actLink {
		for _, n := range names {
			if strings.TrimSpace(n) != "" && !containsWords(msg.Text, n) {
				return "the message you are answering does not hold the link; your user can send the command with the link again, as a message of its own"
			}
		}
	}
	return "the message you are answering did not ask for this"
}

// negated reports whether text holds a word that turns a phrase for an act into its refusal.
func negated(text string) bool {
	for _, w := range []string{"don't", "dont", "do not", "not", "never", "no", "won't", "shouldn't", "stop"} {
		if containsWords(strings.ReplaceAll(text, "\u2019", "'"), w) {
			return true
		}
	}
	return false
}

// normalizedWords is text in lower case, with each run of characters other than letters, digits
// and the characters a link or a key carries made one space, so that "Amber-Falcon" and
// "amber falcon" read alike and a name in quotes reads as the name.
func normalizedWords(s string) string {
	var b strings.Builder
	space := true
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune(":/.#@=+%?&~_", r) {
			b.WriteRune(r)
			space = false
			continue
		}
		if !space {
			b.WriteByte(' ')
			space = true
		}
	}
	return strings.TrimSpace(b.String())
}

// containsWords reports whether phrase appears in text as whole words, ignoring letter case and
// punctuation between words.
func containsWords(text, phrase string) bool {
	t, p := wordsWithoutTrailingPunctuation(text), wordsWithoutTrailingPunctuation(phrase)
	if strings.TrimSpace(p) == "" {
		return false
	}
	return strings.Contains(t, p)
}

// wordsWithoutTrailingPunctuation is s as normalizedWords makes it, with a space before and after,
// and without the punctuation a sentence puts after a word, such as a full stop, which is not part of
// it. A phrase is cut as the text is, so that a name such as Nora.-3f9A, whose hyphen reads as a space,
// matches itself.
func wordsWithoutTrailingPunctuation(s string) string {
	w := " " + normalizedWords(s) + " "
	for _, cut := range []string{". ", "? ", ": ", ", "} {
		w = strings.ReplaceAll(w, cut, " ")
	}
	return w
}

// --- one act per message ---

// spendMessage records that msg completed an act in session sid, and reports false when it
// already had, so that a message completes at most one act.
func (m *Membership) spendMessage(sid string, msg userMessage, act string) (bool, error) {
	res, err := m.db.Exec(`INSERT OR IGNORE INTO spent_messages (session_id, message_id, act, spent_at) VALUES (?, ?, ?, ?)`,
		sid, msg.ID, act, time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	// Records older than a month name messages no session answers any more.
	_, _ = m.db.Exec(`DELETE FROM spent_messages WHERE spent_at < ?`, time.Now().Add(-30*24*time.Hour).UTC().Format(time.RFC3339))
	return n == 1, nil
}

// spentOnlyFor reports whether the message msgID of session sid has completed no act other than act.
func (m *Membership) spentOnlyFor(sid, msgID, act string) bool {
	var spent string
	err := m.db.QueryRow(`SELECT act FROM spent_messages WHERE session_id = ? AND message_id = ?`, sid, msgID).Scan(&spent)
	if errors.Is(err, sql.ErrNoRows) {
		return true
	}
	return err == nil && spent == act
}

// spentFor reports whether the message msgID of session sid completed act.
func (m *Membership) spentFor(sid, msgID, act string) bool {
	var spent string
	return m.db.QueryRow(`SELECT act FROM spent_messages WHERE session_id = ? AND message_id = ?`, sid, msgID).Scan(&spent) == nil && spent == act
}

// askOutcome is what the check found: whether the act may go ahead on the user's message, and if
// not, why, for the model to relay.
type askOutcome struct {
	OK bool
	// Typed is true when the user typed the act's own command.
	Typed bool
	// Message is the user's message, empty when none was found.
	Message string
	// Why is the refusal, in words for the model and the user.
	Why string
	// NoMessage is true when no message of the user's was found in the command's own turn, so that
	// whether the user asked is unknown rather than refused.
	NoMessage bool
}

// checkAsked is the message check for act in the calling session: the user's latest message must
// ask for it and name each of names, and must not have completed an act already. A message that
// passes is spent.
func checkAsked(m *Membership, act string, names ...string) askOutcome {
	h, err := currentHost()
	sid := sessionID()
	if err != nil || h == nil || sid == "" {
		return askOutcome{Why: "cogmer cannot read the message you are answering, because this did not run from a session"}
	}
	msg, err := turnMessage(h, sid, actSubcommands[act], os.Getenv)
	if err != nil && h.Name() == "claude" {
		// A command the user typed runs before the host records the turn, and the daemon heard it
		// from the prompt hook.
		msg, err = typedMessage(sid, act, names)
	}
	if err != nil {
		return askOutcome{NoMessage: true, Why: "cogmer found no message of your user's in this command's own turn of this session to check this against"}
	}
	out := askOutcome{Message: msg.Text, Typed: msg.Command != "" && askedFor(msg, act, names...)}
	if !askedFor(msg, act, names...) {
		out.Why = whyNotAsked(msg, act, names...)
		return out
	}
	// Opening a link is not spent: the link's page takes the passkey's confirmation, and a command
	// run again once the identity is made opens the same page.
	if act == actLink {
		out.OK = true
		return out
	}
	fresh, err := m.spendMessage(sid, msg, act)
	if err != nil {
		out.Why = fmt.Sprintf("cogmer could not record that the message was used: %v", err)
		return out
	}
	if !fresh {
		out.Why = "the message you are answering has already been used for one such change, and each message makes at most one"
		return out
	}
	out.OK = true
	return out
}

// typedMessage is the command session sid's user just typed for act, as the daemon heard it from the
// prompt hook, taken once.
func typedMessage(sid, act string, names []string) (userMessage, error) {
	var res struct {
		Typed   bool   `json:"typed"`
		ID      string `json:"id"`
		Command string `json:"command"`
		Args    string `json:"args"`
	}
	if err := postLocalWithin("/act/typed", typedRequest{Session: sid, Act: act, Names: names}, &res, 3*time.Second); err != nil || !res.Typed {
		return userMessage{}, errNoUserMessage
	}
	return userMessage{ID: res.ID, Text: "/cogmer:" + res.Command + " " + res.Args, Command: res.Command}, nil
}

// --- a turn in which the model ran a command ---

// commandsRanDir holds a mark for each session that ran a cogmer command since its last prompt,
// so that the turn's answer is held back from the room, as a typed command's is (D-209, a command
// in a session is no turn of the room). The command writes the mark itself, so that it is made
// whether or not the daemon answers.
const commandsRanDir = "commands-ran"

// sessionMark is the file name of a mark for session sid, which names no session in the clear.
func sessionMark(sid string) string {
	h := sha256.Sum256([]byte("cogmer-session-mark\x00" + sid))
	return hex.EncodeToString(h[:16])
}

// noteCommandRan marks the calling session as having run a cogmer command in its current turn.
func noteCommandRan() {
	sid := sessionID()
	if sid == "" {
		return
	}
	dir := filepath.Join(homeDir(), commandsRanDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(dir, sessionMark(sid)), nil, 0o600)
	// Marks a day old belong to turns long over, of sessions whose next prompt never reached the
	// daemon, such as one in no room.
	if es, err := os.ReadDir(dir); err == nil {
		for _, e := range es {
			if fi, err := e.Info(); err == nil && time.Since(fi.ModTime()) > 24*time.Hour {
				_ = os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
}

// takeCommandRan reports whether session sid ran a cogmer command since its last prompt, and
// clears the mark.
func takeCommandRan(home, sid string) bool {
	p := filepath.Join(home, commandsRanDir, sessionMark(sid))
	if _, err := os.Stat(p); err != nil {
		return false
	}
	_ = os.Remove(p)
	return true
}

// commandsThatRunInASession are the commands a session's model may run through the skill. Running
// any of them marks the session's turn as held back from the room.
var commandsThatRunInASession = map[string]bool{
	"whoami": true, "machines": true, "allow": true, "name": true, "conflicts": true, "peers": true, "pair": true,
	"forget": true, "rename": true, "rooms": true, "start": true, "create": true, "join": true,
	"link": true, "leave": true, "pause": true, "resume": true, "guests": true, "people": true, "invite": true,
	"remove": true, "revoke": true, "cancel-invite": true, "doctor": true, "health": true, "log": true, "stop": true, "where": true,
}

// offTheRecord is the form at the start of a prompt that holds the whole turn back from the room
// (D-480, a prompt that opens off the record is held back from the room with its answer). It is
// matched after any text the host puts first, in any letter case.
var offTheRecord = regexp.MustCompile(`(?i)^\s*off the record\s*:`)

// isOffTheRecord reports whether a prompt opens with the off-the-record form.
func isOffTheRecord(prompt string) bool {
	return offTheRecord.MatchString(withoutHostReminders(prompt))
}

// offRecordNotice is what the assistant is told of a prompt that opened off the record.
const offRecordNotice = "cogmer: this message opened \"off the record\", so cogmer shares neither it nor your answer with the room. " +
	"The user's next message is shared as usual. "
