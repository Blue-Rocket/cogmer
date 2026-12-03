# D-378 — A user can thank a colleague for a turn, and only that colleague sees it

**Date:** 2026-12-01 · **Status:** not built · **Areas:** view, rooms, sync

**Decision.** A colleague's turn in the view carries one action, "this helped", with an optional note of at most 280 characters, and the thank-you goes from the sender's machine to the machines of the user thanked alone, sealed to them, and never as an event of the room, so that no other guest receives it, and for a turn of an enclave only to those of the user's machines the enclave admits (D-374, an enclave is a room type fixed at creation, which admits only machines on computers their users control or hosted by operators it allows). The user thanked sees who thanked them, for which turn, and the note, and can choose to show a thank-you to the room, as an event that every guest receives. There is no reaction but thanks, nothing counts thank-yous by person, room or week or exports them, and a thank-you never reaches any assistant's context, so that §3.7 (a remote event never drives an interactive session) holds and thanks never becomes a score that guests are compared by.

**Rejected.**
- *Thanks that every guest sees.* Thanks given in front of the room invites comparison of who was thanked and who was not. The maintainer chose "only the person thanked".
- *A count of thank-yous.* A count turns thanks into a score that guests are ranked by.
- *A negative reaction.* A correction belongs in the conversation, where it has the context a reaction lacks.

**Revisit when** users ask to see thanks they gave, or a thanked user's machines cannot be reached often enough that thanks is lost.
