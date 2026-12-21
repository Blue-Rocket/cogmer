#!/bin/sh
# Installs the cogmer plugin in Claude Code and in Codex, whichever are on PATH, and starts
# cogmer with one Claude Code session (D-425, the install script runs only the hosts' own
# commands). On Windows, run it in the Git Bash that Git for Windows provides (D-277).
#
# It runs the commands the README gives, and, when neither host is on PATH, the operating
# system's opener for the part of the start page that fits this computer. The program cogmer
# runs comes inside the plugin, and the plugin's first hook checks it against the hashes the plugin
# carries (D-392), so this script fetches, checks and writes nothing of its own. It changes
# no setting and no shell profile, registers no service, and never trusts Codex's hooks for
# you: Codex leaves that to you, in its /hooks command.
#
# Every host command reads /dev/null, since `curl ... | sh` gives sh the script itself as its
# input, and a command that read it would swallow the rest of the script.
set -u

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

# has_app says whether a macOS app of that name is in either folder macOS installs apps to. The
# script only looks: it never runs a program an app carries inside it, which is the app's own
# copy, at a path the app may change with any update.
has_app() {
  [ -d "/Applications/$1.app" ] || [ -d "${HOME:-/nonexistent}/Applications/$1.app" ]
}

# cogmer on a computer of your own runs in Claude Code or Codex, so one of them comes first. With
# neither command, a computer with Claude's desktop app is sent to the start page's button, which
# installs cogmer from a session in the app's Code tab (D-454, Claude's desktop app installs cogmer
# from a prompt that a start page's button fills in a new Code tab session); a computer with the
# ChatGPT or Codex app is sent to the start page's steps for Codex; and any other computer to the
# page that explains the choices: a machine cogmer hosts for you, or one of the two on this computer.
if ! has claude && ! has codex; then
  if has_app Claude; then
    page="$start_page#claude-desktop"
    printf '%s\n' "Neither Claude Code (claude) nor Codex (codex) is on your PATH, but Claude's desktop
app is on this computer, and cogmer runs in it without either. The button at $page
opens a session in the app's Code tab that installs cogmer, with no terminal command." >&2
  elif has_app ChatGPT || has_app Codex; then
    page="$start_page#codex"
    printf '%s\n' "Neither Claude Code (claude) nor Codex (codex) is on your PATH, but the ChatGPT or
Codex app is on this computer. $page says how to add cogmer to Codex." >&2
  else
    page="$start_page"
    printf '%s\n' "Neither Claude Code (claude) nor Codex (codex) is on your PATH, so cogmer has nowhere
to go on this computer. $page explains your choices: install one of them and run this
again, or have cogmer host a machine for you." >&2
  fi
  open_page "$page" || true
  exit 1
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

# The session's start unpacks cogmer's program and starts its daemon, and /cogmer:start opens
# the page where your passkey makes your identity. The session runs in your home folder, so
# that no project's own settings or hooks run with it. `claude -p` shows no hook's line, so
# COGMER_KEEP_INSTALL_NOTICE leaves the line that says the install finished for your next
# Claude Code session.
if has claude; then
  echo
  echo "Starting cogmer with one Claude Code session."
  if ! (cd "$HOME" && COGMER_KEEP_INSTALL_NOTICE=1 claude -p /cogmer:start < /dev/null); then
    echo
    echo "That session did not finish. If Claude Code asked you to log in, start claude, log in,"
    echo "and run /cogmer:start in that session."
  fi
fi
if has codex; then
  echo
  echo "Codex runs cogmer's hooks only once you trust them, and this script does not trust them"
  echo "for you. Start codex, run /hooks, review cogmer's hooks and trust them. Then, in a new"
  echo "session, run \$cogmer start."
fi
