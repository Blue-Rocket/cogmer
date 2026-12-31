# D-021 — A derived name is a word pair computed from the key, never chosen, and attribution rests on it

**Date:** 2026-09-16 · **Status:** active · **Areas:** identity

**Decision.** A peer's derived name, an adjective and an animal such as quiet-otter, is
computed by `PeerName()` from a hash of the peer's identifier when the identity is loaded.
It is never chosen and never stored, and it is a fingerprint that nobody types (D-317, a
derived name is a fingerprint that nobody types). Attribution rests on it rather than on
the display name a peer asserts, which is a claim and never a colleague's name (D-313, a colleague has a name only when the user gives one).

**Support.**
- The injected block tells a colleague's Claude who said each turn, so a name a peer
  could choose would put words in a colleague's mouth in a form the model reads as the
  colleague saying them. §20 (attribution in injected context).
- A hash covers the whole identifier, so a difference anywhere in it changes the name.
  `cmd/cogmer/peername.go`, `PeerName`.
- The word lists name people, so they hold nothing unkind applied to a person, and a
  test checks them. §6 (naming people), and `cmd/cogmer/peername_test.go`.

**Rejected.**
- *Resting attribution on the display name a peer chooses.* A peer could choose a
  colleague's name and have its words read as that colleague's, which is the
  impersonation above. A claim is shown as the colleague's own, with the end of their key where
  another colleague is shown alike or the claim could pass for another form, such as a name with
  the end of a key, and never as a name the user gave (D-316, a colleague the user has not named is shown by their claim).
- *Storing the name with the identity.* A stored name can drift from the identity it
  represents.
- *Indexing the word lists by the first and last bytes of the identifier, so that a
  person could check the name against the bytes.* Two identifiers differing only in a
  middle byte would derive the same name, because slicing sees sixteen bits and nothing
  between the ends.

**Limits.** A derived name can be ground: an identity can be generated again and again
until its name matches a target, so a derived name is a fingerprint to compare and never
an introduction to a stranger or a name to type (D-317, a derived name is a fingerprint
that nobody types).

**Revisit when** peer names are needed at a scale where collisions become common, since
the lists hold 8,280 combinations (D-140, peer names come from 8,280 combinations).
