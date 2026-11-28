# D-182 — A display name a peer asserts for itself has no uniqueness constraint

**Date:** 2026-09-20 · **Status:** active · **Areas:** identity

**Decision.** The name a peer gives itself carries no uniqueness constraint, and two peers may
assert the same one.

**Support.**
- It is the peer's name for itself, and two colleagues may both be David. The first run with two
  daemons had both assert one because both ran under the same operating system user.
  `cmd/cogmer/identity.go`.
- No rule refuses or admits by a display name as a peer asserts it, and the derived name,
  which comes from the key, is the authoritative one. A display name taken as a colleague's
  label becomes a label, held by one key as every label is, and a second key asserting it is
  shown with the end of its key (D-315, a colleague given a name another key holds is shown
  with the end of their key), so the claim itself is never refused. D-017 (a room's
  identifier is authoritative, and its name is not), D-021 (a derived name is a word pair
  computed from the key, never chosen), D-313 (every colleague has a name from the moment
  they are recorded, or is asked about once when none is known).

**Rejected.**
- *A constraint that refuses a colliding display name.* A colleague would be refused for
  having the same name as another, and the name proves nothing about who they are.
