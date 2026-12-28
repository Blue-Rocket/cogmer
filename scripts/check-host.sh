#!/usr/bin/env bash
# Runs cogmer's behavior checks against one published version of a host, installed for the
# run and removed after it, so that a change in the host is found before a user meets it.
#
#   scripts/check-host.sh claude [<version>]
#   scripts/check-host.sh codex [<version>]
#
# With no version it takes the newest one npm offers. The host's login is the one the
# account running this has, and each run spends a few model turns of it.
#
# It exits 0 when every check passed, 1 when a behavior check failed twice, and 2 when the
# checks could not run, which says nothing about the host. A first failure is tried once
# more, because several checks read what a model answered. scripts/check-new-hosts.sh
# runs it on a schedule.
set -u
host="${1:-}"
case "$host" in
  claude) package=@anthropic-ai/claude-code; deep=--deep ;;
  codex) package=@openai/codex; deep="" ;; # doctor has no compaction check for Codex
  *) echo "usage: scripts/check-host.sh claude|codex [<version>]" >&2; exit 2 ;;
esac
cd "$(dirname "$0")/.." || exit 2
version="${2:-$(npm view "$package" dist-tags.latest)}"
[ -n "$version" ] || { echo "check-host: npm named no version of $package" >&2; exit 2; }

# Not under /tmp, which Codex's sandbox may write and where Codex declines to make its
# helpers: B39 and B40 would then pass or fail for the wrong reason.
work=$(mktemp -d "$HOME/cogmer-check-host.XXXXXX") || exit 2
trap 'rm -rf "$work"' EXIT
mkdir "$work/host" "$work/state" || exit 2

go build -o "$work/cogmer" ./cmd/cogmer & build=$!
npm install --silent --no-fund --no-audit --prefix "$work/host" "$package@$version" >&2
installed=$?
wait "$build" && [ "$installed" -eq 0 ] ||
  { echo "check-host: could not build cogmer or install $package@$version" >&2; exit 2; }

export PATH="$work/host/node_modules/.bin:$PATH" COGMER_HOME="$work/state"
[ "$host" = codex ] && export COGMER_CODEX_BIN="$work/host/node_modules/.bin/codex"
# The version npm installed is the one to check, never one that replaced it while it ran.
export DISABLE_AUTOUPDATER=1

for attempt in 1 2; do
  echo "== $host $version, attempt $attempt"
  # shellcheck disable=SC2086 # deep is one flag or nothing
  timeout -k 10 300 "$work/cogmer" doctor --host "$host" $deep 2>&1 | tee "$work/out"
  status=${PIPESTATUS[0]}
  if [ "$status" -eq 0 ]; then
    echo "check-host: $host $version passed every check"
    exit 0
  fi
done
if grep -q '^  FAIL  ' "$work/out"; then
  echo "check-host: $host $version FAILED a behavior check twice: $(sed -n 's/^  FAIL  \(B[0-9]*\).*/\1/p' "$work/out" | tr '\n' ' ')" >&2
  exit 1
fi
echo "check-host: the checks could not run on $host $version (exit $status), which says nothing about the host" >&2
exit 2
