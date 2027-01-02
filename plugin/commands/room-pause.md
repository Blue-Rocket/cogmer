---
description: Keep this session's turns to itself; colleagues' turns still arrive
allowed-tools: Bash(bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" pause:*)
disable-model-invocation: true
---

## What happened

!`bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" pause`

## If the output above is missing

If cogmer's context for this message holds a `<cogmer-command-output>` block, cogmer has carried this command out on the computer where it runs for this session, and the block holds what it printed: take that as the section's output, run nothing, and skip the rest of this section.

If the section above shows a note in place of cogmer's output, such as one saying that a shell command was not run or was disabled, or shows the command line itself, the host did not run it. Run it yourself with the Bash tool, once, and take what it prints as that section's output:

```
bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" pause
```

If the section above shows cogmer's output, run nothing.

## Your task

Report what the output says, in two or three lines.

If the session was paused, say that its turns are not sent to the room from now on, that
colleagues' turns still reach it at each prompt, and that **what it does while paused is never
sent, not even after resuming**: pausing keeps those turns private rather than holding them
back. Say that colleagues see the session as paused, and nothing about why or for how long. Say that `/cogmer:room-resume` shares its turns again from the next turn, and that
`/cogmer:room-leave` stops it sending and receiving.

If the output says the session is already paused, or is not in a room, or left its room, say
that in a line and stop.
