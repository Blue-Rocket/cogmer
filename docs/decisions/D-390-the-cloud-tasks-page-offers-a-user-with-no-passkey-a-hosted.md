# D-390 — The cloud task's page offers a user with no passkey a hosted machine or a computer of their own, and returns to the task after a hosted sign-up

**Date:** 2026-12-02 · **Status:** active · **Areas:** view, identity, hosts

**Decision.** The task's page offers, beside its button that approves the task, a second that says the user has no cogmer passkey yet, which shows the two places the user's identity can live, since an identity needs a machine that holds the shared key, keeps the user's rooms and renews their tasks (D-387, the user's machines renew a cloud task's certificate for three days at a time, and a task none renews pauses its sharing), and a task keeps nothing past its sandbox. A machine cogmer hosts sends the user to the account service's sign-up at `https://account.<domain>/?then=cloud`, with the task's link held in the browser's storage at the domain, and a hosted machine's page whose claim link carries `then=cloud` sends the user, once the identity is made and the operator has certified the machine (D-360, a new hosted machine makes its first identity only for the page that holds its claim token), to `https://<domain>/sign/cloud.html#resume`, which opens the task's link it holds, so that the user approves the task with the new passkey at once. A computer of their own shows the two commands that install cogmer in Claude Code there and `/cogmer:start`, which makes the passkey, after which the user returns to the task's page. Neither is chosen for the user, since which is the default is not decided.

**Rejected.**
- *Making the passkey on the task's page with no machine.* The passkey would certify the task and nothing else, and the user's lists, rooms and renewals would have nowhere to live once the task ended.

**Limits.** The return from a hosted sign-up rests on the account service carrying `then=cloud` into the claim link it sends the user to, which the hosting service runs, and a hosted machine rests on D-285 (a user with no computer of their own has a machine hosted for them) and the computer route on D-309 (a user's master key is a passkey for their domain's site), neither of which is built. The page's commands are those of Claude Code, and a user of Codex installs as the README says.

**Revisit when** whether a hosted machine is the default for a cloud-first user is decided.
