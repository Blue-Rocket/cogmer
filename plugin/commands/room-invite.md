---
description: Invite a colleague to this room, or make a link that invites one you have not verified
argument-hint: <peer>
allowed-tools: Bash(bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" invite:*)
disable-model-invocation: true
---

## What happened

!`bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" invite $ARGUMENTS`

## If the output above is missing

If the section above shows a note in place of cogmer's output, such as one saying that a shell command was not run or was disabled, or shows the command line itself, the host did not run it. Run it yourself with the Bash tool, once, and take what it prints as that section's output:

```
bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" invite $ARGUMENTS
```

If the section above shows cogmer's output, run nothing.

## Your task

No room is named above and none can be: this runs inside a session, and the room
it acts on is the one this session is in. The same command at a terminal is refused
outright — membership belongs to a session, so a terminal has no room to admit
anybody to.

The output is one of five things and says which.

**Told them.** The invitation reached their machine over the connection the two
already share. Say so in a line, and that they accept it with the room name shown.
There is nothing to copy.

**Not told yet, because the two have not verified each other.** This is not a
refusal and must not be relayed as one: the admission is recorded and the
invitation goes the moment they are verified. Relay the step offered, which is to forget
them and invite them again, which gives a link. Their wanting to start a room is exactly
why verifying is worth doing now, so present it as one step remaining rather than an
obstacle.

**A link, for a colleague they have not verified.** Give the link whole, on a line of
its own, and say in a sentence that they send it to that colleague themselves in a chat or
email they already share, that the colleague sends a reply link back the same way, and that
opening the reply and confirming it admits the colleague. Then say in a sentence when the
colleague's session joins, from the output: once they are let in, a session of theirs joins once
they send a message in the session where they pasted the invitation's join command, or once they
send the room's join command in a session, and nothing more is needed from the user. Do not shorten
or rewrite the link.

If a cogmer notice later says the colleague's machine is hosted, give the hosted route it names
when the user asks how the colleague joins: they open the room on their hosted machine's page and
press its button, which opens Claude with the room's join command filled in. Never tell a colleague
whose machine is hosted to paste or send a command as their first step.

**No link, in a cloud session.** A cloud session makes no invitation link, and the output
says where the user makes one: their hosted machine's page, with an address for this room
there, or a computer of theirs. Give an address whole, on a line of its own, and say in a
sentence that the user makes the link there with Invite a colleague by link and sends it to
the colleague themselves. Do not shorten or rewrite the address.

**Could not reach them.** Then there is a line to send, and it should be given
exactly as printed, unaltered. Do not rewrite it or explain its parts unless asked
— it is a string to be copied.
