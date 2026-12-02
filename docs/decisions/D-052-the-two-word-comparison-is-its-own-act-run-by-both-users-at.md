# D-052 — The two-word comparison is its own act, run by both users at once

**Date:** 2026-09-17 · **Status:** active · **Areas:** pairing

**Decision.** The two-word comparison, one of the two ways a peer is verified (D-055, a peer
is verified by the two-word comparison or by an invitation link and its reply), is separate
from joining a room and from host approval, and a user verifies a colleague once, whichever
machines the two of them use. Both users run it at the same time on a call. Each user's
daemon runs the exchange with one of the colleague's machines, both show the same two words,
and each user says whether the other read out the same ones. The other way, an invitation
link and its reply, travels with an invitation, which carries the pairing, and the reply
confirms it (D-404, an invitation link and its reply verify two colleagues over a channel
they trust, with no call).

**Support.**
- Verification confirms a key that is on file, whichever way the key arrived, so it
  needs nothing from the path by which a key is approved. `cmd/cogmer/verify.go`,
  `handleVerify`, and `cmd/cogmer/sas_test.go`, `TestAnUnknownPeerCannotVerify`.
- It is interactive and blocks on another person. `cmd/cogmer/main.go`, `runPair`.
- Each daemon dials every address it knows for the colleague's machines and keeps one
  whose key is certified to the user asked for (D-219, a user is a master key that
  certifies machines through a shared key), and a reply from a machine of a different user
  is a wrong peer and not a wrong address. `cmd/cogmer/verify.go`, `RunVerification`, and
  `cmd/cogmer/verify_test.go`, `TestVerifyDialsOnlyTheNamedPeer`.

**Rejected.**
- *Running the word exchange as a step of joining a room, where both daemons are connected.*
  Joining is a room operation and verifying a key is not, and the exchange is interactive
  and blocks on another person.

**Limits.** The surface that shows the words is D-088 (the pairing ceremony lives in the
view). What may start an exchange is D-162, what records a verification is D-163, and
which words are shown is D-164.
