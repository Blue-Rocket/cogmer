# D-101 — Peer connections are TLS pinned to a key this machine has recorded

**Date:** 2026-09-20 · **Status:** active · **Areas:** trust, transport, identity

**Decision.** Every connection between machines is TLS with a required client certificate,
through a relay and at a hosted machine's public name alike. Each side accepts only a machine key whose
certificates end at a master key this machine has recorded, the user's own included (D-219,
a user is a master key that certifies each of their machines): the named user's master
key when it dials a named user, as a machine dialing one of its own user's machines does, and any
recorded peer's or the user's own when syncing. Each side refuses
a machine that has been removed (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post). No setting turns the encryption off.

**Support.**
- Room content is a person's prompts and whatever their Claude said back, so confidentiality
  is a requirement, and a signature proves authorship and does nothing to stop a third party
  reading. §25 (security).
- A peer's identifier is the user's master public key confirmed by an invitation link and its
  reply (D-451, a colleague is verified only by an invitation link and its reply), so there is
  no stranger for an authority to vouch for. The check disables the authority
  machinery and runs one of its own, whether the chain of the key in the certificate ends at a
  key known, which is stricter than the machinery it leaves out. `cmd/cogmer/peertls.go`, `pinnedVerifier`.
- The certificate is a container that the format requires, generated self-signed at startup
  from the machine's key, and the check is on the key inside it, so regenerating it costs nothing
  and its expiry is meaningless. `cmd/cogmer/peertls.go`.
- A client certificate is required, since a machine with nothing to pin has no business
  completing a handshake and refusing there is earlier and clearer than refusing after a body
  is read. `cmd/cogmer/peertls.go`.
- The test is that the master key is recorded and not that it is verified. D-054 (verification
  gates synchronization and injection) stops an unverified peer's events a layer up, where the
  refusal names the peer and what to do. `cmd/cogmer/peertls_test.go`, `TestARecordedButUnverifiedPeerCanConnect`.
- When dialing a named user, that user's master key is demanded, since an address can change
  hands and without the demand the request could reach a stranger. When syncing, a machine of any
  recorded peer is accepted, and the signature inside the request says which one. D-044 (sync requests are signed),
  `cmd/cogmer/peertls_test.go`, `TestAnAddressAnsweringForAnotherKeyIsRefused`.
- Go decides whether to encrypt by the URL scheme and not by the TLS config, so the URLs that
  `peerURL` builds are `https://peer/...`, with a placeholder host that is never resolved, since a change to
  `http://` would send every connection in plaintext and break nothing. `cmd/cogmer/transport.go`,
  `peerURL`, `cmd/cogmer/peertls_test.go`, `TestPeerURLsAreHTTPS`.
- Through a relay, which reads none of what it carries, and at a public name alike, TLS runs
  end to end, so nobody has to reason about which dial took the safe path. `cmd/cogmer/transport.go`,
  `cmd/cogmer/relay.go`.
- A stranger completes no handshake. `cmd/cogmer/peertls_test.go`, `TestAStrangerCompletesNoHandshake`.

**Rejected.**
- *A key exchange built directly on the identity keys.* It avoids a reviewed implementation and
  not certificates, and means writing a handshake, nonce discipline, a replay window and
  rekeying, where the primitives are sound and the composition fails silently.
- *Pinning to verified keys.* An unverified peer's machine would fail at the handshake, before
  the refusal of D-054 (verification gates synchronization and injection) says why.
- *A guard that refuses bare-TCP connections to other machines, with a setting to turn it off.*
  A bare TCP connection carries a TLS session, so the guard would refuse the connections TLS made
  safe, and a security property with an off switch is one somebody eventually switches off.

**Limits.** The encryption protects content in transit and nothing at rest, since events are
stored unencrypted in each machine's room database, and it does not protect a room from its own
members. §25 (security).
