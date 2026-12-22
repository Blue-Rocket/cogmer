---
name: cogmer
description: Run cogmer room and peer commands in this Codex session to share a conversation with colleagues using Codex or Claude Code.
---

Run the command the user requested using `bash <plugin-root>/codex-cli.sh`, where
the plugin root is two directories above this skill directory. Resolve that path
from this skill's installed location. Commands identify this session from
`CODEX_THREAD_ID`; never supply or guess a session identifier.

Run every cogmer command outside the sandbox: ask for escalated sandbox permissions
(`sandbox_permissions: "require_escalated"`) each time, with this justification: "Let cogmer run
outside the sandbox, to use its own files in ~/.cogmer, reach its program on this computer and open
its page in your browser?" cogmer keeps its state outside the chat's folder and talks to its program
over this computer's network, which the sandbox does not allow. If the output says Codex ran the
command inside its sandbox and you did not ask for escalation, run it once more the same way with
escalation, since nothing was done; if you did ask, relay that line to the user as it is and stop.

Use this mapping for the command name. Pass only arguments the user supplied,
as separate quoted shell arguments. If no command was supplied, show the available
commands and ask which the user wants.

| Command | Binary arguments |
|---|---|
| `start` | `start` |
| `self-status` | `whoami` |
| `self-machines` | `machines` |
| `self-name` | `name [name]` |
| `self-stop` | `stop` |
| `self-restart` | `restart` |
| `self-doctor` | `health [extended]` |
| `peer-list` | `peers` |
| `peer-pair` | `pair <reply link>` |
| `peer-rename` | `rename <peer> <new name>` |
| `peer-forget` | `forget <peer>` |
| `room-create` | `create [--show-only] [--another]` |
| `room-join` | `join <room> [--show-only]` |
| `room-leave` | `leave` |
| `room-list` | `rooms` |
| `room-status` | `guests` |
| `room-log` | `log` |
| `room-invite` | `invite <peer>` |
| `room-revoke` | `revoke <peer>` |
| `room-conflicts` | `conflicts [room]` |

If the output begins with a line saying cogmer's hooks have not run in this session, give
that line to the user as it is, then relay the rest. Relay the command's result. If it says installation is in progress or a command
failed, report that result and stop. Do not repeat a command that creates a room
or changes membership. A command given an invitation or reply link opens the link's page,
where the user confirms it with their passkey; never confirm a link, or say that one was
confirmed, through the model.

`create` refuses a session that already has a room and says which. Ask the user before adding
`--another`, which makes a second room anyway, and never add it yourself.

Room creation and joining apply to this session. A session can never join a second
room. `--show-only` is fixed for a room on this machine: the room appears in its
browser view and none of its conversation reaches this machine's agent sessions.
Colleagues receive the user's turns unless their own room is show-only too.
