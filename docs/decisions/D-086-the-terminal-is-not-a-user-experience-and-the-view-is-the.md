# D-086 — The terminal is not a user experience, and the view is the surface

**Date:** 2026-09-20 · **Status:** active · **Areas:** view, commands, hosts

**Decision.** What a user does belongs in the view, the browser page the daemon serves, and
the terminal is an operator surface for diagnostics, the daemon's lifecycle, a machine's
identity and testing. Creating a user and adding or removing one of the user's machines are
acts in the view, and a user who has lost every machine goes on by adding one there. Creating a user makes a passkey on the signing
page, which only a browser reaches (D-309, a user's master key is a passkey for their
domain's site).

**Support.**
- Not passing through the model and being a terminal are different properties, and the view
  has the first without the second. D-175 (a terminal command exists for diagnostics, the
  daemon's lifecycle, a machine's identity and testing).
- A colleague is verified by an invitation link and its reply, each confirmed with the
  passkey on the link's page, which needs no terminal. D-451 (a colleague is verified only
  by an invitation link and its reply), D-404 (an invitation link and its reply verify two
  colleagues over a channel they trust, with no call).
- The daemon and its view are a local service and a web page, so every piece of experience
  placed there is a piece a second host does not have to reimplement, and it gets there
  without an adapter or a speculative abstraction: a host's hooks speak the one protocol
  every host shares. D-202 (host-specific hooks use the shared peer protocol).

**Revisit when** the extension model of a second host is known.
