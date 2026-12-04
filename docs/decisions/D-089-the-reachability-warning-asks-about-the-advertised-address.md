# D-089 — The reachability warning asks about the advertised address, and travels with the pairing string

**Date:** 2026-09-20 · **Status:** active · **Areas:** transport, pairing

**Decision.** `printPairingInvitation` asks whether the address in a pairing string can be
reached, and when it cannot it prints no string and says why. `writeLinkInvitation` asks the
same before `/cogmer:room-invite` makes an invitation link, which carries the pairing string
(D-404, an invitation link and its reply verify two colleagues over a channel they trust, with no
call). It asks about `AdvertisedEndpoint()`,
the address the machine advertises, and not the address the daemon binds. A relay address, which
every machine that runs no overlay advertises (D-342, a machine is reached through
its domain's relay or at a hosted machine's certified public name), is reachable when the running
daemon is attached to its relay and a connection from outside gets through it (D-196, a relay
address is reachable when a connection from outside gets through it), and otherwise the warning
says whether no daemon answers, the daemon could not start, it runs no relay connection, it is
attached to no relay, or the test connection failed. An overlay address, which a machine of the
move release whose identity is not a passkey's advertises in place of its relay address (D-900, a
machine of the move release whose identity is not a passkey's runs the overlay as releases before
0.11 ran it), is reachable when a connection that the daemon's own check makes from outside
reaches the daemon through the overlay. A machine advertises no address before a
daemon has recorded its relay or overlay address. The warning says which of three causes leaves the
machine with no reachable address, so that the user is sent to the right remedy: no daemon has
recorded an address, the daemon could not start, or the address recorded is neither a relay
address nor an overlay address, as a TCP address an older release recorded is not. When `/cogmer:room-invite` cannot reach the colleague,
it prints an invitation to send by hand only when the address it would carry is a relay address,
and otherwise says why there is none.

**Support.**
- The bind address is loopback by default and remains so while the machine advertises its
  relay address, which is the ordinary case, so a warning on it fired under every string
  including the working ones, and a warning that is always on trains somebody to ignore the real one.
  `cmd/cogmer/main.go`, `pairingReachable`, `cmd/cogmer/pairview_test.go`,
  `TestPairingReachabilityWarnsOnlyWhenItShould`.
- Every path that hands a user's identity to somebody else comes through one function, so a
  check kept there travels with the string. `cmd/cogmer/main.go`, `printPairingInvitation`.
- "No daemon has recorded an address" is fixed by starting a session, and "the daemon could not
  start" is fixed by whatever holds its address, which the daemon wrote down. An address of
  another kind, recorded by an older release, is fixed by restarting the daemon, which records
  its relay or overlay address at every start. Sending a user to start a session that has started wastes
  their time. `cmd/cogmer/main.go`, `checkReachable`, `daemonBlockedReason` and `runDaemon`,
  `cmd/cogmer/pairview_test.go`, `TestPairingReachabilityDistinguishesItsTwoCauses` and
  `TestPairingReachabilityNamesABlockedDaemon`.
- A string with an unreachable address is useless to a colleague, and a note printed after it
  still leaves a string to copy and send, so none is printed.
  `cmd/cogmer/pairview_test.go`, `TestNoPairingStringIsPrintedWhenNobodyCanReachIt`.

**Rejected.**
- *A warning on the address the daemon binds.* It fired on every string.
- *Printing the string with a note after it.* The string goes out looking sendable.

**Limits.** What a machine advertises is D-342 (a machine is reached through its domain's relay
or at a hosted machine's certified public name).
