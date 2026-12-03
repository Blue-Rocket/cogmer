# D-413 — A live act counts a passkey's shared-key certificate only on the chain the receiver resolves, and asks for the certificates before it

**Date:** 2026-12-03 · **Status:** active · **Areas:** identity, sync, trust

**Decision.** A receiver accepts a passkey user's machine for a live act, which is a connection, a sync request or a verification step, only when the shared-key certificate its chain carries is on the chain the receiver resolves from the user's records with that certificate added (D-310, a shared key's version is the length of the chain of certificates that leads to it), so that a certificate the passkey signed whose chain does not lead back to the passkey counts for nothing, at whatever version it names. A certificate one past the head the receiver holds resolves at once, and one further ahead is refused until the certificates before it arrive, which the receiver asks for at once from the machine that presented it, the user's other machines and the machines of the rooms the receiver shares with the user, as it asks for the records an event names (D-221, an event whose identity version the receiver lacks is withheld from the assistant until fetched). The connection that fetches them accepts a machine whose certificate the receiver cannot yet follow back, since what it answers are records that prove themselves, so that two users whose machines have missed each other's certificates do not refuse each other for good.

**Rejected.**
- *Accepting a certificate whose version the receiver does not hold yet, because the chain carries its own proof.* A page that has the passkey sign one certificate at a high version, naming a hash nobody holds, gets a key that passes every live act and that no chain the user signs outranks, while the receiver's own resolution never shows it.

**Revisit when** a live act is found refused for longer than a fetch takes because the certificates before a colleague's are held by no machine the receiver reaches.
