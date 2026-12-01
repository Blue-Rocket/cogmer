# D-371 — A hosted user's cloud session in an enclave syncs with the machines the enclave admits and never with the user's hosted machine

**Date:** 2026-12-01 · **Status:** active · **Areas:** hosts, rooms, sync, identity

**Decision.** In an enclave (D-374, an enclave is a room type fixed at creation, which admits only machines on computers their users control), a hosted user's cloud session sends its turns to every machine the enclave admits and fetches the enclave's history from them, the user's own machines among them when their custody record says the user controls the computer they run on, and neither sends a turn of the enclave to the user's hosted machine nor takes one from it, since the enclave refuses that machine as it refuses any machine on a computer someone else holds. The hosted machine still gives the session the user's lists (D-245, a cloud session takes its user's lists only from one of the user's machines), which name the enclave and hold none of its guests or turns, so the session can join the enclave by name. The enclave then holds its guests' words only on machines the people invited control and with the model providers their sessions use, which receive the turns anyway, and the hosted user's copy of the enclave is in their sandboxes and on any machine of theirs that the enclave admits: each new session fetches the history it lacks from a machine the enclave admits that can be reached, and the session's view tells the user that the enclave keeps no copy on their hosted machine.

**Rejected.**
- *A hosted machine that keeps only its own user's turns of the enclave.* The user's assistant reads the colleagues' turns, so its replies restate and summarize them, and the colleagues' words would reach the operator in that form.
- *Keeping the hosted user out of the enclave.* The enclave exists to keep its guests' words off computers someone else holds, and a cloud session adds no party that does not hold them anyway.
- *Syncing the cloud session only with other guests' machines.* The user's own machines on computers the user controls are admitted like any guest's. The maintainer said "a cloud session can sync with their own self-hosted machine".

**Limits.** Only the machines the enclave admits and sandboxes keep the enclave, so while every guest takes part from a cloud session and every such session is idle, no machine answers for the enclave, and a session that wakes reaches its colleagues only once one of them is awake too.

**Revisit when** a cloud sandbox is observed to discard its files, or to keep them indefinitely.
