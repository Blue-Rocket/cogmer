# D-462 — Pausing makes a session's turns private while the session goes on receiving its room

**Date:** 2026-12-28 · **Status:** active · **Areas:** rooms, capture, commands, sync

**Decision.** A paused session sends nothing it captures to its room, and its colleagues' turns still reach it at each prompt. What it captures while paused is never sent, before or after it resumes, because a user pauses to do something in the session that is not for their colleagues. Each part of a turn is judged when it is captured, and an answer is never sent without its prompt, so a pause holds back even the answer to a turn that is running when the user pauses, and a resume sends from the session's next turn. A pause is a detail of the session's status, held as presence is (D-133, presence is not membership): only the machine the session runs on tells a colleague's machine of it, as it answers that machine, and the colleague's machine holds only the newest thing that machine told it, only while that machine can be reached, and never stores it.

**Why a decision.** It governs every way a session's turns reach its room, those there are and any added later, such as a way to catch a room up on what a session did, which a maintainer would otherwise let send on resume what a paused session captured. It also governs what the assistant is told of its session, what the commands and pages tell a user about stopping sharing, and what one machine tells another of its sessions. The rule binds each of those places at once, so no test, code or comment at one of them could hold it.

**The maintainer's words.** On 2026-12-28, after a usability test of staging in which every tester looked for a way to stop sharing and found none: "'pause sharing' and 'resume sharing' seem more apropos" and "the pauser may only want to stop sending". On 2026-12-28, of how a colleague learns of a pause: "A pause is a detail of the session's status".

**Rejected.**
- *Pausing that stops receiving as well as sending.* The pauser may only want to stop sending, and leaving the room (§12a, room membership) is what stops both.
- *Leaving as the only way to stop sharing.* Leaving also stops the session receiving, so a user who wants to keep one turn from colleagues gives up the room's turns to do it.
- *Sending on resume what was captured while paused.* A user pauses to keep those turns from colleagues, and a turn sent later reaches them as surely as one sent at once.
- *Judging a whole turn by whether the session was paused at its prompt.* A pause made while a turn runs would then send that turn's answer, which cannot be taken back, where holding it back costs colleagues only a reply.
- *A record of each pause and resume in the room's history.* Every guest's machine would keep for good when each session paused and for how long, and a pause is a detail of the session's status, not something the room said.
- *A report of a session from another of the user's machines that holds the room's turns.* That machine holds no record of the session, so its word would be stale, and an answer from it would set or clear what the session's own machine reported.

**Revisit when** a user is found to want what a paused session captured shared later, or to want a pause to stop receiving as well.
