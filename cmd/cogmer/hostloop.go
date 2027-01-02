package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// --- a local Cowork session, whose hooks run on the user's computer and whose shell does not ---
//
// Claude Desktop runs a Cowork session that is "only on this computer" with its hooks on the user's
// computer and its model's shell in a Linux sandbox apart from it (B52). The hooks reach the computer's
// daemon, which captures and delivers the session's turns as it does a Claude Code session's, but the
// host refuses a command's own shell lines there, and the model's shell reaches no cogmer: a cogmer run
// in the sandbox has no rooms and stops after each command. So the prompt hook of a command the user
// types in such a session carries the command out itself, on the computer, with the lines the
// command's file gives, and hands the model their output with the user's message (D-524, a local
// Cowork session's typed commands are carried out by its prompt hook on the user's computer).

// hostLoopVar is set in the environment of a command the prompt hook runs for a local Cowork session,
// so that the command script knows it runs on the computer and not in the session's sandbox.
const hostLoopVar = "COGMER_HOSTLOOP_HOOK"

// hostLoopDirMark is what the folder Claude Desktop gives a local Cowork session's hooks as Claude
// Code's folder holds in its path (B52).
const hostLoopDirMark = "/claude-hostloop-plugins/"

// hostLoopSession reports whether this hook runs for a session whose shell runs apart from its hooks:
// a Cowork session that Claude Desktop runs on the user's computer.
func hostLoopSession(getenv func(string) string) bool {
	if getenv("CLAUDE_CODE_ENTRYPOINT") == "remote_cowork" || getenv("CLAUDE_CODE_REMOTE") == "true" {
		return false
	}
	return strings.Contains(filepath.ToSlash(getenv("CLAUDE_CONFIG_DIR")), hostLoopDirMark)
}

// hostLoopRunTimeout bounds the commands the hook runs for one typed command, below the time a host
// gives a hook. A command that waits for the user's passkey returns once it has opened the page.
const hostLoopRunTimeout = 50 * time.Second

// commandLine is a command file's shell line: the command script and the words it is given, none of
// them the user's.
var commandLine = regexp.MustCompile("(?m)^!`bash \"\\$\\{CLAUDE_PLUGIN_ROOT\\}/cli\\.sh\" ([a-z][a-z-]*(?: --typed)?)`$")

var commandName = regexp.MustCompile(`^[a-z][a-z-]{0,40}$`)

// hostLoopLines is the words each shell line of the command file for name gives the command script,
// in order, read from the plugin's own files, or nil when the plugin has no such command.
func hostLoopLines(root, name string) [][]string {
	if root == "" || !commandName.MatchString(name) {
		return nil
	}
	src, err := os.ReadFile(filepath.Join(root, "commands", name+".md"))
	if err != nil {
		return nil
	}
	var lines [][]string
	for _, m := range commandLine.FindAllStringSubmatch(string(src), -1) {
		lines = append(lines, strings.Fields(m[1]))
	}
	return lines
}

// runHostLoopScript runs the command script with args for session sid, and answers what it printed. A
// variable, so that a test need not run the script.
var runHostLoopScript = func(ctx context.Context, root, sid string, args []string) string {
	cmd := exec.CommandContext(ctx, "bash", append([]string{filepath.Join(root, "cli.sh")}, args...)...)
	cmd.Env = append(os.Environ(), "CLAUDE_CODE_SESSION_ID="+sid, "COGMER_HOST=claude", "CLAUDE_PLUGIN_ROOT="+root, hostLoopVar+"=1")
	var out bytes.Buffer
	cmd.Stdout = &limitedWriter{w: &out, n: maxCodexRunOutput}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Run(); err != nil && ctx.Err() != nil {
		fmt.Fprintf(&out, "\nThe command did not finish within %s, so what it did is unknown; %s says where this session stands.\n",
			hostLoopRunTimeout, commandText("/cogmer:room-status"))
	}
	return out.String()
}

// hostLoopContext carries out the command name, which the user of session sid typed, with the lines
// its file gives, and tells the model that it was carried out, what it printed, and not to run it. It
// is empty when the plugin gives no such command.
func hostLoopContext(root, sid, name string) string {
	if !sessionIDForm.MatchString(sid) {
		return ""
	}
	lines := hostLoopLines(root, name)
	if len(lines) == 0 {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), hostLoopRunTimeout)
	defer cancel()
	var out strings.Builder
	for _, args := range lines {
		out.WriteString(runHostLoopScript(ctx, root, sid, args))
		if ctx.Err() != nil {
			break
		}
	}
	return fmt.Sprintf(hostLoopContextFrame, commandText("/cogmer:"+name), out.String())
}

// hostLoopContextFrame wraps what a command the hook carried out printed, in the block each command
// file tells the model to take as its output.
const hostLoopContextFrame = "<cogmer-command-output>\ncogmer has carried out %s on the user's computer as the user sent it, since the shell you run commands in here is a sandbox that cannot reach cogmer. " +
	"What it printed follows, and it is that command's output: where the command's section \"What happened\" shows a note in place of the output, take this in its place, " +
	"and do not run the command or cogmer's program yourself, with the Bash tool or any other way, since a run in the sandbox does nothing.\n%s</cogmer-command-output>\n"

// hostLoopCommand is hostLoopContext for a command typed in a Claude Code session whose shell runs
// apart from its hooks, once the daemon has heard it, and empty for any other session, whose host
// runs the command's own lines.
func hostLoopCommand(payload map[string]any, host Host, name string) string {
	if host.Name() != "claude" || !hostLoopSession(os.Getenv) {
		return ""
	}
	sid, _ := payload["session_id"].(string)
	return hostLoopContext(os.Getenv("CLAUDE_PLUGIN_ROOT"), sid, name)
}
