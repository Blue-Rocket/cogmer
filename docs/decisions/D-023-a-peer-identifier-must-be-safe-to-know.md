# D-023 — A peer identifier must be safe to know

**Date:** 2026-09-16 · **Status:** active · **Areas:** identity, pairing

**Decision.** A peer's identifier is the user's master public key, so knowing it grants
nothing. An identifier is safe to know only because signatures are checked: every event is
signed by the machine that created it, with a key whose certificates end at that master key
(D-219, a user is a master key that certifies each of their machines), and rejected
on receipt if it does not verify.

**Support.**
- An identifier appears in every event its peer's machines create, in every interface and
  in every exchange between machines, so an identifier that gave its holder any power could not be
  protected. §6 (identity).
- A peer's identifier is a public key, and events are signed at origin. D-042 (a peer's identifier is the user's master public key itself) and D-152 (events are signed at origin over
  length-prefixed fields).

**Rejected.**
- *Treating the identifier as sensitive.* It appears in every event, and a secret that
  must be broadcast is not a secret.
- *Introducing key pairs before signatures were checked.* A peer could still assert
  another's identifier and be believed, so it would look like the fix and deliver none
  of it.

**Limits.** An identifier proves possession of a key, and never which person holds it.
Verification establishes that. D-054 (verification gates synchronization and
injection).

**Revisit when** an identifier has to carry something other than the master public key.
