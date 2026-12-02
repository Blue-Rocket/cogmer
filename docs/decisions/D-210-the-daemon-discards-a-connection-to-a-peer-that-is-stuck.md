# D-210 — The daemon discards a connection to a peer that is stuck

**Date:** 2026-10-14 · **Status:** active · **Areas:** transport, daemon

**Decision.** After a machine has failed to answer for three minutes, and at most every five, the client and the connection held to it (D-303, a machine keeps one connection to each address it polls) are discarded and built again at the next poll, and the daemon logs that it did so. A connection is built once and kept, so one that got into a state it cannot leave would fail for as long as the daemon ran (`discardConnection` in `cmd/cogmer/ui.go`, `TestAConnectionHeldToAPeerThatKeepsFailingIsDiscarded` in `cmd/cogmer/peerdiscard_test.go`).

**Rejected.**
- *Discarding the connection at every failed poll.* A first connection costs a TLS handshake through the relay, and a machine that does not answer is usually asleep or offline, so a new connection at each poll would cost that much and recover nothing.

**Limits.** A dial through cogmer's relay to a machine that is not registered is refused at once, and the daemon logs that the relay has no machine registered at that key (D-337, the relay refuses a dial to a key no machine has registered at once). Whether discarding a held connection recovers a machine that has stopped answering has not been observed.

**Revisit when** a log shows a discarded connection recovering a machine, or failing to.
