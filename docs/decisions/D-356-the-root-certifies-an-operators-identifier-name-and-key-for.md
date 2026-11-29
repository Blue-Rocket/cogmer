# D-356 — The root certifies an operator's identifier, name and key for a period

**Date:** 2026-11-29 · **Status:** active · **Areas:** trust, identity

**Decision.** An operator certificate is a record the root signs (D-355, cogmer's root key is two security keys for the site root.cogmer.ai) whose fields, encoded as identity records are (D-238, identity records are signed over length-prefixed fields and carried as JSON), are the tag `peer-room/operator-cert/v1`, the scheme, which is 1, the root key that signs, the operator's identifier, the operator's name, the operator's key, and the start and end of the period in which it counts, each in RFC 3339 in UTC to the second. The identifier is 1 to 32 bytes of `a` to `z`, `0` to `9` and `-` and never changes, so that a revocation and every hosted machine name the operator by something its name can change beside. The name is what a colleague is shown, at most 64 bytes with no control character. The key is an Ed25519 key, which certifies each machine the operator hosts (D-357, a hosted machine is marked by a certificate from its operator's key, carried in its chain with the operator's certificate), so that the root, kept offline, signs once for each operator and each period rather than once for each machine. A receiver checks the period only for a live act, which is a connection, a sync request or a verification step, as it checks a session certificate's expiry, so that an event a hosted machine signed while its operator's certificate counted still verifies when a colleague relays it later. An operator renews its certificate by having the root sign a new one, and its machines carry the new one.

**Rejected.**
- *An operator certificate with no end.* An operator that stopped hosting, or whose key leaked and nobody noticed, would be trusted until a revocation named it, and a revocation needs someone to notice.
- *The root certifying each hosted machine itself.* The root signs only offline, so every new hosted user would wait for a ceremony.

**Revisit when** an operator is found to need more than one key at once, or a period is found too short to renew in.
