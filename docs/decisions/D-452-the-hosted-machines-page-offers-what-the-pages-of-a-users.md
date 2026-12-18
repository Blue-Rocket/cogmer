# D-452 — The hosted machine's page offers what the pages of a user's own computer offer, apart from three kinds of act

**Date:** 2026-12-18 · **Status:** active · **Areas:** view, pairing, identity

**Decision.** The page of a user's hosted machine offers every act the pages of a computer of the user's own offer, through its machine's routes for those acts, which it reaches in its signed-in session (D-345, a hosted page gets its authority from its session with the machine and a passkey sign-in that admits a key the page keeps), so that a user whose only machine is hosted can do whatever a user with a computer does on that computer's pages. The user said on 2026-12-18: "the hosted pages should have parity with the self-hosted pages". Inviting a colleague by link is one such act: the room's page, on a computer and on the hosted page alike, makes an invitation link for the room it shows, lists the room's invitations that await a reply and cancels one, and the reply's page asks first the machine the reply names when the browser remembers it, whether that machine is a computer or a hosted machine, since only the machine that made the invitation confirms the reply (D-404, an invitation link and its reply verify two colleagues over a channel they trust, with no call). Three kinds of act are left out:

- An act that serves the sessions of the computer the page belongs to, such as a command typed before the identity existed (D-394, a command typed on a computer before the identity exists runs once the identity is made) and the next steps that tell the user what to send in a session there (D-429, with no command waiting, the identity page shows the next step of making a room, inviting a colleague and letting them in), since a hosted machine runs no sessions.
- Making the user's identity, adding the page's own machine to it, and offering a hosted machine, which the hosted page does in a way of its own when its machine is claimed (D-360, a new hosted machine makes its first identity only for the page that holds its claim token; D-439, a user with an identity gets a hosted machine through the account service), and which a user who has a hosted machine is not offered.
- An act a decision withholds from a page served as static files, which is the export of a room (D-308, the static page is sent a page of a room's turns and asks for the earlier ones).

**Rejected.**
- *A hosted page that offers only the acts found to matter to users with no computer.* A user whose only machine is hosted has no other page, so an act the hosted page lacks is one that user cannot take at all, and it is found only when such a user needs it.

**Revisit when** a hosted machine runs its user's sessions, or a decision withholds another act from a page served as static files.
