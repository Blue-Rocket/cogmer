package main

import (
	"regexp"
	"strings"
	"sync"
)

// A prompt that is a command is held back from the room (D-209): the session's own host runs
// the command, and the daemon only notes the prompt so that the model's account of it is not
// published either.

// commandPromptsKept bounds how many prompts that were commands the daemon remembers.
const commandPromptsKept = 256

type typedCommand struct {
	name string
	args []string
}

// leadingReminder is a block of text a host puts before what the user typed, such as the
// timezone and time a Cowork cloud task adds to every prompt.
var leadingReminder = regexp.MustCompile(`(?s)^\s*<system-reminder>.*?</system-reminder>\s*`)

// withoutHostReminders is a prompt without the blocks of host text before it, so that what is
// left is what the user typed (D-300). A prompt that is nothing but such blocks is returned as
// it came.
func withoutHostReminders(prompt string) string {
	for {
		loc := leadingReminder.FindStringIndex(prompt)
		if loc == nil {
			return prompt
		}
		rest := prompt[loc[1]:]
		if strings.TrimSpace(rest) == "" {
			return prompt
		}
		prompt = rest
	}
}

// parseTypedCommand reads a prompt that begins with the host's command prefix, after any text
// the host put before what the user typed. The first line is the command and its arguments,
// split on white space and never interpreted by a shell.
func parseTypedCommand(prompt, prefix string) (typedCommand, bool) {
	text := strings.TrimSpace(withoutHostReminders(prompt))
	if prefix == "" || !strings.HasPrefix(text, prefix) {
		return typedCommand{}, false
	}
	if i := strings.IndexAny(text, "\r\n"); i >= 0 {
		text = text[:i]
	}
	fields := strings.Fields(strings.TrimPrefix(text, prefix))
	if len(fields) == 0 {
		return typedCommand{}, false
	}
	return typedCommand{name: fields[0], args: fields[1:]}, true
}

// commandPrompts remembers the prompts that were commands, so that the stop call of the
// same turn does not publish the model's account of one: it can hold a pairing string, an
// invitation or a room's guests, which the user typed a command to see and did not mean
// to share.
type commandPrompts struct {
	mu    sync.Mutex
	order []string
	seen  map[string]bool
}

func (c *commandPrompts) note(session, prompt string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.seen == nil {
		c.seen = map[string]bool{}
	}
	key := session + "\x00" + prompt
	if c.seen[key] {
		return
	}
	c.seen[key] = true
	c.order = append(c.order, key)
	if len(c.order) > commandPromptsKept {
		delete(c.seen, c.order[0])
		c.order = c.order[1:]
	}
}

func (c *commandPrompts) has(session, prompt string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.seen[session+"\x00"+prompt]
}
