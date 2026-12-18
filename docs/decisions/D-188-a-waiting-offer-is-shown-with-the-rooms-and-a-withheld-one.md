# D-188 — A waiting offer is shown with the rooms and a withheld one beside the peer who can release it

**Date:** 2026-09-21 · **Status:** active · **Areas:** admission, pairing, commands

**Decision.** An offer waiting to be accepted is listed apart from the rooms that are joined. An
invitation withheld for want of a verification is shown beside the peer who can release it. It
names the colleague and what to do, forget them and invite them again by link, and does not count
rooms, and it stops being said once the colleague is verified.

**Support.**
- Accepting an offer is the act that has not happened, so it belongs with rooms and apart from
  the joined ones, and a withheld invitation is invisible to the person it is for and wholly
  visible to the person who can release it. `cmd/cogmer/membership.go`, `Offers`.
- An ordinary room holds two people, so a count of withheld rooms is always one and carries
  nothing, where the colleague who is unfinished and the command to type are what a user can act
  on. `cmd/cogmer/main.go`, `cmd/cogmer/offer_test.go`.
- An invitation link is what verifies a colleague, and `/cogmer:room-invite` makes one only for
  a name no colleague of the user's has, so the line says to forget the recorded colleague first.
  D-451 (a colleague is verified only by an invitation link and its reply),
  `cmd/cogmer/main.go`, `unverifiedAdvice`.

**Rejected.**
- *A tally of withheld rooms.* It is always one.
