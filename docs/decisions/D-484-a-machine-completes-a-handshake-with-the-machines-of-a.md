# D-484 — A machine completes a handshake with the machines of a guest of a room it holds

**Date:** 2026-12-29 · **Status:** active · **Areas:** transport, trust, admission

**Decision.** A machine accepts at the handshake, besides the machines of users it recorded, the machines of a user on the guest list of a room it holds, as the room's events compute the list, so that guests accepted through a chain of the room's guests exchange turns directly (D-470, a room accepts the people its verified members verified), and a guest cut off by a revocation reaches the machines that can tell them why (D-483, a guest whose chain a revocation broke is told why by the machines that refuse them). It is an exception for this narrower case to D-101 (peer connections are TLS pinned to a key this machine has recorded) and to D-157 (the relay listener admits any dialer), whose recorded peers are otherwise the one list that decides who completes a handshake. Every route past the handshake judges its asker by its own rule, so admitting a guest at the handshake gives their machine nothing that the user's trust would not.

**Why a decision.** It governs whom every connection between machines admits, through every transport and for every later route a machine serves, and so whether each later route must judge its asker itself. No test, code or comment at one place could hold that, since each route is written apart from the handshake.

**Rejected.**
- *Admitting only users the machine recorded.* Guests accepted through a chain would exchange turns only through a third guest's machine, and a guest cut off would never reach a machine that could tell them why.
- *Recording every guest of every room as a colleague.* A guest would then appear among the user's colleagues without the user ever having chosen them, and forgetting one would have to be done for a person the user never met.

**Limits.** A revoked guest is on no room's list, so a machine that never recorded them refuses them at the handshake, and only machines that recorded them tell them of their revocation.

**Revisit when** a route is found that serves a machine past the handshake without judging who signed its request.
