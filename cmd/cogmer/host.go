package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// A host is the application a session runs in: Claude Code or Codex. A daemon serves
// the sessions of every host on the machine at once, so the host belongs to a
// request or a session and the daemon holds none (D-203).
//
// What differs between hosts is gathered here, so that nothing else compares a host's
// name: how a session is identified, how a completed turn and the evidence of an
// injection are read from the host's transcript, how a prompt hook hands context to
// the model, what a command is called, and what the host's behaviors and checks are.
type Host interface {
	Name() string
	// SessionEnv is the environment variable that carries a session's identifier into
	// a tool the session runs.
	SessionEnv() string
	// SessionID is the identifier a session of this host is stored under. Sessions of
	// different hosts on one machine cannot share one.
	SessionID(raw string) string
	// NormalizeHook checks a hook payload and rewrites the session and prompt
	// identifiers to the form this host's sessions are stored under.
	NormalizeHook(session, prompt *string, turn string) error
	// ReassembleTurn reads a completed assistant turn from the part of the host's transcript a
	// stop reads, and from the whole transcript when the turn began before that part.
	ReassembleTurn(t *stopTranscript, lastMessage, turnID string) (*AssistantTurn, error)
	// InjectedBlocks reads what the host recorded as injected from the part of the transcript a
	// stop reads.
	InjectedBlocks(t *stopTranscript) ([]string, error)
	// PromptHookOutput is what a prompt hook writes to its standard output so that the
	// host gives the context to the model.
	PromptHookOutput(context string) []byte
	// CommandText rewrites text that names a command into this host's way of invoking
	// one.
	CommandText(text string) string
	// CommandPrefix is what the prompt of a command a user typed begins with. A prompt
	// that does is no turn of the room, and nothing about it is published (D-209).
	CommandPrefix() string
	// PastedImages is the files holding the images that were sent with a prompt, found from
	// the prompt's text and the directory the host keeps the session's files in. A path is
	// empty when the prompt names an image and no file is there. A host that saves none
	// returns nothing.
	PastedImages(prompt string, ctx imageContext) []pastedFile
	// Executable is what is run to ask the host for its version.
	Executable() string
	Installed() bool
	Version() string
	// MayTrustWithoutEvidence reports whether a turn offered to a session of this host
	// version may be counted as delivered when the transcript shows no evidence.
	MayTrustWithoutEvidence(version string) bool
	Behaviors() []Behavior
	// Preflight runs the host's behavior checks the first time a room is formed under
	// a version this machine has not checked, if the host has such a step.
	Preflight(room string)
	// Doctor runs the host's checks and says whether they all passed.
	Doctor(deep bool) (bool, error)
}

// hosts is every host cogmer supports.
var hosts = []Host{claudeHost{}, codexHost{}, coworkHost{}}

// hostByName finds a host by the name a hook or a wrapper declares. A hook that
// declares none is Claude Code's, which is every hook installed before there was a
// second host.
func hostByName(name string) (Host, bool) {
	if name == "" {
		name = "claude"
	}
	for _, h := range hosts {
		if h.Name() == name {
			return h, true
		}
	}
	return nil, false
}

// --- finding the host of the process a command runs in ---

// AmbiguousHostError is returned when the environment of a command carries the
// session variables of more than one host and nothing declares which is meant.
type AmbiguousHostError struct{ Hosts []string }

func (e *AmbiguousHostError) Error() string {
	return fmt.Sprintf("cannot tell which host this command was run from: the environment holds the session of %s and nothing says which is meant. "+
		"Run it through the plugin's command.", strings.Join(e.Hosts, " and "))
}

// hostFromEnv decides which host a command is running in. An entry point that cogmer
// wrote says so with COGMER_HOST, and that wins, because each host loads only the
// wrapper cogmer wrote for it. Without it, the host is the one whose session variable
// is set, and a process that holds the variables of two hosts, as a Claude Code run
// started from inside a Codex shell does, is refused and not guessed at. A terminal
// holds neither, and has no host.
func hostFromEnv(getenv func(string) string) (Host, error) {
	if name := strings.TrimSpace(getenv("COGMER_HOST")); name != "" {
		h, ok := hostByName(name)
		if !ok {
			return nil, fmt.Errorf("COGMER_HOST names no host cogmer supports: %q", name)
		}
		return h, nil
	}
	var found []Host
	for _, h := range hosts {
		if env := h.SessionEnv(); env != "" && getenv(env) != "" {
			found = append(found, h)
		}
	}
	switch len(found) {
	case 0:
		return nil, nil
	case 1:
		return found[0], nil
	}
	var names []string
	for _, h := range found {
		names = append(names, h.Name())
	}
	return nil, &AmbiguousHostError{Hosts: names}
}

// currentHost is the host of this process, nil at a terminal.
func currentHost() (Host, error) { return hostFromEnv(os.Getenv) }

// sessionID is the session a command was invoked from, empty at a terminal and
// whenever the host cannot be told. It is stored in the form of the host that owns it.
func sessionID() string {
	h, err := currentHost()
	if err != nil || h == nil {
		return ""
	}
	env := h.SessionEnv()
	if env == "" {
		return ""
	}
	raw := os.Getenv(env)
	if raw == "" {
		return ""
	}
	return h.SessionID(raw)
}

// noSessionNote adds to a message about a missing session the reason, when the reason
// is that the host could not be told.
func noSessionNote() string {
	if _, err := currentHost(); err != nil {
		return "\n" + err.Error()
	}
	return ""
}

// commandText writes a command the way the host this process runs in invokes it.
func commandText(text string) string {
	if h, err := currentHost(); err == nil && h != nil {
		return h.CommandText(text)
	}
	return text
}

// --- what to check ---

// doctorTargets says which hosts `doctor` checks. One that is named is checked.
// Otherwise the host a session is running in, and at a terminal every host that is
// installed.
func doctorTargets(explicit string, current Host, installed func(Host) bool) ([]Host, error) {
	if explicit != "" {
		h, ok := hostByName(explicit)
		if !ok {
			return nil, fmt.Errorf("unknown host %q; cogmer supports %s", explicit, hostNames())
		}
		return []Host{h}, nil
	}
	if current != nil {
		return []Host{current}, nil
	}
	var out []Host
	for _, h := range hosts {
		if installed(h) {
			out = append(out, h)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no supported host is installed here (%s); install one, or name it with --host", hostNames())
	}
	return out, nil
}

func hostNames() string {
	var names []string
	for _, h := range hosts {
		names = append(names, h.Name())
	}
	return strings.Join(names, ", ")
}

// --- host facts the daemon needs ---

// hostVersions remembers each host's version for a few minutes, because the daemon
// outlives the hosts' upgrades and serves several hosts. A version that is not known
// yet is "", and the lookup runs in the background, so that a hook is never delayed by
// running another program. Unknown has to fall on the safe side wherever it is used.
type hostVersions struct {
	mu      sync.Mutex
	entries map[string]versionEntry
	pending map[string]bool
	lookup  func(Host) string // Host.Version when nil
	ttl     time.Duration     // ten minutes when zero
	now     func() time.Time  // time.Now when nil
}

type versionEntry struct {
	version string
	at      time.Time
}

const hostVersionTTL = 10 * time.Minute

// hostVersion is the last version known of a host, which may be stale and may be "".
func (d *Daemon) hostVersion(h Host) string {
	v := &d.versions
	v.mu.Lock()
	defer v.mu.Unlock()
	now := time.Now
	if v.now != nil {
		now = v.now
	}
	ttl := v.ttl
	if ttl == 0 {
		ttl = hostVersionTTL
	}
	name := h.Name()
	e, known := v.entries[name]
	if (!known || now().Sub(e.at) >= ttl) && !v.pending[name] {
		if v.pending == nil {
			v.pending = map[string]bool{}
		}
		v.pending[name] = true
		d.inBackground(func() {
			lookup := v.lookup
			if lookup == nil {
				lookup = func(h Host) string { return h.Version() }
			}
			version := lookup(h)
			v.mu.Lock()
			defer v.mu.Unlock()
			if v.entries == nil {
				v.entries = map[string]versionEntry{}
			}
			v.entries[name] = versionEntry{version: version, at: now()}
			delete(v.pending, name)
		})
	}
	return e.version
}

// --- Claude Code ---

type claudeHost struct{}

func (claudeHost) Name() string                     { return "claude" }
func (claudeHost) SessionEnv() string               { return "CLAUDE_CODE_SESSION_ID" }
func (claudeHost) SessionID(raw string) string      { return raw }
func (claudeHost) CommandText(text string) string   { return text }
func (claudeHost) CommandPrefix() string            { return "/cogmer:" }
func (claudeHost) Executable() string               { return "claude" }
func (claudeHost) Behaviors() []Behavior            { return Behaviors }
func (claudeHost) Version() string                  { return ClaudeVersion() }
func (claudeHost) Installed() bool                  { _, err := exec.LookPath("claude"); return err == nil }
func (claudeHost) PromptHookOutput(c string) []byte { return []byte(c + "\n") }

func (claudeHost) NormalizeHook(session, prompt *string, turn string) error { return nil }

func (claudeHost) ReassembleTurn(t *stopTranscript, lastMessage, _ string) (*AssistantTurn, error) {
	// A hook that sends no transcript path leaves the last message as the whole turn (D-295,
	// a turn with no transcript path is recorded from the Stop hook's last message).
	if t.path == "" {
		return &AssistantTurn{Text: strings.TrimSpace(lastMessage)}, nil
	}
	for {
		in, err := t.reader()
		if err != nil {
			return nil, err
		}
		turn, found, err := reassembleLastTurn(in, lastMessage)
		if err != nil || found || t.whole() {
			return turn, err
		}
		t.widen()
	}
}

func (claudeHost) InjectedBlocks(t *stopTranscript) ([]string, error) {
	in, err := t.reader()
	if err != nil {
		return nil, err
	}
	return injectedBlocks(in)
}

// MayTrustWithoutEvidence is true only for a version on which B20 is recorded as
// failing. "No evidence" is otherwise as consistent with an injection that never
// arrived as with a changed transcript format, and committing on trust would lose that
// context silently.
// pastedFile is one image sent with a prompt, and where the host saved it.
type pastedFile struct {
	N    int
	Path string
}

// imageContext is what a host needs to find the images sent with a prompt.
type imageContext struct {
	// ScratchpadDir is the session's scratch directory, which the hook reports.
	ScratchpadDir string
	// Entrypoint is the host's own name for the program running the session.
	Entrypoint string
	// Attached is the numbers of the images this session has already sent.
	Attached map[int]bool
	// UploadsDir is the folder a cloud container saves a user's attachments in, and empty where there
	// is none (D-304).
	UploadsDir string
	// SentHashes is the hashes of the images this session has already sent.
	SentHashes map[string]bool
	// Now is when the prompt arrived.
	Now time.Time
}

// desktopEntrypoint is what Claude Code's desktop app reports as its entry point.
const desktopEntrypoint = "claude-desktop"

// desktopImageWindow is how recently the desktop app must have saved an image for it to have
// been sent with this prompt. The app saves the file at the moment of sending, and the hook
// runs within a second of it.
const desktopImageWindow = 30 * time.Second

var imageFileName = regexp.MustCompile(`^(\d+)\.[A-Za-z0-9]+$`)

// PastedImages finds the images sent with a prompt in the images directory beside the
// session's scratchpad. Where the host saves an image differs by entry point, and so does how
// to tell which were sent.
//
// The terminal saves an image when it is pasted, so a file is there for an image the user
// pasted and then removed from the prompt. Only an image the prompt names by its
// "[Image #N]" placeholder was sent. The desktop app saves an image when the prompt is sent
// and puts no placeholder in the text, so a file saved just now that this session has not
// sent before was sent with this prompt. Any other entry point is read as the terminal is,
// since that sends nothing the user did not name.
func (claudeHost) PastedImages(prompt string, ctx imageContext) []pastedFile {
	if ctx.UploadsDir != "" {
		if out := uploadedImages(ctx); len(out) > 0 {
			return out
		}
	}
	if ctx.ScratchpadDir == "" {
		return nil
	}
	dir := filepath.Join(filepath.Dir(ctx.ScratchpadDir), "images")
	if ctx.Entrypoint == desktopEntrypoint {
		return desktopImages(dir, ctx)
	}
	var out []pastedFile
	for _, n := range imageNumbers(prompt) {
		f := pastedFile{N: n}
		if matches, _ := filepath.Glob(filepath.Join(dir, strconv.Itoa(n)+".*")); len(matches) > 0 {
			f.Path = matches[0]
		}
		out = append(out, f)
	}
	return out
}

func desktopImages(dir string, ctx imageContext) []pastedFile {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []pastedFile
	for _, e := range entries {
		m := imageFileName.FindStringSubmatch(e.Name())
		if m == nil {
			continue
		}
		n, err := strconv.Atoi(m[1])
		if err != nil || n <= 0 || ctx.Attached[n] {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if age := ctx.Now.Sub(info.ModTime()); age > desktopImageWindow || age < -desktopImageWindow {
			continue
		}
		out = append(out, pastedFile{N: n, Path: filepath.Join(dir, e.Name())})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].N < out[j].N })
	if len(out) > maxImagesPerTurn {
		out = out[:maxImagesPerTurn]
	}
	return out
}

func (codexHost) PastedImages(string, imageContext) []pastedFile  { return nil }
func (coworkHost) PastedImages(string, imageContext) []pastedFile { return nil }

func (claudeHost) MayTrustWithoutEvidence(version string) bool {
	return version != "" && BehaviorKnownBroken(version, "B20")
}

// Preflight runs the session-tier checks the first time a room is formed under a
// Claude Code version this machine has not checked (D-129).
func (claudeHost) Preflight(room string) { EnsureVerified(room) }

func (claudeHost) Doctor(deep bool) (bool, error) { return runDoctor(deep), nil }

// --- Codex ---

type codexHost struct{}

func (codexHost) Name() string                { return "codex" }
func (codexHost) SessionEnv() string          { return "CODEX_THREAD_ID" }
func (codexHost) SessionID(raw string) string { return "codex:" + raw }
func (codexHost) Executable() string          { return codexExecutable() }
func (codexHost) Behaviors() []Behavior       { return CodexBehaviors }
func (codexHost) Version() string             { return CodexVersion() }
func (codexHost) Installed() bool             { _, err := exec.LookPath(codexExecutable()); return err == nil }
func (codexHost) Preflight(room string)       { EnsureCodexVerified() }

func (codexHost) CommandText(text string) string {
	return strings.ReplaceAll(text, "/cogmer:", "$cogmer ")
}

// CommandPrefix is the form the skill is invoked in. Codex's own prompt for it was not
// observed, so this is the text a user types and nothing more is assumed.
func (codexHost) CommandPrefix() string { return "$cogmer " }

// NormalizeHook requires the identifiers Codex's hooks carry. A turn is identified by
// turn_id, which stands in for the prompt identifier.
func (c codexHost) NormalizeHook(session, prompt *string, turn string) error {
	if *session == "" || turn == "" {
		return fmt.Errorf("Codex hooks require session_id and turn_id")
	}
	*session = c.SessionID(*session)
	*prompt = turn
	return nil
}

func (codexHost) ReassembleTurn(t *stopTranscript, lastMessage, turnID string) (*AssistantTurn, error) {
	if turnID == "" {
		return nil, fmt.Errorf("cannot capture a Codex turn without turn_id")
	}
	// A rollout names a subagent in its first line, so a read that starts at a cursor reads that
	// line too, and a subagent's rollout is refused whatever an earlier stop left behind.
	if err := t.open(); err != nil {
		return nil, err
	}
	if !t.whole() {
		first, err := codexFirstRecord(t.head())
		if err != nil {
			return nil, err
		}
		if isCodexSubagent(first) {
			return nil, errCodexSubagent
		}
	}
	for {
		in, err := t.reader()
		if err != nil {
			return nil, err
		}
		records, err := codexRecords(in)
		if err != nil {
			return nil, err
		}
		turn, err := reassembleCodexTurn(records, lastMessage, turnID)
		if errors.Is(err, errTurnStartNotRead) && !t.whole() {
			t.widen()
			continue
		}
		return turn, err
	}
}

func (codexHost) InjectedBlocks(t *stopTranscript) ([]string, error) {
	in, err := t.reader()
	if err != nil {
		return nil, err
	}
	records, err := codexRecords(in)
	if err != nil {
		return nil, err
	}
	return codexInjectedBlocks(records), nil
}

// PromptHookOutput is the JSON Codex reads a hook's context from.
func (codexHost) PromptHookOutput(context string) []byte {
	return append(hookContextJSON(context), '\n')
}

// hookContextJSON is the structured form in which a prompt hook hands context to the
// model, which Codex and Claude Code's hooks of type mcp_tool read, and which the plain
// form of the latter is dropped in favor of (D-206).
func hookContextJSON(context string) []byte {
	b, _ := json.Marshal(map[string]any{"hookSpecificOutput": map[string]string{
		"hookEventName": "UserPromptSubmit", "additionalContext": context,
	}})
	return b
}

// MayTrustWithoutEvidence is never true for Codex: missing evidence leaves a turn
// pending, whatever a behavior check found (D-202).
func (codexHost) MayTrustWithoutEvidence(string) bool { return false }

var errDeepUnsupported = fmt.Errorf("the compaction checks are not available for this host")

func (codexHost) Doctor(deep bool) (bool, error) {
	if deep {
		return true, errDeepUnsupported
	}
	return runCodexDoctor(), nil
}

// --- Claude Cowork ---

// coworkHost is a Cowork session reached through the bridge (D-205). The session runs in
// a sandbox, so nothing here can read its transcript or its environment, and the host
// program whose behavior is checked is the Claude Code on the user's own machine, which
// runs the same harness.
type coworkHost struct{}

// coworkReplyShape is the behavior that a Claude Code session adds the JSON form of an
// mcp_tool hook's reply to the model's context. It is checked on the user's machine
// because no check can run inside Cowork (D-206).
const coworkReplyShape = "B30"

func (coworkHost) Name() string { return "cowork" }

// SessionEnv is a variable the daemon sets for the command it runs for a Cowork session
// (D-207). No process of a Cowork session holds it, because the session runs in a sandbox.
func (coworkHost) SessionEnv() string { return "COGMER_COWORK_SESSION_ID" }

// CommandPrefix is what a prompt that is a command begins with: the plugin's name, as
// Claude Code's commands are typed.
func (coworkHost) CommandPrefix() string { return "/cogmer:" }

// RunsTypedCommands marks a host whose commands the daemon runs, because the session
// has no process on this machine to run them in (D-207).
func (coworkHost) RunsTypedCommands() bool { return true }

func (coworkHost) SessionID(raw string) string { return "cowork:" + raw }

// CommandText is the text itself: a Cowork plugin's commands are typed with the plugin's
// name in front, as Claude Code's are.
func (coworkHost) CommandText(text string) string { return text }

// Executable, Installed and Version describe the Claude Code on this machine, which a
// check runs against, and Version is the key its verification is recorded under, apart
// from Claude Code's own. Installed is false until a setup exists that says Cowork is in
// use here, so that `doctor` does not check a host nobody has set up unless it is named.
func (coworkHost) Executable() string { return "claude" }
func (coworkHost) Installed() bool    { return false }
func (coworkHost) Version() string    { return coworkVerificationKey() }

// PromptHookOutput is the reply the bridge returns to a prompt hook, with no trailing
// newline, since it is the text of a tool result and not a line of standard output.
func (coworkHost) PromptHookOutput(context string) []byte { return hookContextJSON(context) }

// NormalizeHook requires the identifiers the bridge relays. A turn is identified by
// the prompt identifier its hooks carry, which the stop call repeats.
func (c coworkHost) NormalizeHook(session, prompt *string, turn string) error {
	if *session == "" || *prompt == "" {
		return fmt.Errorf("Cowork calls require session_id and prompt_id")
	}
	*session = c.SessionID(*session)
	return nil
}

// ReassembleTurn is the text of the last assistant message and nothing else. The
// transcript is in the sandbox, so a turn carries no count of its tool operations.
func (coworkHost) ReassembleTurn(_ *stopTranscript, lastMessage, _ string) (*AssistantTurn, error) {
	return &AssistantTurn{Text: lastMessage}, nil
}

// InjectedBlocks is none, because the evidence of an injection is in the sandbox.
func (coworkHost) InjectedBlocks(*stopTranscript) ([]string, error) { return nil, nil }

// MayTrustWithoutEvidence is true for a turn whose stop call arrived, unless the check
// that the harness still adds the JSON form is recorded as failing on this machine's
// Claude Code (D-206). A version not yet looked up is not trusted, so that the first
// stop after the daemon starts offers the turns again and loses nothing, and a machine
// with no Claude Code, whose version is "unknown", has no check to fail.
func (coworkHost) MayTrustWithoutEvidence(version string) bool {
	if version == "" {
		return false
	}
	return !BehaviorKnownBroken(version, coworkReplyShape)
}

func (coworkHost) Behaviors() []Behavior { return CoworkBehaviors }

// Preflight checks what Cowork relies on in the Claude Code on this machine, once for each
// version (D-129).
func (coworkHost) Preflight(room string) { EnsureCoworkVerified(room) }

func (coworkHost) Doctor(deep bool) (bool, error) {
	if deep {
		return true, errDeepUnsupported
	}
	return runCoworkDoctor(), nil
}

// uploadImageExtensions are the file types of an upload that can be an image cogmer shows.
var uploadImageExtensions = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true}

// uploadedImages finds the images a cloud container saved for a prompt among a user's attachments
// (D-304). A cloud task puts no placeholder in the text and no number in the file's name, so an
// image was sent with this prompt when its file was saved in the last 30 seconds and this session
// has not sent the same bytes before. Files of any other kind, and images saved earlier, are never
// read, since the folder holds everything the user attached to the task.
func uploadedImages(ctx imageContext) []pastedFile {
	entries, err := os.ReadDir(ctx.UploadsDir)
	if err != nil {
		return nil
	}
	type found struct {
		path string
		at   time.Time
	}
	var fresh []found
	for _, e := range entries {
		if !uploadImageExtensions[strings.ToLower(filepath.Ext(e.Name()))] {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if age := ctx.Now.Sub(info.ModTime()); age > desktopImageWindow || age < -desktopImageWindow {
			continue
		}
		fresh = append(fresh, found{filepath.Join(ctx.UploadsDir, e.Name()), info.ModTime()})
	}
	sort.Slice(fresh, func(i, j int) bool { return fresh[i].at.Before(fresh[j].at) })
	next := 1
	for n := range ctx.Attached {
		if n >= next {
			next = n + 1
		}
	}
	var out []pastedFile
	for _, f := range fresh {
		if sum, ok := fileHash(f.path); !ok || ctx.SentHashes[sum] {
			continue
		}
		out = append(out, pastedFile{N: next, Path: f.path})
		next++
		if len(out) == maxImagesPerTurn {
			break
		}
	}
	return out
}

// fileHash is the lower-case hexadecimal SHA-256 of a file, and false when it cannot be read.
func fileHash(path string) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", false
	}
	return hex.EncodeToString(h.Sum(nil)), true
}
