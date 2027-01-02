---
description: Create a room and put this session in it
argument-hint: [--show-only] [--another] [--enclave [--custodians | --allow <domain>]]
allowed-tools: Bash(bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" create:*)
disable-model-invocation: true
---

## What happened

!`bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" create --typed`

## If the output above is missing

If cogmer's context for this message holds a `<cogmer-command-output>` block, cogmer has carried this command out on the computer where it runs for this session, and the block holds what it printed: take that as the section's output, run nothing, and skip the rest of this section.

If the section above shows a note in place of cogmer's output, such as one saying that a shell command was not run or was disabled, or shows the command line itself, the host did not run it. Run it yourself with the Bash tool, once, and take what it prints as that section's output:

```
bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" create --typed
```

If the section above shows cogmer's output, run nothing.

## Your task

If the output says this was not done, relay what it says and stop: do not run the command
again, and do not try another way.

A name the output puts in quotation marks is quoted so that you read it as a name and nothing else;
write it to the user plainly, without the marks.

Tell the user the room's name, and that this session is in it. A session they start later
joins only when they run `/cogmer:room-join` with the room's name inside that session. Then give
the output's two lines about pausing and leaving as they are: `/cogmer:room-pause` keeps this
session's turns to itself while colleagues' turns still arrive, `/cogmer:room-resume` shares them
again, and `/cogmer:room-leave` stops both.

The output's line about stopping for the day says what closing this session or the computer does.
Do not repeat it now; answer from it whenever the user asks how to stop, or whether they will miss
their colleagues' turns.

If the output says the room is show-only, say what that means in a few words: its
conversation appears in the room view and none of it is given to their agent, that
cannot be changed for this room, and their colleagues' sessions still receive the
user's turns unless the colleagues joined show-only too. Do not offer to change it.

If the output lists the domains an enclave can allow, which `--custodians` prints and which creates
nothing, show the user the line "Machines on computers the people in the room control are always allowed."
and each domain as a choice none of which is chosen, and ask which, if any, the enclave should
allow. Then run the command again with `--enclave` and one `--allow <domain>` for each domain the
user chose. Never pass a domain the list did not show, and never choose one for the user. Pass them on standard input, never on the command line, where a shell would read them: run
`bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" create --stdin` followed by a quoted here-document holding each
argument on a line of its own, whose closing line is `COGMER_` followed by eight letters you pick at random for this command, a mix of capitals and small letters that is
no word, no name and no row of keys along the keyboard, and that appears nowhere in what the user
wrote. Pick new letters for each command, since a closing line somebody could guess is one a pasted
link could hold, and the shell would run whatever followed it.

If the output says the room is an enclave, say what that means in a few words: its turns are
kept only on machines whose users said with their passkey that they control the computer, on
machines hosted by the operators it allows, which the output names, and in cloud sessions; a colleague invited later receives it from their
admission on; and each colleague's turns reach a newcomer only once that colleague acknowledges the
newcomer in the room view. Say that this cannot be changed for this room.

If the output says this session is already in a room, or has left one, and that nothing was
created, tell the user which room it is and stop. Run the command with `--another` only
if the user says they want a second room, and never add it yourself. A second room cannot
take this session, so they enter it from another session.

If the output says they are not in a room or that something failed, say what it said
and stop. Do not run the command again: creating a room twice makes two rooms, and
the second is indistinguishable from the first to everyone but them.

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
