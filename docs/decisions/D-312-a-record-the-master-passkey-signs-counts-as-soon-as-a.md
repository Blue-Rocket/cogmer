# D-312 — A record the master passkey signs counts as soon as a receiver verifies it

**Date:** 2026-11-28 · **Status:** active · **Areas:** identity, sync, trust

**Decision.** A custody record or a removal that the user's passkey signs (D-309, a user's master key is a passkey for their domain's site) counts as soon as a receiver verifies it, with no wait in which the user could cancel it. A machine whose custody record the user did not mean to sign is listed in the user's machines view with every other machine of theirs that counts, and the user's removal of that machine ends it (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post) (D-448, a user trusts their domain's signing page and the operator that serves it).

**Rejected.**
- *A record the passkey signs counting only after a delay, such as 48 hours.* A machine the user adds would be refused for the delay, the removal of a stolen machine would wait as long, and colleagues' daemons would hold pending records, while a removal ends a machine the user did not add as soon as the user removes it.

**Limits.** A custody record that a hostile page had the passkey sign speaks for the user from the moment a receiver verifies it until the user's removal of its machine reaches that receiver, and an assistant that read a turn its machine signed in that time cannot unread it.

**Revisit when** a hostile page is found to have had a user's passkey sign a record.
