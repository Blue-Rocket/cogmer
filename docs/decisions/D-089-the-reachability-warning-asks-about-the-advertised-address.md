# D-089 — The reachability warning asks about the advertised address, and travels with the pairing string

**Date:** 2026-09-20 · **Status:** active · **Areas:** transport, pairing

**Decision.** `printPairingInvitation` asks whether the address in a pairing string can be
reached, and when it cannot it prints no string and says why. `writeLinkInvitation` asks the
same before `/cogmer:room-invite` makes an invitation link, which carries the pairing string
(D-404, an invitation link and its reply verify two colleagues over a channel they trust, with no
call). It asks about `AdvertisedEndpoint()`,
the address the machine advertises, and not the address the daemon binds. A relay address, which
every machine advertises unless its user turns the relay off (D-342, a machine is reached through
its domain's relay or at a hosted machine's certified public name), is reachable when the running
daemon is attached to its relay and a connection from outside gets through it (D-196, a relay
address is reachable when a connection from outside gets through it), and otherwise the warning
says whether no daemon answers, the daemon could not start, it runs no relay connection, it is
attached to no relay, or the test connection failed. A TCP address is checked for the three
causes that leave it unreachable, that no daemon has published an address, that the daemon could
not start, or that it ran and negotiated no route out, so that the user is sent to the right
remedy.

**Support.**
- The bind address is loopback by default and remains so while the machine advertises its
  relay address, which is the ordinary case, so a warning on it fired under every string
  including the working ones, and a warning that is always on trains somebody to ignore the real one.
  `cmd/cogmer/main.go`, `pairingReachable`, `cmd/cogmer/pairview_test.go`,
  `TestPairingReachabilityWarnsOnlyWhenItShould`.
- Every path that hands a user's identity to somebody else comes through one function, so a
  check kept there travels with the string. `cmd/cogmer/main.go`, `printPairingInvitation`.
- "No daemon has ever published an address, so this one is a guess" is fixed by starting a
  session, "a daemon ran and negotiated no route out" is fixed by setting `COGMER_PEER_ADDR`,
  and "the daemon could not start" is fixed by whatever holds its address, which the daemon
  wrote down. Sending a user to start a session that has started wastes their time.
  `cmd/cogmer/main.go`, `endpointRecorded` and `daemonBlockedReason`,
  `cmd/cogmer/pairview_test.go`, `TestPairingReachabilityDistinguishesItsTwoCauses` and
  `TestPairingReachabilityNamesABlockedDaemon`.
- A string with an unreachable address is useless to a colleague, and a note printed after it
  still leaves a string to copy and send, so none is printed.
  `cmd/cogmer/pairview_test.go`, `TestNoPairingStringIsPrintedWhenNobodyCanReachIt`.
- A bare TCP endpoint must parse as a host and a port, because `ParseEndpoint` accepts
  anything without a scheme and `isLoopback` answers false for what it cannot parse, which
  would read a malformed address as fine. `cmd/cogmer/main.go`, `pairingReachable`.

**Rejected.**
- *A warning on the address the daemon binds.* It fired on every string.
- *Printing the string with a note after it.* The string goes out looking sendable.

**Limits.** What a machine advertises as its location is D-091 (identity is advertised, and
location is discovered).
