#!/usr/bin/env bash
# A PreToolUse hook on Bash. Before a `git push` that sends added or changed decisions,
# it asks for the decision-consistency skill unless that check has read the present text
# of each decision being pushed. It fails open: anything it cannot work out lets the push through.
#
# It checks the repository the push runs in, which is often a worktree rather than the
# project directory. That is the session's working directory, from the hook input's `cwd`,
# moved by a leading `cd <dir> &&` or `cd <dir>;` and by `git -C <dir> push`.
input=$(cat)
dir=$(printf '%s' "$input" | python3 -I -c '
import json, os, re, shlex, sys
d = json.load(sys.stdin)
cmd = (d.get("tool_input") or {}).get("command") or ""
push = re.search(r"\bgit\s+(?:-C\s+(\"[^\"]*\"|\x27[^\x27]*\x27|\S+)\s+)?push\b", cmd)
if not push:
    sys.exit(0)
def path(word):
    return os.path.expanduser(os.path.expandvars(shlex.split(word)[0]))
where = d.get("cwd") or os.environ.get("CLAUDE_PROJECT_DIR") or "."
cd = re.match(r"\s*cd\s+(\"[^\"]*\"|\x27[^\x27]*\x27|\S+)\s*(?:&&|;)", cmd)
if cd:
    where = os.path.join(where, path(cd.group(1)))
if push.group(1):
    where = os.path.join(where, path(push.group(1)))
print(where)
' 2>/dev/null) || exit 0
[ -n "$dir" ] || exit 0
cd "$dir" 2>/dev/null || exit 0
git rev-parse --git-dir >/dev/null 2>&1 || exit 0

# The decisions pushed are those changed by commits that no remote-tracking ref holds,
# which are the commits a push sends. A diff against one ref overstates them: origin/main
# is only as fresh as the last fetch, and on a clone that pushes branches and rarely
# fetches it lags by hundreds of commits, while the refs of branches pushed from the clone
# move with each push. This reads only local refs, so it needs no network. `--cc` adds
# what a merge commit changed beyond its parents. A clone with no remote-tracking ref has
# nothing to compare with, and is let through.
[ -n "$(git for-each-ref --count=1 refs/remotes)" ] || exit 0
changed=$(git log --format= --name-only --diff-filter=AMR --cc HEAD --not --remotes -- docs/decisions/ 2>/dev/null |
  sort -u | grep -E '^docs/decisions/D-[0-9]{3}-[^/]*\.md$') || exit 0

# The check is recorded for each decision under the hash of the text it read, and the hook
# looks for the hash of the decision's blob at HEAD, so a decision whose text has not
# changed since its check keeps it whatever else changes, and one edited after its check
# needs another. The record
# is in the clone's common git directory, which every worktree of the clone shares.
record="$(git rev-parse --git-common-dir)/decision-consistency"
list=
for f in $changed; do
  blob=$(git rev-parse --verify --quiet "HEAD:$f") || continue
  [ -e "$record/$blob" ] || list="$list$f "
done
[ -n "$list" ] || exit 0

reason="This push from $(pwd) sends decisions whose present text has not been checked against the other active decisions: ${list% }. Run the decision-consistency skill once in $(pwd), now that the branch is ready to push, which runs in a subagent and records the text it checked. Fix its clear findings, give the person a short summary with open questions highlighted, and push again only if the person says to."
python3 -I -c 'import json,sys; print(json.dumps({"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":sys.argv[1]}}))' "$reason"
