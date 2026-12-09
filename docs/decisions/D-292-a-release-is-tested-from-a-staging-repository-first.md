# D-292 — A release is tested from a staging repository first

**Date:** 2026-11-20 · **Status:** active · **Areas:** release

**Decision.** Before a release is published to the distribution repository (D-393, a release is published as the one commit of a distribution repository), `scripts/stage.sh` publishes it with `scripts/publish.sh` as the one commit of `Blue-Rocket/cogmer-staging`, with three files changed: `plugin/distribution.txt` names the staging repository, `plugin/service-domain.txt` names `cogmer.dev`, the domain of cogmer's staging service (D-368, a user's identifier names the domain their passkey belongs to), and `install.sh` names the staging repository and `https://cogmer.dev/start` (D-427, the install script is published at the root of the distribution repository with each release). The release is installed from that repository as `README.md` says for the distribution repository. claude.ai reads a marketplace only from its repository's default branch, so a release can be installed in a Cowork cloud session as a user installs it only from the default branch of some repository. The staged plugin carries the release's builds, so what the test runs is the program that is released. A candidate rebuilt after a failed test takes the next version, because a plugin updates only when its version moves (D-120, the manifest version is the release version) and a program gives way only to a newer one (D-215, the installer and the daemon replace a program only with a newer version).

**Rejected.**
- *A second plugin in the `blue-rocket` marketplace that names the release branch.* It needs a name other than `cogmer`, so its commands take another prefix (D-118, the plugin manifest name is the command namespace) and do not match `README.md`, and every user of the marketplace sees it.
- *Testing from the distribution repository.* Every candidate that failed its test would reach users who installed from it.

**Limits.** Only a person testing a release adds the staging repository, so it is not the second name a user has to know that D-190 (the repository carries the marketplace manifest beside the plugin it lists) rejects. The staging repository is public, because claude.ai and the hosts fetch a marketplace without credentials. A user the test makes belongs to `cogmer.dev` until the tester removes the staging marketplace and adds the distribution repository.

**Revisit when** claude.ai can add a marketplace from a branch other than the repository's default.
