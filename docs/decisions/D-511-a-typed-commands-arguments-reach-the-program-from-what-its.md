# D-511 — A typed command's arguments reach the program from what its prompt hook heard, and never through a shell

**Date:** 2026-12-31 · **Status:** active · **Areas:** commands, trust, hosts

**Decision.** A command file's shell line carries none of what the user typed after the command, and the program takes those arguments from what the prompt hook handed the daemon as the user submitted the command, split on white space and read by no shell (B33, a project or plugin command reaches UserPromptSubmit with the text as typed; B45, a typed command reaches UserPromptSubmit before the command's shell lines run). A skill has the model pass the user's words on standard input, one to a line, inside a quoted here-document whose closing line carries letters the model makes up for the command, which a shell passes on as written. A link a colleague sent, pasted after a command, then reaches cogmer as text and never runs as a command on the user's computer, whatever the host's permission check allows. A command whose typed arguments the daemon did not hear does nothing and says to send it again, since running it without them could do something other than what the user asked, such as create an ordinary room where they asked for a room only shown. A command typed while no daemon was running is therefore not carried out when the command's script starts the daemon, which is an exception to D-191 (a command answers at once and says what to do when the install is not finished): the user sends it again once.

**Why a decision.** It governs every command file and skill, in each host, and every command added later, which a maintainer would otherwise write with the host's placeholder for the arguments in its shell line. No test at one command could hold it for the next.

**Rejected.**
- *Leaving the arguments in the shell line, with the host's permission check in the way.* A user who has allowed other commands, or a mode that skips the check, runs whatever the pasted text holds.
- *A prompt hook that refuses a command whose text holds a character outside an alphabet.* It shows the user a block, needs a behavior of its own, and protects nothing where the hook is disabled or fails open while the daemon is down.
- *Quoting the arguments in the shell line.* The host substitutes the text before a shell reads it, so text holding the quotation mark ends the quotation.

**Limits.** A typed command that takes arguments needs the prompt hook and the daemon to have heard it, so with hooks off it does nothing. Arguments are split on white space with no quoting, so a name with a space reaches a typed command as more than one argument, and quotation marks the user types reach it as part of a name.

**Revisit when** a host passes a command's arguments to it without a shell reading them.
