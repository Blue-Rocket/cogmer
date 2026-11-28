# D-198 — The view shows the derived name and the unverified marker only on turns of a colleague not verified or not named

**Date:** 2026-09-17 · **Status:** active · **Areas:** view, identity, trust

**Decision.** The room view shows a turn's unverified marker only when the turn was written by a user
other than the reader whom the reader has not verified, and its derived name only when that user is
not verified or has no label (D-317, a derived name is a fingerprint that nobody types). A turn written on any of this user's machines is this
user's, judged by the user's identifier, and shows a name, the machine's name (D-233, every turn
carries the name of the machine it came from, as a field the user asserts) and a time.

**Support.**
- On a turn the reader wrote, the derived name and the marker identify nobody the reader does not
  know and attest to nothing. The first screenshot of real use showed three identifiers for one
  entity on one line, a name with "Claude" before it, a derived name and a badge, for a turn that was the
  reader's. `33ce996`, `cmd/cogmer/ui.html`.
- The derived name matters on the turns of a user the reader has not verified, whose identity
  nothing about the turn itself verifies, since attribution rests on it and a changed key is noticed
  against it. D-021 (a derived name is a word pair computed from the key, never chosen), §6 (naming
  people).
- Whose turn it is comes from the identifier the daemon sends as `selfPeerId`, and never from the
  display name, which two users can assert alike. `cmd/cogmer/ui.go`, `uiState`,
  `cmd/cogmer/ui.html`.
- The daemon sends the derived name only for a turn of a user the reader has not verified or has
  not named, so the rule is held by the state a test reads as well as by the page. `cmd/cogmer/ui_test.go`,
  `TestTheViewCarriesTheNameYouChose`.

**Rejected.**
- *Showing both on every turn.* On the reader's own turns they add identifiers and no information.
- *Judging "mine" by this machine's key.* The user's turns from another of their machines would carry
  a derived name and a marker that identify the reader to the reader.

**Limits.** No test runs the view's script, so where the page places the name is held by
`cmd/cogmer/ui.html` alone.
