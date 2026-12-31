# D-513 — An event of a type a machine does not know is kept and passed on, and never shown or given to an assistant

**Date:** 2026-12-31 · **Status:** active · **Areas:** sync, capture, view, storage

**Decision.** A machine takes an event of a type it does not know as it takes a turn: it verifies the signature and the chain, judges the author by the room's trust and guest list, stores the event, and passes it on to the machines that poll it, so that a later release can add an event type without leaving older machines a gap in the room's history that every poll asks across again. It never shows such an event, counts it as a turn, or gives it to an assistant, since it cannot say what the event means, and a machine that holds a room only for its structure keeps such an event as its outline. A later release therefore extends the room by a new event type, and raises the wire version to add a type that changes the guest list or a cutoff, to change a type's meaning, or to add a key to the content of a change to the guest list or of a cutoff (D-065, the daemon reads a range of wire versions, so upgrading is not a flag day). An older machine would compute the guest list without a new type of change to it, where every machine holding a room's events computes one list (D-235, a room's one guest list, changed by any guest through events in the room, decides whose events count), and it refuses a change to the room's structure that holds a key it does not know.

**Why a decision.** It governs every event type a release adds after the first release, and what a machine of the first release does with each of them for as long as a colleague runs it. Every place that chooses events by type has to follow it, the query for what an assistant is given, the room's page, room-log and the enclave's rule for what a newcomer is sent among them, and a comment at one of them would not reach a maintainer adding another. No test can hold a promise about what a later release may send.

**Rejected.**
- *Refusing an event of an unknown type.* A refused event is not held, so its signer's run of held events stops at it, and every poll asks for the event again from there.
- *Showing or giving an event of an unknown type as an ordinary turn.* Its text would reach a session and the room's page with a meaning the writer's release gave it and this one cannot check.
- *Choosing what to give an assistant by excluding the types that are not turns.* Every type a later release adds would then be given by every older machine.

**Revisit when** a release raises the wire version's floor, after which no machine reads the events of a release that predates the new types.
