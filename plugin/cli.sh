#!/usr/bin/env bash
# What the slash commands invoke.
#
# A command cannot say `cogmer` and expect it to resolve: the program is unpacked into
# ~/.cogmer/bin, which is not on PATH, and §29 forbids modifying
# a shell profile to put it there. So commands go through here, which uses the same
# resolution the hooks use.
#
# Unlike the hook wrapper, this does NOT fail open. A hook that cannot find the
# binary must leave the session alone; a command a person typed must say why
# nothing happened, with the reason the unpacking recorded.
#
# It always exits 0, and everything it says goes to stdout. Claude Code abandons a
# command whose `!` line exits non-zero: no model turn runs, so the model never sees
# the explanation and the person sees only a failed shell line. Every message below
# is written to be read by the model and relayed, which needs the turn to run.
#
# A machine with no program of the plugin's version or newer, such as a cloud task's new
# sandbox or a machine where the plugin was installed inside a running session, has the
# program unpacked from the plugin first, in under a second, and the command then runs, so no
# command is typed twice (D-392, the plugin carries the program for each target, compressed,
# and its first hook unpacks the one for the machine; D-191).
set -u
. "$(dirname "$0")/hooks-handlers/common.sh"

# The binary reads the plugin's VERSION through this, to report whether the plugin,
# the binary and the running daemon agree.
export CLAUDE_PLUGIN_ROOT="${CLAUDE_PLUGIN_ROOT:-$(cd "$(dirname "$0")" && pwd)}"

# Which host this command was run from. Claude Code's commands call this script
# directly, and Codex's go through codex-cli.sh, which sets it first, so the host is
# declared by the entry point and not guessed from whatever the environment holds
# (D-203).
export COGMER_HOST="${COGMER_HOST:-claude}"

# restart_daemon stops whichever cogmer daemon holds this installation's addresses
# and starts one with the function the session-start hook uses, so the start is
# detached and logged the same way on every platform (D-195). It waits a few
# seconds for the daemon to answer, because "started" and "answering" are different
# facts and a person asking for a restart wants the second. COGMER_RESTART_WAIT is
# that wait in seconds, and exists so a test need not sit through it.
restart_daemon() {
  local bin="$1" addr="${COGMER_ADDR:-127.0.0.1:4782}" waited=0 limit="${COGMER_RESTART_WAIT:-5}"
  local state_file="${COGMER_HOME:-$HOME/.cogmer}/daemon-state" state when detail
  "$bin" stop --for-restart 2>&1
  start_daemon_if_needed
  while [ "$waited" -lt "$limit" ]; do
    if curl -s -m 1 "http://${addr}/healthz" > /dev/null 2>&1; then
      echo "The daemon was restarted and is answering on ${addr}, version $("$bin" version 2>/dev/null)."
      echo
      echo "Nothing that was captured is lost, because it is written to disk before it is"
      echo "shared. Connecting to colleagues again can take a few seconds more."
      return 0
    fi
    sleep 1
    waited=$((waited + 1))
  done
  echo "The daemon was started and is not answering on ${addr} yet."
  if [ -r "$state_file" ]; then
    IFS=$'\t' read -r state when detail < "$state_file"
    if { [ "$state" = blocked ] || [ "$state" = upgrade-failed ]; } && [ -n "$detail" ]; then
      echo
      echo "It recorded why: $detail"
    fi
  fi
  echo
  echo "~/.cogmer/daemon.log says what happened."
}

# A command the installed program does not know is answered with its usage and status 2. The
# program is unpacked from the plugin before any command runs, so a program older than the plugin
# remains only when the unpack failed, and the command then says why rather than passing on a usage
# the model would read as a fault (D-191).
older_than_plugin() {
  local have="$1" want
  want="$(tr -d "[:space:]" < "$CLAUDE_PLUGIN_ROOT/VERSION" 2>/dev/null)"
  [ -n "$have" ] && [ -n "$want" ] && [ "$have" != "$want" ] && version_newer "$want" "$have"
}

# run_command runs the command with the binary at $1 and prints what it says.
run_command() {
  local bin="$1" out status have
  shift
  if [ "${1:-}" = restart ]; then
    restart_daemon "$bin"
    return 0
  fi
  out="$(mktemp)"
  "$bin" "$@" > "$out" 2>&1
  status=$?
  if [ "$status" -eq 2 ] && have="$("$bin" version 2>/dev/null)" && older_than_plugin "$have"; then
    echo "This command needs a newer cogmer than the $have on this machine, and the newer program"
    echo "this plugin carries could not be unpacked: ${ct_unpack_failed:-the reason is in ~/.cogmer/install.log}."
  else
    cat "$out"
  fi
  rm -f "$out"
}

# A program unpacked here, rather than by a session-start hook, has no daemon of its version yet,
# as in a session whose plugin was installed after it began.
if unpack_program && [ -n "$ct_unpacked" ]; then
  start_daemon_if_needed
fi

if bin="$(cogmer_binary)"; then
  run_command "$bin" "$@"
  exit 0
fi

echo "cogmer's program is not on this machine, and the plugin's copy could not be unpacked:"
echo
echo "  ${ct_unpack_failed:-the reason is in ~/.cogmer/install.log}"
echo
echo "~/.cogmer/install.log says what happened."
exit 0
