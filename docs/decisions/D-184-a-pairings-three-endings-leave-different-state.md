# D-184 — A pairing's three endings leave different state

**Date:** 2026-09-20 · **Status:** active · **Areas:** pairing, identity

**Decision.** An abandoned pairing leaves the key unverified, under the name the user gave it
when the pairing began, and resumable. A match leaves the key verified under that name. A
mismatch leaves nothing when this pairing created the row. Otherwise it takes the name back
from a key never verified, whichever pairing or path gave the key that name, and leaves a
verified colleague as they were. A key whose name a mismatch took back is recorded as such
until a later pairing verifies it, and until then the view never asks the user to name it
and no name it claims is adopted for it (D-316, a colleague with no name is named from the
name they chose, or the user is asked once), since the name it claims is the colleague's
whom it stood in for. The take-back holds on every machine of the user's: the user's lists
carry the cleared label and when the mismatch happened, and each machine clears the name,
records the mismatch and treats the key as this one does, until a verification clears it
(D-228, a user's colleagues, verifications, labels and rooms belong to the user and are copied between the user's machines). The lists' order decides between the cleared label and a name the user gives the
key later on another machine, which is used as any name is: the key takes it from a key that
holds it here only as adopted and is not verified, is otherwise shown by it with the end of
its key, and takes that name like any such key once no key holds it (D-315, a colleague given a name another key holds is shown with the
end of their key).

**Support.**
- Abandoning and mismatching once left identical state, so a detected interception left the
  attacker's key on the list under the name meant for the real person, and the uniqueness of
  a name then blocked pairing with the real colleague until somebody worked out that they had
  to `forget` first. `cmd/cogmer/pairview_test.go`, `TestTheThreeEndingsOfAPairing`.
- Re-verifying a colleague of years and seeing different words is an alarm about an existing
  relationship and not a reason to discard it, so a mismatch removes only a row this
  pairing created. D-073 (forgetting a peer changes no room's guest list), `cmd/cogmer/verify.go`.
- An abandoned key under a name exchanges nothing, since it is unverified. D-054
  (verification gates synchronization and injection, not just a marker).
- A pairing resumed after one was abandoned created nothing and named nobody, so a rule
  keyed on what the pairing created would leave an intercepted key under the colleague's
  name. A key never verified has nothing established about it to keep.
  `cmd/cogmer/pairview_test.go`, `TestTheThreeEndingsOfAPairing`.

**Rejected.**
- *Leaving a mismatched key recorded under the colleague's name.* The attack that was detected
  becomes a second, unrelated-looking problem at the worst moment.
- *Discarding an existing relationship on a mismatch.* It destroys a pairing to answer an
  alarm.
