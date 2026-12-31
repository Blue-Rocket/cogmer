# D-174 — A typed name that could mean more than one colleague is refused unless a page shows one by it

**Date:** 2026-09-19 · **Status:** active · **Areas:** identity

**Decision.** `resolvePeer` refuses a typed name that could mean more than one colleague, listing
each key with whether it is verified and saying what that probably means, unless it is the name a
page shows one of them by, which reaches that colleague, since D-316 (a colleague the user has not
named is shown by their claim) keeps the names shown distinct. A
name matches only a colleague whose name the user gave looks the same as it, or a colleague shown by a name that looks the same as it, alone or followed by the end of a key, which is one the user gave a name to more than one key (D-315, a name the user gave more than one key is shown with the end of each key)
or one the user has not named, by their claim (D-316, a colleague the user has not named is shown by their claim) or, for a guest accepted through a chain, also by the name the guest before them gave them (D-471, a guest accepted through a chain is shown by the name the guest who verified them gave them), and a command run in a session also matches, by those names, a guest of that session's room whom this machine does not know, since a derived name finds nobody (D-317, a derived
name is a fingerprint that nobody types). A name with the end of a key that fits more than one key is refused with each key, and says that the keys end alike, so that the user gives more of the key. A name the user gave more than one key is refused listing each key with its name and the end of its key, which reaches it. A name that matches more than one key this way, and is the claim or the given name the view shows one colleague by, reaches that colleague, so that every such name shown can be typed (D-316).

**Support.**
- A store may hold two keys under one name, as when two of the user's machines name different
  keys before their lists reach each other (D-315, a name the user gave more than one key is shown
  with the end of each key), and choosing between them would admit a peer nobody named. `cmd/cogmer/main.go`, `resolvePeer`.
- Two keys under one name the user chose is what a substituted key looks like once recorded, so the
  message tells the user to ask the person which key is theirs over a channel they can
  recognize them on. `cmd/cogmer/main.go`, `resolvePeer`.

**Rejected.**
- *Taking the first match.* It chooses on the user's behalf without saying so, as D-161
  (an ambiguous room name is reported with both identities and never guessed) refuses to
  for rooms.
