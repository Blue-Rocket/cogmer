# D-379 — A passkey user's cloud key counts only with a record their passkey signs

**Date:** 2026-12-01 · **Status:** not built · **Areas:** identity, trust, hosts

**Decision.** When a passkey user adds a cloud environment (D-246, a cloud environment is added from the machines page), the machines page sends the user to the signing page, where the passkey signs a custody record of the cloud kind that names the user and the new cloud key (D-373, the user's passkey attests where each of their machines runs), and only then does the machine keep the cloud key's certificate and show the value, which carries the record. A cloud session's chain carries the record, and a receiver refuses a live act from a passkey user's cloud key without one, in every room and not only in an enclave, and refuses a machine whose record is of the cloud kind. The operator of a user's hosted machine holds the user's shared key (D-285, a user with no computer of their own has a machine hosted for them), which certifies cloud keys (D-216, a cloud session signs with a key of its own that the user's shared key vouches for), and the passkey is the one key no operator holds, so the record keeps an operator from making a cloud key that speaks for the user. Replacing a cloud key (D-280, a user has one cloud key at a time) adds a new one, so the passkey signs again.

**Rejected.**
- *A cloud key certified by the shared key alone.* The operator of a hosted machine holds the shared key and could make a cloud key that speaks for the user in every room. The maintainer agreed: "I think its ok to require a passkey to add a cloud environment".

**Limits.** Adding a cloud environment takes a visit to the signing page.
