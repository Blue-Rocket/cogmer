# D-335 — A machine's relay address is its machine key, and cogmer's relay serves it unless the address names another

**Date:** 2026-11-29 · **Status:** active · **Areas:** transport, identity

**Decision.** A machine's relay address is `cr://<key>`, where the key is the machine's Ed25519 key in base64url, the key it signs with and its TLS certificate carries (D-101, peer connections are TLS pinned to a key this machine has recorded), and the address is reached through the relay network cogmer runs at `relay.cogmer.ai`. An address `cr://<key>@<host>` names another relay: the relay of the machine's user's domain whenever that is not `cogmer.ai` (D-368, a user's identifier names the domain their passkey belongs to), or one a user runs, which the daemon registers with when `COGMER_RELAY_URL` names it. A daemon dials an address that names the relay of a domain other than its user's through its own domain's relay, which forwards the dial (D-408, a daemon reaches a machine on another domain through its own domain's relay, which forwards to that domain's relay). No address names a server of cogmer's, so cogmer can move, add or retire relay servers and nothing a user holds changes, and an address is the same at every start, on every network and after every update, as §4 (networking) requires of a change to cogmer's servers. One key serves as the address, the TLS pin and a page's handshake (D-341, a page uses the same relay and dial, with a Noise handshake to the machine key's X25519 form).

**Rejected.**
- *A region number and a relay map that cogmer serves.* Every address would still name a region, so retiring a region would break the addresses that name it.
- *Keys only, with a lookup of which relay holds a key now, in DNS or a service.* The service learns who looks for whom, and a relay network that finds a key itself needs no such service.
- *A key of the machine's own for the relay, apart from the machine key.* It would have to be certified and carried in every record that names the machine, where the machine key is in them all.

**Limits.** An address that names no relay depends on the one relay network cogmer runs, which is one server at `relay.cogmer.ai` until a network of several has to find which server holds a key. A user who would rather not use it sets `COGMER_RELAY=off`, and is then reached at a TCP address or `COGMER_PEER_ENDPOINT` (D-019, no network provider is required). Because the address is the machine key, anyone who knows the key can dial the machine through cogmer's relay, and every colleague knows it; the TLS pin, the signed request and the guest list decide what a dialer gets, as on every transport.

**Revisit when** one relay server cannot hold every registered machine, or a relay other than cogmer's is run by a user.
