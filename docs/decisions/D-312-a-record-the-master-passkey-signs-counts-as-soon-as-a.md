# D-312 — A record the master passkey signs counts as soon as a receiver verifies it

**Date:** 2026-11-28 · **Status:** not built · **Areas:** identity, sync, trust

**Decision.** A shared-key certificate or a removal that the user's passkey signs (D-309, a user's master key is a passkey for their domain's site) counts as soon as a receiver verifies it, with no wait in which the user could cancel it. The user's other machines are certified under a new shared key only once the key counts (D-234, a machine not certified under the current shared key is suspended until it is certified again), and a key the user did not make is undone by the user's next certificate (D-310, a shared key's version is the length of the chain of certificates that leads to it), which the notice of each machine prompts as soon as the user sees it (D-311, each of the user's machines tells the user when a new shared key is certified).

**Rejected.**
- *A record the passkey signs counting only after a delay, such as 48 hours.* A new shared key after a removal would leave the user's other machines suspended for the delay, and colleagues' daemons would hold pending records, while the chain and the notice let the user supersede a key they did not make as soon as the user sees a notice.

**Limits.** A shared key that a hostile page had the passkey sign speaks for the user from the moment a receiver verifies it until the user's next certificate reaches that receiver, and an assistant that read a turn signed under it in that time cannot unread it.

**Revisit when** a hostile page is found to have had a user's passkey sign a record.
