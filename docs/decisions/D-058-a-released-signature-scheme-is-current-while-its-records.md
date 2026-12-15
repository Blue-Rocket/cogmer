# D-058 — A released signature scheme is current while its records are read

**Date:** 2026-09-18 · **Status:** active · **Areas:** identity, sync

**Decision.** A signed record, an event or an identity record, carries the number of the
scheme it was signed under and is verified under that scheme. A verifier knows only the
current schemes, and refuses a record whose scheme is missing or is any other as a version
problem and not as a forgery, so a decision that names the scheme of a record needs no clause
refusing others. A scheme under which a release has signed records is current for as long as
such records are read, since others hold them and none can be re-signed: a new scheme is a new
function beside it, and it is never edited. A scheme under which no release has signed is
removed with its reader when a new scheme takes its place, since no record under it exists
anywhere.

**Support.**
- Events are immutable and cannot be re-signed, and they are relayed between machines and
  refetched as recovery, so after a format change old events keep arriving and would be
  rejected if they were verified under the new bytes. §7 (event model), §13 (transitive
  synchronization), D-029 (losing a room database does not end membership).
- The version is not covered by the signature. An attacker who alters it only makes
  verification fail, since every scheme whose number is outside the signature is Ed25519 over
  length-prefixed fields and there is no weaker scheme to be downgraded to. `cmd/cogmer/store.go`, `Event`.
- A refusal worded as a forgery sends a person hunting an attacker, and one worded as a
  version problem sends them to install a build, and the two need opposite responses. A
  test requires the message to say "upgrade" and not "does not match the peer id".
  `cmd/cogmer/keys_test.go`, `TestAnUnknownSchemeIsRefusedAsAVersionProblem`.
- Signing records the scheme, so nothing relies on a zero value meaning one. `cmd/cogmer/keys_test.go`,
  `TestSigningRecordsItsScheme` and `TestAnEventWithNoRecordedSchemeIsRefused`.
- Every other signing test signs a fresh record and verifies it, so an edit to the signing bytes
  changes signer and verifier together and none fails. Records signed once from a fixed key and
  checked in are what an edit cannot change: three events under format 5, which are an event of a
  machine with no user, an event signed for a user and that event's outline, and an offer, a
  verification step, the two pairing words and a commitment. The hashes of the bytes each frozen
  event signs were computed by a program apart from the code, which also checked each signature.
  `cmd/cogmer/testdata/vectors.json`, `cmd/cogmer/vectors_test.go`,
  `TestAnEventSignedUnderFormat5BeforeAnyEditStillVerifies` and `TestTheBytesFormat5SignsAreFrozen`.

**Rejected.**
- *Editing the signing bytes in place and verifying every event under them.* Every
  historical event would stop verifying, and none can be re-signed.
- *Keeping a reader for every scheme a build has signed under, released or not.* Every
  receiver would carry a reader for records that exist nowhere, each a way into the verifier
  that no record needs.

**Limits.** If a scheme is found weak, that version is refused. The number of an Ed25519 scheme is not signed.
