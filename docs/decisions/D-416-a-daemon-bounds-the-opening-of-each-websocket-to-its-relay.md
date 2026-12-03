# D-416 — A daemon bounds the opening of each WebSocket to its relay at 20 seconds, shared among the relay name's addresses

**Date:** 2026-12-03 · **Status:** active · **Areas:** transport, daemon

**Decision.** A daemon bounds the opening of each WebSocket it makes to its relay, a registration's or an accept's, at 20 seconds, and Go's dialer divides that deadline among the addresses the relay's name resolves to, so that an address that drops packets is left for the next after its share. A connection once open has no deadline. Several relays can then answer at one name, `relay.<domain>`, with no change to the daemon, and one that fails costs a daemon at most its share of the 20 seconds before the next address is tried.

**Rejected.**
- *A deadline on the WebSocket's handshake alone.* net/http dials with a context that keeps none of the request's deadline (`getConn` in Go 1.27.3's `net/http/transport.go`), so the first address spends the whole deadline, the request ends with it, and the next address is never tried. `TestARelayAddressThatDropsPacketsIsLeftForTheNextAtItsShareOfTheDeadline` fails with only that deadline.

**Limits.** A daemon of an earlier release can spend about two minutes on one address that drops packets, so a relay serves such a daemon only from addresses that answer.
