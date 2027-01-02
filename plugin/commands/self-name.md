---
description: Show or set the name other people see for you
argument-hint: [what people should call you]
allowed-tools: Bash(bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" name:*)
disable-model-invocation: true
---

## What happened

!`bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" name --typed`

## If the output above is missing

If cogmer's context for this message holds a `<cogmer-command-output>` block, cogmer has carried this command out on the computer where it runs for this session, and the block holds what it printed: take that as the section's output, run nothing, and skip the rest of this section.

If the section above shows a note in place of cogmer's output, such as one saying that a shell command was not run or was disabled, or shows the command line itself, the host did not run it. Run it yourself with the Bash tool, once, and take what it prints as that section's output:

```
bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" name --typed
```

If the section above shows cogmer's output, run nothing.

## Your task

If the output says this was not done, relay what it says and stop: do not run the command
again, and do not try another way.

Report what the output says, in one or two lines.

This name is seen only by other people — it travels with every turn they receive and
with every invitation link handed to a colleague. The user never sees it on their own
turns, which is why it can sit wrong for weeks without anybody noticing.

If the output says other people see no name yet, because the only name is the
computer's username, say so plainly and offer to set it. Nothing they send carries a
name until they do. Do not pick one for them. A username is often right and often not:
"David" needs no changing, and "Ec2-user" would read to a colleague as a claim about a
person.

If they set one, be clear about what did not change: turns already sent keep the name
they were sent with, and a colleague who gave them a name of their own still sees
that one. Renaming yourself is not a way to change what somebody else calls you.
