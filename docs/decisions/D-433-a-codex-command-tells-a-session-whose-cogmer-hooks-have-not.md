# D-433 — A Codex command tells a session whose cogmer hooks have not run by a mark its prompt hook leaves

**Date:** 2026-12-09 · **Status:** active · **Areas:** hosts, commands, daemon

**Decision.** Each of cogmer's Codex prompt and stop hooks that runs leaves a mark for its session in the state directory, and a command run through Codex's skill in a session with no mark first says, in one line, that cogmer's hooks have not run in this session, so nothing in it is captured or shared, and how to trust the hooks where Codex keeps them, start a new session and send the start command there (D-432, every way in to cogmer on a computer names the room command first). The command then runs as it would, since a command needs no hook (D-191, a command answers at once and says what to do when the install is not finished). Codex runs a plugin's hooks only once the user trusts them (D-425, the install script installs cogmer only through a host's own commands), and a user who has not would otherwise have commands that work in a session that shares nothing, with nothing to say why.

The command finds its session by the identifier Codex gives both the hooks and the command, and the prompt hook runs before the model can run the command the prompt asks for (B27, Codex records injected context as a hook-marked message and the model receives it), so a session whose hooks Codex runs has its mark by then. Every prompt marks the session again, and a Codex session start removes marks left untouched for a long time. The prompt hook of a Codex session in no room leaves this mark, and still runs no program of cogmer's and sends the daemon nothing, which is an exception to D-284 (a session in no room reaches cogmer only through the commands its user types) for the mark alone.

**Why a decision.** It governs every Codex command, both Codex hooks and every later attempt to tell a user why a session shares nothing, and the alternatives below would each be proposed again by someone who met a session whose hooks never ran.

**Rejected.**
- *Asking the daemon whether it heard the session's prompt hook.* A prompt in a session in no room reaches the daemon only when it names cogmer's skill, which a skill chosen from the desktop app's picker or a request in words may not hold, so a session whose hooks run would be told they had not.
- *One mark for the machine, left by any Codex session's hook.* A session started before the user trusted the hooks runs none of them, and a mark from a later session would leave it told nothing.
- *A mark left by the session-start hook alone.* The registry checks the session identifier only in the prompt and stop hooks (B25, Codex prompt and Stop hooks carry matching session and turn identifiers), and a session kept open long enough to lose an old mark would be told its hooks had not run.

**Limits.** A missing mark says that no hook ran, not why. On Windows without Git for Windows' shell on the PATH no hook runs either (D-277, Claude Code and Codex on Windows run cogmer through Git for Windows), and the line then names trusting the hooks when the cause is the PATH.
