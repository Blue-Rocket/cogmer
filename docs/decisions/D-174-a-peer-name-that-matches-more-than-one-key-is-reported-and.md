# D-174 — A peer name that matches more than one key is reported and never chosen

**Date:** 2026-09-19 · **Status:** active · **Areas:** identity

**Decision.** `resolvePeer` refuses a name that matches more than one key, lists each key
with whether it is verified, and says what that probably means, and it never picks one. A
name matches only the colleague the user gave it to, or, followed by the end of a key, a
colleague shown by it that way (D-315, a colleague given a name another key holds is shown with the end of their key), since a derived name finds nobody (D-317, a derived
name is a fingerprint that nobody types). A name with the end of a key that fits more
than one key is refused with each key, and says that the keys end alike, so that the user
gives more of the key.

**Support.**
- A store written before names were limited to one key may hold two under one name, and
  choosing between them would admit a peer nobody named. `cmd/cogmer/main.go`, `resolvePeer`.
- Two keys under one name the user chose is what a substituted key looks like once recorded, so the
  message tells the user to ask the person which key is theirs over a channel they can
  recognize them on. `cmd/cogmer/main.go`, `resolvePeer`.

**Rejected.**
- *Taking the first match.* It chooses on the user's behalf without saying so, as D-161
  (an ambiguous room name is reported with both identities and never guessed) refuses to
  for rooms.
