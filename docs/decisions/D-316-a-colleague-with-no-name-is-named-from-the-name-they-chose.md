# D-316 — A colleague with no name is named from the name they chose, or the user is asked once

**Date:** 2026-11-28 · **Status:** active · **Areas:** identity, storage, view

**Decision.** When the daemon starts, every colleague with no name, none another key holds and no pairing that ended in a mismatch (D-184, a pairing's three endings leave different state), is given the name they chose, the display name on their latest turn signed for their user identity in any room on this machine, and is shown by it with the end of their key when another key holds it (D-315, a colleague given a name another key holds is shown with the end of their key). Each name adopted this way is shown in the view once, as D-313 (every colleague has a name from the moment they are recorded, or is asked about once when none is known) says, and is this machine's alone: it is never written to the user's lists, which carry only names the user gave, since every machine of the user's adopts it from the same claim, and a name the user gives the colleague, here or on another machine, takes its place (D-228, a user's colleagues, verifications, labels and rooms belong to the user and are copied between the user's machines). A colleague whose chosen name cannot be found keeps none: the first view asks the user once to name them, with a way to put it off, unless their pairing ended in a mismatch or a claim of theirs is known, from which the next start names them. Until they are named they are shown by the name they claim with the derived name beside it, or by the derived name alone when no claim is known (D-094, the name you chose leads in the view), and reached by key. A user's identity records carry no display name, so their turns are the only place this machine can find one.

**Rejected.**
- *Naming them by the name derived from their key.* A derived name is a fingerprint and never a name (D-317, a derived name is a fingerprint that nobody types).
- *Running when the membership store opens.* It reads every room's database, which every command and hook would then pay for.
- *Asking at every view until they are named.* A question that never goes away is one a user learns to ignore.

**Revisit when** a user's identity records carry the name the user chose, since they would then be a source that does not depend on a shared room.
