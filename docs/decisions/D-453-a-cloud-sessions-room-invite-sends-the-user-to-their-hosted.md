# D-453 — A cloud session's room-invite sends the user to their hosted machine's page to make an invitation link

**Date:** 2026-12-18 · **Status:** active · **Areas:** commands, pairing

**Decision.** `/cogmer:room-invite` in a cloud session, given a name no colleague of the user's has, makes no invitation link and prints the address of the room on the page of the user's hosted machine, `https://<public name>/#r=<room>`, where the user makes the link (D-452, the hosted machine's page offers what the pages of a user's own computer offer), or, when the user has no hosted machine, says to make it on a computer of theirs. The reply to an invitation is confirmed only on the machine that made the invitation, which keeps it (D-404, an invitation link and its reply verify two colleagues over a channel they trust, with no call), and a cloud session is none of the user's machines (D-230, a user identity is made in the daemon's page the first time the user needs one), so the link is made where the reply comes back, by the page that acts for the user on that machine. The address is that of the user's hosted machine that counts on the session's copy of the user's records, the user's default machine first.

**Rejected.**
- *The cloud session asking the user's hosted machine to make the link.* The hosted machine would take a request to act for the user from a session, which none of its routes takes, and a session's model, which a room's content can steer, would then make invitations the user never chose.
- *The cloud session making the invitation and keeping it.* A cloud session ends with its sandbox, so a reply that comes after would find no invitation, and a colleague it confirmed would be on none of the user's machines' lists.

**Limits.** A room the hosted machine does not hold, such as an enclave that does not allow its operator, is refused on the page with the reason.

**Revisit when** a cloud session keeps what it holds past its sandbox, or the user's machines take requests to act from a cloud session.
