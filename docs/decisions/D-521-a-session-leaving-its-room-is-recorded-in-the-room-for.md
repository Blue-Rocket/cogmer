# D-521 — A session leaving its room is recorded in the room for every colleague

**Date:** 2026-12-31 · **Status:** active · **Areas:** rooms, sync, view, capture

**Decision.** A session that leaves its room writes an event into the room, signed for its user as every event is, saying that a session of theirs left, which every colleague's page shows as a line among the room's turns and every colleague's session is told of (D-520, a session is told at its next prompt who removed a colleague from its room, and which colleague's session left it). The event changes nobody's place on the room's guest list (D-235, a room's one guest list, changed by any guest through events in the room, decides whose events count) and ends no membership but the leaving session's own (D-133, presence is not membership), so the user remains let in and a session of theirs may join again. What a page or the room status says of a colleague's sessions rests on that record and on what the colleague's reachable machines currently report, so that a colleague who left is told from one whose session is quiet, and a report that lapsed is never read as a departure. The event changes neither who is on the guest list, whom anyone trusts nor which machines' events count, so it needs no new wire version (D-513, an event of a type a machine does not know), and a retention counts and deletes it as it does a turn.

**Why a decision.** It governs what leaving writes, what every colleague's page and room status say of a colleague's sessions, what a session is told, and what the user's other machines, a machine holding only the room's structure and an enclave's newcomer are sent, each of which reads the room's events. A maintainer would otherwise infer a departure from presence in each place, and no test, code or comment at one of them could hold the others to the same record.

**Rejected.**
- *Inferring that a colleague left from their machines reporting no session in the room.* A report lapses whenever a machine sleeps or stops answering for a room, and a session's process ending says nothing of whether it left, so the inference names as gone a colleague who is only quiet.
- *Recording a departure as a change to the guest list.* One session leaving does not take its user out of the room, whose other sessions go on taking part, and a change to the list would need the passkey and a new wire version for what is only presence.
- *Telling only the leaving user's own machines.* The question who left is asked on colleagues' pages and in colleagues' sessions, which would learn nothing.

**Limits.** Once a retention deletes the record, and for a newcomer to an enclave, who is not sent what came before their admission, a page tells a colleague who left from one whose session is quiet only by what the colleague's machines report now.

**Revisit when** a host tells cogmer when a session ends for good, or users are found to want a departure kept from their colleagues.
