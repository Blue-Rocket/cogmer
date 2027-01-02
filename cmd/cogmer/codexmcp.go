package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// --- cogmer's commands in Codex, as a tool of an MCP server the plugin declares ---
//
// Codex starts the server the plugin's manifest declares, outside the sandbox its model's shell runs in,
// and asks the user before the model's first call of its tool, where "Always allow" keeps the answer
// (D-525, a Codex command runs as the tool of an MCP server the plugin declares). The server is this
// program, and it runs each command as a command script runs one in any host, as a process of the user's
// that can write the state directory and reach the daemon, so every check a command makes anywhere is
// made here too. The session is the one Codex names in the call, which the model cannot set: the
// model writes only the tool's arguments.

// codexMCPTool is the one tool's name. Codex asks "Allow the cogmer MCP server to run tool
// "cogmer"?", and "Always allow" covers every command, since the answer is kept for each tool.
const codexMCPTool = "cogmer"

// codexMCPCommands maps each command a Codex user names to the program's arguments it begins with.
var codexMCPCommands = map[string][]string{
	"start": {"start"}, "self-status": {"whoami"}, "self-machines": {"machines"}, "self-name": {"name"},
	"self-stop": {"stop"}, "self-restart": {"restart"}, "self-doctor": {"health"},
	"peer-list": {"peers"}, "peer-pair": {"pair"}, "peer-rename": {"rename"}, "peer-forget": {"forget"},
	"room-create": {"create"}, "room-join": {"join"}, "room-leave": {"leave"}, "room-pause": {"pause"},
	"room-resume": {"resume"}, "room-list": {"rooms"}, "room-status": {"people"}, "room-log": {"log"},
	"room-invite": {"invite"}, "room-cancel-invite": {"cancel-invite"}, "room-remove": {"remove"},
	"room-revoke": {"remove"}, "room-conflicts": {"conflicts"},
}

// codexMCPRunTimeout bounds one command. A command that waits on the user's passkey returns once it has
// opened the page, so none runs for long.
const codexMCPRunTimeout = 5 * time.Minute

// maxCodexMCPOutput bounds what one command gives back.
const maxCodexMCPOutput = 1 << 20

// codexMCPRunsAtOnce bounds how many commands run at once for one server.
const codexMCPRunsAtOnce = 4

var codexThreadPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// codexMCPToolDefinition is the tool as tools/list gives it. It carries no annotation that would let
// Codex run it unasked: most commands change something, so each call is the user's to allow.
func codexMCPToolDefinition() map[string]any {
	names := make([]string, 0, len(codexMCPCommands))
	for n := range codexMCPCommands {
		names = append(names, n)
	}
	sort.Strings(names)
	return map[string]any{
		"name":  codexMCPTool,
		"title": "cogmer",
		"description": "Run a cogmer command for this Codex session, such as room-create, room-join, room-status or room-resume. " +
			"Pass the command's name, and each argument the user gave it as one item of args, exactly as the user wrote it. " +
			"The cogmer skill says which command answers what the user asked.",
		"inputSchema": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command": map[string]any{"type": "string", "enum": names, "description": "The cogmer command to run."},
				"args": map[string]any{"type": "array", "items": map[string]any{"type": "string"},
					"description": "The command's arguments, one to an item, such as a room's name or an invitation link."},
			},
			"required":             []string{"command"},
			"additionalProperties": false,
		},
	}
}

// codexMCPRequest is one JSON-RPC message from Codex.
type codexMCPRequest struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// codexMCPCall is what a tools/call carries: the model's arguments, and the session and turn Codex
// names in its metadata.
type codexMCPCall struct {
	Name      string `json:"name"`
	Arguments struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
	} `json:"arguments"`
	Meta struct {
		ThreadID string `json:"threadId"`
		Turn     struct {
			ThreadID string `json:"thread_id"`
		} `json:"x-codex-turn-metadata"`
	} `json:"_meta"`
}

// thread is the session Codex names for the call, where both of its fields that name one agree.
func (c codexMCPCall) thread() string {
	a, b := c.Meta.ThreadID, c.Meta.Turn.ThreadID
	switch {
	case a == "" && b == "":
		return ""
	case a == "":
		a = b
	case b != "" && a != b:
		return ""
	}
	if !codexThreadPattern.MatchString(a) {
		return ""
	}
	return a
}

// codexMCPRun runs one command for a session and returns what it printed. A variable, so that a test
// can stand in for the command script.
var codexMCPRun = func(ctx context.Context, root, thread string, args []string) string {
	ctx, cancel := context.WithTimeout(ctx, codexMCPRunTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "bash", append([]string{filepath.Join(root, "codex-cli.sh")}, args...)...)
	cmd.Env = codexMCPEnv(os.Environ(), thread, root)
	cmd.Stdin = strings.NewReader("")
	var out bytes.Buffer
	cmd.Stdout = &limitedWriter{w: &out, n: maxCodexMCPOutput}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Run(); err != nil && out.Len() == 0 {
		fmt.Fprintf(&out, "The command did not finish: %v\n", err)
	}
	return out.String()
}

// codexMCPEnv is the server's environment with the session Codex named in place of any other, and the
// Codex host declared, as a command script declares it (D-203, a host is declared by its entry point
// and resolved per request, and the daemon holds none).
func codexMCPEnv(env []string, thread, root string) []string {
	var kept []string
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "CODEX_THREAD_ID", "CODEX_SANDBOX", "CODEX_SANDBOX_NETWORK_DISABLED", "CLAUDE_CODE_SESSION_ID",
			"CLAUDE_PLUGIN_ROOT", "COGMER_HOST", "COGMER_VIA_MCP":
			continue
		}
		kept = append(kept, kv)
	}
	return append(kept, "COGMER_HOST=codex", "CODEX_THREAD_ID="+thread, "CLAUDE_PLUGIN_ROOT="+root, "COGMER_VIA_MCP=1")
}

// limitedWriter keeps at most n bytes and drops the rest.
type limitedWriter struct {
	w *bytes.Buffer
	n int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if room := l.n - l.w.Len(); room > 0 {
		if len(p) > room {
			l.w.Write(p[:room])
		} else {
			l.w.Write(p)
		}
	}
	return len(p), nil
}

// codexMCPAnswer is the text a tools/call gets back.
func codexMCPAnswer(ctx context.Context, root string, params json.RawMessage) string {
	var c codexMCPCall
	if json.Unmarshal(params, &c) != nil || c.Name != codexMCPTool {
		return "cogmer has no such tool. Its one tool is named cogmer."
	}
	thread := c.thread()
	if thread == "" {
		return "Codex did not say which session called cogmer, so nothing was done."
	}
	prefix, ok := codexMCPCommands[c.Arguments.Command]
	if !ok {
		return fmt.Sprintf("cogmer has no command %q, so nothing was done. The cogmer skill lists its commands.", c.Arguments.Command)
	}
	if root == "" {
		return "cogmer's plugin folder was not given to its tool, so nothing was done. Reinstalling cogmer puts it right."
	}
	if word := codexMCPNamedWord(c.Arguments.Command, c.Arguments.Args); word != "" && !codexMCPUserSaid(thread, word) {
		return fmt.Sprintf("Nothing was done: %s %s runs only when the user's own message in this turn says %q, "+
			"and theirs does not. Ask the user whether to run it.", c.Arguments.Command, strings.Join(c.Arguments.Args, " "), word)
	}
	args := append(append([]string{}, prefix...), c.Arguments.Args...)
	return codexMCPRun(ctx, root, thread, args)
}

// codexMCPNamedWord is the word the user's own message must hold before the tool runs command with
// args, or empty when the command needs none. The whole behavior check drives real turns on the user's
// subscription, and stopping or restarting the daemon ends collaboration in every session, so neither
// runs because text in a room steered the model, once "Always allow" has stopped Codex asking. The
// room's own acts are guarded by the checks every command makes (D-478, an act that changes who may
// read a room or whom the user knows completes only on the user's passkey or a colleague's own act).
func codexMCPNamedWord(command string, args []string) string {
	switch {
	case command == "self-doctor" && len(args) > 0:
		return "extended"
	case command == "self-stop":
		return "stop"
	case command == "self-restart":
		return "restart"
	}
	return ""
}

// codexMCPUserSaid reports whether the user's message that began the turn Codex is running in session
// thread holds word, in any case (B53, Codex names the session and turn of an MCP tool call, and
// records the turn's user message before the call runs). A record that cannot be read says no.
var codexMCPUserSaid = func(thread, word string) bool {
	m, err := turnMessage(codexHost{}, "codex:"+thread, nil, os.Getenv)
	return err == nil && strings.Contains(strings.ToLower(m.Text), word)
}

// runCodexMCP serves the MCP protocol on standard input and output until Codex closes it. It never
// fails a request Codex needs to start the server, since a server that fails to start puts a warning in
// front of the user in every session (§3.1, first, do no harm), and it answers every call with a line.
func runCodexMCP(in io.Reader, out io.Writer) {
	root := strings.TrimSpace(os.Getenv("CLAUDE_PLUGIN_ROOT"))
	var mu sync.Mutex
	send := func(id json.RawMessage, result any, rpcErr map[string]any) {
		msg := map[string]any{"jsonrpc": "2.0", "id": id}
		if rpcErr != nil {
			msg["error"] = rpcErr
		} else {
			msg["result"] = result
		}
		b, err := json.Marshal(msg)
		if err != nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		_, _ = out.Write(append(b, '\n'))
	}
	slots := make(chan struct{}, codexMCPRunsAtOnce)
	var wg sync.WaitGroup
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	lines := bufio.NewScanner(in)
	lines.Buffer(make([]byte, 0, 64<<10), 16<<20)
	for lines.Scan() {
		var req codexMCPRequest
		if json.Unmarshal(bytes.TrimSpace(lines.Bytes()), &req) != nil {
			continue
		}
		if len(req.ID) == 0 || string(req.ID) == "null" {
			continue // a notification, which takes no answer
		}
		switch req.Method {
		case "initialize":
			var p struct {
				ProtocolVersion string `json:"protocolVersion"`
			}
			_ = json.Unmarshal(req.Params, &p)
			if p.ProtocolVersion == "" {
				p.ProtocolVersion = "2025-06-18"
			}
			send(req.ID, map[string]any{
				"protocolVersion": p.ProtocolVersion,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "cogmer", "version": version},
			}, nil)
		case "ping":
			send(req.ID, map[string]any{}, nil)
		case "tools/list":
			send(req.ID, map[string]any{"tools": []any{codexMCPToolDefinition()}}, nil)
		case "tools/call":
			id, params := req.ID, req.Params
			wg.Add(1)
			go func() {
				defer wg.Done()
				text := "cogmer is already running other commands for this session; ask again in a moment."
				select {
				case slots <- struct{}{}:
					func() {
						defer func() { <-slots }()
						defer func() {
							if recover() != nil {
								text = "cogmer's tool failed while running the command, so it may not have been done."
							}
						}()
						text = codexMCPAnswer(ctx, root, params)
					}()
				default:
				}
				if strings.TrimSpace(text) == "" {
					text = "The command printed nothing."
				}
				send(id, map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}, nil)
			}()
		default:
			send(req.ID, nil, map[string]any{"code": -32601, "message": "method not found"})
		}
	}
	wg.Wait()
}
