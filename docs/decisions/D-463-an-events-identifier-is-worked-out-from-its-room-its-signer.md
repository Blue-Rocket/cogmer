# D-463 — An event's identifier is worked out from its room, its signer and its sequence

**Date:** 2026-12-28 · **Status:** active · **Areas:** sync, identity

**Decision.** Every machine works out an event's identifier from the event's room, the key that signed it and that key's sequence, all of which the signature covers, and no event carries an identifier of its own. No event can then bear another's identifier, and two events share one only when one key signed both at one sequence in one room, which is a conflict (D-027, a sequence conflict is quarantined, not dropped), so that no guest can make another guest's change to the guest list, or a cutoff, count for nobody. The format events are signed under changes in place to leave the identifier out of what is signed, and the stored record of a conflict drops the identifiers it held without a migration, which are exceptions to D-058 (a released signature scheme is current while its records are read) and D-127 (a change to a stored table is applied to existing stores when they open), since no production release has published that format, as the maintainer's words in D-441 (an event is signed over a digest of its text and metadata) allow.

**Why a decision.** It governs every place one event names another, such as a later image naming its prompt and a cutoff's acknowledgement, every record a machine keeps of an event by name, and every field a later format adds to name an event. Any of them that took a name a sender wrote would let one signer's event stand in for another's, and the rule binds the signer, every receiver and every format between them, so no test, code or comment at one place could hold it.

**The maintainer's words.** On 2026-12-28: "take the identifier change before the release and stop applying the idea that we should wait until we observe an attack before we close a gap". On 2026-12-12, as D-441 holds them: "Until we release a new public release to production no backwards compatibility for existing releases needs to be designed."

**Rejected.**
- *An identifier the signer chooses, such as the time and a random value, covered by the signature, with an event that shares a held event's identifier at another sequence set aside as a conflict.* A guest who holds another guest's change can sign an event of their own under its identifier, and each machine that holds the change and then receives the guest's event stops counting the change. Taking the guest's event as an event of its own instead would leave two events under one name, and whatever names that identifier would name either.
- *An identifier the signer carries, which each receiver checks against the event's room, signer and sequence.* The carried field holds nothing the check cannot work out, and each place that reads it would have to be shown to read a checked copy.
- *An identifier worked out from the signer and the sequence alone.* Each key counts its own sequence in each room (D-249, each key that signs in a room counts its own sequence), so one machine's events at one sequence in two rooms would share an identifier wherever a machine keeps anything by identifier across its rooms.

**Limits.** An identifier names an event and proves nothing about whoever names it: any guest can work out the identifier of an event not yet made, so a name that has to show its author saw the event, such as an invitation's name for a revocation it lifts, is one only the event's signer can make.

**Revisit when** an event has to be named by a machine that cannot know its room, its signer or its sequence.
