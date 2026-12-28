# D-188 — A waiting offer is shown with the rooms and a withheld one beside the peer who can release it

**Date:** 2026-09-21 · **Status:** active · **Areas:** admission, pairing, commands, view

**Decision.** On the user's pages and in the command that lists the user's rooms, an offer waiting to be accepted, and a room the user accepted an invitation to and waits to be let in to (D-464, accepting an invitation by link is a pending join), are rows of the user's one list of rooms, each such row marked by its state in the same words wherever the list is shown. Joining them is the act that has not happened yet. An invitation withheld for want of a verification is shown beside the colleague who can release it, since it is invisible to the colleague it is for and wholly visible to the user who can release it. It names the colleague and what to do, forget them and invite them again by link (D-451, a colleague is verified only by an invitation link and its reply), and it stops being said once the colleague is verified.

**Why a decision.** It governs every list of rooms on the user's pages, every place that tells the user of an invitation held back for a colleague, and every later kind of room that is not yet joined. It spans the daemon's lists, the pages and the commands' wording, so no test, code or comment at one of them could hold it.

**The maintainer's words.** On 2026-12-28, of offered and pending rooms shown as marked rows among the joined ones: "the single room list is fine".

**Rejected.**
- *Offers and pending rooms in a list of their own, apart from the joined rooms, on the pages or in a command's text.* The maintainer's words above accept them as marked rows of the one list on the pages, where a user looking for a room finds it whatever state it is in, and a command that set them apart would describe the user's rooms otherwise than their pages do.
- *A tally of withheld rooms.* It tells the user nothing they can act on, where the colleague's name and what to type do.

**Limits.** It does not decide the order of the rows within the list.
