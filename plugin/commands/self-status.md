---
description: Show who you are, whether colleagues can reach you, and which versions are running
allowed-tools: Bash(bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" whoami:*)
disable-model-invocation: true
---

## What happened

!`bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" whoami`

## If the output above is missing

If cogmer's context for this message holds a `<cogmer-command-output>` block, cogmer has carried this command out on the computer where it runs for this session, and the block holds what it printed: take that as the section's output, run nothing, and skip the rest of this section.

If the section above shows a note in place of cogmer's output, such as one saying that a shell command was not run or was disabled, or shows the command line itself, the host did not run it. Run it yourself with the Bash tool, once, and take what it prints as that section's output:

```
bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" whoami
```

If the section above shows cogmer's output, run nothing.

## Your task

Lead with the name other people see, and the room this session is in if it is in one.
Keep it brief.

If the output says other people see no name yet, because the only name is this
computer's username, mention it once and offer `/cogmer:self-name`. Do not press the
point: a username is often exactly right, and keeping it counts as choosing it.

If the output says colleagues cannot reach this machine yet, that is the important part
and it outranks everything else: no invitation link can be made until they can. Relay the
reason it gives, which distinguishes
a daemon that is not running, one that could not start, one that is not attached to its
relay, and one that is attached but could not be reached by a test connection from
outside. If it names `/cogmer:self-restart`, offer it. Do not guess a cause the output
does not give.

If the output says the daemon has failed the check for some time, give that time: it
tells the user how long colleagues have been unable to reach them.

If the output says "Checked just now", the address was tried from outside and it
worked. Say so in a few words, since that is what a person wants to know before
inviting a colleague.

The output ends with the versions of the plugin, the binary and the running daemon.
Give them in one line. If the output says they disagree, say which, and relay what it
says resolves it.

Do not print the key on its own. A colleague is invited with a link from
`/cogmer:room-invite`, and a bare key sent to them does nothing.

If the output has a line that begins "Next step", give it as the last sentence of your answer,
in the words it uses. It is the one thing the user does next on the way to a first shared room,
and the command's output reaches them only through you.
