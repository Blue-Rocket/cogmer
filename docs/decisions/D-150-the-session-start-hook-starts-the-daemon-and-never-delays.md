# D-150 — The session-start hook starts the daemon, and never delays the session

**Date:** 2026-09-17 · **Status:** active · **Areas:** daemon

**Decision.** The session-start hook starts the daemon when it is not running. Starting it
never delays the session, finding it running is the ordinary case, and a failure
to start is silent to the user and recorded by the daemon. A start also touches a marker that
says a daemon is starting, which lets a prompt hook hold a prompt for it (D-294, a prompt that
finds no daemon listening just after one was started is held for it).

**Support.**
- A user never has to start the daemon, notice that it has stopped, or know that it
  exists. §29 (the experience we want).
- Several sessions often begin at once on one machine, each tries to start the daemon,
  and at most one succeeds. §29.
- A session is never worse for having cogmer installed. §3.1 (first, do no harm).

**Rejected.**
- *The user starting the daemon by hand.* Installing would not be the whole of setup.

**Limits.** The first session after an install or an update waits while its session-start hook
unpacks the program, under 0.7s in `b95bd2c` (D-392, the plugin carries the program for each
target, compressed, and its first hook unpacks the one for the machine). A session start that asks the program for a line to show the person waits at most one second for it, and starts without the line past that (D-419, a machine given a new key after a restore waits for its user's passkey to sign where it runs).

**Revisit when** starting the daemon is found to delay a session.
