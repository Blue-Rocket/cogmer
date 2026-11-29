# D-337 — The relay refuses a dial to a key no machine has registered at once, and holds no dial

**Date:** 2026-11-29 · **Status:** active · **Areas:** transport, view

**Decision.** A dial to a key that no machine has registered gets 404 at once, whether it comes from a machine or a page, and a page connects again while it is shown, as a page does when the proxy in front of hosted machines refuses it while its machine is stopped. The relay therefore holds nothing for a machine that is stopped or asleep, and a dial that waits is a dialer's own choice to make again. A colleague's daemon treats the 404 for a machine with no certified public name as a machine it cannot reach, and says the relay has no machine registered at that key. For a machine whose operator's certificate gives it a public name, the daemon dials that name at once on a 404 (D-338, a dialer reaches a machine through the relay by its key, and first at a public name when it knows one), and says the relay has no machine registered at that key only when that dial fails as well.

**Rejected.**
- *Holding a page's dial while its machine is not registered, and passing it on when the machine registers.* An open page would show a turn as soon as its machine woke, and the relay would hold a connection for every page whose machine sleeps, 51.1KB and 0.012 CPU seconds an hour each at 1,000 pages before TLS (`ae9afa0`), for a gain of up to a minute.
- *Holding a machine's dial.* A machine that does not answer is polled every 15 to 60 seconds (D-305, an address is polled less often while its rooms are quiet), so held polls of a stopped machine would pile up.

**Limits.** An open page shows a turn written while its machine slept up to a minute after the machine wakes and registers.
