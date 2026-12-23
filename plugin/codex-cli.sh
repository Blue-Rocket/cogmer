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
      echo "cogmer's hooks have not run in this Codex session, so nothing in it is captured or shared: trust cogmer's hooks (in the ChatGPT or Codex app under Settings > Hooks, in the Codex CLI with /hooks), start a new session, and send \$cogmer start there."
      echo
    fi ;;
esac
# A command Codex ran inside its sandbox without the access cogmer asks for can neither write
# cogmer's state nor reach its program on this computer, so it does nothing and says to allow the
# request (D-457, a Codex command asks Codex each time for the access cogmer needs beyond the
# sandbox). Codex marks a command it sandboxes in its environment: with CODEX_SANDBOX on a Mac, and
# with CODEX_SANDBOX_NETWORK_DISABLED wherever the sandbox cuts the network (B38, Codex marks a
# command it runs in its sandbox in the command's environment). A sandbox that lets the command
# write the state directory and use the network, as one does once the user grants the access the
# skill asks for, is left to run it.
if [ -n "${CODEX_SANDBOX:-}" ] || [ "${CODEX_SANDBOX_NETWORK_DISABLED:-}" = 1 ]; then
  state="${COGMER_HOME:-$HOME/.cogmer}"
  writable=""
  if (umask 077; mkdir -p "$state") 2>/dev/null && check="$(mktemp "$state/.write-check.XXXXXX" 2>/dev/null)"; then
    rm -f "$check"
    writable=1
  fi
  if [ -z "$writable" ] || [ "${CODEX_SANDBOX_NETWORK_DISABLED:-}" = 1 ]; then
    echo "Codex ran this command inside its sandbox, where cogmer can neither write its own files nor reach its program on this computer, so nothing was done. Run it again and allow cogmer's request for access when Codex asks, or give this chat permissions that allow it, such as Approve for me or Full access."
    exit 0
  fi
fi
# The version of the plugin this command ran from is recorded, since Codex drops its trust in a
# plugin's hooks at every update: the status and the daemon's page compare it with the version
# each Codex hook's mark holds, and say so when no hook of this version has run. It runs no program.
v=""
if read -r v 2> /dev/null < "$CLAUDE_PLUGIN_ROOT/VERSION" && [ -n "$v" ] && [ -d "${COGMER_HOME:-$HOME/.cogmer}" ]; then
  printf '%s\n' "$v" > "${COGMER_HOME:-$HOME/.cogmer}/codex-installed" 2> /dev/null || true
fi
exec bash "$CLAUDE_PLUGIN_ROOT/cli.sh" "$@"
