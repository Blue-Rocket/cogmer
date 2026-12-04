# D-331 — An identity made from a recovery phrase moves to a new passkey identity, which its rooms invite

**Date:** 2026-11-29 · **Status:** active · **Areas:** identity, admission, sync

**Decision.** A user whose identity was made from a recovery phrase, which takes part in nothing but this move (D-372, a state directory from a release before passkey identities runs only in the move release, which moves it to a passkey identity), moves to a passkey (D-309, a user's master key is a passkey for their domain's site) by making a new identity, which colleagues verify again with the two words or by links, and which the old identity invites into every room it is a guest of through the room's guest list (D-235, a room's one guest list, changed by any guest through events in the room), so that the new identity takes each room's history from the room's other guests. No record a colleague receives links the two identities, so a machine of the general release reads the new identity as it reads any passkey user, and the old identity's turns remain the old identity's, each verified under the scheme it was signed with (D-058, an event is verified under the scheme it was signed with). The move runs only in the move release, and the general release runs no state directory that holds a move the move release has not finished (D-372). D-372 also says that how the move runs is governed by the decisions of the commit the move release is built from.

**Rejected.**
- *A succession record, in which the phrase's master key names the passkey identity as its successor, so that colleagues need not verify again.* It is a permanent record format, read and verified forever by every receiver, for a migration that happens once on three installs.
- *Starting fresh with no invitation from the old identity.* A room whose guests all moved would have nobody left on its list to invite the new identities, and would be orphaned.

**Revisit when** no identity made from a recovery phrase is in use, to retire the move release.
