---
description: Invite a colleague to this room, or make a link that invites one you have not verified
argument-hint: <peer>
allowed-tools: Bash(bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" invite:*)
disable-model-invocation: true
---

## What happened

!`bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" invite --typed`

## If the output above is missing

If cogmer's context for this message holds a `<cogmer-command-output>` block, cogmer has carried this command out on the computer where it runs for this session, and the block holds what it printed: take that as the section's output, run nothing, and skip the rest of this section.

If the section above shows a note in place of cogmer's output, such as one saying that a shell command was not run or was disabled, or shows the command line itself, the host did not run it. Run it yourself with the Bash tool, once, and take what it prints as that section's output:

```
bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" invite --typed
```

If the section above shows cogmer's output, run nothing.

## Your task

No room is named above and none can be: this runs inside a session, and the room
it acts on is the one this session is in. The same command at a terminal is refused
outright — membership belongs to a session, so a terminal has no room to admit
anybody to.

The output is one of four things and says which.

**It waits for the user's passkey.** Letting a colleague the user knows in to a room completes
only when the user approves it with their passkey, on their own page, which the output says it
opened or gives the address of. Say so in a line, and give an address whole, on a line of its own.
Nothing has changed yet: do not say the colleague was added, and do not run the command again.
Once the user approves, the page says what happened, including whether the colleague was told.

**A link, for a colleague they have not verified, which the user's passkey makes.** The output
says it opened a page in the user's browser, or gives its address, where one tap of the user's
passkey makes the link and the page shows it to copy. Say so in a line, and give an address whole,
on a line of its own. No link exists until the user taps: do not invent one. Say in a sentence
that they send the link to that colleague themselves in a chat or email they already share, that
the colleague sends a reply link back the same way, and that opening the reply and confirming it
admits the colleague. Then say in a sentence when the colleague's session joins, from the output:
once they are let in, a session of theirs joins once they send a message in the session where they
pasted the invitation's join command, or once they send the room's join command in a session, and
nothing more is needed from the user. Do not run the command again.

If a cogmer notice later says the colleague's machine is hosted, give the hosted route it names
when the user asks how the colleague joins: they open the room on their hosted machine's page and
press its button, which opens Claude with the room's join command filled in. Never tell a colleague
whose machine is hosted to paste or send a command as their first step.

**No link, in a cloud session.** A cloud session makes no invitation link, and the output
says where the user makes one: their hosted machine's page, with an address for this room
there, or a computer of theirs. Give an address whole, on a line of its own, and say in a
sentence that the user makes the link there with Invite a colleague by link and sends it to
the colleague themselves. Do not shorten or rewrite the address.

**Not done.** Relay what the output says and stop. Do not run the command again and do not try
another way.
