---
description: Share this session's turns with its room again
allowed-tools: Bash(bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" resume:*)
disable-model-invocation: true
---

## What happened

!`bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" resume`

## If the output above is missing

If cogmer's context for this message holds a `<cogmer-command-output>` block, cogmer has carried this command out on the computer where it runs for this session, and the block holds what it printed: take that as the section's output, run nothing, and skip the rest of this section.

If the section above shows a note in place of cogmer's output, such as one saying that a shell command was not run or was disabled, or shows the command line itself, the host did not run it. Run it yourself with the Bash tool, once, and take what it prints as that section's output:

```
bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" resume
```

If the section above shows cogmer's output, run nothing.

## Your task

If the output says this was not done, relay what it says and stop: do not run the command
again, and do not try another way.

Report what the output says, in one or two lines.

If the session resumed, say that its turns are shared with the room again from the next turn,
and that what it did while paused stays with this session and is never sent.

If the output says the session is not paused, or is not in a room, or left its room, say that
in a line and stop.
