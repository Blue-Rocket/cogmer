# D-201 — Claude Code and Codex are supported hosts

**Date:** 2026-10-12 · **Status:** active · **Areas:** hosts, project

**Decision.** cogmer supports Claude Code and Codex CLI and desktop sessions in the same room. Users run each host through its own launch and extension mechanisms.

**Support.**
- Hosts are used unchanged, and a room belongs to the session that joins it. §3.8 (the host is launched and used unchanged), §3.6 (session-scoped rooms).
- Codex documents plugins and the prompt and completion hooks needed to capture and inject turns. https://learn.chatgpt.com/docs/hooks, https://developers.openai.com/plugins/build/plugins.
- Host capture and session identity are checked against a real Codex turn. `cmd/cogmer/codex_probe.go`, `RunCodexChecks`.

**Rejected.**
- *Ordering CoWork before Codex and deferring OpenAI hosts.* Codex provides the extension mechanisms this integration uses. `plugin/.codex-plugin/plugin.json`, `plugin/hooks/codex-hooks.json`.

**Limits.** A daemon in a remote sandbox speaks for a user and joins rooms only when the session holds a cloud value (D-279, a cloud session's daemon reads its cloud value from the plugin files it finds; D-288, a Cowork cloud session that holds a cloud value starts the daemon as its user) or the user's passkey or token certifies the task (D-386, a cloud task with no cloud value is certified by one passkey assertion that also approves it for its first room; D-399, a task with nobody there to approve it is certified by one of the user's machines on a token the passkey granted). A Cowork task on the user's computer runs in such a sandbox too (D-396, every Cowork task takes the cloud task's path, and cogmer has no Cowork bridge).
