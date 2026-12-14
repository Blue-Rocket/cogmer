# D-312 — A record the master passkey signs counts as soon as a receiver verifies it

**Date:** 2026-11-28 · **Status:** not built · **Areas:** identity, sync, trust

**Decision.** A custody record or a removal that the user's passkey signs (D-309, a user's master key is a passkey for their domain's site) counts as soon as a receiver verifies it, with no wait in which the user could cancel it. The user learns of a custody record they did not make from the machine of theirs that the record's machine asks to add it, which tells the user once, and from each machine of theirs that learns of the record's machine some other way, which tells the user until the user answers (D-446, each of the user's machines tells the user of a machine of theirs it does not know), and the user's removal of that machine ends it (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post).

**Rejected.**
- *A record the passkey signs counting only after a delay, such as 48 hours.* A machine the user adds would be refused for the delay, the removal of a stolen machine would wait as long, and colleagues' daemons would hold pending records, while the notice and a removal end a machine the user did not add as soon as the user sees the notice.

**Limits.** A custody record that a hostile page had the passkey sign speaks for the user from the moment a receiver verifies it until the user's removal of its machine reaches that receiver, and an assistant that read a turn its machine signed in that time cannot unread it.

**Revisit when** a hostile page is found to have had a user's passkey sign a record.
