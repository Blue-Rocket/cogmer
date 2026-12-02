#!/usr/bin/env bash
# Shared by every entry point: the hooks, the installer, and the slash commands.
#
# One resolution rule, in one place. The slash commands used to invoke a bare
# `cogmer`, which resolves only if the person installed it themselves — and
# the installer puts it in ~/.cogmer/bin, which is on nobody's PATH. So every
# command failed for every installed user, while the hooks worked, because only
# the hooks knew where to look. Two rules meant one of them was wrong.

# The domain whose service this plugin's users belong to, from service-domain.txt beside
# release-url.txt, which a staging or operator's plugin changes (D-368, a user's identifier
# names the domain their passkey belongs to). A value already in the environment wins, as
# a hosted machine's operator or a test sets it. The program reads it only to make a new
# user; a user that exists keeps the domain its identifier names.
if [ -z "${COGMER_DOMAIN:-}" ]; then
  _ct_domain_file="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." 2>/dev/null && pwd)/service-domain.txt"
  if [ -r "$_ct_domain_file" ]; then
    COGMER_DOMAIN="$(tr -d '[:space:]' < "$_ct_domain_file")"
    export COGMER_DOMAIN
  fi
  unset _ct_domain_file
fi

# cogmer_binary prints the path to the binary, or fails.
#
# Searched in the order a person would expect to win: an explicit override, a
# binary they installed themselves, the plugin's own copy, then PATH.
cogmer_binary() {
  if [ -n "${COGMER_BIN:-}" ] && [ -x "$COGMER_BIN" ]; then
    printf '%s' "$COGMER_BIN"; return 0
  fi
  for candidate in \
    "${COGMER_HOME:-$HOME/.cogmer}/bin/cogmer" \
    "${CLAUDE_PLUGIN_ROOT:-}/bin/cogmer"
  do
    if [ -x "$candidate" ]; then printf '%s' "$candidate"; return 0; fi
  done
  if command -v cogmer > /dev/null 2>&1; then
    command -v cogmer; return 0
  fi
  return 1
}

# ct_state_dir creates the state directory with mode 0700 and tightens one that exists, so
# the databases and logs in it are not readable by other accounts whatever the umask is.
# The umask is set in a subshell, so the caller's files keep the mode they had.
ct_state_dir() {
  local d="${COGMER_HOME:-$HOME/.cogmer}"
  (umask 077; mkdir -p "$d") 2>/dev/null
  chmod 700 "$d" 2>/dev/null
}

# hook_for_session_in_no_room succeeds when a hook's payload comes from a session in
# no room and holds no cogmer command, so the hook can end without calling anything
# (D-284). Its arguments are the payload and then the hook's own arguments, such as
# `hook --host codex prompt`.
#
# Every doubt fails it, and failing it calls the daemon, which answers for a session
# in no room exactly as it did before this check: no directory of bound sessions yet,
# an argument list that is not a hook's, a host it does not know, no session
# identifier, an identifier holding anything but letters, digits, `-` and `_`, and any
# mention of a command. A command has to reach the daemon even from a session in no
# room, because the daemon records it so that the reply to it is never captured once
# the command has put the session in a room (D-209). The reverse error, answering "no
# room" for a session that is in one, would stop capture with nothing saying so.
hook_for_session_in_no_room() {
  local payload="$1" host=claude dir id
  shift
  [ "${1:-}" = hook ] || return 1
  shift
  if [ "${1:-}" = --host ]; then host="${2:-}"; fi
  dir="${COGMER_HOME:-$HOME/.cogmer}/bound-sessions"
  [ -d "$dir" ] || return 1
  case "$payload" in *'/cogmer:'*|*'$cogmer'*) return 1 ;; esac
  local re='"session_id"[[:space:]]*:[[:space:]]*"([A-Za-z0-9_-]+)"'
  [[ $payload =~ $re ]] || return 1
  id="${BASH_REMATCH[1]}"
  case "$host" in
    claude) ;;
    codex) id="codex_$id" ;;
    *) return 1 ;;
  esac
  [ ! -e "$dir/$id" ]
}

# cowork_cloud_without_value succeeds in a Cowork cloud session that holds no cloud value,
# where a daemon would speak for nobody and could join no room, so the session-start hook
# fetches and starts nothing (D-286). A value is the variable, or a cloud.value in a synced
# plugin folder of the name the daemon reads one from (D-279, a cloud session's daemon reads
# its cloud value from the plugin files it finds), and the file is never read here. Any doubt
# fails the check, which starts the daemon. COGMER_SYNCED_PLUGINS names another folder, for a
# test, as it does for the daemon. A task one of whose sessions is in a room, which its user
# approved with their passkey (D-386), starts the daemon, so that a woken task shares again.
cowork_cloud_without_value() {
  local root f name re='^cogmer-cloud-[0-9a-f]{8}(~g[0-9]+)?$'
  [ "${CLAUDE_CODE_ENTRYPOINT:-}" = remote_cowork ] || return 1
  [ -z "${COGMER_CLOUD_KEY:-}" ] || return 1
  for f in "${COGMER_HOME:-$HOME/.cogmer}"/bound-sessions/*; do
    [ -e "$f" ] && return 1
  done
  root="${COGMER_SYNCED_PLUGINS:-$HOME/.claude/plugins/synced}"
  for f in "$root"/*/cogmer-cloud-*/cloud.value; do
    [ -e "$f" ] || continue
    name="$(basename "$(dirname "$f")")"
    [[ $name =~ $re ]] && return 1
  done
  return 0
}

# ct_say appends one timestamped line to a log under the state directory.
#
# §3.1 requires failure to be silent TO THE PERSON AT THE KEYBOARD. It does not require silence
# to the log, and conflating the two is how a broken start became indistinguishable
# from a working one. Nothing here ever writes to stdout: stdout is injected into
# the user's turn, so a stray line there would corrupt every prompt.
ct_say() {
  local f
  f="${COGMER_HOME:-$HOME/.cogmer}/$1"; shift
  ct_state_dir
  (umask 077; printf '%s %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*" >> "$f") 2>/dev/null
}

# json_safe strips what would break a JSON string literal.
#
# These details are assembled from error text -- a path, an OS message -- and land
# in the one line of stdout a hook is allowed to write. A stray quote there does not
# produce a worse message, it produces malformed JSON, and §3.1 says a hook must
# never do that to a session.
json_safe() { printf '%s' "$*" | tr -d '\\"' | tr '\r\n\t' '   '; }

# start_daemon_if_needed starts the daemon unless it is already answering.
#
# Called from the session-start hook and again from the installer when it has just
# fetched the binary. Without the second call the first session installs and the
# SECOND one starts the daemon, because the hook looked for a binary that was still
# downloading — a two-session warm-up nobody would guess at.
start_daemon_if_needed() {
  local bin addr log
  if ! bin="$(cogmer_binary)"; then
    # Ordinary on a first session -- the binary is still downloading -- and a real
    # fault on any later one. install-state tells those apart (D-075); this records
    # that the start was attempted and found nothing, which is the half that used
    # to be missing.
    ct_say daemon.log "hook: no binary yet (searched COGMER_BIN, ${COGMER_HOME:-$HOME/.cogmer}/bin, plugin bin, PATH); not starting"
    return 0
  fi

  addr="${COGMER_ADDR:-127.0.0.1:4782}"
  if command -v curl > /dev/null 2>&1; then
    local health running want
    if health="$(curl -s -m 1 "http://${addr}/healthz" 2>/dev/null)"; then
      # Already running is the ordinary outcome, not an error. A daemon of another
      # version is the one exception: after an update it would keep the old code
      # serving until something else ended it. The daemon started below decides
      # whether to replace it, which it does only for an older one, detached like any start (D-158).
      running="$(printf '%s' "$health" | sed -n 's/.*"version":"\([^"]*\)".*/\1/p')"
      want="$("$bin" version 2>/dev/null)"
      if [ "$running" = "$want" ]; then
        return 0
      fi
      ct_say daemon.log "hook: the daemon on ${addr} runs ${running:-a version from before daemons reported one} and $bin is ${want:-unknown}; starting it to replace the running one"
    fi
  else
    # "curl said no" and "there is no curl" are not the same answer, and reading the
    # second as the first starts a daemon on every single session. Say which it was.
    ct_say daemon.log "hook: no curl, so whether a daemon already answers on ${addr} is unknown; starting one, which exits harmlessly if the port is already ours"
  fi

  log="${COGMER_HOME:-$HOME/.cogmer}/daemon.log"
  ct_state_dir
  (umask 077; : >> "$log") 2>/dev/null

  # Says a daemon is being started, so that a prompt hook that finds nothing listening in the next
  # few seconds keeps its prompt for it and does not lose it (D-294).
  touch "${COGMER_HOME:-$HOME/.cogmer}/daemon-starting" 2>/dev/null

  # Detached, so the daemon outlives the session that started it: a room may have
  # members in several sessions, and starting it repeatedly is worse than leaving
  # it running.
  #
  # Both branches are correct, and neither costs the daemon its GUI session --
  # which matters, because opening the room view and raising a notification are
  # the only two ways this design ever reaches a person (B23). macOS ships no
  # setsid at all, so it always takes the second branch; and a new POSIX session
  # was measured not to change anything anyway, since the Mach bootstrap
  # namespace is inherited separately. Do not collapse these to one branch on the
  # theory that setsid strands the daemon somewhere it cannot open a window. It
  # does not. That was tested, and the test that appeared to show otherwise was
  # measuring a `setsid` that did not exist.
  if command -v setsid > /dev/null 2>&1; then
    setsid nohup "$bin" daemon >> "$log" 2>&1 < /dev/null &
  else
    nohup "$bin" daemon >> "$log" 2>&1 < /dev/null &
  fi
  # Which binary, which branch, which process. All three were decided here and
  # recorded nowhere, so "the daemon is not running" had no next question.
  ct_say daemon.log "hook: starting $bin on ${addr} (pid $!)"
  disown 2>/dev/null
  return 0
}

# daemon_state prints "<state> <age-seconds> <detail>", mirroring install_state.
#
# Written by the daemon itself when it cannot bind. A busy port used to kill it
# silently: no daemon, no capture, no injection, and nothing anywhere saying why.
daemon_state() {
  local f line state when detail age
  f="${COGMER_HOME:-$HOME/.cogmer}/daemon-state"
  [ -f "$f" ] || { printf 'none 0 '; return 0; }
  IFS=$'\t' read -r state when detail < "$f" || { printf 'none 0 '; return 0; }
  age=$(( $(date +%s) - ${when:-0} ))
  printf '%s %s %s' "$state" "$age" "$detail"
}

# --- what the install is doing, as a fact rather than an inference ---
#
# Absence of the binary used to mean three different things, and every reader
# guessed the same one: never started, arriving now, or failed an hour ago and
# waiting out a cooldown. Telling a person "it may still be arriving" when nothing
# is arriving sends them to wait for something that will not happen (D-075).
#
# One file, three readers: the installer sets it and honors the cooldown, the
# command wrapper explains it, and the session-start hook passes it to the model so
# an answer to "why isn't this working" is true rather than invented.

install_state_file() { printf '%s' "${COGMER_HOME:-$HOME/.cogmer}/install-state"; }

# set_install_state <installing|failed> <detail>
set_install_state() {
  local f; f="$(install_state_file)"
  ct_state_dir
  (umask 077; printf '%s\t%s\t%s\n' "$1" "$(date +%s)" "${2:-}" > "$f") 2>/dev/null
}

clear_install_state() { rm -f "$(install_state_file)" 2>/dev/null; }

# The mark that says a first install has finished and the person has not been told. The
# installer writes the version into it, and the first hook that runs afterwards shows the person
# one line and removes it (D-282).
install_notice_file() { printf '%s' "${COGMER_HOME:-$HOME/.cogmer}/install-notice"; }

write_install_notice() {
  ct_state_dir
  (umask 077; printf '%s\n' "$1" > "$(install_notice_file)") 2>/dev/null
}

# install_state prints "<state> <age-seconds> <detail>".
#
# An `installing` mark older than staleAfter is reported as `stalled`: a crash
# between setting the mark and clearing it would otherwise leave the file saying
# a download is in progress forever, which is the one answer worse than silence.
install_state() {
  local f line state when detail age
  f="$(install_state_file)"
  [ -f "$f" ] || { printf 'none 0 '; return 0; }
  IFS=$'\t' read -r state when detail < "$f" || { printf 'none 0 '; return 0; }
  age=$(( $(date +%s) - ${when:-0} ))
  if [ "$state" = installing ] && [ "$age" -gt 300 ]; then state=stalled; fi
  printf '%s %s %s' "$state" "$age" "$detail"
}
