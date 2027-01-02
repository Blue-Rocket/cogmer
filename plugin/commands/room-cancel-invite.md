---
description: Cancel an invitation link you made for this room, so that it adds nobody
argument-hint: <name>
allowed-tools: Bash(bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" cancel-invite:*)
disable-model-invocation: true
---

## What happened

!`bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" cancel-invite --typed`

## If the output above is missing

If cogmer's context for this message holds a `<cogmer-command-output>` block, cogmer has carried this command out on the computer where it runs for this session, and the block holds what it printed: take that as the section's output, run nothing, and skip the rest of this section.

If the section above shows a note in place of cogmer's output, such as one saying that a shell command was not run or was disabled, or shows the command line itself, the host did not run it. Run it yourself with the Bash tool, once, and take what it prints as that section's output:

```
bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" cancel-invite --typed
```

If the section above shows cogmer's output, run nothing.

## Your task

Relay what the output says in a line or two, in its own terms: either that the invitation was
cancelled, so its link adds nobody and a reply to it is refused, or that nothing was cancelled and
why, naming the open invitations it lists. Say nothing was cancelled unless the output says it was.
Each open invitation is also listed on the room's page, with a button that cancels it.

No room is named above and none can be: this runs inside a session, and it acts on the room that
session is in.
