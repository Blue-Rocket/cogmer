# D-184 — A pairing's three endings leave different state

**Date:** 2026-09-20 · **Status:** active · **Areas:** pairing, identity

**Decision.** An abandoned pairing leaves the key unverified, under the name the user gave it
when the pairing began, and resumable. A match leaves the key verified under that name. A
mismatch on a key never verified keeps the key recorded, with no name and marked as
mismatched, whether or not this pairing recorded it, and leaves a verified colleague as they
were. Until a later pairing verifies the key, it is never offered a name, in the view's
question or at `/cogmer:room-join` (D-316, a colleague the user has not named is shown by their claim with the end of their key), since the name it claims is the colleague's whom it
stood in for, and the user can still name it on purpose. The mismatch holds on every machine
of the user's: the user's lists carry the cleared name and when the mismatch happened, and
each machine clears the name, records the mismatch and treats the key as this one does, until
a verification clears it (D-228, a user's colleagues, verifications, labels and rooms belong
to the user and are copied between the user's machines). The lists' order decides between
the cleared name and a name the user gives the key later on another machine, which is used as
any name the user gave is (D-315, a name the user gave more than one key is shown with the end of each key).

**Support.**
- Abandoning and mismatching once left identical state, so a detected interception left the
  attacker's key on the list under the name meant for the real person, and the uniqueness of
  a name then blocked pairing with the real colleague until somebody worked out that they had
  to `forget` first. `cmd/cogmer/pairview_test.go`, `TestTheThreeEndingsOfAPairing`.
- Re-verifying a colleague of years and seeing different words is an alarm about an existing
  relationship and not a reason to discard it, so a mismatch takes nothing from a verified
  colleague. D-073 (forgetting a peer changes no room's guest list), `cmd/cogmer/verify.go`.
- An abandoned key under a name exchanges nothing, since it is unverified. D-054
  (verification gates synchronization and injection, not just a marker).
- A pairing resumed after one was abandoned created nothing and named nobody, so a rule
  keyed on what the pairing created would leave an intercepted key under the colleague's
  name. A key never verified has nothing established about it but the mismatch.
  `cmd/cogmer/pairview_test.go`, `TestTheThreeEndingsOfAPairing`.

**Rejected.**
- *Leaving a mismatched key recorded under the colleague's name.* The attack that was detected
  becomes a second, unrelated-looking problem at the worst moment.
- *Discarding an existing relationship on a mismatch.* It destroys a pairing to answer an
  alarm.
- *Forgetting a key whose first pairing ended in a mismatch.* Every machine of the user's would
  lose that the key stood in for a colleague, and another machine that knew it could offer it
  the colleague's name.
