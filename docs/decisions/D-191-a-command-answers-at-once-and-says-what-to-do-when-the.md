# D-191 — A command answers at once and says what to do when the install is not finished

**Date:** 2026-10-02 · **Status:** active · **Areas:** commands, release

**Decision.** A slash command that finds no program of the plugin's version or newer has `cli.sh` unpack the one the plugin carries and start the daemon (D-392, the plugin carries the program for each target, compressed, and its first hook unpacks the one for the machine), and then runs, so it answers in under a second as it would have with the program present. A plugin installed inside a running session never runs its session-start hook, so the first command a user types is the first chance to put the program in place. When the program cannot be unpacked, `cli.sh` says why at once, with the reason the unpack recorded, and when an older program answers a command with its usage and status 2 because the newer one could not be unpacked, it says that in place of the usage, which the model would read as a fault. It exits 0 with everything on stdout, since a command whose `!` line exits non-zero is abandoned with no model turn and the explanation reaches nobody (B24, a slash command whose ! line exits non-zero produces no model turn; `TestACommandWithABinaryPrintsEverythingAndExitsZero`).

**Rejected.**
- *Telling the user to start a new session.* For a plugin installed mid-session it costs the session the user was working in.
