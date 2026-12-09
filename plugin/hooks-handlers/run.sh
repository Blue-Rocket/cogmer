#!/usr/bin/env bash
# Run a cogmer subcommand as a hook, failing open.
#
# Every path exits 0 with whatever the binary wrote, or with nothing. A dead
# daemon, a missing binary and an unreadable payload all degrade to "no
# collaboration" and never to a broken session (§3.1).
. "$(dirname "$0")/common.sh"

# A session in no room ends here, before the program is found or started, so its
# prompts and responses reach nothing of cogmer's (D-284).
#
# A first install is announced by the first hook after the unpacking leaves its mark
# (D-282), which is usually the session-start hook that unpacked it, and otherwise the prompt
# hook of a session whose command unpacked it, which is in no room. So a Claude Code prompt that finds the mark runs
# `cogmer notice`, which takes it, and is shown the line. The prompt still reaches
# nothing, and once the mark is gone the hook costs one file test.
payload="$(cat)"
# A Codex hook marks its session, so that a command in a session whose hooks never ran, because the
# user has not trusted them, says so (D-433). Every prompt marks it again, before the model can run
# the command the prompt asks for.
if [ "${1:-} ${2:-} ${3:-}" = "hook --host codex" ]; then
  codex_hook_mark "$payload"
fi
if hook_for_session_in_no_room "$payload" "$@"; then
  if [ "$*" = "hook prompt" ] && install_notice_due && bin="$(cogmer_binary)"; then
    line="$(bounded_line "$bin" notice)"
    if [ -n "$line" ]; then
      printf '{"systemMessage":"%s"}\n' "$(json_safe "$line")"
    fi
  fi
  exit 0
fi

bin="$(cogmer_binary)" || exit 0
printf '%s' "$payload" | "$bin" "$@" || true
exit 0
