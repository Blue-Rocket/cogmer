#!/usr/bin/env bash
# Publish a release commit's plugin, with the builds in dist/, as the one commit of a distribution
# repository.
#
# Usage: scripts/publish.sh [commit]                 (default HEAD)
#        scripts/publish.sh --where [commit]
#        scripts/publish.sh --tree <dir> [commit]
#        scripts/publish.sh --to <repository> --domain <domain> --branch <branch> [--tree <dir>] [commit]
#        scripts/publish.sh --builds <dir> ...
#
# A distribution repository holds only the latest release: its main branch is one commit whose tree
# is the plugin with its builds, beside the two marketplace manifests that list it and the install
# script, and each release replaces that commit (D-392, the plugin carries the program for each target, compressed,
# and its first hook unpacks the one for the machine). A user's Claude Code, Codex and Claude
# account then fetch one release's files and no history of builds.
#
# Everything published is read from the commit named: the plugin, the manifests, the hashes in
# plugin/checksums.txt that every build in dist/builds must match, and the repository named in
# plugin/distribution.txt. The install script, packaging/install.sh, is published as install.sh at
# the commit's root, naming the repository it is published to and the start page of the domain the
# plugin names, so that a user who pipes it to a shell installs the plugin beside it (D-427, the
# install script is published at the root of the distribution repository with each release).
# --to and --domain publish to another repository and write it and the domain into the plugin and
# the install script, which is how scripts/stage.sh publishes to the staging repository (D-292). --where prints the repository and the version and publishes nothing. --tree writes the
# commit into <dir>, a new repository, and pushes nothing. --builds takes the builds from a
# directory other than dist/builds, for a test.
#
# A push publishes only the commit at the head of origin's main, or of the branch --branch names,
# which is staging for scripts/stage.sh, read from origin itself so that a local branch that has
# not been pushed, or that is behind, cannot pass. main is what production runs and staging what
# staging runs, so a release is published only from the branch whose head the servers of the same
# environment build.
set -euo pipefail
cd "$(dirname "$0")/.."

where="" tree="" to="" domain="" branch=main builds=dist/builds
while [ $# -gt 0 ]; do
  case "$1" in
    --where) where=1; shift ;;
    --tree) tree="${2:?--tree takes a directory}"; shift 2 ;;
    --to) to="${2:?--to takes a repository}"; shift 2 ;;
    --domain) domain="${2:?--domain takes a domain}"; shift 2 ;;
    --branch) branch="${2:?--branch takes a branch}"; shift 2 ;;
    --builds) builds="${2:?--builds takes a directory}"; shift 2 ;;
    *) break ;;
  esac
done
commit="$(git rev-parse --verify "${1:-HEAD}^{commit}")"
if [ -z "$where" ] && [ -z "$tree" ]; then
  head="$(git ls-remote origin "refs/heads/$branch" | awk '{print $1}')"
  [ "$head" = "$commit" ] ||
    { echo "$commit is not the head of origin's $branch, which is ${head:-missing}; push it to $branch first" >&2; exit 1; }
fi
version="$(git show "$commit:plugin/VERSION" | tr -d '[:space:]')"
repo="${to:-$(git show "$commit:plugin/distribution.txt" | grep -v '^#' | head -1 | tr -d '[:space:]')}"
[[ "$repo" =~ ^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$ ]] || { echo "the distribution repository '$repo' is not owner/name" >&2; exit 1; }
if [ -n "$where" ]; then echo "$repo $version"; exit 0; fi
site="${domain:-$(git show "$commit:plugin/service-domain.txt" | grep -v '^#' | head -1 | tr -d '[:space:]')}"
[[ "$site" =~ ^[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)+$ ]] || { echo "the domain '$site' is not a domain name" >&2; exit 1; }

sha256() {
  if command -v shasum > /dev/null 2>&1; then
    shasum -a 256 "$1" | awk '{print $1}'
  else
    sha256sum "$1" | awk '{print $1}'
  fi
}

# The toolchain the commit's go.mod pins, which made every build scripts/release.sh writes, so that
# anyone who rebuilds from the commit gets the bytes the checksums authorize.
toolchain="$(git show "$commit:go.mod" | awk '$1 == "toolchain" {print $2}')"
[ -n "$toolchain" ] || { echo "go.mod at $commit pins no toolchain" >&2; exit 1; }

# check_builds <dir> checks every .gz line of the commit's checksums.txt against <dir>, which must
# hold each of them and nothing else, and checks that the pinned toolchain built each program.
check_builds() {
  local d="$1" sum name n=0 program built
  while read -r sum name; do
    case "$sum" in \#*|"") continue ;; esac
    case "$name" in *.gz) ;; *) continue ;; esac
    [ "$(sha256 "$d/$name" 2>/dev/null || true)" = "$sum" ] || { echo "  $name does not match its hash; rerun scripts/release.sh $version" >&2; return 1; }
    program="$(mktemp)"
    gzip -dc < "$d/$name" > "$program" 2>/dev/null || true
    built="$(go version "$program" 2>/dev/null | awk '{print $2}')"
    rm -f "$program"
    [ "$built" = "$toolchain" ] || { echo "  $name was built by ${built:-no Go toolchain go can name}, not the $toolchain go.mod pins; rerun scripts/release.sh $version" >&2; return 1; }
    n=$((n + 1))
  done < <(git show "$commit:plugin/checksums.txt")
  [ "$n" -eq 5 ] || { echo "  plugin/checksums.txt names $n builds, not five" >&2; return 1; }
  [ "$(find "$d" -maxdepth 1 -name '*.gz' | wc -l | tr -d ' ')" -eq 5 ] || { echo "  $d holds builds checksums.txt does not name" >&2; return 1; }
}

[ -d "$builds" ] || { echo "no $builds -- run scripts/release.sh $version first" >&2; exit 1; }
echo "checking $builds against plugin/checksums.txt at $(git rev-parse --short "$commit"):"
check_builds "$builds"
echo "  all five match"

work="${tree:-$(mktemp -d)}"
[ -n "$tree" ] || trap 'rm -rf "$work"' EXIT
mkdir -p "$work"
[ -z "$(ls -A "$work")" ] || { echo "$work is not empty" >&2; exit 1; }
git archive "$commit" plugin .claude-plugin .agents LICENSE NOTICE | tar -x -C "$work"
mkdir -p "$work/plugin/builds"
cp "$builds"/*.gz "$work/plugin/builds/"
if [ -n "$to" ]; then
  # The staging tree names its own repository, so a copy of it with no builds names the staging
  # repository to the tester, and its users belong to the domain given (D-368).
  { git show "$commit:plugin/distribution.txt" | grep '^#'; echo "$to"; } > "$work/plugin/distribution.txt"
  [ -n "$domain" ] && echo "$domain" > "$work/plugin/service-domain.txt"
fi
# The install script names the repository it is published to and its domain's start page, and the
# two lines that name them are each replaced whole.
git show "$commit:packaging/install.sh" |
  sed -e "s|^marketplace=.*|marketplace=${repo}|" -e "s|^start_page=.*|start_page=https://${site}/start|" > "$work/install.sh"
chmod 755 "$work/install.sh"
[ "$(grep -c -x -e "marketplace=${repo}" -e "start_page=https://${site}/start" "$work/install.sh")" -eq 2 ] ||
  { echo "packaging/install.sh at $commit has no single marketplace= and start_page= line to set" >&2; exit 1; }
cat > "$work/README.md" <<EOF
# cogmer plugin

This repository holds the cogmer plugin for Claude Code and Codex as released, version ${version},
with the program for each platform it runs on. It is replaced at each release.

The source, and how to install cogmer, are at https://github.com/Blue-Rocket/cogmer, and this
release was built from its commit ${commit}.

\`install.sh\` installs this release in Claude Code and in Codex, whichever are on your PATH:

    curl -fsSL https://raw.githubusercontent.com/${repo}/main/install.sh | sh
EOF
(
  cd "$work"
  git init -q -b main
  git add -A
  git -c user.name="${GIT_AUTHOR_NAME:-$(git -C "$OLDPWD" config user.name)}" \
      -c user.email="${GIT_AUTHOR_EMAIL:-$(git -C "$OLDPWD" config user.email)}" \
      commit -q -m "cogmer ${version}, built from Blue-Rocket/cogmer ${commit}"
)
published="$(git -C "$work" rev-parse HEAD)"
echo "the plugin for ${version} is $(du -sh "$work/plugin" | cut -f1), as commit ${published:0:12}"
if [ -n "$tree" ]; then echo "$published"; exit 0; fi

git -C "$work" push --force "git@github.com:${repo}.git" "main:refs/heads/main"

# What the repository serves is checked against the same hashes the plugin's hook will check, and
# its install script against the one written here. A
# push that succeeded while the repository serves something else is the one failure a user would
# meet and the maintainer would not.
echo "verifying what ${repo} serves:"
served="$(git ls-remote "https://github.com/${repo}.git" refs/heads/main | awk '{print $1}')"
[ "$served" = "$published" ] || { echo "  main is ${served:-nothing}, not ${published}" >&2; exit 1; }
fetched="$(mktemp -d)"
git clone -q --depth 1 "https://github.com/${repo}.git" "$fetched/repo"
check_builds "$fetched/repo/plugin/builds"
cmp -s "$fetched/repo/install.sh" "$work/install.sh" || { echo "  the install.sh it serves is not the one written for ${version}" >&2; exit 1; }
rm -rf "$fetched"
echo "published and verified ${version} as ${repo} ${published:0:12}"
