# D-427 — The install script is published at the root of the distribution repository with each release

**Date:** 2026-12-09 · **Status:** active · **Areas:** release

**Decision.** `scripts/publish.sh` writes `packaging/install.sh` (D-425, the install script installs cogmer only through a host's own plugin commands) as `install.sh` at the root of the one commit it publishes (D-393, a release is published as the one commit of a distribution repository), so a user installs from a terminal with `curl -fsSL https://raw.githubusercontent.com/Blue-Rocket/cogmer-plugin/main/install.sh | sh`. The script a user fetches then comes from the same commit as the plugin it installs, so it always installs the plugin published with it. `publish.sh` sets the script's `marketplace=` line to the repository it publishes to and its `start_page=` line to `https://<domain>/start` for the domain the published plugin's `service-domain.txt` names, so the staged script names `Blue-Rocket/cogmer-staging` and `https://cogmer.dev/start` (D-292, a release is tested from a staging repository first), while the source names the production repository and start page, and the released copy is the source unchanged. `publish.sh` checks the `install.sh` that a clone of the repository holds against the one it wrote, as it checks the builds. The maintainer chose this on 2026-12-09 from a list of options that held the alternatives below: "yes, go with option 2".

**Rejected.**
- *Serving the script from the source repository's main branch.* That branch changes before a release, so the script there can name a marketplace, a plugin or a step that the published plugin lacks.
- *Serving the script from cogmer's own site, at `cogmer.ai/install`.* The site's copy would be a second copy of the script, kept in step by hand with the plugin's install steps, while a terminal user is served as well by the copy in the release, which comes from the commit that holds the plugin and into which `publish.sh` writes the names of the repository it publishes to.
- *A redirect at `cogmer.ai/install` to the copy in the distribution repository.* It adds a route to each domain's site to shorten an address that no user has been seen held back by.

**Limits.** Nothing checks what the `raw.githubusercontent.com` address serves, since `publish.sh` checks a clone of the repository, and no run has fetched the script from that address.

**Revisit when** the length of the address is seen to keep users from installing with it, which would make the redirect worth its cost.
