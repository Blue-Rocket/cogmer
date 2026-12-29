# D-478 — An act that changes who may read a room or whom the user knows completes only on the user's passkey or a colleague's own act

**Date:** 2026-12-29 · **Status:** active · **Areas:** admission, trust, commands, rooms

**Decision.** An act that admits a colleague to a room, removes one from it or forgets one completes only once the user approves it with their passkey on their own page, whoever started it, the user typing a command or the model running one, and whether or not the user's message asked for it. The user's message changes only how the page puts the question (D-482, a request the user's message did not make is put to the user as a question whose safe answer is the easier one). Inviting someone the user does not know makes a link, which admits nobody until the colleague replies and the user confirms the reply with their passkey (D-404, an invitation link and its reply verify two colleagues over a channel they trust, with no call). A passkey needs a person at the authenticator and a colleague's act needs the colleague, so neither is within reach of room content or of the model's shell, and an act that widens or narrows who reads the user's work, or whom the user trusts, rests on one of them.

**Why a decision.** It governs every command, page and route that admits, removes or forgets a colleague, and every later act that changes who may read a room or whom the user knows, which a maintainer would otherwise gate on the user's message or on a click. The rule spans the program, the commands and the pages, so no test, code or comment at one of them could hold it.

**The maintainer's words.** On 2026-12-29, "yes" to drafting this design, and "yes to both" to approving it with its choices, which included these acts completing only on a passkey tap or a colleague's own act whoever starts them.

**Rejected.**
- *A click on a page the user's own machine serves, as the gate.* A program running as the user, the model's shell among them, can make the same request the page makes (D-087, the local API requires a header that a web page cannot send).
- *The user's own message as enough.* A colleague's name turns up in ordinary messages, so finding it is weak evidence that the user asked, and a model that forges the host's call from its own shell defeats a check of the message where the host lets that shell run unasked.

**Limits.** A program running as the user can write cogmer's state directly, as D-087 (the local API requires a header that a web page cannot send) records, and nothing here closes that. A cloud session lets no colleague in, removes none and forgets none: the user does that on a computer of theirs.
