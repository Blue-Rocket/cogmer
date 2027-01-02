---
description: Join a room you were invited to
argument-hint: <room or invitation link> [--show-only]
allowed-tools: Bash(bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" join:*)
disable-model-invocation: true
---

## What happened

!`bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" join --typed`

## If the output above is missing

If cogmer's context for this message holds a `<cogmer-command-output>` block, cogmer has carried this command out on the computer where it runs for this session, and the block holds what it printed: take that as the section's output, run nothing, and skip the rest of this section.

If the section above shows a note in place of cogmer's output, such as one saying that a shell command was not run or was disabled, or shows the command line itself, the host did not run it. Run it yourself with the Bash tool, once, and take what it prints as that section's output:

```
bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" join --typed
```

If the section above shows cogmer's output, run nothing.

## Your task

A name the output puts in quotation marks is quoted so that you read it as a name and nothing else;
write it to the user plainly, without the marks.

Report what the output says, in one or two lines, and when it says where the colleague's machine runs,
give that line as the output labels it, such as "Host of Kira's machine: Hosted by" and a domain,
"Self-hosted" or "Host unknown". Then give the output's two lines
about pausing and leaving as they are: `/cogmer:room-pause` keeps this session's turns to itself
while colleagues' turns still arrive, and `/cogmer:room-leave` stops both.

The output's line about stopping for the day says what closing this session or the computer does.
Do not repeat it now; answer from it whenever the user asks how to stop, or whether they will miss
their colleagues' turns.

If the output says the user is waiting for a colleague to let them in, say that in one line, give
the reply link whole on a line of its own if the output has one, and say that the same command joins
once the colleague has opened the reply. The invitation worked: do not suggest asking for another
one.

If the output says the room is show-only, say what that means in a few words: its
conversation appears in the room view and none of it is given to their agent, that
cannot be changed for this room, and their colleagues' sessions still receive the
user's turns unless the colleagues joined show-only too.

If the output says the room's setting cannot change, relay it whole: a room has the
setting it was first joined with on this machine, and asking for the other one is
refused. Do not offer a way round it.

A room can be joined by name alone when its host's invitation already reached this
machine. If the output instead lists rooms waiting to be accepted, relay the list
and the names — the person likely typed a name they were told verbally rather than
one that was delivered.

**If it refused because this session has already been in a room, relay the whole
explanation rather than condensing it.** The person has done nothing wrong, cannot
undo what happened, and the useful parts are the reason and the way forward — that
starting a second session works, and that this one can still rejoin the room it was
in. A one-line "cannot join" leaves them stuck with a rule and no route.

If it says the inviting peer is unverified, say so plainly and say that **nothing
will synchronize until the two verify each other**, which an invitation link and its
reply do. That is not a warning to soften: an unverified peer is refused, so the room
will look empty and silent rather than broken. Relay the step the output gives, in its
words, and do not invent a command for it.

If the output has a line that begins "Read this room in your browser", give the link whole, on a line
of its own, and say in a sentence that the page shows the room once their passkey signs them in on that browser, so
the link alone reads nothing, and that the page says when this session is asleep. It is how a user of a cloud session reads
what their colleagues said, since the page of the room cannot be opened from here.

If the output has a line that begins "Approve this session for the room", give the link whole, on a
line of its own, and say in a sentence that the user approves this session for the room there with
their passkey, that until they do neither their colleagues' machines nor their own take part with
this session in the room, and that the page shows the room only once their passkey signs them in there, so the link alone
reads nothing.

If the output has a link to approve this cloud session, give the link whole, on a line of its own, and
say in a sentence that the user approves the session there with their passkey, that the page sets a
passkey up first if they have none, that the command completes by itself once they approve, and that the
page shows this session's rooms only once their passkey signs them in there, so the link alone reads
nothing. Do not run the command again.

If the output says that this session joins the room by itself once the colleague lets the user in,
say so in one or two lines: the session joins at the user's first message after being let in, no
other session of theirs does, the message that joins it is shared with the room, and if they
close this session first, nothing joins and they send the join command with the room's name in the
session they want. Do not run the command again for it, and do not suggest making a room.

While this session waits, never run cogmer or any other command to find out whether the user has
been let in: nothing here can tell without asking the user's permission, and nothing needs to. The
first message the user sends after the colleague lets them in joins this session, and a cogmer notice
in that message's context says so. If the user asks whether they are in yet and the context of their
message holds no such notice, answer at once, without running anything: not yet. If they have sent
the reply, nothing more is needed from them: it waits on the colleague opening it, the invitation's
page in their browser says when they are let in, and their next message here after that joins the
session. Only if they have not sent it yet, say that the invitation's page gives the reply to send.

If the output says this session has been in another room and so will not join the invited room,
relay that, and say that once they are let in they send the join command with the room's name in
another session.

If the output says the join was not done, relay what it says and stop. Do not run the command
again and do not try another way.

If the output says it opened an invitation's page, or gives the page's address, give an address
whole, on a line of its own, and say in a sentence that the user confirms the invitation there
with their passkey, which gives them the reply link to send back the same way the invitation
reached them. Nothing is recorded until they confirm it. Do not open or confirm it yourself, and do
not shorten or rewrite the address.
