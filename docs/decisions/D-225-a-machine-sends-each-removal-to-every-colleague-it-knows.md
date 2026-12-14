# D-225 — A machine sends each removal to every colleague it knows until each acknowledges

**Date:** 2026-10-19 · **Status:** not built · **Areas:** identity, sync

**Decision.** A machine that makes a removal, which is the machine whose page asked for the passkey's signature (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post), sends the record to every colleague it knows and resends until that colleague acknowledges it, up to the limit that D-268 (a record is owed to no removed machine and for no more than a week of failed attempts) sets. A machine that posts a cutoff in a room whose turns none of the user's machines holds sends the cutoff to that room's colleagues in the same way (D-444, each machine of the user that finds no cutoff following from a removal notice in a room whose structure it holds posts one). A record counts as delivered only when the colleague has said it has it, since a record sent once to a colleague who is offline is lost. One machine of the colleague acknowledging counts for the colleague, and that machine copies the record to the colleague's other machines and resends among them until each acknowledges (D-222, a machine tells every machine it knows of each machine it adds, until each has acknowledged).

**Rejected.**
- *Leaving colleagues to learn from the removal notices each event names (D-221, an event whose removal notices the receiver lacks is withheld from the assistant until fetched).* A colleague learns nothing until a machine that is ahead of them speaks to them, and a stolen machine keeps being accepted until then.
- *Resending until every machine of the colleague acknowledges.* The sending machine knows only the colleague's machines that have reached it, would never learn of the others, and would resend without end to one it can never reach.

**Revisit when** a colleague is found to learn of a record from an event that names it before the machine's resends reach them.
