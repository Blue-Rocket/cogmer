# D-340 — cogmer's relay sees which network addresses connect to which machine keys, when and how much, and `plugin/README.md` says so

**Date:** 2026-11-29 · **Status:** active · **Areas:** transport, trust

**Decision.** Every daemon registers with cogmer's relay unless its user sets `COGMER_RELAY=off`, and `plugin/README.md` tells a user what the relay sees. For each machine registered, it sees the machine key, the machine's network address and when it is connected. For each dial, it sees the dialer's network address, the key dialed, whether the dialer is a page or a machine by the protocol the dial names, when and for how long, and how many bytes pass each way. It does not see who the dialer is, since a machine's certificate travels inside TLS 1.3 and a page holds no key, nor any room, user or turn. The relay logs its start and its failures and nothing about any connection. It benefits the user, as D-115 (a centralized component must trace to a disclosed tradeoff that benefits the person) asks: two people behind routers or in sandboxes reach each other, an organization owner allows the names under `cogmer.ai` for everything cogmer reaches, and the page that reads a room needs a client of about 5KB in place of a module of 27MB.

**Rejected.**
- *Tailcat's free relays beside cogmer's for every user.* Every address would name a relay cogmer does not run, and an owner would allow five more hosts.

**Limits.** That the relay keeps no log is a promise a user cannot check in the code that runs on cogmer's server. A recording of relayed traffic is protected by TLS and Noise on elliptic curves only, so not against a later quantum computer.
