# D-182 — A display name a peer asserts for itself has no uniqueness constraint

**Date:** 2026-09-20 · **Status:** active · **Areas:** identity

**Decision.** The name a peer gives itself carries no uniqueness constraint, and two peers may
assert the same one.

**Support.**
- It is the peer's name for itself, and two colleagues may both be David. The first run with two
  daemons had both assert one because both ran under the same operating system user.
  `cmd/cogmer/identity.go`.
- No rule refuses or admits by a display name as a peer asserts it, and the derived name,
  which comes from the key, is the authoritative one. A display name is never a colleague's
  name, which only the user gives (D-313, a colleague has a name only when the user gives one), and two keys claiming one are shown each with the end
  of their key (D-316, a colleague the user has not named is shown by their claim with the end of their key). D-017 (a room's identifier is authoritative, and its name is not), D-021
  (a derived name is a word pair computed from the key, never chosen).

**Rejected.**
- *A constraint that refuses a colliding display name.* A colleague would be refused for
  having the same name as another, and the name proves nothing about who they are.
