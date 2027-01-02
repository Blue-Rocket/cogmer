# D-523 — A prompt answered before the daemon has caught up with the room says so

**Date:** 2027-01-02 · **Status:** active · **Areas:** capture, daemon, sync

**Decision.** A session in a room whose prompt reaches a daemon that started moments ago, and has not yet heard from every colleague's machine of the room since it started, is told with that prompt that cogmer is still catching up, that colleagues' turns sent meanwhile may not be in that message and arrive with a later one, and that its assistant must not say nothing new came. A prompt that is a cogmer command is not told, since it is no turn of the room and is offered no colleague's turn (D-209, a command in a session is no turn of the room). A prompt kept for a daemon that is not yet listening is told the same, which is an exception to D-294 (a prompt that finds no daemon listening just after one was started is held for it), whose hook otherwise adds nothing. An assistant given nothing from the room answers a question about a colleague by saying the colleague said nothing new, which misleads the user about what their colleague said whenever the turn is only late, as it is at the first prompt after a sandbox sleeps.

**Why a decision.** It governs what the prompt hook gives a session when it keeps a prompt, what the daemon adds to its answer after it starts, and how the daemon judges that it has caught up with a room, in every host. A maintainer changing one of them would otherwise leave the other saying nothing, and no test, comment or code at one of those places reaches the others.

**Rejected.**
- *Waiting in the prompt hook until the daemon has caught up, so that the first prompt carries the colleague's turn.* Every first prompt after a wake would wait for the daemon to start and for every colleague's machine to answer, which §3.1 (first, do no harm) rules out for a session that may not be asking about the room at all.
- *Saying nothing, and leaving the late turn to the next prompt.* The assistant tells the user that nothing new came, which the user takes as cogmer's word about what their colleague said.
- *Telling the session for as long as any colleague's machine is silent.* A colleague whose computer is off would put the notice in every prompt, when their silence is not lateness, and the room's status says which machine cannot be reached.

**Revisit when** a host runs a prompt hook only after the daemon its session start began has listened and caught up, or a daemon answers with every colleague's turn from the moment it starts.
