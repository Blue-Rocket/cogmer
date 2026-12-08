# D-322 — Each connection to a store has a page cache of 256KiB

**Date:** 2026-11-28 · **Status:** active · **Areas:** storage, daemon

**Decision.** Every connection to a room's database or to membership.db sets SQLite's page cache to 256KiB, against SQLite's default of 2MB, so that the memory an idle daemon's connections hold is bounded by the cache and not by the size of its rooms, which a hosted machine pays for as long as it runs (D-285, a user with no computer of their own has a machine hosted for them). The allocator under SQLite keeps the memory a connection's cache has filled until the connection closes, and a daemon keeps a connection to each database open while it polls, so each connection holds its whole cache once a read of a large room has filled it. The cache is set where the database is opened, so that it holds for every connection the pool opens and not only the one that ran a statement.

**Rejected.**
- *A memory limit for the Go runtime.* The Go heap of an idle daemon on two days of turns was about 2MB live on 2026-11-28 (`83dc4d3`), and the runtime returns what a burst of work used without a limit, so a limit changes nothing of what an idle daemon holds.
- *Closing a connection that has been idle for a minute.* A daemon polls its rooms at least once a minute, so a room's connection is used again before it would close, and with the small cache the saving was about 2MB (`83dc4d3`).

**Revisit when** a query that a hook or a poll runs is measured to take longer for want of cache, or a store's connections are closed between uses.
