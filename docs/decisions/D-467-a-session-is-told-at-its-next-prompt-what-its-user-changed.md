# D-467 — A session is told at its next prompt what its user changed about its room outside it

**Date:** 2026-12-29 · **Status:** active · **Areas:** capture, admission, rooms

**Decision.** When a user changes, outside a session, something about the session's room that its assistant would otherwise answer wrongly about, the session is told at its next prompt, once, in cogmer's own words and apart from colleagues' turns, because an assistant answers from what it last read and a change made elsewhere reaches it at no moment of its own. A change whose effect shows in the room later is told of once more when it first shows, since until then the assistant can say only that the effect has not shown. A notice is never a turn of the room, and a change made before the session joined is not told, since nothing the session knew was wrong. Anyone a notice names is named by the name the user gave them, by the name the guest who verified them gave them where the user accepts them through a chain (D-471, a guest accepted through a chain is shown by the name the guest who verified them gave them), or by the name derived from their key, and never by a name they claim, since a notice stands outside the record of colleagues' turns and text a colleague chose for themselves would read there as cogmer's own words, where a name from a chain is one a guest the user trusts gave somebody else; this is an exception to D-316 (a colleague the user has not named is shown by their claim). The record of the change is not itself given to the session among colleagues' turns.

**Why a decision.** It governs every change a user can make to a session's room from outside the session, those there are and any added later, and every place a maintainer would otherwise leave the assistant to learn of such a change from the room's turns or put the change among those turns. The rule binds whatever makes such a change and what a session is given at its prompt at once, so no test, code or comment at one place could hold it.

**The maintainer's words.** On 2026-12-29, after usability runs in which an assistant offered to invite a colleague its user had just let in, and another said a colleague its user had let in had not joined: "I think we should tell the session".

**Rejected.**
- *Giving the session the record of the change among colleagues' turns.* A change to the room is the room's structure and nobody's words, and the record of turns is framed as what other people said elsewhere, where the change is something the session's own user did.
- *Telling the session of the change at every prompt.* The fact does not change once told, and repeating it adds words to every prompt of a session that needs none.
- *Leaving the assistant to learn of a change from the room's turns.* Until a turn shows it, the assistant answers from what it last read, which is what users had to correct it for.

**Revisit when** an assistant is found answering from a change its user made outside the session that it was not told of, or a host lets a session be told of a change before its next prompt.
