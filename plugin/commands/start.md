---
description: Set cogmer up here, or in a cloud session, approve the session with your passkey
allowed-tools: Bash(bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" start:*)
disable-model-invocation: true
---

## What happened

!`bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" start`

## If the output above is missing

If cogmer's context for this message holds a `<cogmer-command-output>` block, cogmer has carried this command out on the computer where it runs for this session, and the block holds what it printed: take that as the section's output, run nothing, and skip the rest of this section.

If the section above shows a note in place of cogmer's output, such as one saying that a shell command was not run or was disabled, or shows the command line itself, the host did not run it. Run it yourself with the Bash tool, once, and take what it prints as that section's output:

```
bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" start
```

If the section above shows cogmer's output, run nothing.

## Your task

Report what the output says, in one or two lines.

If the output has a link to approve this session, give the link whole, on a line of its own, and say in
a sentence that the user approves the session there with their passkey, that the page sets a passkey up
first if they have none, and that the
page shows this session's rooms only once their passkey signs them in there, so the link alone reads
nothing.
Do not open the link and do not run the command again.
