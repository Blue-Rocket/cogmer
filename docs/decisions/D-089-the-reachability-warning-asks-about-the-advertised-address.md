# D-089 — The reachability warning asks about the advertised address, and travels with the pairing string

**Date:** 2026-09-20 · **Status:** active · **Areas:** transport, pairing

**Decision.** `printPairingInvitation` asks whether the address in a pairing string can be
reached, and when it cannot it prints no string and says why. `writeLinkInvitation` asks the
same before `/cogmer:room-invite` makes an invitation link, which carries the pairing string
(D-404, an invitation link and its reply verify two colleagues over a channel they trust, with no
call). It asks about `AdvertisedEndpoint()`,
the address the machine advertises, and not the address the daemon binds. A relay address, which
every machine advertises (D-342, a machine is reached through
its domain's relay or at a hosted machine's certified public name), is reachable when the running
daemon is attached to its relay and a connection from outside gets through it (D-196, a relay
address is reachable when a connection from outside gets through it), and otherwise the warning
says whether no daemon answers, the daemon could not start, it runs no relay connection, it is
attached to no relay, or the test connection failed. A machine advertises a TCP address only
before a daemon has recorded its relay address, or when its environment names one, and the
warning says which of three causes leaves such an address unreachable, that no daemon has
recorded an address, that the daemon could not start, or that the address recorded or named is
loopback, so that the user is sent to the right remedy.

**Support.**
- The bind address is loopback by default and remains so while the machine advertises its
  relay address, which is the ordinary case, so a warning on it fired under every string
  including the working ones, and a warning that is always on trains somebody to ignore the real one.
  `cmd/cogmer/main.go`, `pairingReachable`, `cmd/cogmer/pairview_test.go`,
  `TestPairingReachabilityWarnsOnlyWhenItShould`.
- Every path that hands a user's identity to somebody else comes through one function, so a
  check kept there travels with the string. `cmd/cogmer/main.go`, `printPairingInvitation`.
- "No daemon has recorded an address, so this one is a guess" is fixed by starting a session,
  and "the daemon could not start" is fixed by whatever holds its address, which the daemon
  wrote down. A recorded loopback address is fixed by restarting the daemon, which records its
  relay address at every start, unless `COGMER_PEER_ENDPOINT` names that address. Sending a
  user to start a session that has started wastes their time. `cmd/cogmer/main.go`,
  `checkReachable`, `endpointRecorded`, `daemonBlockedReason` and `runDaemon`,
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

**Limits.** What a machine advertises is D-342 (a machine is reached through its domain's relay
or at a hosted machine's certified public name).
