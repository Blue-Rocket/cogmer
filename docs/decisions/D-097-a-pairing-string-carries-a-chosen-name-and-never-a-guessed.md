# D-097 — A pairing string carries a chosen name and never a guessed one

**Date:** 2026-09-20 · **Status:** active · **Areas:** pairing, identity

**Decision.** A pairing string carries the user's identifier and the address of one of the
user's machines, and may end in `#<name>`, as in `p256:POINT@cogmer.ai@cr://KEY#Alice`, carrying the
name its sender chose when the user identity was made (D-230, a user identity is made in
the daemon's page the first time the user needs one). `p256:POINT@cogmer.ai` is the user's
identifier, their passkey's public key and the domain it belongs to (D-042, a peer's identifier
is the user's master public key itself; D-368, a user's identifier names the domain their passkey
belongs to), and `cr://KEY` is the machine's relay address (D-335, a machine's relay address is
its machine key, and cogmer's relay serves it unless the address names another). The identifier
holds an `@` of its own, as does the relay address of a domain other than `cogmer.ai`, so the
address begins at the last `@` before its `://`. A guessed name is never carried. The receiver
offers the name as the label of a colleague not yet recorded when they typed none, writing
nothing until they give it (D-313, a colleague has a name only when the user gives one), and reduces it with `sanitizeName` before use.

**Support.**
- `#` matches the invitation format's use of the same character for a trailing identifier. A
  string without a name is ordinary, and the endpoint is untouched, `tc://` included, since
  the name is stripped before the address is split. `cmd/cogmer/main.go`, `parsePairing`, and
  `cmd/cogmer/sas_test.go`, `TestPairingStringsWithoutANameStillParse`.
- A username presented as a name is a claim about a person that nobody made, where the derived
  name is plain about being made by a machine, so `chosenName` returns nothing while
  `NameChosen` is false. D-095 (whether a name was chosen is recorded, and never inferred),
  `cmd/cogmer/sas_test.go`, `TestAPairingStringCarriesAChosenNameOnly`.
- The name is a claim by whoever sent the string, and a substituted string carries a
  substituted name, which is safe because the colleague it names is unverified, and
  exchanges nothing, until the two words match on a call or the user confirms an invitation link or its reply. D-313 (a colleague has a name only when the user gives one).
- The name arrives from another machine and becomes a unique key and an argument to
  `resolvePeer`, so `sanitizeName` strips what would break the format, span lines or be
  invisible, collapses whitespace and caps the length, and whatever it does the endpoint
  survives. `cmd/cogmer/main.go`, `sanitizeName`, `cmd/cogmer/sas_test.go`,
  `TestANameFromAnotherMachineIsReduced`.
- The name is offered for the user to give, and written only when the user gives it, since
  somebody's description of themselves becomes the user's own label only by the user's act
  (D-313, a colleague has a name only when the user gives one). `cmd/cogmer/main.go`, `runPair`.

**Revisit when** the string carries a third thing, since `#` would then be a separator with
two jobs and want a real encoding.
