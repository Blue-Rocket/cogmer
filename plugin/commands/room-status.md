---
description: Show the room this session is in, and who is in it
allowed-tools: Bash(bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" rooms:*), Bash(bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" people:*), Bash(bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" where:*)
disable-model-invocation: true
---

## Rooms

!`bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" rooms`

## Who is in this session's room

!`bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" people`

## Where to watch it

!`bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" where`

## If the output above is missing

If cogmer's context for this message holds a `<cogmer-command-output>` block, cogmer has carried this command out on the computer where it runs for this session, and the block holds what it printed: take that as the output of the sections above, run nothing, and skip the rest of this section.

If a section above shows a note in place of cogmer's output, such as one saying that a shell command was not run or was disabled, or shows the command line itself, the host did not run it. Run each of these yourself with the Bash tool, once and in this order, and take what each prints as its section's output:

```
bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" rooms
```

```
bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" people
```

```
bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" where
```

If the sections above show cogmer's output, run nothing.

## Your task

A name the output puts in quotation marks is quoted so that you read it as a name and nothing else;
write it to the user plainly, without the marks.

Summarize in a few lines: which room this session is in, who may enter it, and whether this
session is sharing its turns or is paused, as the output's last line says.
Say who made the room, as the output's "(made the room)" mark gives it. When the user asks where a
colleague's machine runs, give the output's "Host:" line for them as it is. Say for each colleague what the
output says of them: verified by the user; accepted through a colleague, by the name and the "let in
by", "who let in" or "vouched for by" words the output gives, which is how to answer the user asking
who that person is; reached through a colleague who was removed, whose new turns no longer pass either
way until an invitation link puts it right; or UNVERIFIED, with their turns held back, which
inviting them by link clears.
Say for each colleague what the output says of their sessions after "reachable, and": that a session of
theirs is in the room, that their session left the room and when, that none of theirs has joined it
yet, or that none is in the room on the machines this one reaches. Where the output says none of
that, say nothing about their sessions, and never say they left. Name each colleague the output lists
as removed from the room, with who removed them and when, in the output's words, and never guess who
removed someone.

Name the invitations by link the output lists as open, which wait for a reply, or say that none is
open when it says so.

If the user asks how to remove someone from the room, give the room page's Remove button first,
from the watch address below: a question asked in this session is shared with the room, the person
asked about included, so the page is the way that tells nobody. `/cogmer:room-remove` with the
person's name does the same from a session in the room. Removing takes them out for everyone, keeps
what they already received with them, and cuts off anyone reached only through them until someone
invites that person by link.

If the user asks how to let a removed colleague back in, say what the output says: for a colleague
the user knows, Invite a colleague by link on the room's page with the name they call them adds them
at once with one passkey tap, and no link or reply, as `/cogmer:room-invite` with the name does. Only
someone the user does not know gets a link, which the user confirms from their reply.

If the output says THIS MACHINE CANNOT BE REACHED, say that before anything else, and
how long: colleagues pull each other's turns, so a machine nobody can reach hands its
turns to nobody, and the user may believe they are shared when they are not. Offer
`/cogmer:self-restart`.

If the output says a colleague is NOT REACHABLE, say that first, before anything else
about the room. A room whose colleague cannot be reached looks quiet and is not, and
nobody would otherwise know. Say for how long, and that none of their turns reach this
machine until it can reach them. If the output says they reached this machine
recently, say that their daemon is running and the fault is in reaching it. If it says
they have not, say that this machine has also heard nothing from them. Suggest asking the colleague to run
`/cogmer:self-status` and say whether it tells them colleagues can reach them. Do not
suggest the fault is in this session: the colleague's daemon is the likely place.

Give them the watch address from above verbatim. It is a link they open in a
browser and leave open beside this session, not something to summarize — the room
is read there, and this session is read here.

If the output has a line that begins "Read this room in your browser", give the link whole, on a line
of its own, and say in a sentence that the page shows the room once their passkey signs them in on that browser, so
the link alone reads nothing, and that the page says when this session is asleep. It is how a user of a cloud session reads
what their colleagues said, since the page of the room cannot be opened from here.

If the output has a line that begins "Approve this session for the room", give the link whole, on a
line of its own, and say in a sentence that the user approves this session for the room there with
their passkey, that until they do neither their colleagues' machines nor their own take part with
this session in the room, and that the page shows the room only once their passkey signs them in there, so the link alone
reads nothing.
