---
description: Take this session out of its room
allowed-tools: Bash(bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" leave:*)
disable-model-invocation: true
---

## What happened

!`bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" leave`

## If the output above is missing

If cogmer's context for this message holds a `<cogmer-command-output>` block, cogmer has carried this command out on the computer where it runs for this session, and the block holds what it printed: take that as the section's output, run nothing, and skip the rest of this section.

If the section above shows a note in place of cogmer's output, such as one saying that a shell command was not run or was disabled, or shows the command line itself, the host did not run it. Run it yourself with the Bash tool, once, and take what it prints as that section's output:

```
bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" leave
```

If the section above shows cogmer's output, run nothing.

## Your task

If the output says this was not done, relay what it says and stop: do not run the command
again, and do not try another way.

Report what the output says.

Be precise about what leaving did and did not do, because the difference matters:
this session stops sending its turns and stops receiving colleagues', and **nothing
about the room's history changes**. It is still readable, still shown in the browser
view, and everything already published stays in the room.

Relay the output's line about pausing: a user who wanted only to keep this session's
turns to themselves can rejoin the room and run `/cogmer:room-pause`, which stops sending
and still receives colleagues' turns.

Say also that this session may rejoin the same room later, but may not join a
different one — what it has been told cannot be taken back out of its context.
