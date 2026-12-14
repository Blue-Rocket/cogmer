# D-224 — A conflict between identity records goes to the higher serial, then to the lowest hash

**Date:** 2026-10-19 · **Status:** not built · **Areas:** identity, sync

**Decision.** Of two custody records of one machine (D-445, a machine's certificate is the custody record its user's passkey signs, and a user has no shared key), the one with the higher serial wins, then the one with the lower hash, so that a machine renamed under a new record with the next serial takes that name, and every receiver holding the same records picks the same one, with no clock and no server. The serial is a counter the machine the record names keeps, and that machine signs each of its own custody records beside the passkey (D-445, a machine's certificate is the custody record its user's passkey signs), so only that machine sets the order of its records. A removal and the certificate of the machine or cloud task it removes do not conflict, since the removal presupposes that certificate, so every valid removal takes effect, a machine's removal of itself included (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post).

**Rejected.**
- *A serial chosen by whoever has the passkey sign the record.* A hostile script on the signing page that the user answers could have the passkey sign a record for one of the user's machines with a serial larger than any the machine will reach and a false account of where it runs, and that record would win for as long as the machine exists, while D-446 (each of the user's machines tells the user of a machine of theirs it does not know) says nothing, since the machine is known.
- *A window of time in which one record can override another.* It needs every receiver to agree when a record was made, and an author states the time of its own records.
- *The latest record wins.* It needs the same agreed time, and a thief could date a record later than the user's.
- *Ranking a removal against the certificate it removes.* The passkey signs both, so the rank would fall to the hash, and a removal could lose to the certificate it ends.
- *A later certificate restoring a removed machine.* A cutoff only moves earlier (D-220), and whoever had the passkey sign a later record could bring a removed machine back.

**Limits.** Every record this rule ranks is signed by the passkey and by the machine it names, so a record a hostile page had the passkey sign ranks only when the page holds that machine's key. A page holds no key of a machine on a computer the user controls, so its record names a new machine, which only a removal ends. The machine of the user's that the new machine asks to add it tells the user once, and each machine of the user's that learns of the new machine some other way tells the user until the user answers (D-446, each of the user's machines tells the user of a machine of theirs it does not know). An operator holds the key of each machine it hosts, so an operator that serves a hostile script on the signing page can rank a record of its own above the user's for a machine it hosts.

**Revisit when** a conflict is found that the rule decides in a way users reject.
