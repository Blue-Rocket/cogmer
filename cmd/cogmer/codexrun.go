package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// --- a Codex command run in the sandbox, carried out by the daemon ---
//
// Codex runs its model's commands in a sandbox that cannot write cogmer's state directory, and a grant
// that let it write there would let the model's shell, steered by room content, change the membership
// database itself and get past every check cogmer makes. So a command Codex runs in its sandbox writes
// nothing: it hands the daemon the command, its arguments and its session over the network, which is
// all the skill asks Codex for, and the daemon runs the command as a process of its own, outside the
// sandbox, where the command makes the same checks it makes anywhere (D-510, a Codex command in the
// sandbox is run by the daemon, and the routes only hooks and commands call require a proof that the
// caller can write the state directory).

// codexRunTimeout bounds a command the daemon runs for Codex. A command that waits for the user's
// passkey returns once it has opened the page, so none runs for long.
const codexRunTimeout = 5 * time.Minute

// maxCodexRunOutput bounds what a command run for Codex prints.
const maxCodexRunOutput = 1 << 20

// codexRunRefused are the commands the daemon does not run for Codex from the sandbox: stopping the
// daemon would end the request that asked, and the behavior check drives real turns on the user's
// subscription, so each needs Codex's run outside the sandbox.
var codexRunRefused = map[string]bool{"stop": true, "doctor": true}

// codexRunsAtOnce bounds how many commands the daemon runs for Codex at once.
const codexRunsAtOnce = 4

var codexRunSlots = make(chan struct{}, codexRunsAtOnce)

// codexCallRunning reports whether the Codex session thread's own record holds a call of sub that is
// still running, as the session's shell call of the command script leaves it (B46, Codex records a
// shell call with its turn before the call's output, in the turn of the user's message). A request
// naming another session, whose record shows no such call, is refused, so the model's shell in one
// session cannot run a command as another. A variable, so that a test can stand in for a rollout.
var codexCallRunning = func(thread, sub string) bool {
	_, err := turnMessage(codexHost{}, "codex:"+thread, []string{sub}, os.Getenv)
	if err == nil {
		return true
	}
	return !errors.Is(err, errNoPendingCall) && !errors.Is(err, errNoUserMessage) && !errors.Is(err, os.ErrNotExist)
}

var codexThreadPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
var pluginVersionPattern = regexp.MustCompile(`^[0-9A-Za-z.+-]{1,64}$`)

// codexRunRequest is a Codex command handed to the daemon from the sandbox.
type codexRunRequest struct {
	Thread     string   `json:"thread"`
	Args       []string `json:"args"`
	PluginRoot string   `json:"plugin_root,omitempty"`
}

// codexRunSelf is the program the daemon runs a command with, as a variable so a test can name it.
var codexRunSelf = os.Executable

// handleCodexRun runs a command Codex handed over from its sandbox and answers what it printed.
func (d *Daemon) handleCodexRun(w http.ResponseWriter, r *http.Request) {
	var req codexRunRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if !codexThreadPattern.MatchString(req.Thread) {
		http.Error(w, "no Codex session was named", http.StatusBadRequest)
		return
	}
	if len(req.Args) == 0 || !commandsThatRunInASession[req.Args[0]] || codexRunRefused[req.Args[0]] ||
		(req.Args[0] == "health" && len(req.Args) > 1) {
		http.Error(w, "not a command cogmer runs for Codex from its sandbox", http.StatusBadRequest)
		return
	}
	if !codexCallRunning(req.Thread, req.Args[0]) {
		// Said so that the model reads it as about this one command and how it was run, and neither as
		// a fault of the session nor as a refusal of any other command it ran beside it.
		http.Error(w, "Codex's record of this session shows no shell command of its own running "+req.Args[0]+
			", as when several commands run from one script, so this "+req.Args[0]+" was not run and nothing changed. "+
			"It says nothing about any other command. Run it again as a shell command on its own.", http.StatusForbidden)
		return
	}
	select {
	case codexRunSlots <- struct{}{}:
		defer func() { <-codexRunSlots }()
	default:
		http.Error(w, "cogmer is already running other commands for Codex; try again in a moment", http.StatusServiceUnavailable)
		return
	}
	// The plugin's folder counts only when it holds the plugin's command script, and its version is
	// read from there, never taken from the request.
	root, ver := "", ""
	if req.PluginRoot != "" && filepath.IsAbs(req.PluginRoot) {
		if fi, err := os.Stat(filepath.Join(req.PluginRoot, "codex-cli.sh")); err == nil && fi.Mode().IsRegular() {
			root = req.PluginRoot
			if b, err := os.ReadFile(filepath.Join(root, "VERSION")); err == nil {
				ver = strings.TrimSpace(string(b))
			}
		}
	}
	// The version of the plugin the command ran from, which the command script records where it
	// can write, so that the status can say when no Codex hook of that version has run.
	if pluginVersionPattern.MatchString(ver) {
		_ = os.WriteFile(filepath.Join(d.homeDirectory(), codexInstalledFile), []byte(ver+"\n"), 0o600)
	}
	self, err := codexRunSelf()
	if err != nil {
		http.Error(w, "cogmer's program could not be found", http.StatusInternalServerError)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), codexRunTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, self, req.Args...)
	cmd.Env = codexRunEnv(os.Environ(), d.homeDirectory(), req.Thread, root)
	var out bytes.Buffer
	cmd.Stdout = &limitedWriter{w: &out, n: maxCodexRunOutput}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Run(); err != nil && out.Len() == 0 {
		fmt.Fprintf(&out, "The command did not finish: %v\n", err)
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write(out.Bytes())
}

// codexRunEnv is the daemon's environment with the session's identity in place of any it carried, such
// as the session whose hook started the daemon: the Codex host, the session, the plugin's folder and
// the daemon's own state directory.
func codexRunEnv(env []string, home, thread, root string) []string {
	var kept []string
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "CODEX_THREAD_ID", "CODEX_SANDBOX", "CODEX_SANDBOX_NETWORK_DISABLED", "CLAUDE_CODE_SESSION_ID",
			"CLAUDE_PLUGIN_ROOT", "COGMER_HOST", "COGMER_HOME":
			continue
		}
		kept = append(kept, kv)
	}
	kept = append(kept, "COGMER_HOST=codex", "CODEX_THREAD_ID="+thread, "COGMER_HOME="+home)
	if root != "" {
		kept = append(kept, "CLAUDE_PLUGIN_ROOT="+root)
	}
	return kept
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

// codexNoNetworkLine is what a command says when Codex ran it in its sandbox with the network cut, so
// that it could not reach the daemon (D-457, a Codex command asks Codex each time for the access cogmer
// needs beyond the sandbox). A command Codex ran outside the sandbox, or with the network granted,
// reaches the daemon or can write the state directory, so it never gives this line, and the line never
// asks the user to allow a request they allowed. It names every way to give a command the network,
// since Codex's default mode refuses the request to leave the sandbox without showing it, and it
// states the cost of Codex's feature for asking beside it, since turning the feature on is the user's
// choice. The modes are named as Codex's /permissions shows them.
const codexNoNetworkLine = "Codex ran this command inside its sandbox, which cuts the network, so cogmer could not reach its program on this computer and nothing was done. " +
	"A cogmer command runs once Codex lets it reach the network: allow cogmer's request when Codex asks, or, where this chat refused it or never showed it, as Codex's \"Ask for approval\" mode does, " +
	"switch the chat to \"Approve for me\" or \"Full Access\" with /permissions and send the command again, or turn on Codex's feature for asking with codex features enable request_permissions_tool and start a new session, " +
	"after which Codex shows a small warning marker about a feature under development at the start of every session, with its text on F2, until suppress_unstable_features_warning = true is set in its config.toml."

// runCodexRun is the program's side of a command Codex runs in its sandbox: it writes nothing, hands
// the command to the daemon, and prints what the daemon's run of it printed.
func runCodexRun(args []string) {
	if len(args) >= 2 && args[1] == stdinArgsFlag {
		args = append([]string{args[0]}, stdinArgs(os.Stdin)...)
	}
	if len(args) == 0 {
		fmt.Println("No command was given.")
		return
	}
	if codexRunRefused[args[0]] || args[0] == "restart" || (args[0] == "health" && len(args) > 1) {
		fmt.Println("Codex ran this command inside its sandbox, from where cogmer cannot run it. Run it again outside the sandbox when Codex asks.")
		return
	}
	root := strings.TrimSpace(os.Getenv("CLAUDE_PLUGIN_ROOT"))
	req := codexRunRequest{Thread: strings.TrimSpace(os.Getenv("CODEX_THREAD_ID")), Args: args, PluginRoot: root}
	body, _ := json.Marshal(req)
	resp, err := localPost(localClient(codexRunTimeout+10*time.Second), "http://"+addr()+"/codex/command", body)
	// A refused connection reached this computer's network and found no daemon, so only a failure of
	// another kind, such as a sandbox's refusal to open the connection, is worded as a cut network, and
	// only when Codex marks the chat's network as cut (B38).
	if err != nil {
		if os.Getenv("CODEX_SANDBOX_NETWORK_DISABLED") == "1" && !errors.Is(err, syscall.ECONNREFUSED) {
			fmt.Println(codexNoNetworkLine)
			return
		}
		fmt.Println("cogmer's program is not running on this computer, and a command Codex runs inside its sandbox cannot start it. A new Codex session starts it, after which the command can run.")
		return
	}
	defer resp.Body.Close()
	var out bytes.Buffer
	_, _ = out.ReadFrom(io.LimitReader(resp.Body, maxCodexRunOutput))
	if resp.StatusCode != http.StatusOK {
		fmt.Printf("cogmer did not run the command: %s\n", strings.TrimSpace(out.String()))
		return
	}
	_, _ = os.Stdout.Write(out.Bytes())
}
