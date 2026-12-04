# D-242 — A machine key from before the user identity carries its verification, label and turns to the first user it proves it belongs to

**Date:** 2026-10-25 · **Status:** active · **Areas:** identity, pairing, admission

**Decision.** A machine reads the links its state directory holds between a machine key from before user identities and the first user that key proved it belongs to, and treats a linked key as that user: every turn the key signed counts as the user's, the verification and the label held for the key are the user's, and the user is a guest wherever the key was one (D-235, a room's one guest list, changed by any guest through events in the room, decides whose events count). A key belongs to the first user it proved it belongs to, and is given to no second user, since only a copied or stolen key is certified under two users. Only the move release records a link, and the general release links no key itself, since it meets no machine of a release before passkey identities (D-372, a state directory from a release before passkey identities runs only in the move release, which moves it to a passkey identity). D-372 also says that what the move release does is governed by the decisions of the commit the move release is built from.

**Rejected.**
- *Pairing every colleague again in place of reading the links.* The words would confirm a key the colleague has verified, and a label held for that key would sound the alarm for a key substituted in transit (D-074, a name means one master key).
- *The latest user a key proves it belongs to.* A thief holding a copy of the key could take over the owner's verification by creating a user of their own after the owner did.

**Revisit when** a user's machine has to change its key while keeping its colleagues' verification.
