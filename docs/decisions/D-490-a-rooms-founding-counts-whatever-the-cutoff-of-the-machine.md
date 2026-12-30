# D-490 — A room's founding counts whatever the cutoff of the machine that signed it

**Date:** 2026-12-29 · **Status:** active · **Areas:** admission, rooms, identity

**Decision.** The invitation of themselves with which a user founds a room counts in the room's guest list even when a cutoff of the machine that signed it marks the event, which is an exception to D-220 (a removal is a notice, and each room's cutoff is an event the user's machines post), whose cutoffs otherwise mark a removed machine's changes to the guest list as they mark its turns, and even when another event shares its machine's sequence, which is an exception to D-027 (a sequence conflict is quarantined) and to D-235 (a room's one guest list), under which such a change counts for nobody. The founding hashes to the room's identifier (D-240, a room's identifier is the hash of its creator and a random value), which fixed it before any machine was removed, so whoever holds the removed machine's key gains nothing from it counting, while a room whose founding stopped counting would admit nobody and count no guest's turns (D-235, a room's one guest list decides whose events count).

**Why a decision.** It governs every rule by which a removed or retired machine's changes to a room's guest list stop counting, and any later rule that discounts a change to the list by its signer's standing. Each of those is applied by every machine that computes the list, the user's and their colleagues', so no test, code or comment at one of them could hold the exception.

**Rejected.**
- *Applying the cutoff to the founding as to every other change to the list.* A removal made after a theft marks every event of the machine, and removing the machine that founded a room would then empty the room's guest list on every machine.
- *Letting a sequence conflict void the founding as it voids every other change.* Whoever holds the founding machine's key could sign a second event at the founding's sequence and empty the room's guest list on each machine that receives it.

**Limits.** Every other change to the list that a removed machine signed past its cutoff counts for nobody, so a guest that machine let in is out until another guest lets them in again, as is each guest whose place on the list rests on that guest's invitations.

**Revisit when** users are found to lose colleagues from a room after removing the machine that let them in.
