#!/bin/sh
# Prepares a computer that ran a cogmer release from before passkey identities for a fresh install.
# It stops cogmer's daemon, moves cogmer's state directory into a backup folder in the home folder,
# writes each room's turns there as a Markdown file, and removes the cogmer plugin and its
# marketplace from Claude Code and Codex. It deletes nothing: the state directory is moved whole.
#
#   sh fresh-start-backup.sh
#
# It needs sqlite3, which macOS includes. COGMER_HOME names a state directory other than ~/.cogmer.
set -u

state="${COGMER_HOME:-$HOME/.cogmer}"
backup="$HOME/cogmer-backup-$(date +%Y%m%d-%H%M%S)"

if [ ! -d "$state" ]; then
  echo "There is no cogmer state at $state, so there is nothing to back up."
  exit 0
fi
if ! command -v sqlite3 > /dev/null 2>&1; then
  echo "sqlite3 is not installed, so the rooms cannot be written out. Nothing was changed."
  exit 1
fi

echo "1. Stopping cogmer's daemon."
pids=$(pgrep -f 'cogmer.* daemon' || true)
for p in $pids; do
  [ "$p" = "$$" ] && continue
  kill "$p" 2> /dev/null || true
done
if [ -n "$pids" ]; then
  sleep 2
  left=$(pgrep -f 'cogmer.* daemon' || true)
  if [ -n "$left" ]; then
    echo "   cogmer's daemon is still running (process $left). Stop it, then run this again."
    echo "   Nothing was changed."
    exit 1
  fi
fi

echo "2. Moving $state to $backup/state."
(umask 077 && mkdir -p "$backup/history") || exit 1
if ! mv "$state" "$backup/state"; then
  echo "   The move failed, and $state is as it was."
  exit 1
fi
# An unfinished move to a passkey identity stages a state directory beside this one, which the
# general release also refuses, so it goes into the backup too.
if [ -e "$state.moving" ]; then
  mv "$state.moving" "$backup/state.moving" && echo "   Moved $state.moving to $backup/state.moving."
fi

echo "3. Writing each room's turns to $backup/history."
membership="$backup/state/membership.db"
count=0
for db in "$backup/state/rooms/"*.db; do
  [ -f "$db" ] || continue
  # A store from an older release may have no display-name column, and then the key names a turn.
  if sqlite3 -readonly "$db" "SELECT 1 FROM pragma_table_info('events') WHERE name = 'user_display_name'" | grep -q 1; then
    speaker="COALESCE(NULLIF(user_display_name, ''), peer_id)"
  else
    speaker="peer_id"
  fi
  for room in $(sqlite3 -readonly "$db" "SELECT DISTINCT room_id FROM events"); do
    name=""
    if [ -f "$membership" ]; then
      name=$(sqlite3 -readonly "$membership" "SELECT room_name FROM rooms WHERE room_id = '$(printf '%s' "$room" | sed "s/'/''/g")'" 2> /dev/null)
    fi
    [ -n "$name" ] || name="$room"
    file="$backup/history/$(printf '%s' "$name" | tr -c 'A-Za-z0-9._-' '-' | cut -c1-60)-$(printf '%s' "$room" | tail -c 8).md"
    {
      printf '# %s\n\n' "$name"
      printf 'The turns of this cogmer room, oldest first, written out on %s. Each is a prompt someone sent or the answer their assistant gave.\n\n' "$(date +%Y-%m-%d)"
      sqlite3 -readonly -noheader -list "$db" "
        SELECT '## ' || $speaker || ' · ' || timestamp || ' · ' ||
               CASE event_type WHEN 'USER_PROMPT' THEN 'asked' ELSE 'their assistant answered' END ||
               char(10) || char(10) || content || char(10)
        FROM events
        WHERE room_id = '$(printf '%s' "$room" | sed "s/'/''/g")'
          AND event_type IN ('USER_PROMPT', 'ASSISTANT_MESSAGE') AND content IS NOT NULL
        ORDER BY timestamp, rowid_alias"
    } > "$file"
    count=$((count + 1))
    echo "   $(basename "$file")"
  done
done
[ "$count" -gt 0 ] || echo "   There were no rooms."

if command -v claude > /dev/null 2>&1; then
  echo "4. Removing cogmer from Claude Code."
  claude plugin uninstall cogmer@blue-rocket < /dev/null > /dev/null 2>&1 || echo "   (no plugin to remove)"
  claude plugin marketplace remove blue-rocket < /dev/null > /dev/null 2>&1 || echo "   (no marketplace to remove)"
fi
if command -v codex > /dev/null 2>&1; then
  echo "5. Removing cogmer from Codex."
  codex plugin remove cogmer@blue-rocket < /dev/null > /dev/null 2>&1 || echo "   (no plugin to remove)"
  codex plugin marketplace remove blue-rocket < /dev/null > /dev/null 2>&1 || echo "   (no marketplace to remove)"
fi

echo
echo "Done. Your rooms' turns are in $backup/history, and everything cogmer kept is in $backup/state."
echo "Install cogmer again from the link you were sent. It starts with a new identity and no rooms."
