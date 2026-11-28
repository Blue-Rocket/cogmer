# D-320 — The scan for identity records that events name reads only the events stored since its last pass

**Date:** 2026-11-28 · **Status:** active · **Areas:** identity, sync, storage

**Decision.** Each time the daemon's loop that fetches and pushes identity records runs, once when the daemon starts and every five seconds after, a machine reads the events of each room stored after the last one an earlier pass read, and records a request to fetch each shared-key version or removal that one of those events names and the machine lacks (D-221, an event whose identity version the receiver lacks is withheld from the assistant until fetched). A start then costs work in proportion to what arrived since the last pass and not to the room's history, which is longest on a machine hosted for a user, since that machine joins every room its user's sessions join and keeps their turns (D-285, a user with no computer of their own has a machine hosted for them). membership.db records how far each room was read, beside the requests, with the identifier of the event the pass stopped at, so that losing membership.db loses the requests and that record together and every room is read again, and a room database made again, which does not hold that event at that row, is read from its first event. A pass reads only what an event says of its signer's records, never the event's content.

**Rejected.**
- *Running the scan in full once for each build that changes what it looks for, with a marker in the state directory.* An event stored by a daemon that stopped before the daemon recorded the event's request would then wait for the next such build.
- *Recording the request in the transaction that stores the event.* The event is in the room's database and the request in membership.db, and a transaction commits one database unless the other is attached to it.

**Revisit when** a room's stored events can be deleted or numbered again, since the record of a pass names a row.
