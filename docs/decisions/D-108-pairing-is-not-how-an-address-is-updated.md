# D-108 — Pairing is not how an address is updated

**Date:** 2026-09-21 · **Status:** active · **Areas:** pairing, transport

**Decision.** No command of its own updates a machine's stored address, and confirming a link records only the address its sender's machine gives for itself, as D-404 (an invitation link and its reply verify two colleagues over a channel they trust, with no call) has it. The machine's next synchronization of a room repairs it, and so does its next exchange of machine lists with another machine of its user, since a user's machines may share no room (D-398, a machine is added with the user's passkey alone). An address matters only when it is used, and every use repairs itself: a user who cannot reach a guest is told so and invites them again once they are online, which sends the offer again (D-105, an invitation is delivered to a paired guest as an offer over the paired channel), and the guest's first synchronization carries their current address back.

**Why a decision.** It governs every way a stored address could change, and every later proposal of a way to set an address, which a maintainer would otherwise attach to the next verification or give a command. Repair spans synchronization, the exchange between a user's machines and the offer, so no test, code or comment at one place could hold it.

**Rejected.**
- *A command that sets an address.* It is a mechanism for a problem that resolves itself, and one more thing to explain.

**Revisit when** a colleague's machine can move while sharing no room with this user and still need to be reached, which would mean something other than an invitation had come to depend on a stored address.
