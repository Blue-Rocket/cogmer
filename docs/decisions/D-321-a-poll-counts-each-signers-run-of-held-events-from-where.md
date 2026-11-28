# D-321 — A poll counts each signer's run of held events from where the last poll found it ended

**Date:** 2026-11-28 · **Status:** active · **Areas:** sync, storage

**Decision.** A room's database records, for each key that signs in the room, the highest sequence up to which the database holds every stored event of that key, as the last poll found it, and a poll reads the key's events only from there (D-249, each key that signs in a room counts its own sequence from 1). A poll of a room whose events have not changed then costs one lookup for each key, however long the room's history, and a poll after new events reads only those. The recorded sequence counts stored events alone, which are never removed, so it only rises, and a write that would lower it leaves it as it was. The refused and quarantined sequences that a poll also reports as held are added at each poll, since a refusal can be cleared and its sequence is then asked for again (D-236, a revocation names the last turn of each of the revoked user's machines that counts; D-027, a sequence conflict is quarantined, not dropped). A store made before the record gains it empty when it opens, and its first poll fills it by reading each key's events once. What a poll sends and answers is unchanged.

**Rejected.**
- *Raising the recorded sequence in the transaction that stores each event.* Every path that stores an event would have to raise the recorded sequence, and an event stored by a build without that write would leave the recorded sequence behind with nothing to raise it again, while a sequence a poll raises is corrected by the next poll.
- *Counting refused sequences in the recorded sequence.* Clearing a refusal would have to lower the recorded sequence, and a poll that read it before the clear could write the higher value back after.

**Revisit when** a room's stored events can be removed, since the recorded sequence could then be above what the room holds.
