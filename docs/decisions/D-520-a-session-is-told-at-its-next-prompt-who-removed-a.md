# D-520 — A session is told at its next prompt who removed a colleague from its room, and which colleague's session left it

**Date:** 2026-12-31 · **Status:** active · **Areas:** capture, admission, rooms, commands

**Decision.** When anyone in a session's room removes a colleague from it, or a colleague's session leaves it, the session is told at its next prompt, once, who did it, to whom and when, in the way D-467 (a session is told at its next prompt what its user changed about its room outside it) tells a change the user made, and the room status names each colleague removed and not let in again with who removed them. An assistant that is not told who acted answers a question about it by guessing, and a guess names somebody who did nothing, which a colleague reading the shared answer takes as cogmer's word. A change to the user's own place in the room is told as the user's removal is (D-241, an expelled user is told, through the refusal that carries the revocation).

**Why a decision.** It governs every removal from a room and every session leaving it, whoever makes it, and every place that answers a question about one: what a session is given at its prompt, the room status a session reads and the room's page. A maintainer changing how a removal or a departure is told would otherwise tell only the session of the user who made it, as D-467 alone requires, and no test, code or comment at one of those places could reach the others.

**Rejected.**
- *Telling a session only of the changes its own user made.* An assistant asked about a colleague's change then guesses who made it, and the guess can name its own user.
- *Leaving the assistant to read who acted from the room's page.* A session cannot open the page, and its user asks the assistant because they have not looked there.
- *Giving the session the record of the change among colleagues' turns.* A change to who is in the room is nobody's words, and the record of turns is framed as what other people said.

**Revisit when** an assistant is found guessing who removed a colleague from its room or whose session left it, or a host lets a session be told of a change before its next prompt.
