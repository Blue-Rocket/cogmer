#!/bin/sh
# Installs the cogmer plugin in Claude Code and in Codex, whichever are on PATH, and starts
# cogmer with one Claude Code session (D-425, the install script runs only the hosts' own
# commands). On Windows, run it in the Git Bash that Git for Windows provides (D-277).
#
# It runs the commands the README gives, and nothing else. The program cogmer runs comes
# inside the plugin, and the plugin's first hook checks it against the hashes the plugin
# carries (D-392), so this script fetches, checks and writes nothing of its own. It changes
# no setting and no shell profile, registers no service, and never trusts Codex's hooks for
# you: Codex leaves that to you, in its /hooks command.
#
# Every host command reads /dev/null, since `curl ... | sh` gives sh the script itself as its
# input, and a command that read it would swallow the rest of the script.
set -u

marketplace=Blue-Rocket/cogmer-plugin
plugin=cogmer@blue-rocket
start_page=https://cogmer.ai/start

fail() {
  printf '%s\n' "$*" >&2
  exit 1
}

has() { command -v "$1" > /dev/null 2>&1; }

if ! has claude && ! has codex; then
  fail "Neither Claude Code (claude) nor Codex (codex) is on your PATH, so cogmer has nowhere
to go. Install one of them, then run this again. $start_page says more."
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
# that no project's own settings or hooks run with it.
if has claude; then
  echo
  echo "Starting cogmer with one Claude Code session."
  if ! (cd "$HOME" && claude -p /cogmer:start < /dev/null); then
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
