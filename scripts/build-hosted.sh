#!/usr/bin/env bash
# Builds a hosted user's page, which cogmer serves at https://<id>.cogmer.ai, into <output
# directory> (D-348, a hosted user's page is the view built as static files whose policy runs only
# the page's own scripts; D-349, each release publishes the hashes of a hosted user's page).
#
# The page is the view the daemon serves, cmd/cogmer/ui.html, with its style and its script moved
# into files of their own, so that the page's policy allows no inline script, and with
# web/view/poll.js, web/view/relay-client.js, web/view/elsewhere.js, web/view/distribution.js and the
# scripts of web/hosted/
# added at the place the view marks. The build reads only files of this tree and writes only text it copies
# or fixed lines, so the same commit builds the same bytes on any machine. Nothing in it is secret.
#
#   scripts/build-hosted.sh <output directory>
set -euo pipefail
export LC_ALL=C

out=${1:?usage: scripts/build-hosted.sh <output directory>}
root=$(cd "$(dirname "$0")/.." && pwd)
ui="$root/cmd/cogmer/ui.html"

for line in '<style>' '</style>' '<script>' '</script>' '<!-- cogmer:view-hooks -->'; do
  if [ "$(grep -cxF -- "$line" "$ui")" != 1 ]; then
    echo "ui.html does not hold the line $line exactly once" >&2
    exit 1
  fi
done
# web/hosted/policy.txt is the policy whoever serves the page sends as its Content-Security-Policy
# header. A policy in a meta tag cannot say which pages may frame this one, so the meta tag carries
# the same policy without frame-ancestors, which only the header can.
policy=$(sed -E "s/; *frame-ancestors [^;]*//" "$root/web/hosted/policy.txt")

mkdir -p "$out"
# The view loads the brand's typefaces from the daemon at /font/, and this page from the copies
# beside view.css, which the signing page's domain also serves beside the cloud session's page
# (D-430, pages load the brand's typefaces from their own origin).
awk '$0 == "</style>" { on = 0 } on { print } $0 == "<style>" { on = 1 }' "$ui" | sed 's|url("/font/|url("fonts/|' > "$out/view.css"
mkdir -p "$out/fonts"
for f in quicksand.ttf inter-latin.woff2 OFL-Quicksand.txt OFL-Inter.txt; do
  cp "$root/web/sign/fonts/$f" "$out/fonts/$f"
done
awk '$0 == "</script>" { on = 0 } on { print } $0 == "<script>" { on = 1 }' "$ui" > "$out/view.js"
awk -v policy="$policy" '
  NR == 1 {
    print "<!doctype html>"
    print "<meta charset=\"utf-8\">"
    print "<meta http-equiv=\"Content-Security-Policy\" content=\"" policy "\">"
    print "<meta name=\"referrer\" content=\"no-referrer\">"
  }
  # The opening comment of the view is about the page the daemon serves.
  NR == 1 && /^<!--/ { comment = 1 }
  comment { if ($0 ~ /-->/) comment = 0; next }
  $0 == "<meta charset=\"utf-8\">" { next }
  $0 == "<style>" { skip = 1; print "<link rel=\"stylesheet\" href=\"view.css\">"; next }
  $0 == "</style>" { skip = 0; next }
  $0 == "<!-- cogmer:view-hooks -->" {
    print "<script src=\"poll.js\"></script>"
    print "<script type=\"module\" src=\"hosted.js\"></script>"
    next
  }
  $0 == "<script>" { skip = 1; print "<script type=\"module\" src=\"view.js\"></script>"; next }
  $0 == "</script>" { skip = 0; next }
  !skip { print }
' "$ui" > "$out/index.html"
cp "$root/web/view/poll.js" "$root/web/view/relay-client.js" "$root/web/view/elsewhere.js" "$root/web/view/distribution.js" "$root/web/hosted/session.js" \
  "$root/web/hosted/machines.js" "$root/web/hosted/hosted.js" "$out/"
echo "built the hosted page in $out"
