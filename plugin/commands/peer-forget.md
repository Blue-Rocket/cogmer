---
description: Stop recognizing a colleague on all your machines; their place in rooms is unchanged
argument-hint: <peer>
allowed-tools: Bash(bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" forget:*)
disable-model-invocation: true
---

## What happened

!`bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" forget $ARGUMENTS`

## If the output above is missing

If the section above shows a note in place of cogmer's output, such as one saying that a shell command was not run or was disabled, or shows the command line itself, the host did not run it. Run it yourself with the Bash tool, once, and take what it prints as that section's output:

```
bash "${CLAUDE_PLUGIN_ROOT}/cli.sh" forget $ARGUMENTS
```

If the section above shows cogmer's output, run nothing.

## Your task

Forgetting a colleague completes only when the user approves it with their passkey, on their own
page, which the output says it opened or gives the address of. Say so in a line, give an address
whole, on a line of its own, and do not say the colleague was forgotten: nothing has changed until
the user approves. If the output says it was not done, relay that and stop.

Once approved, forgetting discards the colleague's identity on every one
of the user's machines, so the user's machines stop recognizing them and their turns
stop reaching the user, since a colleague the user does not know is unverified, unless
colleagues the user verified verified them in that room, in which case their turns still arrive
and they are shown as let in through those colleagues. It leaves every room's guest list as it
is, and the other guests keep working with them. Revoking them from a room, with
`/cogmer:room-revoke`, is what takes them out of it for everyone.
Inviting them again with `/cogmer:room-invite` gives a new invitation link, and once
the two of you confirm it and its reply they are known and verified again, and a guest
of every room they were never revoked from.

To remove somebody from one room while still knowing them, that is
`/cogmer:room-revoke`.
