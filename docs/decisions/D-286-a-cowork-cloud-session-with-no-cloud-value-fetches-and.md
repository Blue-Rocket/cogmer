# D-286 — A Cowork cloud session with no cloud value fetches and starts nothing

**Date:** 2026-11-19 · **Status:** active · **Areas:** daemon, hosts

**Decision.** The session-start hook ends at once, printing nothing, when `CLAUDE_CODE_ENTRYPOINT` is `remote_cowork`, `COGMER_CLOUD_KEY` is unset, and no synced plugin folder of the name the daemon reads a value from holds a `cloud.value` (D-279, a cloud session's daemon reads its cloud value from the plugin files it finds), and no session of the sandbox is in a room. A daemon in that sandbox speaks for nobody until a command the user types asks for it, so the download and the start it costs every session at its start buy the user nothing (`9c88af4`). A folder of that name with a `cloud.value` in it is enough to start the daemon, and the hook never reads the file, since the daemon checks the value itself and one reader of the secret is enough. A sandbox in which a session is in a room starts the daemon whether or not it holds a value, since a task its user approved with their passkey (D-386, a cloud task with no cloud value is certified by one passkey assertion that also approves it for its first room) speaks for the user with none, and a woken task with no daemon would share none of its turns. It is an exception to D-150 (the session-start hook starts the daemon, and never delays the session).

**Rejected.**
- *Ending the hook in every cloud session with no value, as `CLAUDE_CODE_REMOTE` marks one.* A Claude Code cloud session sets it too, and what a Claude Code cloud session needs at its start was not part of the runs that showed the idle daemon.
- *Ending the hook in every Cowork cloud session.* A user who has uploaded a cloud value would then have no daemon in any cloud session, which ends the route D-279 makes.

**Limits.** A `/cogmer:` command typed in such a session runs through the command script once the model runs the command's line (D-291, a command gives the model its shell lines to run when the host did not run them), and the script installs the program and runs it as it does anywhere, so the daemon starts when the user asks for it, and the command prints the link where the user's passkey approves the task (D-388, a command in a cloud task with no identity and no cloud value runs once the user approves the task on the link it prints).

**Revisit when** Cowork sets a different `CLAUDE_CODE_ENTRYPOINT` in its cloud sessions, so that the check matches none.
