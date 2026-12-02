# D-067 — The release host is data, committed with the checksums, and publishing verifies what it serves

**Date:** 2026-09-18 · **Status:** active · **Areas:** release

**Decision.** The repository a release is published to is the file `plugin/distribution.txt`, committed with `plugin/checksums.txt` and `plugin/VERSION`. `scripts/release.sh` builds and hashes and knows no repository, and `scripts/publish.sh` reads the repository from the commit it is given, publishes there (D-393, a release is published as the one commit of a distribution repository), and fetches what the repository serves back to check every build against the commit's hashes. Moving the repository is then one commit and no change to a script, a publish that succeeded while the repository serves something else fails at the maintainer and not at a user, and the plugin names the repository to a user whose copy carries no builds.

**Rejected.**
- *A repository written into the scripts.* `scripts/stage.sh` publishes the same commit to the staging repository (D-292, a release is tested from a staging repository first), and a name in the scripts would differ from the one the plugin tells a user.
