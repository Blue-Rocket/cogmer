# D-243 — A room from before user identities takes one guest list, founded by the users whose machines wrote its turns

**Date:** 2026-10-25 · **Status:** active · **Areas:** rooms, admission, sync

**Decision.** A room made before user identities, which has no founding invitation, has one guest list computed as every other room's is (D-235, a room's one guest list, changed by any guest through events in the room, decides whose events count), whose founders are the users whose machines signed its turns under the scheme from before user identities, each such key standing for the user it is linked to (D-242, a machine key from before the user identity carries its verification, label and turns to the first user it proves it belongs to). Every machine holding the room holds the same turns, so every machine computes the same founders. A founder lifts no revocation, as a founding self-invitation does not (D-240, a room's identifier is the hash of its creator and a random value), and a room with no turns has no founders. The general release carries no room into user identities itself, since it meets no state directory from before them (D-372, a state directory from a release before passkey identities runs only in the move release, which moves it to a passkey identity), and computes the list of such a room in a state directory the move release left. How the move release carries such a room is governed by the decisions of the commit it is built from, as D-372 says.

**Rejected.**
- *Creating every such room again.* The room's history and its place in every session that joined it are lost, and every user redoes the work, for a room the turns it holds can found.
- *Keeping each machine's own list for such a room, with an entry for a machine key admitting that key's user.* Two guests could hold different lists of the same room, and a revocation would reach only the machine that made it, for as long as the room is used.

**Revisit when** no machine holds a room from before user identities, so that the general release can stop reading the founders of one.
