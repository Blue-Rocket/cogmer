package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// --- a typed command's arguments, taken from what the user typed ---
//
// The host puts what the user typed after a command into the command's shell line before a shell
// reads it, so text a colleague sent, pasted after a command, could run as a command on the user's
// computer, with nothing but the host's permission check in the way. A command file therefore gives
// its shell line no argument, only typedArgsFlag, and the program takes the arguments from what the
// prompt hook handed the daemon as the user submitted the command (B33, a project or plugin command
// reaches UserPromptSubmit with the text as typed; B45, a typed command reaches UserPromptSubmit
// before the command's shell lines run), split on white space and read by no shell (D-511, a typed
// command's arguments reach the program from what its prompt hook heard, and never through a shell).

// typedArgsFlag, in place of a command's arguments, says to take them from what the user typed.
const typedArgsFlag = "--typed"

// typedSubcommands are the program's subcommands each typed command runs, so that a command's
// shell line takes only the arguments of the command the user typed for it.
var typedSubcommands = map[string][]string{
	"peer-forget": {"forget"}, "peer-pair": {"pair"}, "peer-rename": {"rename"},
	"room-cancel-invite": {"cancel-invite"}, "room-create": {"create"}, "room-invite": {"invite"},
	"room-join": {"join"}, "room-remove": {"remove"}, "room-revoke": {"revoke", "remove"},
	"self-doctor": {"health"}, "self-name": {"name"},
}

// typedArgsFor is the arguments session sid's user typed after the command that runs sub, from
// what the daemon heard, or false when the daemon holds no such command for the session.
func typedArgsFor(sid, sub string) ([]string, bool) {
	if sid == "" {
		return nil, false
	}
	var res struct {
		Typed   bool     `json:"typed"`
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}
	if err := postLocalWithin("/act/typed-args", typedArgsRequest{Session: sid}, &res, 3*time.Second); err != nil || !res.Typed {
		return nil, false
	}
	for _, s := range typedSubcommands[res.Command] {
		if s == sub {
			return res.Args, true
		}
	}
	return nil, false
}

// typedArgsOrExit is typedArgsFor for this process's session, or it says why the command did nothing
// and exits. A command run without the arguments the user gave could do something else, such as
// create an ordinary room where they asked for one only shown, so it never runs without them.
func typedArgsOrExit(sub string) []string {
	if args, ok := typedArgsFor(sessionID(), sub); ok {
		return args
	}
	fmt.Println("Nothing was done: cogmer did not hear what you typed after this command, which happens when its program was not running as you sent it. It is running now, so send the command again.")
	os.Exit(0)
	return nil
}

// stdinArgsFlag, in place of a command's arguments, says to read them from standard input, one to a
// line. A skill has the model write the user's words there, inside a quoted here-document, which a
// shell passes on as written, so that no shell reads a name or link the user gave (D-511).
const stdinArgsFlag = "--stdin"

// maxStdinArgs bounds what is read for a command's arguments.
const maxStdinArgs = 64 << 10

// stdinArgs is the arguments on in, one to a line, with blank lines and the white space around each
// argument left out.
func stdinArgs(in io.Reader) []string {
	raw, _ := io.ReadAll(io.LimitReader(in, maxStdinArgs))
	args := []string{}
	for _, line := range strings.Split(string(raw), "\n") {
		if line = strings.TrimSpace(line); line != "" {
			args = append(args, line)
		}
	}
	return args
}
