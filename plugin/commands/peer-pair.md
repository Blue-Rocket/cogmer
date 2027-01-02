---
description: Confirm a colleague's reply to your invitation link, in your browser
argument-hint: <reply link>
allowed-tools: Bash(bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" pair:*)
disable-model-invocation: true
---

## What happened

!`bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" pair --typed`

## If the output above is missing

If cogmer's context for this message holds a `<cogmer-command-output>` block, cogmer has carried this command out on the computer where it runs for this session, and the block holds what it printed: take that as the section's output, run nothing, and skip the rest of this section.

If the section above shows a note in place of cogmer's output, such as one saying that a shell command was not run or was disabled, or shows the command line itself, the host did not run it. Run it yourself with the Bash tool, once, and take what it prints as that section's output:

```
bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" pair --typed
```

If the section above shows cogmer's output, run nothing.

## Your task

If the output says this was not done, relay what it says and stop: do not run the command
again, and do not try another way.

The command takes the reply link a colleague sent back after the user invited them with
`/cogmer:room-invite`. The output says it opened the reply's page, gives its address, or
says what the command takes.

If the output says it opened the reply's page or gives its address, give an address whole,
on a line of its own, and say in a sentence that the user confirms the reply there with
their passkey only if it reached them from that colleague, in the chat or email they sent
the invitation to, and that nothing is
recorded until they do. Do not open or confirm it yourself, and never say it was
confirmed: only the user's passkey on that page confirms it.

If the output says what the command takes, relay it. A colleague is invited with
`/cogmer:room-invite <what you call them>`, which gives a link to send them.

If the output has a line that begins "Next step", give it as the last sentence of your answer,
in the words it uses. It is the one thing the user does next on the way to a first shared room,
and the command's output reaches them only through you.
