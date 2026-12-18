# D-219 — A user is a master key that certifies each of their machines

**Date:** 2026-10-18 · **Status:** active · **Areas:** identity, pairing, admission

**Decision.** A user is a master key, so that a colleague verifies the user once and any machine the user adds later speaks for the user. The master key is a passkey for the site of the user's domain (D-309, a user's master key is a passkey for their domain's site). The master key certifies each machine's own key, with the name the user gave the machine (D-445, a machine's certificate is the custody record its user's passkey signs, and a user has no shared key), and each cloud task's key (D-386, a cloud task is certified by one passkey assertion that also approves it for its first room). A machine signs its events with its own key and its own sequence, and sends its certificate with them, so a receiver checks the links back to the master key it recorded.

**Rejected.**
- *An identity that belongs to one machine, so that a user with two machines is two peers.* A colleague verifies each machine separately, and a user who has lost every machine cannot be recognized again.
- *Receivers that accept only a machine's own key.* Each machine a user adds would need its own invitation link and reply with every colleague, and a connection, an admission proof, a sync request or an event from the new machine would be refused until it had one.
- *Copying one machine's private key to every machine.* Two writers under one key issue the same sequence numbers, which a receiver sets aside as conflicts (D-027, a sequence conflict is quarantined), and nothing can remove one machine.
- *A login from a provider such as Google.* The user becomes a name the provider controls and can take away, and the provider takes part in every machine the user adds.
- *Machines that certify one another, with no master key.* A new machine needs an existing machine to approve it, so a user who has lost every machine cannot add one.
- *Machines that vote on removals, each signing with its own key.* A user with two machines cannot outvote a thief, and a machine cannot be added with none.

**Revisit when** users hold enough machines for a vote among them to be workable.
