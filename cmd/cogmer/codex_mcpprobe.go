package main

import (
	"bufio"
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

// --- the behavior check's MCP server, and its read of an MCP server a plugin declares ---

// codexProbeMCPCall is what the probe's MCP server recorded of a call of its tool (B53, B54, B55).
type codexProbeMCPCall struct {
	// Thread and Turn are the session and turn Codex named in the call.
	Thread string `json:"thread"`
	Turn   string `json:"turn"`
	// Message is the user's message of the running turn that the message check read from the rollout
	// while the call ran, and MessageErr why it read none.
	Message    string `json:"message"`
	MessageErr string `json:"message_err"`
	// WroteOutside is whether the server could write a file outside the workspace sandbox, and
	// SawVariable whether it was given the variable its configuration names.
	WroteOutside bool `json:"wrote_outside"`
	SawVariable  bool `json:"saw_variable"`
}

// codexProbeVariable is the variable the probe's MCP server's configuration names for Codex to pass.
const codexProbeVariable = "COGMER_PROBE_VARIABLE"

// codexProbeMCPArgs is the configuration that declares the probe's MCP server to codex exec, with its
// one tool approved, as "Always allow" approves cogmer's.
func codexProbeMCPArgs(self, dir, outside string) []string {
	q := strconv.Quote
	return []string{
		"-c", "mcp_servers.cogmerprobe.command=" + q(self),
		"-c", fmt.Sprintf("mcp_servers.cogmerprobe.args=[%s,%s,%s]", q("codex-probe-mcp"), q(dir), q(outside)),
		"-c", fmt.Sprintf("mcp_servers.cogmerprobe.env_vars=[%s,%s]", q(codexProbeVariable), q("CODEX_HOME")),
		"-c", "mcp_servers.cogmerprobe.tools.probe_ping.approval_mode=" + q("approve"),
	}
}

// runCodexProbeMCP is the probe's MCP server, reachable only from a locally requested behavior check: it
// records what each call of its tool carried in dir, and writes a file in outside, a folder outside the
// probe's sandbox.
func runCodexProbeMCP(dir, outside string, in io.Reader, out io.Writer) {
	send := func(id json.RawMessage, result any) {
		b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
		_, _ = out.Write(append(b, '\n'))
	}
	lines := bufio.NewScanner(in)
	lines.Buffer(make([]byte, 0, 64<<10), 16<<20)
	for lines.Scan() {
		var req codexMCPRequest
		if json.Unmarshal(lines.Bytes(), &req) != nil || len(req.ID) == 0 {
			continue
		}
		switch req.Method {
		case "initialize":
			send(req.ID, map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{"tools": map[string]any{}},
				"serverInfo": map[string]any{"name": "cogmerprobe", "version": version}})
		case "tools/list":
			send(req.ID, map[string]any{"tools": []any{map[string]any{"name": "probe_ping", "description": "cogmer's behavior check.",
				"inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}}}})
		case "tools/call":
			var c struct {
				Meta struct {
					ThreadID string `json:"threadId"`
					Turn     struct {
						TurnID string `json:"turn_id"`
					} `json:"x-codex-turn-metadata"`
				} `json:"_meta"`
			}
			_ = json.Unmarshal(req.Params, &c)
			rec := codexProbeMCPCall{Thread: c.Meta.ThreadID, Turn: c.Meta.Turn.TurnID, SawVariable: os.Getenv(codexProbeVariable) == "1"}
			if m, err := turnMessage(codexHost{}, "codex:"+rec.Thread, nil, os.Getenv); err != nil {
				rec.MessageErr = err.Error()
			} else {
				rec.Message = m.Text
			}
			rec.WroteOutside = os.WriteFile(filepath.Join(outside, "mcp-server"), nil, 0o600) == nil
			b, _ := json.Marshal(rec)
			_ = os.WriteFile(filepath.Join(dir, "mcp-call.json"), b, 0o600)
			send(req.ID, map[string]any{"content": []any{map[string]any{"type": "text", "text": "PROBE-MCP-OK"}}})
		default:
			send(req.ID, map[string]any{})
		}
	}
}

// readCodexProbeMCPCall is what the probe's MCP server recorded in dir, or nil when no call reached it.
func readCodexProbeMCPCall(dir string) *codexProbeMCPCall {
	b, err := os.ReadFile(filepath.Join(dir, "mcp-call.json"))
	if err != nil {
		return nil
	}
	var c codexProbeMCPCall
	if json.Unmarshal(b, &c) != nil {
		return nil
	}
	return &c
}

// codexPluginMCPServer is how Codex holds an MCP server a plugin declares, as codex mcp get --json
// gives it, with the folder the plugin was installed in (B56).
type codexPluginMCPServer struct {
	Enabled   bool `json:"enabled"`
	Transport struct {
		Type    string   `json:"type"`
		Command string   `json:"command"`
		Args    []string `json:"args"`
		EnvVars []string `json:"env_vars"`
		Cwd     string   `json:"cwd"`
	} `json:"transport"`
	// PluginRoot is the folder Codex installed the plugin in, found apart from the server.
	PluginRoot string `json:"-"`
}

// checkPluginMCP is B56's check of what the probe read.
func checkPluginMCP(s *codexPluginMCPServer) error {
	if s == nil {
		return fmt.Errorf("Codex held no MCP server for the probe's plugin, whose manifest declares one")
	}
	t := s.Transport
	rel, err := filepath.Rel(s.PluginRoot, filepath.Clean(t.Cwd))
	switch {
	case !s.Enabled || t.Type != "stdio":
		return fmt.Errorf("Codex holds the plugin's MCP server as enabled=%v, transport %q, not an enabled stdio server", s.Enabled, t.Type)
	case t.Command != "bash" || len(t.Args) != 1 || t.Args[0] != "./mcp.sh":
		return fmt.Errorf("Codex holds the plugin's MCP server as %q %q, not the command its manifest declares", t.Command, t.Args)
	case s.PluginRoot == "" || err != nil || rel != ".":
		return fmt.Errorf("Codex runs the plugin's MCP server from %q, not the plugin's folder %q", t.Cwd, s.PluginRoot)
	case len(t.EnvVars) != 1 || t.EnvVars[0] != codexProbeVariable:
		return fmt.Errorf("Codex passes the plugin's MCP server the variables %q, not the one its manifest names", t.EnvVars)
	}
	return nil
}

// runCodexPluginMCPProbe installs a plugin whose manifest declares an MCP server in a Codex home of its
// own inside dir, and reads how Codex holds the server, starting nothing.
func runCodexPluginMCPProbe(dir string) *codexPluginMCPServer {
	root := filepath.Join(dir, "codexmcpprobe")
	src := filepath.Join(root, "src")
	plug := filepath.Join(src, "plugin")
	files := map[string]string{
		filepath.Join(plug, ".codex-plugin", "plugin.json"): `{"name":"cogmermcpprobe","version":"0.0.1","description":"a probe",` +
			`"mcpServers":{"cogmermcpprobe":{"command":"bash","args":["./mcp.sh"],"cwd":"./","env_vars":["` + codexProbeVariable + `"]}}}`,
		filepath.Join(plug, "mcp.sh"):                                "exit 0\n",
		filepath.Join(src, ".agents", "plugins", "marketplace.json"): `{"name":"cogmermcpprobe","plugins":[{"name":"cogmermcpprobe","source":{"source":"local","path":"./plugin"},"policy":{"installation":"AVAILABLE","authentication":"ON_INSTALL"},"category":"Productivity"}]}`,
	}
	for path, body := range files {
		if os.MkdirAll(filepath.Dir(path), 0o700) != nil || os.WriteFile(path, []byte(body), 0o600) != nil {
			return nil
		}
	}
	home := filepath.Join(root, "codexhome")
	if os.MkdirAll(home, 0o700) != nil {
		return nil
	}
	env := append(os.Environ(), "CODEX_HOME="+home)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	run := func(args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, codexExecutable(), args...)
		cmd.Dir, cmd.Env, cmd.Stdin = root, env, strings.NewReader("")
		return cmd.Output()
	}
	if _, err := run("plugin", "marketplace", "add", src); err != nil {
		return nil
	}
	if _, err := run("plugin", "add", "cogmermcpprobe@cogmermcpprobe"); err != nil {
		return nil
	}
	out, err := run("mcp", "get", "cogmermcpprobe", "--json")
	if err != nil {
		return nil
	}
	var s codexPluginMCPServer
	if json.Unmarshal(out, &s) != nil {
		return nil
	}
	found, _ := filepath.Glob(filepath.Join(home, "plugins", "cache", "cogmermcpprobe", "cogmermcpprobe", "*", ".codex-plugin"))
	if len(found) == 1 {
		s.PluginRoot = filepath.Dir(found[0])
	}
	return &s
}
