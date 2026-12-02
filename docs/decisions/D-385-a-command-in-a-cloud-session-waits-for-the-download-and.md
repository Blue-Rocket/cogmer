# D-385 — A command in a cloud session waits for the download and then runs

**Date:** 2026-12-02 · **Status:** active · **Areas:** commands, release

**Decision.** Where `CLAUDE_CODE_REMOTE` is `true`, a slash command that finds no binary starts the download unless one is running, waits for the binary for at most 60 seconds, and then runs, answering as it would have with the binary present. A new Cowork cloud task kept no file from an earlier task (`5d4e2ea`), so it starts with no program, and answering at once would make the user type the first command of every task twice, about 15 to 20 seconds apart, and the user waits for the download either way. The wait ends early when the install fails, and a command that finds a failed install does not wait, since the installer does not try again within the hour. When the bound passes, the command says the download is still running and to run the same command again. It is an exception to D-191 (a command answers at once and says what to do when the install is not finished).

**Rejected.**
- *Waiting in every session.* A machine of the user's own fetches the program once, at its first session, so answering at once costs a second command only once there, and a wait would hold up a session the user may want to go on working in.
- *A bound longer than about a minute.* Claude Code 2.1.328 runs a command's shell line through its Bash tool with no timeout of its own, so the tool's default of 120 seconds applies, and the same default applies when the model runs the line (read in Claude Code's code on 2026-12-02, `BASH_DEFAULT_TIMEOUT_MS`). A line still running at that limit is stopped, and a command whose line does not end cleanly is abandoned with no model turn to explain it, as D-191 (a command answers at once and says what to do when the install is not finished) records for one that exits non-zero, so the wait and the command after it have to finish well inside the limit.

**Limits.** No behavior check covers the 120-second default, so a Claude Code that lowered it below the wait and the command together would fail the first command of a task with no explanation.

**Revisit when** Claude Code can show progress from a command's shell line, or a cloud sandbox is found to keep the program from one task to the next.
