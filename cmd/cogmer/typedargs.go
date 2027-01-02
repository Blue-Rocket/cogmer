package main

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode"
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
	args, ok, _ := typedArgsHeard(sid, sub)
	return args, ok
}

// typedArgsHeard is typedArgsFor, and whether the daemon answered at all, so that a command the
// daemon heard no prompt for, as one written inside a longer message, which the host does not run as
// a command and hands the prompt hook as ordinary text, is told apart from cogmer not running.
func typedArgsHeard(sid, sub string) (args []string, ok, answered bool) {
	if sid == "" {
		return nil, false, false
	}
	var res struct {
		Typed   bool     `json:"typed"`
		Command string   `json:"command"`
		Args    []string `json:"args"`
		Rest    string   `json:"rest"`
	}
	if err := postLocalWithin("/act/typed-args", typedArgsRequest{Session: sid}, &res, 3*time.Second); err != nil {
		return nil, false, false
	}
	if !res.Typed {
		return nil, false, true
	}
	for _, s := range typedSubcommands[res.Command] {
		if s == sub {
			return splitTyped(sub, res.Rest), true, true
		}
	}
	return nil, false, true
}

// oneNameSubcommands take one name, which may hold spaces, so the whole of what the user typed after
// the command is that name.
var oneNameSubcommands = map[string]bool{"forget": true, "invite": true, "cancel-invite": true, "remove": true, "revoke": true, "name": true}

// quotePairs are the quotation marks a user may put around a name, straight or curly, each with the
// mark that closes it.
var quotePairs = map[rune]rune{'"': '"', '\'': '\'', '“': '”', '‘': '’', '«': '»'}

// splitTyped is the arguments of sub in rest, what the user typed after the command. A command that
// takes one name takes the whole of rest as it, and any other command takes words split on white
// space, where words inside a pair of quotation marks are one argument. Quotation marks around an
// argument are removed, and nothing else in it is changed: no shell reads it.
func splitTyped(sub, rest string) []string {
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return []string{}
	}
	if oneNameSubcommands[sub] {
		return []string{unquoted(rest)}
	}
	var args []string
	var cur strings.Builder
	var closing rune
	inArg := false
	for _, r := range rest {
		switch {
		case closing != 0 && r == closing:
			closing = 0
		case closing != 0:
			cur.WriteRune(r)
		case unicode.IsSpace(r):
			if inArg {
				args = append(args, cur.String())
				cur.Reset()
				inArg = false
			}
		default:
			if c, ok := quotePairs[r]; ok && !inArg {
				closing, inArg = c, true
				continue
			}
			cur.WriteRune(r)
			inArg = true
		}
	}
	if inArg {
		args = append(args, cur.String())
	}
	return args
}

// unquoted is s without one pair of quotation marks around the whole of it.
func unquoted(s string) string {
	r := []rune(s)
	if len(r) >= 2 {
		if c, ok := quotePairs[r[0]]; ok && r[len(r)-1] == c {
			return strings.TrimSpace(string(r[1 : len(r)-1]))
		}
	}
	return s
}

// typedNotHeardLine opens what a typed command says when the daemon did not hear what the user typed,
// as when cogmer was not running as they sent it, and typedNotHeard says what follows it (D-522, a
// typed command that finds no daemon starts one and waits for it to hear the command).
const typedNotHeardLine = "Nothing was done: cogmer was not running when you sent this command, so it did not hear what you typed."

// typedArgsOrExit is typedArgsFor for this process's session, or it says why the command did nothing
// and exits. A command run without the arguments the user gave could do something else, such as
// create an ordinary room where they asked for one only shown, so it never runs without them.
func typedArgsOrExit(sub string) []string {
	args, ok, answered := typedArgsHeard(sessionID(), sub)
	if ok {
		return args
	}
	if answered {
		fmt.Println(typedInsideLine)
	} else {
		fmt.Println(typedNotHeard())
	}
	os.Exit(0)
	return nil
}

// typedInsideLine is what a typed command says when cogmer is running and heard no message that
// begins with the command, as when the user wrote it inside a longer message, which the host passes on
// as ordinary text rather than running it as a command. The rest of the message still deserves its
// answer, so the line says so, for the assistant reading it.
const typedInsideLine = "Nothing was done: a cogmer command runs only when your message begins with it, and this one was inside a longer message. " +
	"Send the command again as a message of its own. The rest of your message is answered as usual."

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
