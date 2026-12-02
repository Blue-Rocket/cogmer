# D-055 — A peer is verified by the two-word comparison or by an invitation link and its reply, never by comparing a whole key

**Date:** 2026-09-18 · **Status:** active · **Areas:** pairing

**Decision.** A peer is verified in one of two ways: the live two-word comparison (D-048, verification is a live commit-then-reveal exchange that derives two words), or an invitation link and its reply sent over a channel the two users trust (D-404, an invitation link and its reply verify two colleagues over a channel they trust, with no call), with no whole-key comparison beside them. `Fingerprint` renders an identifier for a person to read, and marks nobody verified.

**Support.**
- Verification gates synchronization, so it matters only when collaboration is about to
  happen. D-054 (verification gates synchronization and injection).
- A gate is only as strong as the weakest ceremony that satisfies it, and a reader shown
  forty-three characters of base64 compares the first group and the last and skims the
  middle. `249ddd0:docs/decisions.md`, the entry D-047 held there.
- `verified_at` is set only by the user's confirmation of the two words or of a link.
  `cmd/cogmer/verify.go`, `handleVerifyConfirm`, and `cmd/cogmer/linkinvite.go`, `actOnLink`.
- `Fingerprint` serves the mismatch alarm, where two keys sit side by side, and its test
  requires that it carry the whole identifier. `cmd/cogmer/keys_test.go`,
  `TestFingerprintIsLosslessAndDisplayOnly`.
- A short string is sound where a static one is not, which is what makes the words
  defensible. D-048 (verification is a live commit-then-reveal exchange that derives two
  words).
- The specification names the two ways. §25 (security).

**Rejected.**
- *Rendering the fingerprint as words to compare, beside the two words.* Two ceremonies
  over the same call leave the weaker one to be performed, and a reader shown forty-three
  characters of base64 compares the first group and the last and skims the middle.
  `249ddd0:docs/decisions.md`, the entry D-047 held there.
- *Keeping the whole-key comparison as a fallback where no live exchange is possible.*
  The links verify two users who cannot be connected at the same moment, each carrying the
  whole identifier with nothing for a person to read, so a whole-key comparison would serve
  nobody the links do not, and it is the weakest check a person performs.

**Limits.** Looking at a fingerprint records nothing.

**Revisit when** two users who must verify can neither be on a call together nor share a channel that shows who sent what.
