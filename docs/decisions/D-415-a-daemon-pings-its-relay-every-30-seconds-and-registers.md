# D-415 — A daemon pings its relay every 30 seconds and registers again when an answer does not come within 15 seconds

**Date:** 2026-12-03 · **Status:** active · **Areas:** transport, daemon

**Decision.** A daemon pings the relay it is registered with (D-336, a machine registers its key with the relay by signing the relay's challenge) every 30 seconds, and registers again when an answer does not come within 15 seconds. A relay that dies or drains without closing the connection then leaves the daemon unreachable for under a minute. The daemon pings, rather than counting on the relay to, because a daemon in use does what its own release does until its user upgrades it, so a relay of a later design can count only on what the daemon does now.

**Rejected.**
- *Leaving the pings to the relay, and leaving TCP keepalive to notice a relay that is gone without closing.* Go's keepalive notices a vanished peer after about 150 seconds, 15 seconds idle and then 9 probes 15 seconds apart, and a daemon behind an HTTP proxy, as in a cloud session, has keepalive only to the proxy, so it can hold a dead registration for as long as the proxy keeps the connection.

**Limits.** A daemon of an earlier release pings nothing.
