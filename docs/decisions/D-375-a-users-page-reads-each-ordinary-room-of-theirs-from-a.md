# D-375 — A user's page reads each ordinary room of theirs from a machine of theirs that holds it, and an enclave only where the page's machine holds it

**Date:** 2026-12-01 · **Status:** not built · **Areas:** view, rooms, transport

**Decision.** Every page of a user's view lists every room on the user's room list (D-228, a user's colleagues, verifications, labels and rooms belong to the user and are copied between the user's machines), with which of the user's machines hold each. A page reads an ordinary room its own machine does not hold from a machine of the user's that joined it, through the relay with the Noise handshake a page uses to reach a machine (D-341, a page uses the same relay and dial, with a Noise handshake to the machine key's X25519 form), on a short-lived request the page's machine signs to say the page acts for its user, which extends D-341 to a machine that serves no page and to an authorization other than the page's token or sign-in, so that the page's machine passes on and keeps no turn of a room it did not join. A page reads an enclave (D-374, an enclave is a room type fixed at creation, which admits only machines on computers their users control or held by operators it allows) only where the machine serving it holds the enclave, and elsewhere says which of the user's machines can show it, since a hosted page runs a script its operator serves.

**Rejected.**
- *Showing on each page only the rooms its own machine holds.* A user would have to remember which machine joined which room to read it.
- *Copying a room to the page's machine while the user reads it.* The room's conversation would be on a machine the user did not bring into it.

**Revisit when** a page can show that the script it runs is the one cogmer released.
