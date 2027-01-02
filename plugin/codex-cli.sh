#!/usr/bin/env bash
# How cogmer's tool in Codex runs a command. Codex starts cogmer's MCP server, which the plugin's
# manifest declares, outside the sandbox its model's shell runs in, and the server runs this script for
# each call of its tool, with the session Codex named in the call as CODEX_THREAD_ID (D-525, a Codex
# command runs as the tool of an MCP server the plugin declares). The model never names the session.
export CLAUDE_PLUGIN_ROOT="$(cd "$(dirname "$0")" && pwd)"
export COGMER_HOST=codex
if [ -z "${CODEX_THREAD_ID:-}" ]; then
  echo "No Codex session was supplied. Ask for the cogmer command in the Codex session you want to use."
  exit 0
fi
# The model's shell in Codex's sandbox cannot write cogmer's state directory, and a command that cannot
# write it can do nothing of use, so it says where cogmer's commands run and runs nothing. A chat whose
# shell can write the directory runs the command as any host does, since nothing then keeps the
# model's shell from the directory in any case.
state="${COGMER_HOME:-$HOME/.cogmer}"
if ! { (umask 077; mkdir -p "$state") 2>/dev/null && check="$(mktemp "$state/.write-check.XXXXXX" 2>/dev/null)"; }; then
  echo "Nothing was done: this ran in Codex's shell, which cannot reach cogmer. cogmer's commands run through its cogmer tool, which Codex starts with each session: if this chat has no cogmer tool, start a new Codex session, and if the tool is still missing, reinstall cogmer."
  exit 0
fi
rm -f "$check"
# A session whose cogmer hooks never ran, because the user has not trusted them in Codex, has no mark
# from its prompt hook, which runs before the model can run this command (D-433, a Codex command tells a
# session whose cogmer hooks have not run by a mark its prompt hook leaves). The command still runs,
# and the line says what is missing and how to put it right.
case "$CODEX_THREAD_ID" in
  *[!A-Za-z0-9_-]*) ;;
  *)
    if [ ! -e "$state/codex-hooks/$CODEX_THREAD_ID" ]; then
      echo "cogmer's hooks have not run in this Codex session, so nothing in it is captured or shared: trust cogmer's hooks (in the ChatGPT or Codex app under Settings > Hooks, in the Codex CLI with /hooks), start a new session, and send \$cogmer start there."
      echo
    fi ;;
esac
# The version of the plugin this command ran from is recorded, since Codex drops its trust in a
# plugin's hooks at every update: the status and the daemon's page compare it with the version
# each Codex hook's mark holds, and say so when no hook of this version has run. It runs no program.
v=""
if read -r v 2> /dev/null < "$CLAUDE_PLUGIN_ROOT/VERSION" && [ -n "$v" ]; then
  printf '%s\n' "$v" > "$state/codex-installed" 2> /dev/null || true
fi
# A command cogmer's tool runs starts the daemon when none answers, as a command a user types does
# (D-522, a typed command that finds no daemon starts one and waits for it to hear the command), since
# a session whose hooks have not run, or whose daemon was stopped, would otherwise meet a command that
# tells the user to start cogmer when the tool could. Stopping and restarting start nothing first.
if [ -n "${COGMER_VIA_MCP:-}" ]; then
  case "${1:-}" in
    stop | restart) ;;
    *)
      addr="${COGMER_ADDR:-127.0.0.1:4782}"
      if ! curl -s -m 1 "http://${addr}/healthz" > /dev/null 2>&1; then
        . "$CLAUDE_PLUGIN_ROOT/hooks-handlers/common.sh"
        unpack_program > /dev/null 2>&1
        start_daemon_if_needed > /dev/null 2>&1
        waited=0
        while [ "$waited" -lt "${COGMER_START_WAIT:-10}" ] && ! curl -s -m 1 "http://${addr}/healthz" > /dev/null 2>&1; do
          sleep 0.5
          waited=$((waited + 1))
        done
      fi ;;
  esac
fi
exec bash "$CLAUDE_PLUGIN_ROOT/cli.sh" "$@"
