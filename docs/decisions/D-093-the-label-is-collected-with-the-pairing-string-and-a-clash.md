# D-093 — The label is collected with the pairing string, and a clash is refused before the ceremony

**Date:** 2026-09-20 · **Status:** active · **Areas:** pairing, identity

**Decision.** The name a user gives a colleague is taken with the pairing string, before the ceremony, and written when the pairing records the colleague, who is unverified until the two words match (D-313, every colleague has a name from the moment they are recorded, or is asked about once when none is known). A name another key holds is refused then, while the person is there to choose another, by the rule D-074 (a name means one master key, and a collision is where a new master key surfaces) states, under which an adopted name an unverified key holds is taken instead (D-315, a colleague given a name another key holds is shown with the end of their key), and both the page and the terminal run through one pairing record.

**Support.**
- A second completion point forces a bad choice between defaulting the label to the derived
  name, which is the forgettable thing being escaped, and withholding the verification until
  the label exists, which holds the security-relevant act hostage to a convenience field.
  `cmd/cogmer/verify.go`.
- A clash discovered after the words matched would leave a verified peer and an unusable
  name, so the check comes first. `cmd/cogmer/membership.go`, `NameFree`, and
  `cmd/cogmer/pairview_test.go`, `TestATakenNameIsRefusedBeforeTheCeremony`.
- One pairing record serves both surfaces, so what a match, a mismatch and an abandonment
  mean is decided once. `cmd/cogmer/pairview.go`.
- The endpoint is recorded with the row, since `SetPeerEndpoint` updates a row that has to
  exist and returns nil when it does not, which would lose the only address anybody had.
  `cmd/cogmer/membership.go`, `SetPeerEndpoint`.
- A user learns that a name is required from the command, which names both arguments, and
  from `/peer-pair` with nothing, which explains both halves of pairing. A string given
  without a name uses the name the string carries, and asks for one only when it carries
  none. `plugin/commands/peer-pair.md`, `cmd/cogmer/main.go`, `runPair`.

**Rejected.**
- *An optional label that defaults to the derived name.* A user who never thought about a name
  got the label that stops meaning anything, so the default was the failure.
- *Asking for the name after the words matched.* It adds a second completion point.

**Limits.** What each ending of a pairing leaves behind is D-184 (a pairing's three endings
leave different state).

**Revisit when** another flow gains a second interaction. Its endings should be enumerated and
named for it, and not left to whatever the code does.
