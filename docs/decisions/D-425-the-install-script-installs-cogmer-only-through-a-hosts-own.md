# D-425 — The install script installs cogmer only through a host's own commands

**Date:** 2026-12-07 · **Status:** active · **Areas:** release, hosts

**Decision.** The install script does for a user only what the hosts' own install steps would: it installs the plugin as it is published, marked with the way it was installed, with Claude Code's and Codex's own plugin commands, starts cogmer with one Claude Code session where Claude Code is there, and, with neither host, sends the user to the part of the start page that fits the computer (D-405, wherever a user is told how to start, they are sent to the start page of their domain). It fetches no program of its own, installs no host, trusts no hooks and registers no service, and changes no host's settings but one, with Codex's own command and only on the user's yes: Codex's feature for asking, which the script asks the user about before installing anything, with its cost stated, where Codex is there and lists the feature off (D-457, a Codex command asks Codex each time for the access cogmer needs beyond the sandbox). So a user who reads it before running it reads only steps they could have taken themselves, and every program it leads to is one the plugin vouches for (D-392, the plugin carries the program for each target, compressed, and its first hook unpacks the one for the machine). A computer with the ChatGPT or Codex app and neither host's command has cogmer installed in the Codex the app carries (D-456, a user of the ChatGPT or Codex app alone installs cogmer from a terminal with the app's Codex).

**Why a decision.** It governs every change to the install script and to what the README and the start page tell a user the script does, and a user's trust in the one-line install rests on it. The promise spans the script and the pages that describe it, so no comment in the script could hold it.

**The maintainer's words.** On 2026-12-09: "I think for someone looking to run their own machine, we can make having one of the CLIs a prerequisite", and "If the script doesn't find an installed CLI, it should take them to a page that explains their choices". Asked on 2026-12-21 whether the start page should offer a user of Claude's desktop app alone their own case: "add the case".

**Rejected.**
- *A script that downloads cogmer's program and checks it itself.* The program and the hashes that authorize it reach the machine inside the plugin, and a script that fetched a program would be a second source of programs that nothing in the plugin vouches for.
- *Installing Claude Code or Codex for a user who has neither.* The script would fetch and run a program that nothing in the plugin vouches for.
- *Running the copy of Claude Code that Claude's desktop app carries.* The app keeps a copy for each of its versions at a place nothing documents, while the start page's button reaches the app's copy from inside a session (D-454, Claude's desktop app installs cogmer from a prompt that a start page's button fills in a new Code tab session).
- *Changing Codex's feature for asking without a yes from the user, in either direction.* The feature's warning at the start of every session is a cost only the user can weigh, and a run with nobody to ask leaves the feature as it is and says how to turn it on.
- *Trusting Codex's hooks for the user.* Codex asks the user to review a plugin's hooks before they run, and a script that answered for them would make that review mean nothing.
- *Registering the daemon as a service with the operating system.* Installing registers no service (§29, the experience we want), and every session's start starts the daemon when it is not running (D-150, the session-start hook starts the daemon).
- *Starting the daemon from the script.* Each host keeps its copy of the plugin where it chooses, while a session's start reaches the program through the plugin's own hook.
- *Making a room in the script's session.* The room would belong to a session that ends with the script, and a command typed before the identity exists runs once the identity is made (D-394, a command typed on a computer before the identity exists runs once the identity is made).

**Limits.** This does not decide how a user with no computer of their own gets a machine (D-285, a user with no computer of their own has a machine hosted for them).

**Revisit when** a host's command line refuses to add a marketplace it has or install a plugin it has, or a Codex session started from the command line is shown to start cogmer.
