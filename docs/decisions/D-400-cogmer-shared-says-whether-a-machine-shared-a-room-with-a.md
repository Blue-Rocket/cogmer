# D-400 — `cogmer shared` says whether a machine shared a room with a colleague

**Date:** 2026-12-02 · **Status:** active · **Areas:** commands, rooms

**Decision.** `cogmer shared` prints one JSON object on standard output, `{"shared": <bool>, "user": <the machine's user, or "">, "rooms": <n>, "colleagues": <n>}`, where `shared` is true when a room this machine holds names on its guest list a user other than the machine's own, `rooms` counts such rooms and `colleagues` the distinct users they name, and exits 0; it reads the state directory that `COGMER_HOME` names and changes nothing there, and exits 1 with the reason on standard error when it cannot read it. It is for the host agent of a hosted machine, which reclaims a machine that has shared no room with a colleague and has to ask the machine, since only the machine holds its rooms, and asks it as `cogmer rekey` is run (D-367, a machine restored from a copy taken while it ran is given a new key), as a command of the program in the machine's own state directory. It is an exception to D-175 (a terminal command exists for diagnostics, the daemon's lifecycle, a machine's identity and testing), as `cogmer rekey` is: it is for the hosting service's host agent, which no slash command reaches, and it reads the machine's rooms only to count them. A guest list is the record of who shares a room (D-024, admission is a guest list), and a colleague invited and not yet joined counts, since the user meant to share with them.

**Rejected.**
- *Counting turns from colleagues in the rooms' stores.* A room a colleague joined and never wrote in would read as unshared, and a machine reclaimed then loses a room the colleague holds.
- *A route on the daemon's local API.* A machine the operator has stopped answers no route, and the host agent decides about machines that are idle.

**Limits.** A room the machine left is not counted, since the machine does not hold it. The command says nothing of rooms the user holds on other machines.
