# D-394 — A command typed on a computer before the identity exists runs once the identity is made

**Date:** 2026-12-02 · **Status:** active · **Areas:** commands, identity, daemon

**Decision.** A create or a join typed on a machine of the user's own that has no identity asks the daemon to keep it, with the host and the session that typed it, opens the identity page (D-230, a user identity is made in the daemon's page the first time the user needs one), and says that the command runs by itself once the identity is made. When the identity is made on that machine, by a new passkey, by adding the machine from another or by recovering, the daemon runs the kept command once for that session, as a cloud task does once its user approves it (D-388, a command in a cloud task with no identity and no cloud value runs once the user approves the task on the link it prints), and the identity page shows the command and, once it has run, what it printed. A user who has just made their identity would otherwise go back to the session to type the command they typed before it. A join whose invitation is from somebody the machine does not know asks for that person's name before the daemon keeps it, since nobody is there to answer when it runs. The daemon keeps one command, the latest, in `pending-command.json` in the state directory, and drops one older than an hour unrun. Where no daemon answers to keep the command, or the command is any other that needs the identity, the command says to run it again once the identity is made.

**Rejected.**
- *Asking the user to run the command again after making the identity.* Every first room would take the command twice, the second typed after the user has been away in the browser.
- *Running a kept command whenever the identity is made, however long ago it was typed.* A user who makes the identity days later may not want the room the command named any more, and nothing would tell them it was made.

**Limits.** The session that typed the command is not told that it ran, and the page says what it did. A create or a join run this way binds the session it names whether or not that session is still open.
