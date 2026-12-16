#!/usr/bin/env bash
# Publish a release commit's plugin to the staging repository, so that the release can be
# installed and tested as a user would install it before it reaches anybody.
#
# Usage: scripts/stage.sh [commit]                (default HEAD)
#        scripts/stage.sh --tree <dir> [commit]
#
# Run after scripts/release.sh and before scripts/publish.sh, from the release commit, with dist/
# built for it. A push stages only the head of origin's staging branch, where the release commit is
# made, so the plugin staged is built from the commit the staging servers run. It publishes with scripts/publish.sh to the staging repository's main, as the one
# commit that repository holds, and what it publishes differs from the release in three files:
# plugin/distribution.txt names the staging repository, plugin/service-domain.txt names cogmer's
# staging service, so a user the test makes belongs to the staging service (D-292, D-368), and
# install.sh names the staging repository and the staging service's start page, so its install
# line installs the staged plugin (D-427). --tree writes that commit into <dir> and pushes nothing.
#
# A candidate rebuilt after a failed test takes the next version: a plugin updates only when its
# version moves, and a program is replaced only by a newer one, so a rebuild under the same
# version never reaches a machine that installed the first.
set -euo pipefail
cd "$(dirname "$0")/.."

staging="Blue-Rocket/cogmer-staging"
staging_domain="cogmer.dev"
exec scripts/publish.sh --to "$staging" --domain "$staging_domain" --branch staging "$@"
