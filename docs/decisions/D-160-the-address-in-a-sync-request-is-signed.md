# D-160 — The address in a sync request is signed

**Date:** 2026-09-17 · **Status:** active · **Areas:** sync, transport, identity

**Decision.** A sync request carries the address its sender listens on, and the
signature covers that address along with the request's other signed fields.

**Support.**
- A machine acts on the address by polling it, so an unsigned one would let anybody
  redirect a machine's polling, which forges nothing and denies a great deal.
  `cmd/cogmer/auth.go`, `requestBytes`.
- The sender signs the address it advertises. `cmd/cogmer/sync.go`.
- The other signed fields are D-044 (sync requests are signed; authentication is not
  admission).

**Rejected.**
- *Leaving the address unsigned because it forges nothing.* It lets a third party send a
  machine's polling to an address of their choosing.

**Limits.** A machine learns the relay address of a passkey user's machine from a turn it stored, relayed by another machine, with no signed request (D-103, an address belongs to a machine). A relay address is the machine's key at the relay of its user's domain, both of which the turn's verified signer and author fix, so no one can redirect a machine's polling through it.

**Revisit when** a machine learns another's address, other than the relay address that its key and its user's domain fix, by a path that does not carry a signed request.
