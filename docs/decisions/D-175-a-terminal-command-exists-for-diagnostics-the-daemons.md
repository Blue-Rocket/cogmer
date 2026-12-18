# D-175 — A terminal command exists for diagnostics, the daemon's lifecycle, a machine's identity and testing

**Date:** 2026-09-20 · **Status:** active · **Areas:** commands, daemon

**Decision.** A command is available at a terminal only for one of four reasons. It must
work when the plugin path is broken, as `doctor`, `behaviors`, `version` and reading
`install.log` do. It is the daemon's own lifecycle, as `daemon` and `stop` are. It concerns
this machine and no room, as `whoami`, `peers`, `forget` and `allow` do. Or it is a test
fixture, such as `seed`. Every other command has a slash command.

**Support.**
- A diagnostic that works only when things work is not a diagnostic, so the check that must
  work when the plugin path is broken is a terminal command. `cmd/cogmer/main.go`.
- The daemon runs when no session exists, and the user whose machine it runs on has to be
  able to find and stop it. §29 (starting the daemon).
- Every slash command names a subcommand the binary has, and every room-scoped command
  fulfills a slash command. `cmd/cogmer/membership_test.go`,
  `TestEverySlashCommandNamesARealSubcommand`.
- A link's confirmation must reach a person without passing through the model, and the
  link's page takes it with the passkey and no terminal. D-404 (an invitation link and its
  reply verify two colleagues over a channel they trust, with no call).

**Limits.** `daemon`, `hook`, `probe-hook` and `seed` are machinery or fixtures that no user
types, and `allow` is the unverified form for scripts. D-165 (`allow` records a peer
without verifying it, for scripts and tests).
