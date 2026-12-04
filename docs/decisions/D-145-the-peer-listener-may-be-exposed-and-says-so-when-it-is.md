# D-145 — The peer listener may be exposed, and says so when it is

**Date:** 2026-09-16 · **Status:** active · **Areas:** transport, trust

**Decision.** The peer listener defaults to loopback, where each hosted daemon on a server has a port of its own (`packaging/systemd/README.md`), and the proxy in front of hosted machines reaches it on that server to pass on a connection made to the machine's certified public name (D-338, a dialer reaches a machine through the relay by its key, and first at a public name when it knows one). It may be bound where other machines can reach it for one use, a proxy of that kind that runs on another machine, as the edge of the container tests does at `0.0.0.0:4783` of each container (`cmd/cogmer/containers_test.go`), and the daemon then notes at start that the listener is reachable. Every other connection to a machine comes through its relay, over the registration the machine opened, so no other use needs the listener exposed. Every connection between machines is TLS pinned to a key this machine knows, so a stranger who reaches an exposed listener completes no handshake (D-101, peer connections are TLS pinned to a key this machine has recorded).

**Rejected.**
- *Exposing the peer listener by default.* Nothing is reachable until someone decides it should be.
- *Refusing to expose it until callers were authenticated.* It would have meant building identity before ever running across a network, which is what identity is for.

**Revisit when** exposing the peer listener is found to reveal something a pinned handshake does not protect.
