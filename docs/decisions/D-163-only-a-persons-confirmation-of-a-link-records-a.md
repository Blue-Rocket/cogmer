# D-163 — Only a person's confirmation of a link records a verification, and a refused link records nothing

**Date:** 2026-09-17 · **Status:** active · **Areas:** pairing

**Decision.** `MarkVerifiedByLink` is reached only from a user's confirmation, with their passkey on the link's page, of an invitation link or its reply that came from the colleague over a channel the two trust (D-404, an invitation link and its reply verify two colleagues over a channel they trust, with no call), never from the protocol: the colleague's confirmation of the invitation and the inviting user's confirmation of the reply are the two confirmations. A link that is refused records nothing, and no failed-verification state exists. `known_peers.verified_at` is empty until the user confirms a link, and the unverified marker in injected text follows it.

**Rejected.**
- *Recording a failed verification.* It invites an interface that offers to retry, and a refusal must not present itself as a transient error worth repeating.

**Revisit when** an approach is found that is equally secure with fewer manual steps.
