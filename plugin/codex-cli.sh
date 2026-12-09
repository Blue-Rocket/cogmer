#!/usr/bin/env bash
# The skill supplies its installed path; room identity comes from Codex's tool
# environment, never from an id guessed by the model or saved for the machine.
export CLAUDE_PLUGIN_ROOT="$(cd "$(dirname "$0")" && pwd)"
export COGMER_HOST=codex
if [ -z "${CODEX_THREAD_ID:-}" ]; then
  echo "No Codex session was supplied. Run the cogmer skill inside the session you want to use."
  exit 0
fi
# A session whose cogmer hooks never ran, because the user has not trusted them in Codex, has no mark
# from its prompt hook, which runs before the model can run this command (D-433, a Codex command tells a
# session whose cogmer hooks have not run by a mark its prompt hook leaves). The command still runs,
# and the line says what is missing and how to put it right.
case "$CODEX_THREAD_ID" in
  *[!A-Za-z0-9_-]*) ;;
  *)
    if [ ! -e "${COGMER_HOME:-$HOME/.cogmer}/codex-hooks/$CODEX_THREAD_ID" ]; then
      echo "cogmer's hooks have not run in this Codex session, so nothing in it is captured or shared: run /hooks, trust cogmer's hooks, start a new session, and send \$cogmer start there."
      echo
    fi ;;
esac
exec bash "$CLAUDE_PLUGIN_ROOT/cli.sh" "$@"
