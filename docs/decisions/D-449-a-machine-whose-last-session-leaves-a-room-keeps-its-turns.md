# D-449 — A machine whose last session leaves a room keeps its turns and its place on the user's room list

**Date:** 2026-12-15 · **Status:** active · **Areas:** rooms, sync

**Decision.** When the last session on a machine leaves a room, the machine keeps the room's turns, and the room's entry on the user's room list goes on naming the machine as one of the user's machines that joined the room (D-228, a user's colleagues, verifications, labels and rooms belong to the user and are copied between the user's machines). An entry then names every machine of the user's where a session has ever joined the room, which with, in an ordinary room, the user's default machine (D-443, the user's first machine is their default machine until the user designates another) are the machines that hold its turns (D-442, every non-cloud machine of a user holds the structure of the user's ordinary rooms, and a room's turns are held where a session joined it and on the default machine), so that the user's other machines and cloud sessions find the room's turns wherever they are, and a session that rejoins the room on the machine (D-016, a session is in one room at most, and never joins a second) finds them there.

**Why a decision.** It governs what leaving does to a machine's copy of a room, how the user's room list names a room's machines and where the user's other machines and cloud sessions fetch a room from, and every later change to what a machine keeps of a room, which a maintainer would otherwise tidy by dropping a machine whose sessions have all left. The rule spans leaving, the room list copied between the user's machines and the fetching of a room's turns, so no comment at one of them could hold it.

**The maintainer's words.** On 2026-12-15: "yes a leaving machine should keep both the turns and its entry in your machines' lists".

**Rejected.**
- *Taking the machine off the room's entry when its last session leaves.* The entry would stop naming a machine that holds the room's turns, so the user's other machines would not fetch the room from it, and a room whose turns only that machine held would be named on the list as joined by none of the user's machines.
- *Deleting the room's turns when the last session leaves.* A session may rejoin the room it left and would fetch again what the machine held, while a room whose turns only that machine held would lose them for every machine of the user's.

**Revisit when** a user is found to want a machine to give up a room's turns once its sessions have all left the room.
