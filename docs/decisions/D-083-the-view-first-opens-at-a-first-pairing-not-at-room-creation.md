# D-083 — The view first opens at a first pairing, not at room creation

**Date:** 2026-09-20 · **Status:** active · **Areas:** view, pairing

**Decision.** The view first opens when a user first pairs with a colleague, at the pairing
page, or confirms an invitation link on their computer, at the daemon's link page, which the
link's page on the domain opens when the user chooses that computer (D-404, an invitation link and its reply verify two colleagues
over a channel they trust, with no call), and not when a room is first created. The page that
the first `/cogmer:room-create` opens on a machine with no identity is the identity page, which
makes the user's identity (D-230, a user identity is made in the daemon's page the first time the
user needs one) and is not the view, since it shows no room and no colleague.

**Support.**
- Pairing comes before a room in the user's experience. It is an act with a colleague that
  outlasts every room, and an unverified peer is refused before any room content moves.
  D-053 (`pair` is the act with a colleague, and `invite` is the room-scope act), D-054
  (verification gates synchronization and injection).
- The first unfamiliar step is reading two words aloud with a colleague, and that step needs
  something on screen where a terminal is the wrong place for something a user must find and
  compare under time pressure. D-055 (a peer is verified by the two words or by links, never by a whole key).
- Pairing opens the view, and creating a room does not. `cmd/cogmer/main.go`, `beginCeremony`;
  a command that needs an identity opens the identity page, `writeIdentityNeeded` in
  `cmd/cogmer/selfcommands.go`.

**Rejected.**
- *Opening the view at the first `create` or `join`.* A room is the second thing a user meets,
  and the first step would happen with nothing on screen.

**Limits.** D-088 (the pairing ceremony lives in the view, and every pairing gets its own
URL) holds that the view drives the ceremony and opens again at each pairing.
