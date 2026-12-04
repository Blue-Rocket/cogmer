# D-145 — The peer listener may be exposed, and says so when it is

**Date:** 2026-09-16 · **Status:** active · **Areas:** transport, trust

**Decision.** The peer listener defaults to loopback. It may be bound where other machines
can reach it, and the daemon then notes at start that it is reachable.

**Support.**
- A machine is reached through its relay, which needs no exposed listener, so exposing the
  peer listener serves only what reaches the listener from another host. One is a proxy in
  front of the machine, as the edge of the container tests passes a hosted machine's peer
  connections to the listener of that machine's container at `0.0.0.0:4783`. The other is a
  machine that holds a TCP address for the exposed machine: a colleague's machine that runs a
  release before the relay, as a machine running `main`'s binary does in those tests, or a
  machine of any release that recorded the address from a release before the relay or
  from the move release. The proxy in front of hosted machines reaches each daemon on
  loopback on the daemon's own server. D-342 (a machine is reached through its domain's relay or
  at a hosted machine's certified public name), `cmd/cogmer/containers_test.go`,
  `packaging/systemd/README.md`.
- Every connection between machines is TLS pinned to a key this machine knows, so a stranger
  completes no handshake. D-101 (peer connections are TLS pinned to a key this machine has recorded).

**Rejected.**
- *Exposing the peer listener by default.* Nothing is reachable until someone decides it
  should be.
- *Refusing to expose it until callers were authenticated.* It would have meant building
  identity before ever running across a network, which is what identity is for.

**Revisit when** exposing the peer listener is found to reveal something a pinned
handshake does not protect.
