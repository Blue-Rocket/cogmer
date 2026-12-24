# D-456 — A user of the ChatGPT or Codex app alone installs cogmer from a terminal with the app's Codex

**Date:** 2026-12-22 · **Status:** active · **Areas:** release, hosts

**Decision.** A user whose computer has the ChatGPT or Codex app, and neither Claude Code's nor Codex's command, installs cogmer by running the install script in a terminal. The script finds the Codex the app carries each time it runs, downloads the plugin as it is published into a folder, marks the folder as installed this way, and installs the plugin into that Codex from the folder, a way of installing that needs no git. Running the same line again is how such a user updates, since nothing else updates the copy the app's Codex keeps, and the mark is how the offer to update knows to give that line (D-455, every daemon reads the newest release's version from its domain, and a cloud session or a user's own computer says when its plugin is older). A chat the app opens from a link runs its commands in a sandbox the app's service controls, which refuses the install and refuses any request to leave the sandbox, and the app gives such a chat no setting a user could change, so a terminal is the one place such a user installs from without working through the app's plugin and settings pages.

**Why a decision.** It governs the install script, the start page's steps for Codex and the README's, and every later attempt to install for Codex from inside the app. It spans the script and the pages that describe it, so no comment at one of them could hold it.

**The maintainer's words.** Asked whether a user with only the Codex app should be given the one-line terminal install, using the copy of Codex inside the ChatGPT app, the maintainer said on 2026-12-22: "worth a try". On 2026-12-21, of the route through the app's settings: "I don't want an install path that makes the user navigate the settings".

**Rejected.**
- *Installing from a chat that a Codex link opens with the install prompt filled in, as Claude's desktop app installs from its Code tab (D-454, Claude's desktop app installs cogmer from a prompt that a start page's button fills in a new Code tab session).* The chat such a link opens refused to write outside its sandbox, and refused to ask to, whatever the prompt said.
- *Adding cogmer through the app's plugin page and its settings by hand.* It makes the user work through the app's settings, which the maintainer ruled out.
- *Naming the place the app keeps its Codex.* Nothing documents that place and an update may move it, so the script looks through the app each time it runs and uses a Codex only when it answers.
- *Telling a user of the Codex app alone to install Codex's command first.* The app carries a Codex, and installing a host for the user is what the install script does not do (D-425, the install script installs cogmer only through a host's own commands).

**Limits.** This covers the apps as they install on macOS only. It does not decide where a Codex user trusts cogmer's hooks, which Codex asks of the user however cogmer is installed, or whether the app's chats run a plugin's hooks.

**Revisit when** a link can open a Codex chat that may ask to run outside its sandbox, or the app puts its Codex where a terminal finds it by name.
