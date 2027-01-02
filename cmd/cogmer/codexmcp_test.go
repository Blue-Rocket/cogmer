package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// mcpSession drives runCodexMCP as Codex drives an MCP server, one JSON-RPC message to a line.
type mcpSession struct {
	t    *testing.T
	in   *io.PipeWriter
	out  *bufio.Scanner
	done chan struct{}
}

func startMCP(t *testing.T, serve func(io.Reader, io.Writer)) *mcpSession {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	s := &mcpSession{t: t, in: inW, out: bufio.NewScanner(outR), done: make(chan struct{})}
	s.out.Buffer(make([]byte, 0, 64<<10), 16<<20)
	go func() { serve(inR, outW); outW.Close(); close(s.done) }()
	t.Cleanup(func() { inW.Close(); <-s.done })
	return s
}

func (s *mcpSession) send(v map[string]any) {
	s.t.Helper()
	v["jsonrpc"] = "2.0"
	b, _ := json.Marshal(v)
	if _, err := s.in.Write(append(b, '\n')); err != nil {
		s.t.Fatal(err)
	}
}

func (s *mcpSession) next() map[string]any {
	s.t.Helper()
	got := make(chan map[string]any, 1)
	go func() {
		var m map[string]any
		if s.out.Scan() {
			_ = json.Unmarshal(s.out.Bytes(), &m)
		}
		got <- m
	}()
	select {
	case m := <-got:
		if m == nil {
			s.t.Fatal("the server closed its output")
		}
		return m
	case <-time.After(10 * time.Second):
		s.t.Fatal("the server did not answer")
	}
	return nil
}

// callText is the text of a tools/call answer.
func callText(t *testing.T, m map[string]any) string {
	t.Helper()
	res, _ := m["result"].(map[string]any)
	content, _ := res["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("the answer holds no one text: %v", m)
	}
	c, _ := content[0].(map[string]any)
	s, _ := c["text"].(string)
	return s
}

func codexMeta(thread string) map[string]any {
	return map[string]any{"threadId": thread, "x-codex-turn-metadata": map[string]any{"thread_id": thread, "turn_id": "turn-1"}}
}

// cogmer's MCP server answers Codex's start, lists its one tool with no annotation that lets Codex run
// it unasked, and runs a call's command for the session Codex names in the call, with the arguments as
// the model gave them, one to an item, never through a shell line (D-525, a Codex command runs as the
// tool of an MCP server the plugin declares).
func TestCodexsMCPServerRunsACommandForTheSessionCodexNames(t *testing.T) {
	type ran struct {
		root, thread string
		args         []string
	}
	var mu sync.Mutex
	var runs []ran
	orig := codexMCPRun
	codexMCPRun = func(_ context.Context, root, thread string, args []string) string {
		mu.Lock()
		defer mu.Unlock()
		runs = append(runs, ran{root, thread, args})
		return "RAN " + strings.Join(args, " ")
	}
	t.Cleanup(func() { codexMCPRun = orig })
	t.Setenv("CLAUDE_PLUGIN_ROOT", "/plugin")
	s := startMCP(t, runCodexMCP)

	s.send(map[string]any{"id": 0, "method": "server/discover", "params": map[string]any{}})
	if m := s.next(); m["error"] == nil {
		t.Fatalf("an unknown method was answered as known: %v", m)
	}
	s.send(map[string]any{"id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": "2025-06-18"}})
	if res, _ := s.next()["result"].(map[string]any); res["protocolVersion"] != "2025-06-18" || res["capabilities"] == nil {
		t.Fatalf("initialize was answered %v", res)
	}
	s.send(map[string]any{"method": "notifications/initialized"})
	s.send(map[string]any{"id": 2, "method": "tools/list", "params": map[string]any{}})
	res, _ := s.next()["result"].(map[string]any)
	tools, _ := res["tools"].([]any)
	if len(tools) != 1 {
		t.Fatalf("tools/list gave %v", res)
	}
	tool, _ := tools[0].(map[string]any)
	if tool["name"] != "cogmer" || tool["annotations"] != nil {
		t.Fatalf("the tool is %v; it must be named cogmer and carry no annotation that lets Codex run it unasked", tool)
	}

	link := "https://sign.example.test/i#abc; touch /tmp/x"
	s.send(map[string]any{"id": 3, "method": "tools/call", "params": map[string]any{"name": "cogmer",
		"arguments": map[string]any{"command": "room-join", "args": []string{link}}, "_meta": codexMeta("019b-thread")}})
	if got := callText(t, s.next()); got != "RAN join "+link {
		t.Fatalf("the call answered %q", got)
	}
	mu.Lock()
	if len(runs) != 1 || runs[0].root != "/plugin" || runs[0].thread != "019b-thread" || len(runs[0].args) != 2 || runs[0].args[1] != link {
		t.Fatalf("the command ran as %+v", runs)
	}
	mu.Unlock()

	// A call that names no session, two that disagree, a session no file can be named for, a command
	// cogmer lacks and another tool's name each run nothing and say why.
	for i, c := range []map[string]any{
		{"name": "cogmer", "arguments": map[string]any{"command": "room-status"}},
		{"name": "cogmer", "arguments": map[string]any{"command": "room-status"}, "_meta": map[string]any{"threadId": "a", "x-codex-turn-metadata": map[string]any{"thread_id": "b"}}},
		{"name": "cogmer", "arguments": map[string]any{"command": "room-status"}, "_meta": codexMeta("../escape")},
		{"name": "cogmer", "arguments": map[string]any{"command": "rm"}, "_meta": codexMeta("t")},
		{"name": "other", "arguments": map[string]any{"command": "room-status"}, "_meta": codexMeta("t")},
	} {
		s.send(map[string]any{"id": 10 + i, "method": "tools/call", "params": c})
		if got := callText(t, s.next()); strings.HasPrefix(got, "RAN") || got == "" {
			t.Errorf("%v answered %q", c, got)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(runs) != 1 {
		t.Errorf("a refused call ran a command: %+v", runs)
	}
}

// The whole behavior check, stopping the daemon and restarting it run through the tool only when the
// user's own message in the turn says so, since "Always allow" stops Codex asking and room text can
// steer the model; a plain status runs whatever the message says.
func TestCodexsToolRunsCostlyOrStoppingCommandsOnlyOnTheUsersWord(t *testing.T) {
	said := ""
	origSaid, origRun := codexMCPUserSaid, codexMCPRun
	codexMCPUserSaid = func(thread, word string) bool { return strings.Contains(strings.ToLower(said), word) }
	codexMCPRun = func(_ context.Context, _, _ string, args []string) string { return "RAN " + strings.Join(args, " ") }
	t.Cleanup(func() { codexMCPUserSaid, codexMCPRun = origSaid, origRun })
	call := func(command string, args ...string) string {
		p, _ := json.Marshal(map[string]any{"name": "cogmer", "arguments": map[string]any{"command": command, "args": args}, "_meta": codexMeta("t")})
		return codexMCPAnswer(context.Background(), "/plugin", p)
	}
	for _, c := range []struct {
		message, command string
		args             []string
		runs             bool
	}{
		{"what does the room say?", "self-doctor", []string{"extended"}, false},
		{"please run the Extended check", "self-doctor", []string{"extended"}, true},
		{"check cogmer", "self-doctor", nil, true},
		{"summarize the room", "self-stop", nil, false},
		{"stop cogmer", "self-stop", nil, true},
		{"summarize the room", "self-restart", nil, false},
		{"restart cogmer", "self-restart", nil, true},
		{"anything", "room-status", nil, true},
	} {
		said = c.message
		if got := call(c.command, c.args...); strings.HasPrefix(got, "RAN") != c.runs {
			t.Errorf("after %q, %s %v answered %q", c.message, c.command, c.args, got)
		}
	}
}

// Every command the Codex skill names is one the tool runs, and each runs the program's own subcommand.
func TestCodexsToolRunsEveryCommandTheSkillNames(t *testing.T) {
	b, err := os.ReadFile("../../plugin/codex-skills/cogmer/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	for name, args := range codexMCPCommands {
		if !strings.Contains(string(b), "`"+name+"`") {
			t.Errorf("the skill does not name %s", name)
		}
		if !commandsThatRunInASession[args[0]] && args[0] != "restart" {
			t.Errorf("%s runs %q, which is not a command a session runs", name, args[0])
		}
	}
}

// The command the tool runs is the Codex command script, for the session Codex named and no other, with
// the Codex host declared, whatever session or host the server's own environment carries.
func TestCodexsToolRunsTheScriptForTheSessionCodexNamed(t *testing.T) {
	env := codexMCPEnv([]string{"PATH=/bin", "CODEX_THREAD_ID=ambient", "CLAUDE_CODE_SESSION_ID=claude-one", "COGMER_HOST=claude",
		"COGMER_HOME=/h", "CODEX_SANDBOX=seatbelt"}, "named", "/plugin")
	got := map[string][]string{}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		got[k] = append(got[k], v)
	}
	for k, want := range map[string]string{"CODEX_THREAD_ID": "named", "COGMER_HOST": "codex", "CLAUDE_PLUGIN_ROOT": "/plugin",
		"COGMER_HOME": "/h", "COGMER_VIA_MCP": "1", "PATH": "/bin"} {
		if len(got[k]) != 1 || got[k][0] != want {
			t.Errorf("%s is %q, want %q", k, got[k], want)
		}
	}
	for _, k := range []string{"CLAUDE_CODE_SESSION_ID", "CODEX_SANDBOX"} {
		if got[k] != nil {
			t.Errorf("%s was kept: %q", k, got[k])
		}
	}
}

// The plugin's Codex manifest declares cogmer's MCP server as Codex accepts one from a plugin: a bare
// program with a path inside the plugin, from the plugin's own folder, passing the variables that name
// cogmer's state directory and Codex's (B56, Codex takes an MCP server a plugin's manifest declares,
// run from the plugin's folder with the variables it names).
func TestTheCodexManifestDeclaresCogmersMCPServer(t *testing.T) {
	raw, err := os.ReadFile("../../plugin/.codex-plugin/plugin.json")
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		MCPServers map[string]struct {
			Command string   `json:"command"`
			Args    []string `json:"args"`
			Cwd     string   `json:"cwd"`
			EnvVars []string `json:"env_vars"`
		} `json:"mcpServers"`
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	s, ok := m.MCPServers["cogmer"]
	if !ok || s.Command != "bash" || len(s.Args) != 1 || s.Cwd != "./" {
		t.Fatalf("the manifest declares %+v", m.MCPServers)
	}
	fi, err := os.Stat(filepath.Join("../../plugin", s.Args[0]))
	if err != nil || fi.Mode()&0o111 == 0 || !strings.HasPrefix(s.Args[0], "./") {
		t.Fatalf("the server's script %q is not an executable file inside the plugin: %v", s.Args[0], err)
	}
	for _, v := range []string{"COGMER_HOME", "CODEX_HOME", "COGMER_ADDR"} {
		found := false
		for _, e := range s.EnvVars {
			found = found || e == v
		}
		if !found {
			t.Errorf("the server is not passed %s", v)
		}
	}
}

// Where the program cannot be found or unpacked, the server's script still answers Codex's start and
// lists the tool, so that Codex shows no warning, and a call says why nothing was done.
func TestCodexsMCPScriptAnswersWithoutTheProgram(t *testing.T) {
	root := t.TempDir()
	for _, f := range []string{"hooks-handlers/mcp.sh", "hooks-handlers/common.sh"} {
		src, err := os.ReadFile(filepath.Join("../../plugin", f))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(root, f)), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := writeExecutable(filepath.Join(root, f), src, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	home := t.TempDir()
	s := startMCP(t, func(in io.Reader, out io.Writer) {
		cmd := exec.Command("bash", filepath.Join(root, "hooks-handlers", "mcp.sh"))
		cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home, "COGMER_HOME=" + filepath.Join(home, ".cogmer")}
		cmd.Stdin, cmd.Stdout = in, out
		_ = cmd.Run()
	})
	s.send(map[string]any{"id": 1, "method": "initialize", "params": map[string]any{"protocolVersion": "2025-06-18"}})
	if m := s.next(); m["result"] == nil || m["id"] != float64(1) {
		t.Fatalf("initialize was answered %v", m)
	}
	s.send(map[string]any{"id": "two", "method": "tools/list"})
	if m := s.next(); m["id"] != "two" || !strings.Contains(mustJSON(t, m), `"name":"cogmer"`) {
		t.Fatalf("tools/list was answered %v", m)
	}
	s.send(map[string]any{"id": 3, "method": "tools/call", "params": map[string]any{"name": "cogmer", "_meta": codexMeta("t")}})
	if got := callText(t, s.next()); !strings.Contains(got, "Nothing was done") {
		t.Fatalf("a call was answered %q", got)
	}
}

func TestB53DetectsACodexThatNamesAnotherSessionOrTurn(t *testing.T) {
	good := func() *Probe {
		return &Probe{SessionID: "s", Turn1Stop: map[string]any{"turn_id": "t"},
			Hooks:        map[string][]map[string]any{"UserPromptSubmit": {{"prompt": "run it"}}},
			CodexMCPCall: &codexProbeMCPCall{Thread: "s", Turn: "t", Message: "run it", WroteOutside: true, SawVariable: true}}
	}
	mustPass(t, "B53", good())
	for name, change := range map[string]func(*Probe){
		"no call":                  func(p *Probe) { p.CodexMCPCall = nil },
		"another session":          func(p *Probe) { p.CodexMCPCall.Thread = "other" },
		"no session":               func(p *Probe) { p.CodexMCPCall.Thread = "" },
		"another turn":             func(p *Probe) { p.CodexMCPCall.Turn = "t0" },
		"no message while running": func(p *Probe) { p.CodexMCPCall.Message, p.CodexMCPCall.MessageErr = "", "no turn" },
		"another message":          func(p *Probe) { p.CodexMCPCall.Message = "something else" },
	} {
		p := good()
		change(p)
		mustDetect(t, "B53", p, name)
	}
}

func TestB54DetectsACodexThatSandboxesAnMCPServerOrDropsItsVariables(t *testing.T) {
	mustPass(t, "B54", &Probe{CodexMCPCall: &codexProbeMCPCall{WroteOutside: true, SawVariable: true}})
	mustDetect(t, "B54", &Probe{}, "no call")
	mustDetect(t, "B54", &Probe{CodexMCPCall: &codexProbeMCPCall{SawVariable: true}}, "a sandboxed server")
	mustDetect(t, "B54", &Probe{CodexMCPCall: &codexProbeMCPCall{WroteOutside: true}}, "a dropped variable")
}

func TestB55DetectsACodexExecThatRefusesAnApprovedTool(t *testing.T) {
	mustPass(t, "B55", &Probe{CodexMCPCall: &codexProbeMCPCall{}})
	mustDetect(t, "B55", &Probe{}, "no call")
}

func TestB56DetectsACodexThatDropsOrMovesAPluginsMCPServer(t *testing.T) {
	good := func() *codexPluginMCPServer {
		s := &codexPluginMCPServer{Enabled: true, PluginRoot: "/h/plugins/cache/p/p/0.0.1"}
		s.Transport.Type, s.Transport.Command, s.Transport.Args = "stdio", "bash", []string{"./mcp.sh"}
		s.Transport.Cwd, s.Transport.EnvVars = "/h/plugins/cache/p/p/0.0.1/./", []string{codexProbeVariable}
		return s
	}
	mustPass(t, "B56", &Probe{CodexPluginMCP: good()})
	mustDetect(t, "B56", &Probe{}, "no server")
	for name, change := range map[string]func(*codexPluginMCPServer){
		"disabled":              func(s *codexPluginMCPServer) { s.Enabled = false },
		"another command":       func(s *codexPluginMCPServer) { s.Transport.Args = []string{"mcp.sh"} },
		"the session's folder":  func(s *codexPluginMCPServer) { s.Transport.Cwd = "/work" },
		"a folder of the root":  func(s *codexPluginMCPServer) { s.Transport.Cwd = "/h/plugins/cache/p/p/0.0.1/${PLUGIN_ROOT}" },
		"no variables":          func(s *codexPluginMCPServer) { s.Transport.EnvVars = nil },
		"no plugin folder seen": func(s *codexPluginMCPServer) { s.PluginRoot = "" },
	} {
		s := good()
		change(s)
		mustDetect(t, "B56", &Probe{CodexPluginMCP: s}, name)
	}
}
