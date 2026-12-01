# D-310 — A shared key's version is the length of the chain of certificates that leads to it

**Date:** 2026-11-28 · **Status:** not built · **Areas:** identity, sync

**Decision.** Each shared-key certificate names the hash of the certificate before it, the first naming none, and a shared key's version is the length of that chain, so no signer chooses it. A new certificate names the one that is current, whichever key that one certifies, so a page that has the passkey sign a certificate (D-309, a user's master key is a passkey for their domain's site) gets only the next link after a real one, and the user's next certificate is longer than one a hostile page made. A receiver that lacks a link fetches it, as it fetches the identity records an event names (D-221, an event whose identity version the receiver lacks is withheld from the assistant until fetched), and accepts a certificate only when its chain leads back to the user's passkey. The longest chain wins, and between two of one length the lowest hash (D-224, a conflict between identity records goes to the higher level, then to a removal, then to the lowest hash), so a user who finds a shared key they did not make signs the next one, and every machine certified under the key the user did not make is suspended (D-234, a machine not certified under the current shared key is suspended until it is certified again).

**Rejected.**
- *A version the signer chooses, below a bound.* A hostile page could have the passkey sign the highest version the bound allows, which no later key could exceed.
- *Refusing a version more than one above the highest a receiver holds.* A machine that was off, or a colleague who joined later, misses versions, and cannot tell a gap from a jump.

**Revisit when** a receiver is found unable to fetch a link of a chain that the user's machines hold.
