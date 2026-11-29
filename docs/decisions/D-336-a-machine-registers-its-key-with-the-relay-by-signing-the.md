# D-336 — A machine registers its key with the relay by signing the relay's challenge, and the relay asks nothing else

**Date:** 2026-11-29 · **Status:** active · **Areas:** transport, trust

**Decision.** A daemon keeps one WebSocket open to its relay at `/serve?key=<key>`. The relay sends a challenge of 32 random bytes, the daemon signs `cogmer-relay-register-v1`, the relay's host and the challenge, each on a line, with its machine key, and the relay registers the key only when the signature verifies, so no one can take a machine's dials without its private key. A later registration of a key takes the place of the earlier one, whose connection the relay closes. The relay asks for no certificate chain and checks no user, so it learns a machine key and never the user it belongs to or which machines share a user. The relay pings each connection every 30 seconds and closes one that does not answer within 15, and the daemon registers again after a second, doubling to 30 seconds, while it cannot. The daemon logs a registration lost for more than five seconds, at the slow repeat while it lasts, and when it is held again, and its self-check dials the machine's own key through the relay (D-196, an address is reachable when a connection from outside gets through it).

**Rejected.**
- *Registering a key without proof.* The relay would hand a colleague's polls to whoever registered the key last. The TLS pin stops the impostor reading them, but the machine's colleagues could not reach it.
- *Requiring the machine's certificate chain at registration, so that the relay refuses keys no cogmer user certifies.* The relay would learn every machine's user and which machines are one user's, which is the one thing about a user that the address does not tell it. The limits of D-339 (the relay limits connections, new connections, dials to one key, message size and bytes) are what keep the relay from carrying other programs' traffic instead.

**Limits.** Anyone can register any key they generate, and dial it.
