---
description: Remove a colleague from this room, for everyone in it (the older name of room-remove)
argument-hint: <name>
allowed-tools: Bash(bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" revoke:*)
disable-model-invocation: true
---

## What happened

!`bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" revoke --typed`

## If the output above is missing

If cogmer's context for this message holds a `<cogmer-command-output>` block, cogmer has carried this command out on the computer where it runs for this session, and the block holds what it printed: take that as the section's output, run nothing, and skip the rest of this section.

If the section above shows a note in place of cogmer's output, such as one saying that a shell command was not run or was disabled, or shows the command line itself, the host did not run it. Run it yourself with the Bash tool, once, and take what it prints as that section's output:

```
bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" revoke --typed
```

If the section above shows cogmer's output, run nothing.

## Your task

Removing a colleague from a room completes only when the user approves it with their passkey, on
their own page, which the output says it opened or gives the address of. Say so in a line, give an
address whole, on a line of its own, and do not say the colleague was removed: nothing has changed
until the user approves. If the output says it was not done, relay that and stop.

Be exact about the scope, because removing is narrower than it sounds: it takes the
colleague out of **this room only**, leaves them known to this machine, and does not
un-say anything they already read. When you name this command to the user, name it
`/cogmer:room-remove`, which does the same. If they should be forgotten entirely rather than
removed from one room, that is `/cogmer:peer-forget`.

No room is named above and none can be: this runs inside a session, and it acts on
the room that session is in.
