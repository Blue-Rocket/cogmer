# D-500 — A turn enters the room without the address of any page that acts for its writer's user

**Date:** 2026-12-31 · **Status:** active · **Areas:** capture, trust, view

**Decision.** Before a turn enters the room, the writer's machine puts a placeholder in place of each address in it of a signing page of the user's domain, of a hosted user's page under that domain, and of the cogmer page on that machine at its own port, however the host is spelled, so that no colleague holds an address of a page that acts for the user, and no colleague's assistant repeats to its user an address that opens a page acting for that user. The placeholder goes in where every captured prompt and response is signed and stored, as the link to a cloud session's page does (D-384, a cloud session's daemon puts a placeholder in place of each link to the session's page before a turn enters the room), so the user's own view, the block given to a colleague's assistant and every other route a turn takes hold the same turn, while the session's conversation holds the address as written. Neither this nor the view's refusal to link an address on the reader's own machine, on a signing page or under the reader's own domain is a boundary: an address that redirects to such a page passes both, and the signing page's own checks are what protect the user.

**Why a decision.** It governs what every captured turn holds, for the signing pages and hosted users' pages of the user's domain and the cogmer page on the user's machine, which a maintainer would otherwise leave in turns, since the view refuses to link them. It sits at capture, apart from the view's rendering, so no test or comment at one of them could hold it.

**Rejected.**
- *Leaving the addresses in turns, since the view shows them only as text.* The block given to a colleague's assistant carries the turn as written, and the assistant repeats an address as a link the colleague can follow.
- *Replacing every address on a loopback host.* A turn about a program the user runs on their own computer, such as a development server, names its address, which acts for nobody, and the user's own view and every colleague's machine would lose it.

**Limits.** An address of another domain's signing page or hosted page, or of the cogmer page at a port other than the writer's machine's own, enters as written. An address of any other name of one label under the user's domain gives way too, since nothing in it tells it from a hosted user's page.
