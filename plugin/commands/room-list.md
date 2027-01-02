---
description: Your rooms, each marked joined, let in, joining or not joined on this machine
allowed-tools: Bash(bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" rooms:*)
disable-model-invocation: true
---

## What happened

!`bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" rooms`

## If the output above is missing

If cogmer's context for this message holds a `<cogmer-command-output>` block, cogmer has carried this command out on the computer where it runs for this session, and the block holds what it printed: take that as the section's output, run nothing, and skip the rest of this section.

If the section above shows a note in place of cogmer's output, such as one saying that a shell command was not run or was disabled, or shows the command line itself, the host did not run it. Run it yourself with the Bash tool, once, and take what it prints as that section's output:

```
bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" rooms
```

If the section above shows cogmer's output, run nothing.

## Your task

List the rooms plainly, as one list in the order given, with each room's state in the words
the output uses. The one marked with an asterisk is the room this session is in, if it is in
one.

A room a colleague let this person in to has already arrived. Do not describe it as an
invitation they need to find: joining takes the room's name alone, and there is nothing to
paste. A room marked joining is waiting for the colleague to let them in, and the reply shown
with it is what to send that colleague again if they lost it.

Any invitations by link listed after the rooms are ones this person made and are waiting for a
reply. Mention them after the rooms.
