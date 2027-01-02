---
description: Add, rename or remove your machines in your browser
allowed-tools: Bash(bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" machines:*)
disable-model-invocation: true
---

## What happened

!`bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" machines`

## If the output above is missing

If cogmer's context for this message holds a `<cogmer-command-output>` block, cogmer has carried this command out on the computer where it runs for this session, and the block holds what it printed: take that as the section's output, run nothing, and skip the rest of this section.

If the section above shows a note in place of cogmer's output, such as one saying that a shell command was not run or was disabled, or shows the command line itself, the host did not run it. Run it yourself with the Bash tool, once, and take what it prints as that section's output:

```
bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" machines
```

If the section above shows cogmer's output, run nothing.

## Your task

The output is one of three things and says which.

**A page was opened.** Adding, renaming and removing machines happen in that page in
their browser. Say so in one line and stop; the instructions are on the page and
repeating them competes with it. If they want to add a machine, the one thing worth
adding is that they install cogmer there, and the new machine's page asks for their
passkey.

**The identity is not made yet.** The page that opened asks whether they have used
cogmer on another machine. Say so in one line, and that they come back and run the
command again once the page is done.

**The daemon is not running.** Relay what the output says, and offer
`/cogmer:self-restart` when it names it.
