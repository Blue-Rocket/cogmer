# D-416 — A daemon bounds the opening of each WebSocket to its relay at 20 seconds, shared among the relay name's addresses

**Date:** 2026-12-03 · **Status:** active · **Areas:** transport, daemon

**Decision.** A daemon bounds the opening of each WebSocket it makes to its relay, a registration's or an accept's, at 20 seconds, and Go's dialer divides that deadline among the addresses the relay's name resolves to, so that an address that drops packets is left for the next after its share. A connection once open has no deadline. An address of the relay's name that fails then costs a daemon at most its share of the 20 seconds before the next is tried, so the daemon needs no change for several relays to answer at one name, `relay.<domain>`.

**Rejected.**
- *A deadline on the WebSocket's handshake alone.* net/http dials with a context that keeps none of the request's deadline (`getConn` in Go 1.27.3's `net/http/transport.go`), so the first address spends the whole deadline, the request ends with it, and the next address is never tried. `TestARelayAddressThatDropsPacketsIsLeftForTheNextAtItsShareOfTheDeadline` fails with only that deadline.

**Limits.** This decides only the daemon's side of several relays at one name. A dialer reaches a machine only through the relay that holds the machine's registration, and no relay finds which of several holds a key (D-335, a machine's relay address is its machine key, and cogmer's relay serves it unless the address names another), so a name answered by several relays leaves a machine unreachable to a dialer whose dial reaches another of them. A daemon of an earlier release can spend about two minutes on one address that drops packets, so a relay serves such a daemon only from addresses that answer.
