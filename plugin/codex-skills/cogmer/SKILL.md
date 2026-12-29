---
name: cogmer
description: Run cogmer room and peer commands in this Codex session to share a conversation with colleagues using Codex or Claude Code.
---

Run the command the user requested using `bash <plugin-root>/codex-cli.sh`, where
the plugin root is two directories above this skill directory. Resolve that path
from this skill's installed location. Commands identify this session from
`CODEX_THREAD_ID`; never supply or guess a session identifier.

cogmer keeps its state outside the chat's folder and talks to its program over this computer's
network, which the sandbox does not allow, so every cogmer command needs that access first:

1. Before running a cogmer command, ask for the access with the `request_permissions` tool, giving
   the state folder as an absolute path (`$COGMER_HOME` if it is set, otherwise `$HOME/.cogmer`,
   expanded): `{"reason": "Let cogmer use its own files in ~/.cogmer and reach its program on this
   computer, which it needs for every command.", "permissions": {"file_system": {"write":
   ["<that path>"]}, "network": {"enabled": true}}}`. Once it is granted, run the command as usual.
2. If that tool is not available, or the request is refused, run the command with escalated sandbox
   permissions (`sandbox_permissions: "require_escalated"`) and the same reason as its justification.
3. If the output says Codex ran the command inside its sandbox, relay that line to the user as it
   is and stop.
4. If the `request_permissions` tool was not available and the escalated run was refused, run
   nothing more. Tell the user that this Codex has its feature for asking turned off, and that
   running `codex features enable request_permissions_tool` in a terminal, or the install line
   again, turns it on, after which a new session can run the command.

Never open a page the command prints yourself, in Codex's browser or a web preview. When the
command says it opened the page, tell the user it is open in their browser. When it gives an
address instead, give the user that address as a link on a line of its own, for them to open in
their own browser, where their passkey is.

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
| `room-pause` | `pause` |
| `room-resume` | `resume` |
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
confirmed, through the model. Given an invitation link on a computer, `join` also has this session
join the room by itself at its first prompt after the colleague lets the user in, and no other
session; relay what the output says about that, and do not run `join` again for it. While the
session waits, never run a command to find out whether the user has been let in: the first prompt
after the colleague lets them in joins the session, and a cogmer notice in that prompt's context says
so. Asked before then whether they are in, answer without running anything: not yet, and the
invitation's page in their browser says when they are let in.

`create` refuses a session that already has a room and says which. Ask the user before adding
`--another`, which makes a second room anyway, and never add it yourself.

Room creation and joining apply to this session. A session can never join a second
room. `--show-only` is fixed for a room on this machine: the room appears in its
browser view and none of its conversation reaches this machine's agent sessions.
Colleagues receive the user's turns unless their own room is show-only too.
