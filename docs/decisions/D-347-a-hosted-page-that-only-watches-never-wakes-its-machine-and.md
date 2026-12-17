# D-347 — A hosted page that only watches never wakes its machine, and a request the user makes sends a wake ping first

**Date:** 2026-11-29 · **Status:** active · **Areas:** view, transport

**Decision.** A hosted user's page opens its session with the machine (D-345, a hosted page gets its authority from its session with the machine and a passkey sign-in that admits a key the page keeps) without asking for the machine to be started, so an open page that only watches never keeps a stopped machine running. While the machine is stopped, whatever stands in front of it refuses the page's connection at once, and the page shows what it last had, says that the machine is asleep and that it tries again, offers a button that wakes it, and tries again after 30 to 60 seconds, spread at random, and only while it is shown. A request the user makes, which is pressing that button, signing in, opening a room from the list, asking for earlier turns or an action such as naming a colleague, pairing or changing a room's guests, first sends a plain POST with no body to `/.cogmer/wake/` on its own origin (D-369, a hosted page reaches every service through its own origin), followed by the page's own host name, which is its machine's public name, and the page then tries every 3 seconds for a minute while the machine starts. A user is unlikely ever to close the page, and a machine kept running by its open page would run all day and night.

**Rejected.**
- *Waking the machine for every connection of the page.* An open page connects again whenever the machine stops, so it would keep its machine running for as long as it is open.
- *A ping that carries the user's identity or a proof.* Whatever answers the ping starts a machine and holds nothing to check a proof against, and a ping anyone sends at most starts a machine that then runs for its interval.

**Limits.** Anyone who knows a page's name, `<id>.<domain>`, can start its machine with the ping. The ping takes the page's host name to be its machine's public name, the name under which the machine is reached. A page opened on a stopped machine has no rooms to show, and says so in place of its rooms, until the user's request or a colleague's write starts it.

**Revisit when** a hosted page is told of each change by the machine, or what starts a stopped machine needs a proof before it does.
