# D-190 — The repository carries the marketplace manifest beside the plugin it lists

**Date:** 2026-09-22 · **Status:** active · **Areas:** release, commands

**Decision.** The distribution repository (D-393, a release is published as the one commit of a distribution repository) carries `.claude-plugin/marketplace.json` and `.agents/plugins/marketplace.json` beside the `plugin/` directory they list, so `/plugin marketplace add` and `/plugin install cogmer@blue-rocket` name one repository, and a user knows one name and not two. The source repository carries the same manifests, which `scripts/publish.sh` copies from the release commit.

**Rejected.**
- *A separate marketplace repository.* One more name for a user to know and one more thing to keep in step with every release, whose only entry would be a plugin that lives somewhere else.
