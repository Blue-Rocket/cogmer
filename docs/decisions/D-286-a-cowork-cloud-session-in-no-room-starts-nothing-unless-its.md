# D-286 — A Cowork cloud session in no room starts nothing unless its user's approval is under way

**Date:** 2026-11-19 · **Status:** active · **Areas:** daemon, hosts

**Decision.** The session-start hook of a Cowork cloud session ends at once, printing nothing, when no session of its sandbox is in a room and no approval its user asked for there with a command is under way, since a daemon in that sandbox speaks for nobody until a command the user types asks for it, and the unpacking and the start it costs every session at its start buy the user nothing. A sandbox in which a session is in a room starts the daemon, since a session its user approved with their passkey (D-386, a cloud task is certified by one passkey assertion that also approves it for its first room) speaks for the user, and a woken session with no daemon would share none of its turns. A sandbox in which the user's approval is under way starts it too, since the page where the user approves the session reaches the session only through its daemon, and that page tells the user that a message wakes the session. A command typed in a sandbox with no daemon starts one (D-522, a typed command that finds no daemon starts one and waits for it to hear the command). This is an exception to D-150 (the session-start hook starts the daemon, and never delays the session).

**Why a decision.** It governs the session-start hook, the prompt hook and every command of a Cowork cloud session, and the page that approves one, each of which has to know when that session has a daemon. A maintainer simplifying the hook would otherwise start nothing in any Cowork cloud session, or start a daemon in every one, and no test at the hook could hold what the page and the commands rely on.

**Rejected.**
- *Ending the hook in every cloud session in no room.* A Claude Code cloud session in no room is not one the idle daemons were seen in, and what it needs at its start is another question.
- *Ending the hook in every Cowork cloud session.* A session woken in a room would then have no daemon, and would share none of its turns.
- *Starting nothing in a sandbox whose user's approval is under way, until the session is in a room.* The approval page tells the user that a message wakes the session, and after the message it would still show the session asleep, since nothing would start the daemon, so the user could not approve the session at all.

**Revisit when** Cowork marks its cloud sessions differently, so that the check matches none, or keeps a session's processes running while it idles.
