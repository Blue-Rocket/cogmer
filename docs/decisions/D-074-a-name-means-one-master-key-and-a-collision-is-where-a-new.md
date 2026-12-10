# D-074 — A name means one master key, and a collision is where a new master key surfaces

**Date:** 2026-09-19 · **Status:** active · **Areas:** identity, pairing

**Decision.** A name a user gives a peer belongs to one master key, which is the peer's
identifier: a passkey's P-256 key for a user made now (D-309, a user's master key is a
passkey for their domain's site), and an Ed25519 key for an identity made from a recovery
phrase (D-042, peer identity is an Ed25519 key pair). `Allow` refuses a name a different key holds,
returning a `NameTakenError` that carries both keys. Its explanation says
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
names. The rule holds where a person is present; a name the user gave that arrives from
the user's other machines with nobody present is written, and every key with it is shown
with the end of its key until the user renames all but one (D-315, a name the user gave more than one key is shown with the end of each key).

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
admissions. A user identity is created once and lives until its passkey is lost (D-309, a
user's master key is a passkey for their domain's site), or, for an identity made from a
recovery phrase, until its phrase is lost or stolen (D-219, a user is a master key that
certifies machines through a shared key) or its user starts fresh with a passkey identity, which
colleagues verify again (D-434, a user of a release before passkey identities backs up
their state directory with a script and installs cogmer fresh).
