# D-376 — A newcomer to an enclave receives its turns only from their admission on

**Date:** 2026-12-01 · **Status:** active · **Areas:** rooms, sync, admission

**Decision.** A guest admitted to an enclave (D-374, an enclave is a room type fixed at creation, which admits only machines on computers their users control) receives no turn written before their admission, so that what the guests said before someone arrived is held only by those who were there. Every turn written in an enclave carries, in its signed metadata, the users its machine held on the guest list when it wrote the turn. A machine answering a guest's sync request sends none of a signer's turns before the first of them that names the guest, sends the changes to the guest list in full, and says through which sequence of each signer it left turns out, and the guest's machine records those turns as deleted, as it records turns outside the history its operator's configuration file keeps (D-364, a daemon keeps of each room only the newest history its operator's configuration file allows), and never asks for them again. This is an exception, for enclaves, to the specification's rule that a session joining a room in progress receives it from its beginning.

**Rejected.**
- *Letting an author release their own earlier turns to a newcomer.* The maintainer said "I'm not sure we need to build the functionality for an author in an enclave to release their own earlier turns".
- *Deciding a turn's place by its timestamp against the invitation's.* An author states its own times, so a machine could place a turn on either side of an admission, where the guest list its machine signed into the turn cannot be moved.

**Limits.** A turn counts as written before an admission when its machine did not yet hold the invitation, so a turn written by a machine that received the invitation late is never sent to the newcomer. A turn of a signer that names the newcomer and is followed by one that does not, as after a revocation and an invitation again, leaves the later one out, and the newcomer's machine asks for it again at each poll.
