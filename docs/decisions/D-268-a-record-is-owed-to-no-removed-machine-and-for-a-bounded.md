# D-268 — A record is owed to no removed machine and for a bounded run of failed attempts

**Date:** 2026-10-28 · **Status:** active · **Areas:** identity, sync

**Decision.** A machine sends a record it owes to a target only while the target is not a machine of the user's that a removal removes (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post), and only until a bounded run of failed attempts ends, after which the record is not sent to that target again. A removal that removes a machine drops what was owed to it and owes it nothing after, except the request to erase its key, which is not a record and is sent under the same bound (D-252, a removed machine the user holds is asked to erase its key when it next answers). A target away for longer than the attempts last learns of the record when it returns, from a machine that is ahead of it (D-221, an event whose removal notices the receiver lacks is withheld from the assistant until fetched), so the bound loses it nothing, while a target that can never answer, such as a cloud session that has ended or a machine that erased its keys, is not sent requests for as long as the daemon runs.

**Why a decision.** It governs every kind of record a machine owes another machine or a colleague, and the request to erase a key, together with every later kind, which a maintainer would otherwise send until it is acknowledged. The bound is safe only because a returning machine fetches what it missed from a machine ahead of it, which spans the sender, each kind of record and the receiver's fetch, so no test, code or comment at one place could hold it.

**Rejected.**
- *Sending until acknowledged, however long it takes.* A cloud session that has ended and a machine that erased its keys never acknowledge, and each costs a request at the longest wait between attempts for as long as the daemon runs.
- *A limit in time from the first attempt.* Attempts are made only while the sending machine runs, so a limit in time would end the attempts of a machine that runs only part of the time before it had tried the target for as long as the bound means.

**Limits.** A machine that is away for longer than the attempts last is not sent what it missed when it returns, and learns it by its first exchange with a machine that is ahead of it.

**Revisit when** a machine back from an absence longer than the attempts last is found to lack a removal.
