# D-436 — A cloud task takes part in a room only once the user approves it with their passkey

**Date:** 2026-12-11 · **Status:** active · **Areas:** identity, trust, rooms, hosts

**Decision.** A cloud task speaks for its user and takes part in a room only once the user approves it with their passkey on the page whose link the task's command prints (D-388, a command in a cloud task with no identity runs once the user approves the task on the link it prints; D-386, a cloud task is certified by one passkey assertion that also approves it for its first room), so that nothing speaks for the user in a room unless the user approved it for that room. A task with nobody there to approve it, such as a scheduled one, shares nothing. The user's machines renew only a key the passkey certified (D-387, the user's machines renew a cloud task's certificate for three days at a time, and a task none renews pauses its sharing), and certify a task on no other credential.

**Rejected.**
- *A token the user uploads once as a plugin, with which one of the user's machines certifies a task that nobody is there to approve, in the rooms a grant the user's passkey signs names.* A task certified that way joins a room the user did not choose when the task ran, and the token is a secret that anything in the task, the model's shell included, can read and copy. The maintainer, on 2026-12-11, after reading the machines page's section on the token and an explanation of it: "I am struggling to understand why I would want a scheduled task to join a room and how it would know I wanted that and how it would know which room to join", and then: "If I approved that decision, I didn't understand what I was approving. I don't want that feature".

**Revisit when** users ask for a task with nobody there to share in a room, together with a way for the user to say which room it shares in at the time it runs.
