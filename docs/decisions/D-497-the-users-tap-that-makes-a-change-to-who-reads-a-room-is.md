# D-497 — The user's tap that makes a change to who reads a room is the approval the change carries

**Date:** 2026-12-29 · **Status:** active · **Areas:** admission, pairing, trust, view

**Decision.** The passkey assertion that a change to who may read a room or whom the user trusts carries (D-496, a change to who may read a room or whom the user trusts counts only with its author's passkey on it) is the one made by the tap with which the user makes the change, so that ordinary use asks for no tap of its own. An act the user approves on their page signs a record that commits to the change the act makes, prepared before the tap. Confirming a colleague's reply link signs a confirmation that commits to the invitation of the colleague the reply names to the room the reply names, which the link's page computes from the link itself and checks against what the inviting machine gives it, so that one tap verifies the colleague and admits them to that room alone, whatever answers the page in the machine's name. A user's passkey's confirmation of a link a colleague sent is the record that the user verified that colleague, so wherever a verification has to be shown, on the user's lists or in a room, that confirmation is carried, with no tap of its own; it names the link's sender and the link by its hash, so that carrying it shows nothing the link named. An act that widens who reads the user's turns and that no tap the user makes for something else approves takes a tap of its own, wherever the user's pages are served.

**Why a decision.** It governs every act, page and link that changes who reads a room or whom the user trusts, and every later kind of such change, which a maintainer would otherwise give a tap of its own or a record of its own beside the one the user signs to make the change. The rule spans the acts, the link exchange, the vouches and the user's lists, so no test, code or comment at one of them could hold it.

**The maintainer's words.** On 2026-12-29, answering "should room membership changes need your passkey's signature, not just the machine key's?": "yes".

**Rejected.**
- *A tap of its own for each change.* A user would tap again for what they approved with the tap before it, and vouches, which the user's machines post for every guest the user verified, would ask for taps the user never asked to make.
- *One record that lists the hashes of every change a tap approves.* The signing page could not show what each hash stands for, and a record naming only hashes is one the signing page refuses, since a page that shows nothing of what it signs can be made to sign anything.
- *Taking the reply's confirmation alone as the approval of the invitation.* The confirmation would approve every invitation of that colleague to that room, so a copy of it posted again later would lift revocations made since.
- *A confirmation that commits to whatever invitation the inviting machine describes.* Whoever holds a copy of the machine's key can answer the link's page in the machine's name and describe an invitation to another room, lifting revocations of the colleague there.
- *A confirmation that signs the link itself.* A vouch carries the confirmation into every room it is posted in, and the link names the room it invited to and where its sender's machine is.

**Limits.** A record that a user verified a colleague names no room, so it counts in any room both are in.

**Revisit when** a change to who reads a room is found that no tap the user makes for it can approve.
