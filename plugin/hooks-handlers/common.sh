#!/usr/bin/env bash
# Shared by every entry point: the hooks and the slash commands.
#
# One resolution rule, in one place. The slash commands used to invoke a bare
# `cogmer`, which resolves only if the person installed it themselves — and
# the plugin's program is unpacked into ~/.cogmer/bin, which is on nobody's PATH. So every
# command failed for every installed user, while the hooks worked, because only
# the hooks knew where to look. Two rules meant one of them was wrong.

# The domain whose service this plugin's users belong to, from service-domain.txt beside
# distribution.txt, which a staging or operator's plugin changes (D-368, a user's identifier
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

# The repository this plugin is published from, from distribution.txt, which the daemon's
# machines page gives in the line that installs cogmer on another computer until the daemon has read
# the distribution its user's domain publishes (D-437, the machines page gives the line that
# installs the plugin from its own distribution repository), and from which the daemon offers to
# update this copy. A value already in the environment wins, as a test sets it.
if [ -z "${COGMER_DISTRIBUTION:-}" ]; then
  _ct_dist_file="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." 2>/dev/null && pwd)/distribution.txt"
  if [ -r "$_ct_dist_file" ]; then
    COGMER_DISTRIBUTION="$(grep -v '^#' "$_ct_dist_file" | head -1 | tr -d '[:space:]')"
    export COGMER_DISTRIBUTION
  fi
  unset _ct_dist_file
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
#
# A session with a file in waiting-sessions/ asked, with an invitation link, to join a
# room once its user is let in, and joins at its first prompt after that, so its hooks
# call the daemon too (D-466, a session whose user sent the join with an invitation before being let in joins the room once let in).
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
  [ ! -e "$dir/$id" ] && [ ! -e "${COGMER_HOME:-$HOME/.cogmer}/waiting-sessions/$id" ]
}

# codex_hook_mark records that a hook of the Codex session named in the payload ran, as a file named
# for the session under codex-hooks/ in the state directory, which a Codex command reads to tell a
# session whose hooks Codex has not run, because the user has not trusted them (D-433, a Codex command
# tells a session whose cogmer hooks have not run by a mark its prompt hook leaves). The file holds the
# version of the plugin the hook ran from, which the status and the daemon's page compare with the
# version a Codex command last ran from, since Codex drops its trust at every update. The
# session's identifier is the one Codex names in a call of cogmer's tool, which the tool gives its
# command as CODEX_THREAD_ID (B53, Codex names the session and turn of an MCP tool call). A payload with no
# identifier of letters, digits, `-` and `_` leaves no mark. It runs no program but mkdir, once.
codex_hook_mark() {
  local re='"session_id"[[:space:]]*:[[:space:]]*"([A-Za-z0-9_-]+)"' dir v=""
  [[ $1 =~ $re ]] || return 0
  dir="${COGMER_HOME:-$HOME/.cogmer}/codex-hooks"
  [ -d "$dir" ] || { ct_state_dir; (umask 077; mkdir -p "$dir") 2> /dev/null; }
  read -r v 2> /dev/null < "${BASH_SOURCE[0]%/*}/../VERSION" || true
  printf '%s\n' "$v" > "$dir/${BASH_REMATCH[1]}" 2> /dev/null
  return 0
}

# cowork_cloud_in_no_room succeeds in a Cowork cloud session none of whose sandbox's sessions is
# in a room, where a daemon would speak for nobody until a command the user types asks for it, so
# the session-start hook fetches and starts nothing (D-286, a Cowork cloud session in no room starts nothing unless its user's approval is under way). Any doubt fails the check, which starts the daemon. A task one of
# whose sessions is in a room, which its user approved with their passkey (D-386, a cloud task is
# certified by one passkey assertion that also approves it for its first room), starts the daemon,
# so that a woken task shares again.
#
# A sandbox whose user asked, with a command, for an approval that has not yet completed starts the
# daemon too, so that the session woken by the user's message serves the page where they approve it
# (D-286). The daemon keeps that request in task.json as an intent with neither "done" nor "failed",
# and any doubt here starts the daemon.
cowork_cloud_in_no_room() {
  local f task text
  [ "${CLAUDE_CODE_ENTRYPOINT:-}" = remote_cowork ] || return 1
  for f in "${COGMER_HOME:-$HOME/.cogmer}"/bound-sessions/*; do
    [ -e "$f" ] && return 1
  done
  task="${COGMER_HOME:-$HOME/.cogmer}/task.json"
  if [ -e "$task" ]; then
    text="$(cat "$task" 2> /dev/null)" || return 1
    case "$text" in
      *'"intent":'*)
        case "$text" in *'"done":'*|*'"failed":'*) ;; *) return 1 ;; esac ;;
    esac
  fi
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
# Called from the session-start hook once the program is unpacked, and from a command that
# had to unpack it, since a plugin installed inside a running session never runs its
# session-start hook.
start_daemon_if_needed() {
  local bin addr log
  if ! bin="$(cogmer_binary)"; then
    # The program is unpacked before this runs, so finding none means the unpack failed, and
    # the unpack's own line in install.log says why. This records that the start was attempted.
    ct_say daemon.log "hook: no binary (searched COGMER_BIN, ${COGMER_HOME:-$HOME/.cogmer}/bin, plugin bin, PATH); not starting"
    return 0
  fi

  addr="${COGMER_ADDR:-127.0.0.1:4782}"
  if command -v curl > /dev/null 2>&1; then
    local running want
    # The answer is kept in ct_health, and ct_health_answered says whether there was one, so that the
    # session-start hook asks the daemon once.
    if ct_health="$(curl -s -m 1 "http://${addr}/healthz" 2>/dev/null)"; then
      ct_health_answered=1
      # Already running is the ordinary outcome, not an error. A daemon of another
      # version is the one exception: after an update it would keep the old code
      # serving until something else ended it. The daemon started below decides
      # whether to replace it, which it does only for an older one, detached like any start (D-158).
      running="$(printf '%s' "$ct_health" | sed -n 's/.*"version":"\([^"]*\)".*/\1/p')"
      # A program that does not say its version within the second leaves the daemon that answers
      # in place, since nothing says it is older.
      if ! program_version "$bin"; then
        ct_say daemon.log "hook: $bin did not say its version within a second; leaving the daemon on ${addr} that runs ${running:-a version from before daemons reported one}"
        return 0
      fi
      want="$ct_version"
      if [ "$running" = "$want" ]; then
        return 0
      fi
      ct_say daemon.log "hook: the daemon on ${addr} runs ${running:-a version from before daemons reported one} and $bin is ${want:-unknown}; starting it to replace the running one"
    else
      ct_health_answered=0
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

# version_older succeeds when the dotted numbers $1 are an older version than the dotted numbers $2,
# and fails for anything else, an empty or malformed version included.
version_older() {
  local a="$1" b="$2" x y
  case "$a" in ''|*[!0-9.]*) return 1 ;; esac
  case "$b" in ''|*[!0-9.]*) return 1 ;; esac
  while [ -n "$a" ] || [ -n "$b" ]; do
    x="${a%%.*}" y="${b%%.*}"
    if [ "$a" = "$x" ]; then a=""; else a="${a#*.}"; fi
    if [ "$b" = "$y" ]; then b=""; else b="${b#*.}"; fi
    x=$((10#${x:-0})) y=$((10#${y:-0}))
    [ "$x" -lt "$y" ] && return 0
    [ "$x" -gt "$y" ] && return 1
  done
  return 1
}

# session_in_room succeeds when the session the hook payload $1 names, for host $2, is in a room: its
# file is in bound-sessions. Every doubt fails it.
session_in_room() {
  local payload="$1" host="${2:-claude}" id
  local re='"session_id"[[:space:]]*:[[:space:]]*"([A-Za-z0-9_-]+)"'
  [[ $payload =~ $re ]] || return 1
  id="${BASH_REMATCH[1]}"
  [ "$host" = codex ] && id="codex_$id"
  [ -e "${COGMER_HOME:-$HOME/.cogmer}/bound-sessions/$id" ]
}

# plugin_too_old succeeds when the state directory's plugin-minimum, which the daemon keeps as the
# oldest plugin its program or its domain serves, names a version newer than this plugin's own (D-504,
# a program or a domain names the oldest plugin it serves, and a session whose plugin is older says so
# when it starts). With no such file, as whenever every plugin is served, it reads one missing file.
plugin_too_old() {
  local min have
  min="$(head -1 "${COGMER_HOME:-$HOME/.cogmer}/plugin-minimum" 2>/dev/null | tr -d '[:space:]')"
  [ -n "$min" ] || return 1
  have="$(tr -d '[:space:]' < "$(dirname "${BASH_SOURCE[0]}")/../VERSION" 2>/dev/null)"
  version_older "$have" "$min"
}

# bounded_line runs a program and prints the first line it wrote when it ends within a second
# with success, and otherwise prints nothing. A program still running after the second is ended,
# and bounded_line then fails, so that a caller runs nothing more that could wait. A hook's requests
# to the daemon wait at most a second (curl -m 1), and a program a hook runs for a line waits no
# longer, so a program that hangs or is slow costs a session start at most a second and shows
# nothing (D-150, the session-start hook starts the daemon, and never delays the session). The
# program reads no input, and nothing it writes reaches the hook's own output.
bounded_line() {
  local late=0
  {
    local out pid killer
    out="$(mktemp "${TMPDIR:-/tmp}/cogmer-line.XXXXXX")" || return 0
    "$@" > "$out" < /dev/null &
    pid=$!
    # The killer marks the second as over before it ends the program, so that a killer still
    # running when the program ends, as on a loaded machine, is not taken for one that never fired.
    ( sleep 1; : > "$out.late"; kill "$pid" ) > /dev/null 2>&1 &
    killer=$!
    if wait "$pid"; then
      head -1 "$out"
    fi
    kill "$killer"
    [ -e "$out.late" ] && late=1
    rm -f "$out" "$out.late"
  } 2> /dev/null
  return "$late"
}

# program_version sets ct_version to the version the program at $1 says it is, and fails when the
# program is still running after bounded_line's second, so that no session start, prompt or command
# waits on a program that hangs (D-150, the session-start hook starts the daemon, and never delays the
# session). The answer is kept for that path, so one hook asks one program once.
program_version() {
  if [ "${_ct_version_of:-}" = "$1" ]; then
    ct_version="$_ct_version"
    return "$_ct_version_late"
  fi
  local late=0
  ct_version="$(bounded_line "$1" version)" || late=1
  _ct_version_of="$1" _ct_version="$ct_version" _ct_version_late="$late"
  return "$late"
}

# daemon_state prints "<state> <age-seconds> <detail>".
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

# user_identity_here succeeds when identity.json names this machine's user and the chain that ties
# the machine to them, which is what the program counts as an identity, read in the shell with no
# program run, so that a session start spends no more than reading one small file on it. A file
# that is missing or unreadable fails it.
user_identity_here() {
  local f="${COGMER_HOME:-$HOME/.cogmer}/identity.json" text
  local user_re='"user"[[:space:]]*:[[:space:]]*"[^"]+"' chain_re='"chain"[[:space:]]*:[[:space:]]*[{]'
  [ -r "$f" ] || return 1
  text="$(< "$f")" 2> /dev/null || return 1
  [[ $text =~ $user_re ]] && [[ $text =~ $chain_re ]]
}

# The mark that says a first install has finished and the person has not been told. The
# unpacking writes the version into it, and the first hook that runs afterwards shows the person
# one line and removes it (D-282).
install_notice_file() { printf '%s' "${COGMER_HOME:-$HOME/.cogmer}/install-notice"; }

# install_notice_due is whether a first install's line waits to be shown here: the mark is there,
# and the session is not the install script's `claude -p`, which shows no hook's line and so sets
# COGMER_KEEP_INSTALL_NOTICE to leave the mark for the next session (D-425).
install_notice_due() { [ -z "${COGMER_KEEP_INSTALL_NOTICE:-}" ] && [ -f "$(install_notice_file)" ]; }

write_install_notice() {
  ct_state_dir
  (umask 077; printf '%s\n' "$1" > "$(install_notice_file)") 2>/dev/null
}

# version_newer A B succeeds when version A is newer than version B. Each is dotted numbers,
# compared number by number, so 0.10.2 is newer than 0.9.1, and a missing number is zero. A
# version that is not dotted numbers of up to nine digits, without leading zeros, such as dev, is
# neither newer nor older than anything, and is replaced when it differs.
version_newer() {
  local num='(0|[1-9][0-9]{0,8})'
  [[ "$1" =~ ^$num(\.$num)*$ && "$2" =~ ^$num(\.$num)*$ ]] || return 1
  local -a a b
  local IFS=. i x y
  read -r -a a <<< "$1"
  read -r -a b <<< "$2"
  for ((i = 0; i < ${#a[@]} || i < ${#b[@]}; i++)); do
    x=$((10#${a[i]:-0}))
    y=$((10#${b[i]:-0}))
    ((x > y)) && return 0
    ((x < y)) && return 1
  done
  return 1
}

# sha256_of prints the SHA-256 of a file, with whichever of the two common tools the machine
# has: sha256sum on Linux and in Git for Windows, and shasum on macOS. sha256sum is tried first,
# since shasum is a Perl script that made an unpack of an 18MB program half as long again on Linux.
sha256_of() {
  local got
  got="$(sha256sum "$1" 2>/dev/null | awk '{print $1}')"
  [ -z "$got" ] && got="$(shasum -a 256 "$1" 2>/dev/null | awk '{print $1}')"
  printf '%s' "$got"
}

# unpack_program puts the program this plugin carries on the machine, and succeeds when a program
# of the plugin's version or a newer one is there afterwards (D-392, the plugin carries the
# program for each target, compressed, and its first hook unpacks the one for the machine).
#
# The plugin holds builds/cogmer_<os>_<arch>.gz for each of the five targets, and checksums.txt
# holds the SHA-256 of each compressed file and of each program. The compressed file is checked
# before gzip reads it and the program after, and only a program that matches is moved into
# ~/.cogmer/bin, outside the plugin directory, where every host's copy of the plugin finds it.
# A program already there of the plugin's version or newer is left alone, so two copies of the
# plugin of different versions leave the newest in place (D-215, a program is replaced only by a
# newer version).
#
# Two sessions that start at once each write a file of their own in the same directory and rename
# it over the program, so neither reads the other's half-written file and either result is the
# same program. It writes nothing to stdout, which a hook would put in the user's turn. It sets
# ct_unpacked when it put a program in place. On failure it sets ct_unpack_failed to the reason,
# logs it to install.log, and returns 1.
#
# COGMER_BIN names a program the caller chose, such as a maintainer's build or a test's stand-in,
# and nothing is unpacked while it names one.
unpack_program() {
  ct_unpack_failed="" ct_unpacked=""
  if [ -n "${COGMER_BIN:-}" ] && [ -x "$COGMER_BIN" ]; then return 0; fi
  local root home_dir bin_dir target want installed os arch name gz want_gz want_raw tmp got
  root="${CLAUDE_PLUGIN_ROOT:-$(cd "$(dirname "${BASH_SOURCE[0]}")/.." 2>/dev/null && pwd)}"
  home_dir="${COGMER_HOME:-$HOME/.cogmer}"
  bin_dir="$home_dir/bin"
  target="$bin_dir/cogmer"
  want="$(tr -d '[:space:]' < "$root/VERSION" 2>/dev/null)"
  installed=""
  if [ -x "$target" ]; then
    # A program that does not say its version within the second is kept, since nothing says this
    # plugin's is newer, and a later hook asks again.
    if ! program_version "$target"; then
      ct_say install.log "keeping $target: it did not say its version within a second"
      return 0
    fi
    installed="$ct_version"
  fi
  if [ -n "$installed" ] && { [ "$installed" = "$want" ] || version_newer "$installed" "$want"; }; then
    [ "$installed" != "$want" ] && ct_say install.log "keeping $installed: this plugin carries ${want:-no version}, which is older"
    return 0
  fi
  [ -n "$want" ] || { _unpack_fail "the plugin names no version"; return 1; }
  case "$(uname -s)" in
    Darwin) os=darwin ;;
    Linux)  os=linux ;;
    MINGW*|MSYS*|CYGWIN*) os=windows ;;
    *) _unpack_fail "cogmer has no build for the operating system $(uname -s)"; return 1 ;;
  esac
  case "$(uname -m)" in
    arm64|aarch64) arch=arm64 ;;
    x86_64|amd64)  arch=amd64 ;;
    *) _unpack_fail "cogmer has no build for the processor $(uname -m)"; return 1 ;;
  esac
  name="cogmer_${os}_${arch}"
  [ "$os" = windows ] && name="$name.exe"
  gz="$root/builds/$name.gz"
  if [ ! -r "$gz" ]; then
    _unpack_fail "this copy of the cogmer plugin carries no program for $os/$arch; install cogmer from the $(_unpack_distribution "$root") marketplace"
    return 1
  fi
  want_gz="$(awk -v n="$name.gz" '$2 == n {print $1; exit}' "$root/checksums.txt" 2>/dev/null)"
  want_raw="$(awk -v n="$name" '$2 == n {print $1; exit}' "$root/checksums.txt" 2>/dev/null)"
  if [ -z "$want_gz" ] || [ -z "$want_raw" ]; then
    _unpack_fail "the plugin's checksums.txt lists no hash for $name"
    return 1
  fi
  command -v gzip > /dev/null 2>&1 || { _unpack_fail "this machine has no gzip, which unpacks the program"; return 1; }
  ct_state_dir
  if ! (umask 077; mkdir -p "$bin_dir") 2>/dev/null; then
    _unpack_fail "cannot create $bin_dir"
    return 1
  fi
  # A file left by an unpack that was killed halfway is removed once it is old enough that no
  # unpack still running can own it.
  find "$bin_dir" -maxdepth 1 -name '.unpack.*' -mmin +10 -exec rm -f {} + 2> /dev/null
  got="$(sha256_of "$gz")"
  if [ "$got" != "$want_gz" ]; then
    _unpack_fail "the plugin's $name.gz hashed ${got:-nothing}, not $want_gz, so the plugin's copy is damaged; reinstall the plugin"
    return 1
  fi
  tmp="$(mktemp "$bin_dir/.unpack.XXXXXX" 2>/dev/null)" || { _unpack_fail "cannot write in $bin_dir"; return 1; }
  if ! gzip -dc < "$gz" > "$tmp" 2>/dev/null; then
    rm -f "$tmp"
    _unpack_fail "gzip could not unpack $name.gz"
    return 1
  fi
  got="$(sha256_of "$tmp")"
  if [ "$got" != "$want_raw" ]; then
    rm -f "$tmp"
    _unpack_fail "the program unpacked from $name.gz hashed ${got:-nothing}, not $want_raw; it was deleted and not run"
    return 1
  fi
  chmod 755 "$tmp" 2>/dev/null
  if ! mv -f "$tmp" "$target" 2>/dev/null; then
    rm -f "$tmp"
    # Windows refuses to replace a program that is running, which another session's unpack of the
    # same version may have started already.
    if [ "$(bounded_line "$target" version)" = "$want" ]; then return 0; fi
    _unpack_fail "cannot put the program at $target"
    return 1
  fi
  ct_unpacked=1
  _ct_version_of="$target" _ct_version="$want" _ct_version_late=0
  ct_say install.log "unpacked $want for $os/$arch${installed:+ over $installed}"
  [ -z "$installed" ] && write_install_notice "$want"
  return 0
}

_unpack_fail() {
  ct_unpack_failed="$*"
  ct_say install.log "FAILED: $*"
}

# _unpack_distribution is the repository the released plugin is published from, as the plugin at
# root names it, which a copy of the plugin without builds, such as the source repository's, names
# for the user.
_unpack_distribution() {
  grep -v '^#' "$1/distribution.txt" 2>/dev/null | head -1 | tr -d '[:space:]'
}
