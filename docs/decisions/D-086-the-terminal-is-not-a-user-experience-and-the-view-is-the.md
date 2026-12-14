# D-086 — The terminal is not a user experience, and the view is the surface

**Date:** 2026-09-20 · **Status:** active · **Areas:** view, commands, hosts

**Decision.** What a user does belongs in the view, the browser page the daemon serves, and
the terminal is an operator surface for diagnostics, the daemon's lifecycle, a machine's
identity and testing. Creating a user and adding or removing one of the user's machines are
acts in the view, and a user who has lost every machine goes on by adding one there. Creating a user makes a passkey on the signing
page, which only a browser reaches (D-309, a user's master key is a passkey for their
domain's site).

**Support.**
- Every room-scoped and peer-scoped act has a slash command, and the pairing ceremony is
  daemon-side and spoken over HTTP, with `/verify/start` returning the words and
  `/verify/confirm` recording the answer, so moving it off the terminal is a change of
  interface and not of protocol. `cmd/cogmer/verify.go`, `handleVerifyStart` and
  `handleVerifyConfirm`.
- Not passing through the model and being a terminal are different properties, and the view
  has the first without the second. D-175 (a terminal command exists for diagnostics, the
  daemon's lifecycle, a machine's identity and testing).
- The word ceremony is unchanged by moving its display: two words from a live exchange,
  compared aloud on a call by both people at once. The other way to verify, an invitation
  link and its reply, needs no call. D-055 (a peer
  is verified by the two-word comparison or by an invitation link and its reply, never by
  comparing a whole key), D-404 (an invitation link and its reply verify two colleagues over
  a channel they trust, with no call).
- The daemon and its view are a local service and a web page, so every piece of experience
  placed there is a piece a second host does not have to reimplement, and it gets there
  without an adapter or a speculative abstraction: a host's hooks speak the one protocol
  every host shares. D-202 (host-specific hooks use the shared peer protocol).

**Limits.** The pairing ceremony itself lives in the view as D-088 (the pairing ceremony
lives in the view) states, at an address of its own for each pairing (D-180, every pairing has its own
address, and the page names a pairing and never a peer).

**Revisit when** the extension model of a second host is known.
