# D-457 — A Codex command runs outside Codex's sandbox, and asks Codex for that each time

**Date:** 2026-12-22 · **Status:** active · **Areas:** hosts, commands

**Decision.** cogmer's commands in Codex run outside the sandbox Codex runs the model's commands in. The skill has the model ask Codex, each time it runs a command, to run it outside the sandbox, with a reason a user can read: that cogmer uses its own files in the user's home folder, reaches its program on this computer and opens its page in the browser. Whether the request is granted is the user's or Codex's to decide, by the chat's permissions. A command that runs inside the sandbox anyway, where it could neither write cogmer's state nor reach its program, does nothing and says so in one line, with what lets it out: allowing the request, or giving the chat permissions that allow it. That command is an exception to D-433 (a Codex command tells a session whose cogmer hooks have not run by a mark its prompt hook leaves): in the sandbox it says why it stopped and runs nothing.

**Why a decision.** It governs the skill, every command a Codex user runs, the start page's steps for Codex and every later attempt to fit cogmer inside the sandbox instead. The skill, the command script and the start page each hold a part of it, so no comment at one of them could hold the choice.

**Rejected.**
- *Keeping cogmer's state where the sandbox lets a command write, such as the chat's folder or the folder Codex gives a plugin for its data.* The state belongs to the computer and is shared by every session in either host (D-203, a host is declared by its entry point and resolved per request, and the daemon holds none), and the sandbox also cuts the network, by which a command reaches the program.
- *Doing a command's work in cogmer's hooks, which Codex runs outside the sandbox.* A hook runs only after the user trusts it (D-433, a Codex command tells a session whose cogmer hooks have not run by a mark its prompt hook leaves), and it cannot answer the user or open a page.
- *Telling every Codex user to give the chat full access.* It lifts the sandbox for everything the model runs in that chat, when only cogmer's commands need it, and Codex can approve a request that gives its reason without lifting the sandbox for anything else.
- *Letting a command fail inside the sandbox with the error it meets.* The error named a database that refused a write, which says nothing a user can act on.

**Limits.** A chat whose permissions refuse every request to leave the sandbox runs no cogmer command, as a chat a Codex link opens does (D-456, a user of the ChatGPT or Codex app alone installs cogmer from a terminal with the app's Codex); the line says what to change. In a chat whose permissions approve such a request without asking the user, a cogmer command the model starts on its own, such as one that room content steers it to, runs outside the sandbox with nobody asked, where it would have failed inside it. What then stands between the model and the command is the chat's approval of the request alone; D-291 (a command gives the model its shell lines to run when the host did not run them) records what stands there in Claude Code, whose default permission mode asks the user first.

**Revisit when** Codex lets a plugin name the folders and addresses its commands need, so that they could run inside the sandbox.
