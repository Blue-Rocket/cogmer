#!/usr/bin/env bash
# Checks each new Claude Code and Codex release for the behaviors cogmer relies on
# (docs/relied-on-behaviors.md), for cron. Several of them fail silently in a user's
# session, so this is how the maintainer hears of a change first.
#
#   scripts/check-new-hosts.sh [claude] [codex]     both when neither is named
#
# The crontab line, for an account logged in to both hosts, with the folders of go, node
# and git in PATH, since cron gives a short one:
#
#   17 */6 * * * PATH=/usr/local/go/bin:/usr/local/bin:/usr/bin:/bin <clone>/scripts/check-new-hosts.sh
#
# It says nothing while all is well. A failure goes to the standard input of the command in
# COGMER_CHECK_ALERT, or, with none, to standard output, which cron mails where the machine
# can send mail.
#
# It checks the code of origin's main, which is what users run, from a copy of its own, and
# leaves the clone's branch and files alone. COGMER_CHECK_REF names another commit. A version
# that passed is not checked again until that code changes. One that failed is checked, and
# reported, once a day, and checks that could not run are tried at every run. Results and
# each host's last output are in ~/.local/state/cogmer-check.
set -u
[ $# -gt 0 ] || set -- claude codex
clone="$(cd "$(dirname "$0")/.." && pwd)" || exit 2
state="$HOME/.local/state/cogmer-check"
mkdir -p "$state" || exit 2
exec 9> "$state/lock"
flock -n 9 || exit 0 # an earlier run is still going

failed=0
alert() {
  failed=1
  local text="cogmer host check on $(hostname): $1"
  [ -n "${2:-}" ] && text="$text"$'\n\n'"$(tail -c 3000 "$2")"
  if [ -n "${COGMER_CHECK_ALERT:-}" ]; then
    printf '%s\n' "$text" | timeout 60 bash -c "$COGMER_CHECK_ALERT" > "$state/alert.log" 2>&1 && return
    echo "The alert command failed; its output is in $state/alert.log."
  fi
  printf '%s\n' "$text"
}

ref="${COGMER_CHECK_REF:-origin/main}"
if ! timeout 120 git -C "$clone" fetch --quiet origin > "$state/fetch.log" 2>&1; then
  alert "could not fetch cogmer's code, so nothing was checked" "$state/fetch.log"
  exit 1
fi
work=$(mktemp -d "$HOME/cogmer-check-source.XXXXXX") || exit 2
trap 'rm -rf "$work"' EXIT
if ! git -C "$clone" archive "$ref" | tar x -C "$work" || [ ! -x "$work/scripts/check-host.sh" ]; then
  alert "$ref does not hold scripts/check-host.sh, so nothing was checked"
  exit 1
fi
code=$(git -C "$clone" rev-parse "$ref:cmd/cogmer")

for host in "$@"; do
  case "$host" in
    claude) package=@anthropic-ai/claude-code ;;
    codex) package=@openai/codex ;;
    *) echo "usage: scripts/check-new-hosts.sh [claude] [codex]" >&2; exit 2 ;;
  esac
  log="$state/$host.log"
  version=$(timeout 60 npm view "$package" dist-tags.latest 2> "$log")
  if [ -z "$version" ]; then
    alert "npm named no version of $package" "$log"
    continue
  fi
  # The last result, as: version, code, status, time.
  read -r was_version was_code was_status was_time 2>/dev/null < "$state/$host.result" || was_status=""
  now=$(date +%s)
  if [ -n "$was_status" ] && [ "$was_version $was_code" = "$version $code" ]; then
    [ "$was_status" = 0 ] && continue
    [ "$was_status" = 1 ] && [ $((now - was_time)) -lt 85000 ] && continue
  fi
  timeout -k 30 1200 "$work/scripts/check-host.sh" "$host" "$version" > "$log" 2>&1 9>&-
  status=$?
  echo "$version $code $status $now" > "$state/$host.result"
  case "$status" in
    0) ;;
    1) alert "$host $version changed a behavior cogmer relies on" "$log" ;;
    *) alert "the checks could not run on $host $version, which says nothing about it" "$log" ;;
  esac
done
exit "$failed"
