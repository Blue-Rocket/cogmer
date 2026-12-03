# D-410 — A relay tells its own domain's wake host whom each wake request is for

**Date:** 2026-12-03 · **Status:** active · **Areas:** transport, trust

**Decision.** A relay that posts a wake request to its own domain's wake host names in the `Cogmer-Wake-For` header whom it posts for: `relay.<domain>` when the request came from the relay of another domain that proved its operator, and otherwise the network address the relay counts the client by (D-339, the relay limits connections, new connections, dials to one key, message size and bytes). A wake host that limits the requests of each sender can then count each one against an allowance of its own, where every request the relay posts would otherwise reach the wake host from the relay's own address and share one allowance, which any client posting to `relay.<domain>/wake` could spend for every colleague on another domain (D-350, a sender wakes a hosted machine before a request that must reach it). A relay that forwards a wake request to another domain's relay sends no `Cogmer-Wake-For`, so the other domain learns which relay forwarded it, as D-408 (a daemon reaches a machine on another domain through its own domain's relay, which forwards to that domain's relay) says, and nothing of the client. `-wake-url` names where the relay posts, by default `https://wake.<domain>`, so that an operator can give the relay an address at the wake host that only the relay reaches.

**Rejected.**
- *Passing the client's address on with a forwarded wake request.* The other domain's wake host would see the network address of each machine on another domain that wakes one of its machines, which D-408 keeps from it.
- *Signing `Cogmer-Wake-For` with the relay's key.* The wake host runs beside the relay under the same operator, which can admit the relay by where the request arrives, and a signature would make the wake host hold the relay's certificate and check it at every request.

**Limits.** The header is only as trustworthy as the wake host's check of where a request came from: a wake host that takes it from any client lets that client choose whose allowance it spends. How the wake host admits its relay is the operator's to arrange.

**Revisit when** an operator's wake host cannot tell a request of its relay from one of a client.
