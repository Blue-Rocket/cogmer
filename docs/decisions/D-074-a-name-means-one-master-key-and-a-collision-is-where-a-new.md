# D-074 — A name means one master key, and a collision is where a new master key surfaces

**Date:** 2026-09-19 · **Status:** active · **Areas:** identity, pairing

**Decision.** A name a user gives a peer belongs to one master key, which is the peer's
identifier (D-042, peer identity is an Ed25519 key pair). `Allow` refuses a name a different key holds,
returning a `NameTakenError` that carries both keys, by one rule: a name another key holds as a name the user gave is refused, and a name it holds only as adopted from its claim is taken when that key is not verified or the key being named is, leaving that key shown by it with the end of its key, and is refused otherwise (D-315, a colleague given a name another key holds is shown with the end of their key). Its explanation says
that a changed key is indistinguishable from somebody else's key sent in their name, so the
user should check on a call before recording it, and that the way to record a new key is to
`forget` the old one first. When the key that holds the name was never verified, the
explanation says so instead and offers to forget it, since nothing has passed between the
user and it (D-054, verification gates synchronization and injection, not just a marker).
A colleague's new machine or new shared key is no key change,
since its certificates end at the master key the name holds (D-219, a user is a master key
that certifies machines through a shared key), so only a new master key meets this rule.
A derived name is a fingerprint and no name (D-317, a derived name is a fingerprint that
nobody types), so two peers whose keys derive one name are both recorded under their own
names. With nobody present, the second key is given no name and is shown by the name with
the end of its key instead of the recording being refused, and a verified key never loses
the name to a key not verified (D-315, a colleague given a name another key holds is shown with the end of their key).

**Support.**
- A peer's identifier is the user's master key, so a user who makes a new master key
  appears to this user as a peer never seen and is refused as a stranger, and nothing
  connects the new key to the name on the old one. D-042 (peer identity is an Ed25519 key
  pair).
- The one moment the two can be connected is when somebody records the new key under a name that is in use, which is also what a substitution looks like from the host's side, and
  without the rule it passed silently. `cmd/cogmer/membership_test.go`, `TestANameMeansOneKey`.
- A new master key is a peer on no room's guest list, so the user invites the new one again on purpose and it inherits no rooms, while forgetting the old key leaves the old key on the guest lists it was on. D-073 (forgetting a peer changes no room's guest list).

**Rejected.**
- *Two keys under one name.* A name would then admit whichever key was listed first,
  which is the failure verification exists to prevent.
- *Recording a peer under its derived name.* Two peers whose keys derive one
  name, about one pair in 8,280 (D-140, peer names come from 8,280 combinations), would look
  like one name held by two keys, and the second would be refused as a changed key though
  nobody named either. `cmd/cogmer/derivedname_test.go`,
  `TestColleaguesWhoseKeysDeriveOneNameAreBothRecorded`.

**Limits.** The rule does not detect a key change by itself. It catches only a key filed
under a familiar name, and a peer that presents a new key is an unknown peer, refused
without ceremony, which is the limit of self-certifying identifiers.

**Revisit when** a user needs a new master key while colleagues keep the user's name and
admissions. A user identity is created once and lives until its recovery phrase is lost or
stolen (D-219), and a new master key would need a way for the old one to vouch for it.
