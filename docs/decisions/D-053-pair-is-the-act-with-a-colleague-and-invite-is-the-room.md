# D-053 — `pair` is the act with a colleague, and `invite` is the room-scope act

**Date:** 2026-09-18 · **Status:** active · **Areas:** pairing, admission, commands

**Decision.** `cogmer pair <identifier>[@address] [name]` records the colleague, records a
bootstrap address for one of the colleague's machines and runs the two-word comparison, in
one command that both users run at once on a call. A user pairs with each colleague once,
and a machine either of them adds later speaks under that pairing (D-219, a user is a
master key that certifies machines through a shared key). `invite` is scoped to a room, so
a pairing by the words is made before any room exists. An invitation to a
colleague the user has not paired with carries the pairing in its link instead, and the
colleague's reply confirms it (D-404, an invitation link and its reply verify two colleagues
over a channel they trust, with no call): `invite` given a name no colleague has makes that
link, and confirming the reply records the colleague on the user's own list and then on the
room's guest list, each at its own scope. `pair` given the reply link opens the reply's page,
and `join` given the invitation link opens the invitation's page, where the user's passkey
confirms what the link names (D-404, an invitation link and its reply verify two colleagues
over a channel they trust, with no call).

**Support.**
- A user's known peers and a room's guests are two lists at two scopes. D-025 (a user
  knows colleagues, and a room admits guests).
- An address recorded at pairing is recorded before any room exists, belongs to one of the
  known colleague's machines, and is among the synchronization targets, so a verification
  can precede the room it protects. `cmd/cogmer/sync.go`, `syncTargets`.
- An address in a pairing need be correct only once. D-018 (identity and reachability are
  separate).

**Rejected.**
- *One flat vocabulary in which recording a peer sits beside inviting to a room.* The two
  acts differ in scope, and a command that does not say which sends a user to the wrong
  one.

**Limits.** The surface that shows the words is D-088 (the pairing ceremony lives in the
view). Recording a peer without verifying it is D-165.

**Revisit when** a colleague's machine can be found without a typed address, since a
pairing string might then reduce to the identifier alone.
