# D-221 — An event whose removal notices the receiver lacks is withheld from the assistant until fetched

**Date:** 2026-10-18 · **Status:** not built · **Areas:** identity, sync, capture

**Decision.** Each event carries, as signed fields of its own (D-239, an event a machine signs for its user names the user, the signing key and the removals seen, all as signed fields), the removal notices the sender has seen (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post). A receiver that lacks those notices fetches them from any machine, because the user's passkey signed them and the receiver can check the signatures. Until the receiver has those notices, the receiver shows the event in the room view and withholds it from the assistant, under the tag and notice of a turn not yet given to the assistant. For each of those notices that removes the event's signer and is not a retirement, the receiver also withholds the event until a cutoff in the room following from that notice arrives (D-444, each machine of the user that finds no cutoff following from a removal notice in a room whose structure it holds posts one). A cutoff following from an earlier notice, one signed by mistake among them, therefore never releases the turns. An assistant cannot unread a forged turn, so the hold is on delivery to the assistant.

**Rejected.**
- *Delivering the event with a marker that the sender's identity is unconfirmed.* A marker is not a control, and the turn is in the assistant's context by then.
- *Holding for a limited time and then delivering.* The hold applies when the records cannot be fetched, which is when delivery is least safe.
- *Asking only the sender for the records.* A sender that is a thief withholds them, and a sender that is offline cannot supply them.

**Limits.** An event names only the notices its sender states. A thief using a stolen machine names no notice that removes it, and a colleague who has not received that notice accepts the machine's events until the notice arrives (D-225, a machine sends each removal to every colleague it knows until each acknowledges). A held event has no time limit.

**Revisit when** events are found held for longer than the users involved can tolerate.
