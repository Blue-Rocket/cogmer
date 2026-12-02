# D-157 — The relay listener admits any dialer

**Date:** 2026-10-01 · **Status:** active · **Areas:** transport, trust

**Decision.** The relay listener accepts every dial the relay joins to this machine's key, from a dialer the relay never names (D-338, a dialer reaches a machine through the relay by its key). Whether the other side is a machine of a recorded peer is decided above the relayed connection, by the TLS pin and the signed request, as on every other transport. During the TLS handshake, before any request is read, the peer listener refuses a client whose certificates do not end at a key this machine has recorded (D-101, peer connections are TLS pinned to a key this machine has recorded), and the recorded peers are the one list that decides who is a peer, so a list of dialers kept at the relay would be a second that can disagree with it.

**Limits.** Anybody who knows this machine's key can open a connection to it through the relay and make the listener perform a TLS handshake. An unrecorded key is refused there, and the dialer receives a TLS error. A stranger who completes the handshake learns the identifier in this machine's certificate, which a pairing string also carries (`peerCert` in `cmd/cogmer/peertls.go`).

**Revisit when** the relay can tell a listener which machine dials it.
