# D-476 — A command line suggested to the user never carries a name in a form a shell would change

**Date:** 2026-12-29 · **Status:** active · **Areas:** trust, commands

**Decision.** A command line cogmer suggests for the user to send names a colleague by a name only when a shell would pass that name to the command as written, and otherwise by the colleague's key, which nobody chooses and which a command takes in place of a name, or leaves a place for the user to write a name of their own. A suggested line can reach a shell that reads it: the user may paste it into a terminal, and the model may copy it into its own shell when it runs the command for the user. A name a colleague chose that held a mark a shell expands or acts on would then run as a command on the user's computer, and a key, which holds no such mark, passes through as written.

**Why a decision.** It governs every suggestion of a command that names a colleague, wherever it is shown, now and later. Each suggestion is written where its sentence is, by somebody thinking about what the user should do next rather than about how a shell reads a name, so no test, code or comment at one place could hold it.

**Rejected.**
- *Quoting the name for the shell.* A name would then be shown one way in prose and another in the command, each shell and host quotes differently, and a quotation that is wrong for one of them runs the name there.
- *Refusing the marks a shell reads in every name.* A name a colleague gives themselves comes from another machine, which no rule here binds, and a user's own names would lose characters people use.

**Limits.** It does not decide how text the user types or pastes after a command, such as a link a colleague sent, reaches the command, which D-511 (a typed command's arguments reach the program from what its prompt hook heard, and never through a shell) decides.

**Revisit when** a host passes a command's arguments to it without a shell reading them.
