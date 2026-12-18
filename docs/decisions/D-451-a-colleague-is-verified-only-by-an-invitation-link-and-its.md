# D-451 — A colleague is verified only by an invitation link and its reply, each confirmed with a passkey

**Date:** 2026-12-18 · **Status:** active · **Areas:** pairing, identity, trust, commands, view

**Decision.** A colleague is verified in one way: an invitation link and its reply, sent over a channel the two users trust, each confirmed by the user who opens it with their passkey on the link's page (D-404, an invitation link and its reply verify two colleagues over a channel they trust, with no call). No command, page or route verifies a colleague in any other way, and nothing has a person compare a whole key. `Fingerprint` renders an identifier for a person to read, and marks nobody verified. A colleague recorded and not verified, as `allow` records one for scripts and tests (D-165, `allow` records a peer without verifying it), becomes verified by being forgotten and invited again by link, since an invitation link is made only for a name no colleague of the user's has.

**Rejected.**
- *Keeping the two-word comparison, a live exchange whose two words both users read aloud to each other on a call, as a second way to verify a colleague.* The user decided that there is one way: "no one should be reading two words to each other any more", said on 2026-12-18.
- *Rendering the fingerprint as words for two people to compare.* A reader shown forty-three characters of base64 compares the first group and the last and skims the middle, so the entropy verified is far less than the entropy shown. `249ddd0:docs/decisions.md`, the entry D-047 held there.
- *A whole-key comparison where no link can be sent.* The links verify two users who cannot be connected at the same moment, each carrying the whole identifier with nothing for a person to read, so a whole-key comparison would serve nobody the links do not, and it is the weakest check a person performs.

**Limits.** Looking at a fingerprint records nothing. Two users who share no channel that shows who sent what cannot verify each other.

**Revisit when** two users who must verify share no channel that shows who sent what.
