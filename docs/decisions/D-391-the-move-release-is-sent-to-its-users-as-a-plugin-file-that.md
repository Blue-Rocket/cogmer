# D-391 — The move release is sent to its users as a plugin file that carries its builds, and is published nowhere

**Date:** 2026-12-02 · **Status:** active · **Areas:** release, trust

**Decision.** The move release (D-372, an identity made from a recovery phrase runs only in the move release, which moves it to a passkey identity) reaches the users whose identity was made from a recovery phrase as one zip file that the maintainer sends each of them, and appears in no marketplace and on no release page, so that no other user installs it. The file holds the plugin with the program for each of the five targets in its `bin` folder, and a marketplace named `cogmer-move` for Claude Code and for Codex, which the user adds from the unzipped folder in place of the general plugin. The installer installs the build the plugin carries, checked against `plugin/checksums.txt` as a download is, so nothing is downloaded, and installs it over a newer program as well, stopping a newer daemon, since the general release does not run the user's identity. This is an exception to D-066 (the binary is fetched and verified, never shipped in the plugin) for the move release, whose branch, `move-release`, builds the file with `scripts/move-file.sh`, which runs `scripts/release.sh`.

**Rejected.**
- *Publishing the move release in the marketplace, or on the repository's release page.* The marketplace holds one version of the plugin, the general release's, and the release page is where the general plugin's installer looks, so either would offer every user a program that three installs need.
- *Having the move release's plugin download its program, as the general plugin does.* The program would have to be published somewhere its users can reach, which a file that carries it does not need.

**Limits.** The file carries a program for each of the five targets, of which an install uses one. A user who keeps the general plugin installed beside the move release has two plugins named cogmer, whose installers replace each other's program, so the note sent with the file says to remove the general plugin first.
