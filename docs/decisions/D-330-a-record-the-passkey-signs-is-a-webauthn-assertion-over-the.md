# D-330 — A record the passkey signs is a WebAuthn assertion over the hash of its fields, its scheme among them

**Date:** 2026-11-29 · **Status:** not built · **Areas:** identity, trust

**Decision.** A record the user's passkey signs (D-309, a user's master key is a passkey for the site cogmer.ai) is encoded as the other identity records are, each string as its 4-byte big-endian length and its bytes and each number as 8 bytes big-endian, behind a purpose tag (D-238, identity records are signed over length-prefixed fields and carried as JSON), with its scheme number as the field after the tag, and the SHA-256 of those bytes is both the record's hash and the challenge of the WebAuthn assertion that signs it. The fields, in order, are:

- a shared-key certificate, scheme 2: the tag `peer-room/shared-key-cert/v2`, the scheme, the user, the version, the hash of the certificate before it as a string of 32 bytes or an empty string for the first, the hash of a certificate the user disowns or an empty string (D-314, a user can disown a shared key they did not make, and its machines are removed from the start), and the shared key;
- a removal of a machine, scheme 3: the tag `peer-room/removal/v3`, the scheme, then the fields of scheme 1 in their order, which are the user, the removed machine, the level, which is the master's, the signer, which is the user, the shared version, which is 0, the number of cutoffs, and each cutoff's room and sequence;
- a removal of a cloud key, scheme 4: the tag `peer-room/cloud-removal/v4`, the scheme, then the fields of scheme 2 in their order, each cutoff a room, a session key and a sequence (D-250, a removal of a cloud key names a cutoff for each of its session keys in each room).

The user is written `p256:` and the 33-byte compressed point in base64url without padding, and an identifier that does not decode to a point on P-256, or does not encode back to itself, is refused, so one key has one identifier. A certificate's version is signed, and counts only when it is one more than the version of the certificate it names, or 1 when it names none, so the version is the length of the chain (D-310, a shared key's version is the length of the chain of certificates that leads to it) and the one certificate an event's chain carries shows the version without the links before it. A certificate disowns only a certificate before it in its own chain. On the wire a record is JSON whose `assertion` holds `authenticatorData`, `clientDataJSON` and `signature` in base64url, where an Ed25519 record has its `signature`.

A receiver accepts an assertion only when the first 32 bytes of the authenticator data are the SHA-256 of `cogmer.ai`, its flags say that the user was present and was verified, the client data's `type` is `webauthn.get`, its `challenge` is the record's hash in base64url without padding, its `origin` is `https://cogmer.ai` and its `crossOrigin` is absent or false, and the signature, ECDSA with SHA-256 in ASN.1 DER, verifies under the user's key over the authenticator data followed by the SHA-256 of the client data. The signature counter is not read, since a synced passkey reports 0 and no receiver sees every assertion.

**Rejected.**
- *A version left out of the signature and read from the chain alone.* An event's chain carries one certificate, so a receiver that had not fetched the links before it could not tell the event's version, and a relay could change it.
- *Accepting any origin under `cogmer.ai`.* Every name under `cogmer.ai` that serves a page, a hosted machine's among them, can ask for the same passkey, and each would be one more script able to choose a record that receivers count.
- *Accepting an assertion in which the user was only present.* Presence is a touch that anyone holding the unlocked device can give, where verification is the user's face, fingerprint or PIN.

**Limits.** An authenticator that cannot verify the user, such as a security key with no PIN, signs no record that counts.

**Revisit when** a browser or an authenticator is found to give an assertion for a record that a receiver refuses.
