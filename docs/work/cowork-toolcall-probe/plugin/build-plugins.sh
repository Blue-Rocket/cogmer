#!/bin/bash
# Builds the four probe plugins from plugin-src/ into marketplace/plugins/<name>/ (a
# local-folder marketplace for Claude Code) and zips/<name>.zip (for claude.ai
# Customize > Plugins > Add > Upload plugin). Each differs only in variant/: which route
# the hook names and whether the Stop hook enforces share_turn.
#   CONNECTOR_NAME  the name the user gives the custom connector in claude.ai (default tcprobe)
#   DESKTOP_NAME    the server's name in Claude Desktop's config on the mini (default tcprobe-computer)
set -euo pipefail
cd "$(dirname "$0")"
CONNECTOR_NAME=${CONNECTOR_NAME:-tcprobe}
DESKTOP_NAME=${DESKTOP_NAME:-tcprobe-computer}
VERSION=${VERSION:-0.1.0}
rm -rf marketplace zips; mkdir -p marketplace/.claude-plugin marketplace/plugins zips
entries=()
for route in connector computer; do
  for enforce in no yes; do
    name=tcprobe-$route; [ $enforce = yes ] && name=$name-enforce
    p=marketplace/plugins/$name
    mkdir -p $p/.claude-plugin $p/hooks $p/variant
    cp plugin-src/hooks/probe.sh plugin-src/hooks/hooks.json $p/hooks/
    chmod 755 $p/hooks/probe.sh
    echo -n $route > $p/variant/route; echo -n $enforce > $p/variant/enforce
    if [ $route = connector ]; then
      echo -n "which come from the custom connector named $CONNECTOR_NAME" > $p/variant/hint
    else
      echo -n "which run on your user's computer through the server named $DESKTOP_NAME" > $p/variant/hint
    fi
    desc="cogmer reliability probe: asks the model to fetch colleague turns and share each turn through the $route route"
    [ $enforce = yes ] && desc="$desc, with a Stop hook that blocks once when share_turn was skipped"
    cat > $p/.claude-plugin/plugin.json <<J
{"name": "$name", "version": "$VERSION", "description": "$desc", "author": {"name": "cogmer probe"}}
J
    entries+=("{\"name\": \"$name\", \"source\": \"./plugins/$name\", \"description\": \"$desc\"}")
    (cd $p && python3 -I -m zipfile -c ../../../zips/$name.zip .claude-plugin hooks variant)
  done
done
{ echo '{"name": "tcprobe", "owner": {"name": "cogmer probe"}, "plugins": ['
  printf '%s' "${entries[0]}"; for e in "${entries[@]:1}"; do printf ',\n%s' "$e"; done
  echo; echo ']}'; } > marketplace/.claude-plugin/marketplace.json
echo "built: $(ls zips | tr '\n' ' ')"
