#!/usr/bin/env bash
# Starts cogmer's MCP server for Codex, which the plugin's manifest declares and Codex starts with the
# plugin's folder as its working folder (D-525, a Codex command runs as the tool of an MCP server the
# plugin declares). Standard output is the protocol's channel, so nothing else is written to it.
#
# A server that fails to start puts a warning in front of the user at the start of every session, so
# where the program cannot be found or unpacked, or is older than the plugin and may not know the
# server, this script serves the protocol itself, with the one tool answering each call with a line
# that says why nothing was done (§3.1, first, do no harm).
export CLAUDE_PLUGIN_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
. "$CLAUDE_PLUGIN_ROOT/hooks-handlers/common.sh"
unpack_program > /dev/null 2>&1 < /dev/null
want="$(tr -d '[:space:]' < "$CLAUDE_PLUGIN_ROOT/VERSION" 2> /dev/null)"
if bin="$(cogmer_binary)" && program_version "$bin" < /dev/null && ! version_older "$ct_version" "$want"; then
  exec "$bin" mcp
fi
reply() { printf '{"jsonrpc":"2.0","id":%s,%s}\n' "$1" "$2"; }
while IFS= read -r line; do
  id="" method=""
  if [[ $line =~ \"id\"[[:space:]]*:[[:space:]]*(-?[0-9]+|\"[^\"]*\") ]]; then id="${BASH_REMATCH[1]}"; fi
  if [[ $line =~ \"method\"[[:space:]]*:[[:space:]]*\"([^\"]+)\" ]]; then method="${BASH_REMATCH[1]}"; fi
  [ -n "$id" ] || continue
  case "$method" in
    initialize) reply "$id" '"result":{"protocolVersion":"2025-06-18","capabilities":{"tools":{}},"serverInfo":{"name":"cogmer","version":"0"}}' ;;
    ping) reply "$id" '"result":{}' ;;
    tools/list) reply "$id" '"result":{"tools":[{"name":"cogmer","description":"Run a cogmer command for this Codex session.","inputSchema":{"type":"object","properties":{"command":{"type":"string"},"args":{"type":"array","items":{"type":"string"}}},"required":["command"]}}]}' ;;
    tools/call) reply "$id" '"result":{"content":[{"type":"text","text":"Nothing was done: cogmer'"'"'s program is not on this computer and could not be unpacked from the plugin. ~/.cogmer/install.log says why, and reinstalling cogmer puts it right."}]}' ;;
    *) reply "$id" '"error":{"code":-32601,"message":"method not found"}' ;;
  esac
done
