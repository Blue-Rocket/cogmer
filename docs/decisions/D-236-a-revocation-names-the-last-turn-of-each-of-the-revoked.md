# D-236 — A revocation names the last turn of each of the revoked user's machines that counts

**Date:** 2026-10-24 · **Status:** active · **Areas:** admission, sync, capture

**Decision.** A revocation names, for each machine of the revoked user, the last of that machine's turns that counts, by the machine's sequence in the room (D-029, losing a room database does not end membership), as the revoking machine saw it, so that every guest holds the same history of the room. The revoked user's later turns are treated as a non-guest's (D-235, a room's one guest list, changed by any guest through events in the room, decides whose events count): not stored, not shown and never given to an assistant, while everything they wrote up to the cutoff remains in the room. When two revocations that no counted invitation lifted name different turns for a machine, the lower one applies, and so does the lowest of the cutoffs a removal of a machine has the user's machines post (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post; D-444, each machine of the user that finds no cutoff following from a removal notice in a room whose structure it holds posts one). An invitation that lifts a revocation lets the user's turns after its cutoff count again, which ordinary synchronization fetches from the machines that hold them, since no receiver stored them (D-054, verification gates synchronization and injection), and a revocation once lifted sets no cutoff, whether or not another revocation keeps the user off the list, since a guest with standing undid it, so that a user let back in and revoked again keeps counting what they wrote while back in, up to the later revocation's cutoff, and a revocation made beside the lifted one applies its own cutoff alone.

**Why a decision.** It governs what every revocation carries, how every machine resolves a room's guest list and which of a revoked user's turns it stores, shows and gives an assistant, what a removed user is told remains in the room, and what synchronization fetches once a revocation is lifted. Each guest's machine resolves the list on its own, and they agree only if every one of them takes the same cutoffs from the same events, so no test, code or comment at one machine's resolution could hold it.

**Rejected.**
- *No cutoff.* Each guest would refuse the revoked guest's turns from whenever the revocation reached it, so guests would hold different histories.
- *Hiding everything the revoked guest ever wrote.* It rewrites the room and withdraws what the other guests have read, and an assistant cannot unread a turn (§25, security).
- *A cutoff given as a time.* An author states the time of its own events, so a revoked guest could backdate later turns to fall before it.
- *Taking the lowest cutoff of every counted revocation of a user, lifted ones included.* A user let back in and revoked again would then lose, for every guest, the turns they wrote while back in, which the others had read, and which the later revocation's own cutoff counts.

**Limits.** An assistant that was given a turn after the cutoff, before the revocation reached its machine, cannot unread it.

**Revisit when** guests find that a cutoff taken as the revoking machine saw it leaves out turns the other guests had read.
