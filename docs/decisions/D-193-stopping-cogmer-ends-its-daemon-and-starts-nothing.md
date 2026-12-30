# D-193 — Stopping cogmer ends its daemon and starts nothing

**Date:** 2026-10-03 · **Status:** active · **Areas:** daemon, commands

**Decision.** Stopping cogmer ends the daemons on this installation's addresses and starts none, and says that nothing is captured or shared until a daemon runs and that a new session starts one, and a command a user types in a session stops it, so that nobody has to type the path of the installed program, which is never put on the shell's path (§29, installation). A user who stops the daemon may want it stopped, and the next session's start starts one anyway (D-150, the session-start hook starts the daemon, and never delays the session), so a stop that also started one would take the choice away.

**Why a decision.** It governs the stop command, the restart built on it (D-195, a restart stops the daemon and starts it with the hook's own function) and what a user is told after either, which a maintainer would otherwise fold together. The rule spans the program, the plugin's command script and the command's text, so no comment at one of them could hold it.

**Rejected.**
- *Stopping and then starting the daemon.* Somebody who wants it stopped would have to stop it twice.
- *No command, only the program run from a terminal.* Typing the installed program's path is the cost this decision removes.
