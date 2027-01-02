---
description: Stop recognizing a colleague on all your machines; their place in rooms is unchanged
argument-hint: <peer>
allowed-tools: Bash(bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" forget:*)
disable-model-invocation: true
---

## What happened

!`bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" forget --typed`

## If the output above is missing

If cogmer's context for this message holds a `<cogmer-command-output>` block, cogmer has carried this command out on the computer where it runs for this session, and the block holds what it printed: take that as the section's output, run nothing, and skip the rest of this section.

If the section above shows a note in place of cogmer's output, such as one saying that a shell command was not run or was disabled, or shows the command line itself, the host did not run it. Run it yourself with the Bash tool, once, and take what it prints as that section's output:

```
bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" forget --typed
```

If the section above shows cogmer's output, run nothing.

## Your task

Forgetting a colleague completes only when the user confirms it with their passkey, on the page the
output says it opened or gives the address of. Say so in a line, give an address whole, on a line of
its own, and do not say the colleague was forgotten: nothing has changed until the user confirms. If
the output says it was not done, relay that and stop.

Describe what forgetting would change only from the lines under "What is true now" in the output,
which come from cogmer's records at this moment, and never from what you remember of the room: who is
in a room, who was removed and whom the user reaches through whom may have changed since. If the output
has no such lines, the colleague is in no room this machine holds.

Once confirmed, the user's machines stop recognizing the colleague, and their turns stop reaching
the user unless a colleague the user verified verified them in that room. Forgetting takes nobody
out of a room. To work with them again, the user invites them by link with
`/cogmer:room-invite`, as they would someone new.
