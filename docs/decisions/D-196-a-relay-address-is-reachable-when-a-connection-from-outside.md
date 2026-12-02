# D-196 — A relay address is reachable when a connection from outside gets through it

**Date:** 2026-10-12 · **Status:** active · **Areas:** transport, commands, trust

**Decision.** `/cogmer:self-status` calls a relay address reachable only when the running daemon holds its registration with the relay (D-336, a machine registers its key with the relay by signing the relay's challenge) and a dial of the machine's own key through the relay, by a client of its own, gets through, as a colleague's dial does. Otherwise it prints no string and says which of four things is the case: no daemon is running, the daemon runs no connection to a relay, it is not registered with the relay, or it is registered and the test connection did not get through. An address called reachable for its form led nowhere for a daemon that never attached to its relay, and on 2026-10-12 a colleague could not be reached through the relay while that colleague's own check said they could be. The check waits for the registration as long as it is allowed to, since a daemon that was just started has not failed to register, and a pass is held for 20 seconds so that two commands in a row open one connection through the relay, while a failure is asked again, because the next ask usually follows a fix (`relaySelfCheck` in `cmd/cogmer/relay.go`, `handleSelf` in `cmd/cogmer/ui.go`, and `cmd/cogmer/selfcheck_test.go`).

**Rejected.**
- *Treating a well-formed relay address as reachable.* That check cannot fail.
- *Asking the colleague to run the check.* Only the daemon whose address it is can try its own, and the person with the fault is the one least able to.

**Limits.** The check dials this machine's own key through the relay, so the relay sees one more connection from this machine to itself, and a daemon behind a network that blocks that route could fail the check while colleagues connect. A pass shows that a connection got through at that moment and does not show that one will.

**Revisit when** the check fails for a daemon that colleagues reach, which would mean the dial from this machine does not stand for theirs.
