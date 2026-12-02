# D-406 — A next step a cogmer page asks of the user opens Claude with the command filled in

**Date:** 2026-12-02 · **Status:** active · **Areas:** view, commands, hosts

**Decision.** Where a page on the user's domain asks the user to run a command next, such as the page an invitation link or its reply opens (D-404, an invitation link and its reply verify two colleagues over a channel they trust, with no call), it gives a button that opens a new Claude Code session at `https://claude.ai/code/new?q=` followed by the command, percent-encoded, a second that opens a new Cowork task in the Claude desktop app at `claude://cowork/new?q=` followed by the same, and the line itself to copy beside them, so that a user in a browser or on a phone sends the command with one press and retypes nothing. The page says before the buttons that Claude may show a caution about running a prompt from a link, and that a Claude Code session needs an environment that reaches the network. The command is filled in and never sent, so the user's press of send in Claude is the user's own act. The user, asked whether every next step on a cogmer page should be such a button: "yes".

**Rejected.**
- *Only the line to copy.* A user on a phone has to switch to Claude, find where to paste and paste, where the link opens Claude with the line in place.

**Limits.** On the user's iPhone in Safari on 2026-11-27, `https://claude.ai/code/new?q=` opened a new Claude Code session with the prompt filled in and unsent, under a caution about running a prompt from a link (`a48eca4`), and `/cogmer:self-status` sent from it reached cogmer's command (`3e38649`). `claude://cowork/new?q=` is documented by Anthropic and has not been tried. The session the button opens runs in whichever environment Claude chooses, which the link cannot name.
