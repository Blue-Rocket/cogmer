# D-027 — A sequence conflict is quarantined, not dropped

**Date:** 2026-09-16 · **Status:** active · **Areas:** sync

**Decision.** A receiver tells redelivery from conflict: an event the same in every field its signature covers as the event held at the same sequence of the key that signed it is redelivery, and one that differs there is a conflict, which means the key's machine lost its state or someone else signed with the key. A conflicting event is set aside, kept and shown to the user, and never takes the held event's place, because the kept event is the only evidence that tells lost state from forgery, and a dropped one would leave a gap that anti-entropy cannot fill. Neither of two events one key signed at one sequence counts in the room's guest list (D-235, a room's one guest list) or its cutoffs (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post), so that a machine past its cutoff cannot sign a change at a sequence within it.

**Why a decision.** It governs every way a machine takes in another machine's event, a synchronization answer, a relayed event, a pushed cutoff and the changes a refusal carries among them, and every computation that decides which events count, such as the guest list, the cutoffs and what synchronization asks for again. A new way to receive or count events would otherwise be written with a duplicate check that drops the second event, so no test, code or comment at one of those places could hold it.

**Rejected.**
- *Ignoring the conflict as a duplicate.* It is unrecoverable: the sender believes it shared the event and the receiver never holds it, and anti-entropy cannot fill the gap, since the sender's highest sequence is below what the receiver reports holding.
- *Overwriting the event held.* The incoming event has no better claim, and events are immutable.
- *Giving the incoming event a free sequence number.* It would keep the event and change its identity, which makes the receiver's copy disagree with every other machine's.
- *Keying the conflict on the user.* Each machine of a user numbers its own events (D-219, a user is a master key that certifies each of their machines), so every event two machines of one user both publish would collide with the other's.

**Revisit when** conflicts are found to have a cause other than lost state or forgery.
