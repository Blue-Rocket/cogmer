# D-165 — `allow` records a peer without verifying it, for scripts and tests

**Date:** 2026-09-18 · **Status:** active · **Areas:** pairing, commands

**Decision.** `cogmer allow <identifier> [name]` records a known peer without running a
verification, and prints that the peer is UNVERIFIED and how to finish. Given no name, it
records the peer with none, shown by their claim with the end of their key until the user
names them (D-316, a colleague the user has not named is shown by their claim with the end of their key).

**Support.**
- A peer is verified only when two users compare words or confirm an invitation link and its reply, neither of which `allow` does. D-055 (a peer is verified by the two-word comparison or by an invitation link and its reply).
  `cmd/cogmer/main.go`, `runAllow`.
- Scripts and tests cannot take part in a ceremony that needs a second person on a call.
  `cmd/cogmer/ui_test.go`, which records a peer as a script would.

**Rejected.**
- *Removing `allow` once `pair` exists.* A script or test would then have no way to
  record a peer without a second person.
- *Printing a fingerprint with advice about a ceremony `allow` does not perform.* The
  output would suggest a comparison that D-055 (a peer is verified by the two words or by links, never by a whole key) does not
  accept.

**Revisit when** a script or test can run a verification without a second person.
