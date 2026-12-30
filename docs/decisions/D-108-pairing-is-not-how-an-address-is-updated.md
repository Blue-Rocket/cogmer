# D-108 — Pairing is not how an address is updated

**Date:** 2026-09-21 · **Status:** active · **Areas:** pairing, transport

**Decision.** Neither pairing nor any dedicated command updates a machine's stored address. The
machine's next synchronization of a room repairs it, and so does its next exchange of machine
lists with another machine of its user, since a user's machines may share no room (D-398, a
machine is added with the user's passkey alone).

**Support.**
- Verifying a colleague is a security act, and one that silently writes network state is a quiet
  mutation, and it teaches that sending a link again is a maintenance chore, where verifying a
  colleague should be rare and deliberate. D-404 (an invitation link and its reply verify two
  colleagues over a channel they trust, with no call).
- An address matters only when it is used, and every use repairs itself. A host who cannot reach a
  guest is told so and invites them again once they are online, which sends the offer again, and
  the guest's first synchronization carries their current address back. D-105 (an invitation is
  delivered to a paired guest as an offer over the paired channel).

**Rejected.**
- *A command that sets an address.* It is a mechanism for a problem that resolves itself, and one
  more thing to explain.

**Revisit when** a colleague's machine can move while sharing no room with this user and still
need to be reached, which would mean something other than an invitation had come to depend on a
stored address.
