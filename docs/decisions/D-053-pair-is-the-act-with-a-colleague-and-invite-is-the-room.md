# D-053 — `pair` is the act with a colleague, and `invite` is the room-scope act

**Date:** 2026-09-18 · **Status:** active · **Areas:** pairing, admission, commands

**Decision.** A colleague is recorded and verified at the user's own scope, and `invite` is
scoped to a room. A user verifies each colleague once, and a machine either of them adds
later speaks under that verification (D-219, a user is a master key that certifies each of
their machines). An invitation to a colleague the user has not verified carries the
verification in its link, and the colleague's reply confirms it (D-404, an invitation link
and its reply verify two colleagues over a channel they trust, with no call): `invite` given
a name no colleague has makes that link, and confirming the reply records the colleague on
the user's own list and then on the room's guest list, each at its own scope. `pair` given
the reply link opens the reply's page, and `join` given the invitation link opens the
invitation's page, where the user's passkey confirms what the link names (D-404, an
invitation link and its reply verify two colleagues over a channel they trust, with no
call).

**Support.**
- A user's known peers and a room's guests are two lists at two scopes. D-025 (a user
  knows colleagues, and a room admits guests).
- An address recorded with a colleague belongs to one of the colleague's machines and is
  among the synchronization targets, whichever room it was recorded with.
  `cmd/cogmer/sync.go`, `syncTargets`.
- An address a link carries need be correct only once. D-018 (identity and reachability
  are separate).

**Rejected.**
- *One flat vocabulary in which recording a peer sits beside inviting to a room.* The two
  acts differ in scope, and a command that does not say which sends a user to the wrong
  one.

**Limits.** Recording a peer without verifying it is D-165.

**Revisit when** a colleague's machine can be found without an address a link carries, since
the pairing string a link carries might then reduce to the identifier alone.
