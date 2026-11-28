# D-320 — The scan for the identity records events name reads only the events stored since its last pass

**Date:** 2026-11-28 · **Status:** active · **Areas:** identity, sync, storage

**Decision.** At each turn of the identity loop, once when the daemon starts and every five seconds after, a machine reads the events of each room stored after the last one an earlier pass read, and records a want for each event that names a shared-key version or a removal the machine lacks (D-221, an event whose identity version the receiver lacks is withheld from the assistant until fetched). A start then costs work in proportion to what arrived since the last pass and not to the room's history, which a hosted machine started when it is needed pays at every start (D-285, a user with no computer of their own has a machine hosted for them). membership.db records how far each room was read, beside the wants, with the identifier of the event the pass stopped at, so that losing membership.db loses the wants and that record together and every room is read again, and a room database made again, which does not hold that event at that row, is read from its first event. A pass reads only what an event says of its signer's records, never its content.

**Rejected.**
- *Running the scan in full once for each build that changes what it looks for, with a marker in the state directory.* An event stored by a daemon that stopped before it recorded the event's want would then wait for the next such build.
- *Recording the want in the transaction that stores the event.* The event is in the room's database and the want in membership.db, and a transaction commits one database unless the other is attached to it.

**Revisit when** a room's stored events can be deleted or numbered again, since the record of a pass names a row.
