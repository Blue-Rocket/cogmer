# D-341 — A page uses the same relay and dial, with a Noise handshake to the machine key's X25519 form

**Date:** 2026-11-29 · **Status:** active · **Areas:** transport, view, trust

**Decision.** A page opens `/dial?key=<key>&proto=noise1` at the relay, and the machine answers the dial on the listener that serves the page's lines (D-301, a cloud session's daemon serves its room in lines, with a token made from the cloud key), and only when it serves a page. The page and the machine run Noise_NK_25519_AESGCM_SHA256, in which the page knows the machine's static key from its link and holds none of its own, and then exchange the page's lines, each WebSocket message carrying one sealed piece of the stream, so the token, or a hosted page's sign-in, decides who reads the room. Both sides hash the prologue `cogmer/page/noise1` into the handshake, so that every handshake is bound to a page's use of the machine key and to this version of the protocol. The static key is the X25519 form of the machine key: the private scalar is the first half of SHA-512 of the Ed25519 seed, and the public key is the Montgomery form of the Edwards point, which the page computes from the link's key with no library. One key serves as the address, the TLS pin and the page's handshake (D-335, a machine's relay address is its machine key). The page's client is `web/view/relay-client.js`, WebCrypto and no library, which returns a connection the page's lines run over, and its test runs it in Node against the daemon's side through a relay. The `proto` field names the protocol and its version, so a later protocol is added beside it.

**Rejected.**
- *A second key for the page's handshake, carried in the machine's signed record.* The page would need the record before it could connect, and the record would need a field and a check of its own.
- *TLS in the page over the relayed WebSocket.* The page would carry a TLS implementation, which is more code in the browser than Noise is.
- *Telling a page from a machine by its first message.* A Noise first message is 48 bytes and a TLS ClientHello is longer, which would work, but nothing would name a version.

**Limits.** This decision leaves the static page of D-302 (a cloud session's room is read on a static page, the daemon's own view served from GitHub Pages) as it is: that page reads a room through the overlay with tailcat's browser build. The same Ed25519 key signs and, in its X25519 form, answers a Diffie-Hellman handshake. This is the use libsodium's conversion functions are for, and no published attack combines the two uses. A page's dial tells the relay that a page is reading.

**Revisit when** an attack is published that combines the two uses of one key, or WebCrypto offers Ed25519 to X25519 conversion itself.
