# D-094 — The name you chose leads in the view, with the derived name beside a colleague not verified or not named

**Date:** 2026-09-20 · **Status:** active · **Areas:** view, identity

**Decision.** The view leads with the label the user gave a colleague and shows the derived
name beside it only for a colleague who is not verified. A colleague with no label is shown
by the name they claim with the end of their key (D-316, a colleague the user has not named is shown by their claim with the end of their key) and the derived name beside it,
verified or not, so that no colleague is shown by a claim alone (D-317, a derived name is a
fingerprint that nobody types), and by the derived name alone when no claim of theirs is
known. A label
equal to the derived name counts as absent.

**Support.**
- The label is the one name that is both memorable and bound to a key, since the display name
  is the peer's own claim and the derived name is computed by nobody who chose it. D-074 (a
  name means one master key, and a collision is where a new master key surfaces).
- The derived name has momentary jobs, which are to disambiguate a collision and to anchor an
  alarm, and neither asks anybody to remember it, so a mnemonic nobody chose is not much of
  one. D-021 (a derived name is a word pair computed from the key, never chosen).
- It is shown beside a colleague not verified because that is where a key nobody has checked
  surfaces, and beside a colleague with no label because it separates two keys that claim one
  display name. `cmd/cogmer/ui.go`, and `cmd/cogmer/naming_test.go`,
  `TestAColleagueWithNoLabelIsShownWithTheFingerprint`.
- A placeholder offered as a choice would be a lie, so a label equal to the derived name is
  treated as absent. `cmd/cogmer/ui.go`.

**Rejected.**
- *Leading with the peer's own display name as though it were a name bound to the key.* It is a claim, so a colleague with no label is shown by it with the end of their key and the fingerprint beside it, and it is a name only when the user gives it (D-313, a colleague has a name only when the user gives one).
