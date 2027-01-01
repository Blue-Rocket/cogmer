#!/bin/sh
# Installs the cogmer plugin in Claude Code and in Codex, whichever are on PATH, or in the Codex
# that the ChatGPT or Codex app carries when neither is, and starts cogmer with one Claude Code
# session (D-425, the install script installs cogmer only through a host's own commands).
# On Windows, run it in the Git Bash that Git for Windows provides (D-277).
#
# It runs the commands the README gives, and, when neither host is on PATH, either the Codex an
# app carries, with the plugin downloaded into a folder because that Codex may have no git to fetch
# a marketplace with (D-456, a user of the ChatGPT or Codex app alone installs cogmer from a
# terminal with the app's Codex), or the operating system's opener for the part of the start page
# that fits this computer. The program cogmer runs comes inside the plugin, and the plugin's first
# hook checks it against the hashes the plugin carries (D-392), so this script fetches and checks
# no program of its own. It changes
# no shell profile, registers no service, and never trusts Codex's hooks for you: Codex leaves
# that to you, in its /hooks command or the app's Settings, then Hooks. The one host setting it can
# change is Codex's feature for asking, with Codex's own command, and only on your yes: with Codex
# here it asks you first, stating the warning marker Codex then shows in every session, or takes your answer
# as --codex-feature=yes or --codex-feature=no (D-457, a Codex command asks Codex each time for the
# access cogmer needs beyond the sandbox). Your no is the one thing it writes of its own, in cogmer's
# state folder, so that running it again does not ask again.
#
# Every host command reads /dev/null, since `curl ... | sh` gives sh the script itself as its
# input, and a command that read it would swallow the rest of the script.
set -u

# --install-only installs and does nothing more: no session is started and no page opened, for a user
# whose invitation's page gives them the join command to paste into the session they want in the room,
# which opens the page that makes their identity itself (D-466, a join sent before being let in).
# --codex-feature=yes or --codex-feature=no is the user's answer to whether Codex's feature for asking
# is turned on, for a run with nobody at a terminal to ask, such as one an agent makes for its user
# after asking them. Without it, the script asks when it can, and otherwise leaves the feature off.
install_only=
codex_feature=
usage="usage: install.sh [--install-only] [--codex-feature=yes|no]"
for arg in "$@"; do
  case "$arg" in
    --install-only) install_only=1 ;;
    --codex-feature=yes) codex_feature=yes ;;
    --codex-feature=no) codex_feature=no ;;
    *) printf '%s\n' "$usage" >&2; exit 2 ;;
  esac
done

# scripts/publish.sh sets marketplace to the repository it publishes this script to, and start_page
# to the start page of the domain the plugin there names, so the script installs the plugin
# published beside it (D-427, the install script is published at the root of the distribution
# repository with each release).
marketplace=Blue-Rocket/cogmer-plugin
plugin=cogmer@blue-rocket
start_page=https://cogmer.ai/start

fail() {
  printf '%s\n' "$*" >&2
  exit 1
}

has() { command -v "$1" > /dev/null 2>&1; }

# open_page opens the address in the default browser with the operating system's own opener:
# open on macOS, cmd.exe's start in Git for Windows' bash, and xdg-open elsewhere, when it is
# there. It says nothing when it fails, since the address is printed either way. Linux can have
# an unrelated command named open, so the system is asked before open is run.
open_page() {
  case "$(uname -s 2> /dev/null)" in
    Darwin) opener="open" ;;
    MINGW* | MSYS* | CYGWIN*) opener="cmd.exe" ;;
    *) opener="xdg-open" ;;
  esac
  has "$opener" || return 0
  if [ "$opener" = cmd.exe ]; then
    cmd.exe /c start "" "$1" < /dev/null > /dev/null 2>&1
  else
    "$opener" "$1" < /dev/null > /dev/null 2>&1
  fi
}

# has_app says whether a macOS app of that name is in either folder macOS installs apps to.
has_app() {
  [ -d "/Applications/$1.app" ] || [ -d "${HOME:-/nonexistent}/Applications/$1.app" ]
}

# app_codex prints the Codex program that the ChatGPT or Codex app carries, found by looking
# through the app each time the script runs, since the app keeps it at a path that nothing
# documents and an update may move. A program counts only when it runs and answers --version.
# Claude's desktop app's own Claude Code is never run (D-425).
app_codex() {
  for app in /Applications/ChatGPT.app /Applications/Codex.app \
    "${HOME:-/nonexistent}/Applications/ChatGPT.app" "${HOME:-/nonexistent}/Applications/Codex.app"; do
    [ -d "$app" ] || continue
    for c in "$app"/Contents/*/codex "$app"/Contents/*/*/codex "$app"/Contents/*/*/*/codex; do
      [ -f "$c" ] && [ -x "$c" ] || continue
      "$c" --version < /dev/null > /dev/null 2>&1 || continue
      printf '%s\n' "$c"
      return 0
    done
  done
  return 1
}

# folder_install downloads the plugin's distribution repository into ~/.cogmer-plugin and installs
# cogmer from that folder with the Codex it is given, for the Codex an app carries, which needs git
# to fetch a marketplace from GitHub and may find none. The download goes into a folder beside the
# old one, which replaces the old one only once it is whole, so a failed download leaves the
# installed copy as it was. Codex keeps its own copy of what it installs from the folder. The
# plugin folder is given a file naming this route, which Codex copies with it, so that cogmer's
# update notices name the way to update this copy: running this script again.
folder_install() {
  d="${HOME:?}/.cogmer-plugin"
  echo "Downloading cogmer into $d."
  rm -rf "$d.new" "$d.new.tar.gz" &&
    curl -fsSL -o "$d.new.tar.gz" "https://codeload.github.com/$marketplace/tar.gz/refs/heads/main" < /dev/null &&
    mkdir -p "$d.new" &&
    tar xzf "$d.new.tar.gz" -C "$d.new" --strip-components=1 < /dev/null &&
    printf 'codex-app\n' > "$d.new/plugin/install-route" ||
    { rm -rf "$d.new" "$d.new.tar.gz"; fail "cogmer could not be downloaded from GitHub. curl or tar said why above."; }
  rm -f "$d.new.tar.gz"
  rm -rf "$d" && mv "$d.new" "$d" || fail "cogmer could not be put in $d."
  echo "Installing cogmer in Codex."
  "$1" plugin marketplace add "$d" < /dev/null ||
    fail "Codex could not add the marketplace in $d. It said why above."
  "$1" plugin add "$plugin" < /dev/null ||
    fail "Codex could not install $plugin. It said why above."
}

# cogmer on a computer of your own runs in Claude Code or Codex, so one of them comes first. With
# neither command, a computer with the ChatGPT or Codex app has cogmer installed in the Codex that
# app carries (D-456, a user of the ChatGPT or Codex app alone installs cogmer from a terminal with
# the app's Codex). Otherwise a computer with Claude's desktop app is sent to the start page's button,
# which installs cogmer from a session in the app's Code tab (D-454, Claude's desktop app installs
# cogmer from a prompt that a start page's button fills in a new Code tab session); a computer with
# the ChatGPT or Codex app whose Codex cannot be found is sent to the start page's steps for Codex;
# and any other computer to the page that explains the choices: a machine cogmer hosts for you, or
# one of the two on this computer.
codex_bin=
if has codex; then
  codex_bin=codex
elif ! has claude && codex_bin=$(app_codex); then
  printf '%s\n' "Neither Claude Code (claude) nor Codex (codex) is on your PATH, so cogmer goes into the
Codex that the ChatGPT or Codex app carries, at $codex_bin."
  if has_app Claude; then
    printf '%s\n' "Claude's desktop app is on this computer too. The button at $start_page#claude-desktop
installs cogmer in it."
  fi
  echo
  folder_install "$codex_bin"
fi
if ! has claude && [ -z "$codex_bin" ]; then
  if has_app Claude; then
    page="$start_page#claude-desktop"
    printf '%s\n' "Neither Claude Code (claude) nor Codex (codex) is on your PATH, but Claude's desktop
app is on this computer, and cogmer runs in it without either. The button at $page
opens a session in the app's Code tab that installs cogmer, with no terminal command." >&2
  elif has_app ChatGPT || has_app Codex; then
    page="$start_page#codex"
    printf '%s\n' "Neither Claude Code (claude) nor Codex (codex) is on your PATH, and the Codex that the
ChatGPT or Codex app carries could not be found. $page says how to add cogmer to Codex." >&2
  else
    page="$start_page"
    printf '%s\n' "Neither Claude Code (claude) nor Codex (codex) is on your PATH, so cogmer has nowhere
to go on this computer. $page explains your choices: install one of them and run this
again, or have cogmer host a machine for you." >&2
  fi
  open_page "$page" || true
  exit 1
fi

# feature_state prints how Codex lists its feature for asking, request_permissions_tool, as true or
# false, or nothing when Codex does not list it. It uses only the shell's own commands, since the
# last word of the feature's line is its state whatever the stage before it says.
feature_state() {
  "$codex_bin" features list < /dev/null 2> /dev/null | while read -r name rest; do
    [ "$name" = request_permissions_tool ] || continue
    state=
    for word in $rest; do state=$word; done
    printf '%s\n' "$state"
    break
  done
}

# can_ask says whether somebody is at a terminal to answer: the script's output or its errors go to
# one, and the terminal can be read, which `curl ... | sh` leaves possible, since only the script's
# input is the pipe. Its errors count as well as its output, so that `curl ... | sh | tee log` still
# asks. An agent's shell captures both, so a run an agent makes never waits on a question, even where
# the agent itself runs in a terminal.
can_ask() {
  { [ -t 1 ] || [ -t 2 ]; } && (exec < /dev/tty) 2> /dev/null
}

# A user's no is kept in cogmer's state folder, so that running this script again, as a user of the
# Codex an app carries does to update cogmer, does not ask again. --codex-feature=yes still turns the
# feature on, and forgets the no.
answer_dir="${COGMER_HOME:-${HOME:?}/.cogmer}"
answer_file="$answer_dir/codex-feature-answer"
record_no() {
  (umask 077 && mkdir -p "$answer_dir" && chmod 700 "$answer_dir" && printf 'no\n' > "$answer_file") 2> /dev/null || true
}
said_no() {
  kept=
  [ -f "$answer_file" ] && read -r kept < "$answer_file" 2> /dev/null
  [ "$kept" = no ]
}

# Codex offers a command the way to ask for the network alone only with its feature for asking on,
# which it leaves off and warns about at the start of every session while it is on, so whether to turn
# it on is the user's choice, asked before anything is installed and never assumed (D-457). A Codex
# that lists the feature on, or not at all, is asked nothing.
feature_note="Codex is on this computer. Its feature for asking lets a cogmer command ask you for network
access alone, with Codex's sandbox kept for everything else. Without it, Codex's default mode, \"Ask
for approval\", gives a cogmer command no way to ask, and cogmer runs only in a chat you switch to
\"Approve for me\" or \"Full Access\". While the feature is on, Codex calls it under development and
shows a small warning marker, \"1 warning\", at the start of every Codex session, with or without
cogmer, whose full text F2 shows. suppress_unstable_features_warning = true in Codex's config.toml
hides it, for every feature under development."
turn_on_later="To turn it on later, run $codex_bin features enable request_permissions_tool and start a new
Codex session, or run this script again with --codex-feature=yes."
turn_on_feature=
if [ -n "$codex_bin" ] && [ "$codex_feature" = no ]; then
  record_no
elif [ -n "$codex_bin" ] && [ "$(feature_state)" = false ]; then
  if [ "$codex_feature" = yes ]; then
    turn_on_feature=1
  elif said_no; then
    printf '%s\n%s\n\n' "You answered no before to Codex's feature for asking, which lets a cogmer command ask you for
network access alone and makes Codex show a small warning marker at the start of every session, which
suppress_unstable_features_warning = true in Codex's config.toml hides, so it stays off." "$turn_on_later"
  elif can_ask; then
    printf '%s\n\n' "$feature_note"
    printf '%s' "Turn on Codex's feature for asking, with that warning marker in every Codex session? [y/N] "
    answer=
    read -r answer < /dev/tty || answer=
    case "$answer" in
      [yY] | [yY][eE][sS]) turn_on_feature=1 ;;
      *)
        record_no
        printf '\n%s\n%s\n' "Left off, and this script will not ask again." "$turn_on_later"
        ;;
    esac
    echo
  else
    printf '%s\n' "$feature_note"
    printf '%s\n\n' "Nobody was at a terminal to answer, so it is left off. If you are running this for somebody,
ask them whether to turn it on, telling them of that warning marker, and on their yes run:
$codex_bin features enable request_permissions_tool"
  fi
fi

# Adding a marketplace that is there, or a plugin that is installed, succeeds in both hosts,
# so running this again changes nothing.
if has claude; then
  echo "Installing cogmer in Claude Code."
  claude plugin marketplace add "$marketplace" < /dev/null ||
    fail "Claude Code could not add the marketplace $marketplace. It said why above."
  claude plugin install "$plugin" < /dev/null ||
    fail "Claude Code could not install $plugin. It said why above."
fi
if has codex; then
  echo "Installing cogmer in Codex."
  codex plugin marketplace add "$marketplace" < /dev/null ||
    fail "Codex could not add the marketplace $marketplace. It said why above."
  codex plugin add "$plugin" < /dev/null ||
    fail "Codex could not install $plugin. It said why above."
fi
# The feature is turned on only once cogmer is installed in Codex, so a failed install leaves Codex's
# settings as they were. A failure to turn it on is said and ends nothing, since cogmer runs without it.
if [ -n "$turn_on_feature" ]; then
  rm -f "$answer_file"
  if "$codex_bin" features enable request_permissions_tool < /dev/null > /dev/null 2>&1; then
    echo "Turned on Codex's feature for asking. Codex shows a small warning marker at the start of every"
    echo "session, which suppress_unstable_features_warning = true in Codex's config.toml hides, and"
    echo "$codex_bin features disable request_permissions_tool turns the feature off."
  else
    echo "Codex could not turn on its feature for asking, so it is off. It said nothing more here, and"
    echo "$codex_bin features enable request_permissions_tool tries again."
  fi
fi

# The session's start unpacks cogmer's program and starts its daemon, and /cogmer:start opens
# the page where your passkey makes your identity, which then names /cogmer:room-create, the first
# command the start page gives a new user. The session runs in your home folder, so that no
# project's own settings or hooks run with it, and it ends at once, so it is not the session to make
# a room for: a room command run here would make its room for a session nobody can type in. The
# start command opens the same page with no room waiting. `claude -p` shows no hook's line, so
# COGMER_KEEP_INSTALL_NOTICE leaves the line that says the install finished for your next
# Claude Code session.
if [ -n "$install_only" ]; then
  echo
  echo "cogmer is installed. Start a new Claude Code session in the folder you work in, or a new Codex"
  echo "session, and paste the join command from your invitation's page there. A session started before"
  echo "this install has no cogmer commands."
elif has claude; then
  echo
  echo "Starting cogmer with one Claude Code session."
  if (cd "$HOME" && COGMER_KEEP_INSTALL_NOTICE=1 claude -p /cogmer:start < /dev/null); then
    echo
    echo "Once your passkey has made your identity on the page that opened, start claude in the"
    echo "folder you work in and send /cogmer:room-create there. If a colleague invited you, make no"
    echo "room: paste the join command from their invitation's page into the session you want instead."
  else
    echo
    echo "That session did not finish. If Claude Code asked you to log in, start claude in the"
    echo "folder you work in, log in, and send /cogmer:room-create in that session. It opens the"
    echo "page where your passkey makes your identity, and makes the room once it exists."
  fi
fi
if [ "$codex_bin" = codex ]; then
  echo
  echo "Codex runs cogmer's hooks only once you trust them, and this script does not trust them"
  echo "for you. Start codex, run /hooks, review cogmer's hooks and trust them. Then, in a new"
  if [ -n "$install_only" ]; then
    echo "session in the folder you work in, paste the join command from your invitation's page."
  else
    echo "session in the folder you work in, run \$cogmer room-create."
  fi
  echo "Codex asks you to trust them again after each update of cogmer, with /hooks."
elif [ -n "$codex_bin" ]; then
  echo
  echo "Codex runs cogmer's hooks only once you trust them, and this script does not trust them"
  echo "for you. In the app, open Settings, then Hooks, review cogmer's hooks and trust them. Then"
  if [ -n "$install_only" ]; then
    echo "switch the app to Codex, start a new chat on this computer, and paste the join command from"
    echo "your invitation's page there."
  else
    echo "switch the app to Codex, start a new chat on this computer, and run \$cogmer room-create there."
  fi
  echo "A ChatGPT chat cannot run cogmer, since it runs in OpenAI's cloud."
  echo "Codex asks you to trust them again after each update of cogmer, in the same place."
fi
