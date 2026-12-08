# D-339 — The relay limits connections, new connections, dials to one key, message size and bytes

**Date:** 2026-11-29 · **Status:** active · **Areas:** transport

**Decision.** The relay limits the connections it holds in all to 20,000, the connections from one network address to 64, new connections from one address to 5 a second with bursts of 40, dials relayed for one key at once to 256, and a message to 1MiB, and it closes a connection that answers no ping. It limits the bytes a relayed connection carries, both ways together, to 256KB a second with bursts of 8MB, which carries an image in a few seconds, and the bytes the relayed connections of one key carry to 2GB in a UTC day, after which it closes them and refuses that key's dials until the day ends. Each is set well above what cogmer itself sends, whose turns are text of a few kilobytes and an occasional image. Anyone can register a key and dial it, so the byte limits are what keep the relay from carrying other programs' traffic at cogmer's cost. Behind the proxy that ends TLS, the relay counts a dialer by the last address in `X-Forwarded-For` when it is started with `-forwarded-for`, and by the connection's address otherwise. Each limit is a flag of `cogmer relay`.

**Limits.** A limit for each address counts a whole office behind one router, or every cloud task leaving through one proxy, as one address, so the limits are set from what such an address does and raised when a refusal is seen.

**Revisit when** a refusal is seen for traffic that is cogmer's, or the relay carries traffic that is not.
