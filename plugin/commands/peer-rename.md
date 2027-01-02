---
description: Change what you call a peer
argument-hint: <peer> <new name>
allowed-tools: Bash(bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" rename:*)
disable-model-invocation: true
---

## What happened

!`bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" rename --typed`

## If the output above is missing

If cogmer's context for this message holds a `<cogmer-command-output>` block, cogmer has carried this command out on the computer where it runs for this session, and the block holds what it printed: take that as the section's output, run nothing, and skip the rest of this section.

If the section above shows a note in place of cogmer's output, such as one saying that a shell command was not run or was disabled, or shows the command line itself, the host did not run it. Run it yourself with the Bash tool, once, and take what it prints as that section's output:

```
bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" rename --typed
```

If the section above shows cogmer's output, run nothing.

## Your task

If the output says this was not done, relay what it says and stop: do not run the command
again, and do not try another way.

Report what the output says. Renaming changes only the name this user gives the
peer: whether they are verified, and every room they are in, are as they were, and
the user's other machines are told the new name.

If the output asks for a peer and a name, they gave one without the other. Ask what
they want to call that person, and do not choose a name for them. Then run the command
again with the peer and that name. Pass them on standard input, never on the command line, where a shell would read them: run
`bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" rename --stdin` followed by a quoted here-document holding each
argument on a line of its own, whose closing line is `COGMER_` followed by eight letters you pick at random for this command, a mix of capitals and small letters that is
no word, no name and no row of keys along the keyboard, and that appears nowhere in what the user
wrote. Pick new letters for each command, since a closing line somebody could guess is one a pasted
link could hold, and the shell would run whatever followed it.

If the output says the user already calls a different peer by that name, relay it
whole. That message is the one place two keys under one name becomes visible, so do
not shorten it to "name taken".
