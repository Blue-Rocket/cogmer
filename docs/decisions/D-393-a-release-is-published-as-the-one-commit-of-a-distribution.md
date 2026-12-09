# D-393 — A release is published as the one commit of a distribution repository

**Date:** 2026-12-02 · **Status:** active · **Areas:** release

**Decision.** `scripts/publish.sh` makes, from a release commit and the builds `scripts/release.sh` made, one commit with no parent that holds the plugin with its builds, the marketplace manifests for Claude Code and Codex, the install script (D-427, the install script is published at the root of the distribution repository with each release), the license files and a short README naming the source commit, force-pushes it as the main branch of the repository that `plugin/distribution.txt` names, so that the branch holds that commit alone, and fetches it back and checks every build against the release commit's `plugin/checksums.txt`. The repository is `Blue-Rocket/cogmer-plugin`, which users add as their marketplace directly, and a user who added the source repository `Blue-Rocket/cogmer` removes that marketplace and adds this one. A host then fetches one release's files, 36 MB for 0.11 (`b95bd2c`), however many releases there have been, while the source repository keeps its history and no builds. Claude Code 2.1.328 updated a marketplace whose branch was force-pushed to an unrelated commit, and updated its plugin with it, which B37 (a marketplace follows a force-push to an unrelated commit) checks. A copy of the plugin installed from the source repository carries no builds, and names the distribution repository to the user when it finds no program to run (D-392, the plugin carries the program for each target, compressed, and its first hook unpacks the one for the machine).

**Rejected.**
- *An entry in the source repository's marketplace that names the distribution repository as the plugin's source, so that a user who added `Blue-Rocket/cogmer` follows releases unchanged.* No run has shown a Claude account's sync or Codex to follow such an entry, and the user ruled that users switch: "existing users can switch repository / marketplace, you can add the new repository".
- *Serving the programs as assets of the source repository's GitHub releases, at an address the plugin carries.* The plugin carries its programs (D-392), so nothing is fetched from a release host.
- *Committing the builds to the source repository.* Every release would add about 36 MB that every clone of the source fetches for good, which is the growth that once kept programs out of the plugin.
- *A distribution repository that keeps every release as history.* Any clone that is not shallow would fetch every release's builds, and no host needs an earlier release, since a plugin updates only when its version moves (D-120, the manifest version is the release version).

**Limits.** No run has shown that Codex's marketplace update, or a Claude account's plugin sync, follows such a force-push, and B37 runs only against Claude Code.

**Revisit when** B37 fails, or a host is seen to keep a marketplace at a commit its repository does not hold.
