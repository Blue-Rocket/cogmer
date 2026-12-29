# D-054 — Verification gates synchronization and injection, not just a marker

**Date:** 2026-09-18 · **Status:** active · **Areas:** pairing, sync, capture, trust

**Decision.** A machine serves a room's events only to a guest its user accepts, stores an event only when its user accepts it, and gives an assistant only turns its user accepts, judging again at the moment it gives them; a user accepts the turns of a colleague they verified and of a guest the room's records join to one, and what such a chain brought before a revocation broke it (D-470, a room accepts the people its verified members verified). An event it refuses is held and not discarded, so that it arrives once the user accepts its writer. Admission decides whether a key may enter and verification whether the key is the person's, and every other check passes as well for a key substituted in transit, since a substituted key is a real key held by whoever substituted it, so only a gate keeps such a key out.

**Why a decision.** It governs every path by which a machine takes, serves, pushes or injects a colleague's events, now and in any later transport or host, and each such path has to judge the writer rather than the machine that carried the event. It spans serving, accepting and injecting, so no test, code or comment at one place could hold it.

**Rejected.**
- *A marker on an unverified peer's turns, with the turns let through.* A marker is right to show once content is in front of a reader, but it is not a control, and the manual step the whole chain rests on is skipped if skipping it costs nothing.
- *Judging an event by the machine that carried it.* A relaying machine whose user is verified would launder an author nobody verified (§13, transitive synchronization).
- *Judging only when an event is stored.* An event stored while its writer was accepted outlives a later forgetting, and a context window has no delete.

**Limits.** Inviting a peer the user has not verified is permitted, and has no effect for a guest until that guest accepts them. D-051 (stranger pairing is not a supported case) leaves the choice of whom to admit with the host.

**Revisit when** two users whom no chain of the room's guests joins, and who cannot verify each other, must collaborate.
