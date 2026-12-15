# D-027 — A sequence conflict is quarantined, not dropped

**Date:** 2026-09-16 · **Status:** active · **Areas:** sync

**Decision.** Each event received is classified as stored, duplicate or conflict, where a
conflict is an event that shares its machine and sequence number, or its event identifier,
with an event held and differs from it in any field its signature covers, the digest of its
text among them (D-441, an event is signed over a digest of its text and metadata). An event
the same as one held in every signed field is a duplicate, unless the row held is its outline,
which then takes its text. A signer chooses an event's
identifier, so a signed event can carry another's, and two events that differ in a signed
field are two events whatever identifier each carries. A conflicting event is set aside with both identifiers, and `cogmer
conflicts` shows it. Sequences are counted per machine and never per user (D-219, a user is
a master key that certifies each of their machines), so two machines of one user never
conflict on a sequence number, and they conflict on an identifier only when one of them
carries an identifier forged or made wrongly, since a machine makes each identifier from the
time and a random value.

**Support.**
- A conflict means a machine lost its state or an event was forged, and the kept event is
  the only evidence that tells the two apart. §8 (event identity and ordering).
- A machine and its sequence number are an event's identity, so a receiver that changed
  them would disagree with every other machine's copy. §13 (transitive synchronization).
- A kept conflict nobody can see would be as silent as a dropped one. `cmd/cogmer/main.go`,
  the `conflicts` command.

**Rejected.**
- *Ignoring the conflict as a duplicate.* It is unrecoverable: the sender believes it
  shared the event and the receiver never holds it. On a shared sequence, anti-entropy
  cannot fill the gap, since the sender's highest sequence is below what the receiver
  reports holding, and on a shared identifier the receiver drops the event each time it
  arrives.
- *Overwriting the event held.* The incoming event has no better claim, and events are
  immutable.
- *Giving the incoming event a free sequence number.* It would preserve the event and
  change its identity, which makes the receiver's copy disagree with every other machine's.
- *Keying the conflict on the user.* Two machines of one user each number their own
  events, so every event they both publish would collide with the other's.

**Limits.** A local event takes its sequence from the membership index (D-029, losing a
room database does not end membership; the sequence lives with the machine), so a
conflict on a local event means the local store is inconsistent rather than that another
machine misbehaved, and it is reported that way. A conflict on an identifier alone lets a
guest who knows the identifier of another guest's change to the guest list, or of a cutoff,
make that change or cutoff count for nobody (D-235, a room's one guest list changed by any
guest through events; D-220, a removal is a notice, and each room's cutoff is an event the
user's machines post), since an event whose identifier a conflict records as held counts for
nobody.

**Revisit when** conflicts are found to have a cause other than lost state or forgery.
