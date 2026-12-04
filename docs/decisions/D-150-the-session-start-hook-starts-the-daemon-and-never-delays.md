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
- *One second for the whole session start.* The bash that macOS ships, 3.2, has no clock finer
  than a second, so a shared deadline would need a process that ends whatever runs when the second
  is up. The waits cannot run side by side either: the finished install's notice takes its mark
  when it runs, so it cannot run beside the request to the daemon and be dropped when a fault's
  line outranks it.

**Limits.** The first session after an install or an update waits while its session-start hook
unpacks the program, under 0.7s in `b95bd2c` (D-392, the plugin carries the program for each
target, compressed, and its first hook unpacks the one for the machine). Beyond that, a session
start waits at most one second for each of these: each time the hook asks a program its version,
which it does once for each program it finds and once more on Windows when it cannot replace a
program that runs; the daemon to answer one request to its health check; and the program to write
each line to show the person that a mark asks for (D-419, a machine given a new key after a restore
waits for its user's passkey to sign where it runs). A program still running after its second is
ended, and the session starts without what it would have said. The waits add up, so a session
start whose program, daemon and notice are all slow at once, such as one on a machine with a
restore's mark and a daemon that answers late, waits close to three seconds. When a restore's mark
and a finished install's mark are both there and the restore's notice ends in time with no line,
the install's notice runs as well, and the session start waits close to four seconds. The hook asks
the daemon once, and a mark that the daemon left for a fault adds no request of its own.

**Revisit when** starting the daemon is found to delay a session.
