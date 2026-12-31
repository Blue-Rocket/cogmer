#!/usr/bin/env bash
# A PreToolUse hook on Bash. Before a `git push` to `staging` or `main`, which sends a
# candidate or a release, it asks for the decision-consistency skill unless that check has
# read the present text of each decision the push adds or changes on that branch. A push to
# any other branch goes through unchecked: a candidate's decisions are checked together
# when the candidate's branches are merged into `staging`, which is where one branch's
# decisions are first read beside another's.
#
# It checks the repository the push runs in, which is often a worktree rather than the
# project directory. That is the session's working directory, from the hook input's `cwd`,
# moved by a leading `cd <dir> &&` or `cd <dir>;` and by `git -C <dir> push`. When it
# cannot find that repository it lets the push through, and when it finds the repository
# but cannot tell which branch the push updates it checks the push as one to `staging`.
input=$(cat)
parsed=$(printf '%s' "$input" | python3 -I -c '
import json, os, re, shlex, sys
d = json.load(sys.stdin)
cmd = (d.get("tool_input") or {}).get("command") or ""
if not re.search(r"\bgit\s+(?:-C\s+(\"[^\"]*\"|\x27[^\x27]*\x27|\S+)\s+)?push\b", cmd):
    sys.exit(0)
def path(word):
    return os.path.expanduser(os.path.expandvars(word))
where = d.get("cwd") or os.environ.get("CLAUDE_PROJECT_DIR") or "."
cd = re.match(r"\s*cd\s+(\"[^\"]*\"|\x27[^\x27]*\x27|\S+)\s*(?:&&|;)", cmd)
if cd:
    where = os.path.join(where, path(shlex.split(cd.group(1))[0]))
try:
    lex = shlex.shlex(cmd, posix=True, punctuation_chars=True)
    lex.whitespace_split = True
    words = list(lex)
except ValueError:
    print(where)
    print("? ? ?")
    sys.exit(0)
# Each push prints a line "<remote> <source> <destination>", where "-" stands for what the
# command leaves to git, and "? ? ?" for a push whose branches cannot be told from it.
targets, gitdir = [], None
i = 0
while i < len(words):
    if words[i] != "git":
        i += 1
        continue
    j = i + 1
    c = None
    while j < len(words) and words[j].startswith("-"):
        if words[j] == "-C" and j + 1 < len(words):
            c = words[j + 1]
            j += 1
        j += 1
    if j >= len(words) or words[j] != "push":
        i += 1
        continue
    if c:
        gitdir = c
    args, k = [], j + 1
    while k < len(words) and words[k].strip("();<>|&"):
        args.append(words[k])
        k += 1
    i = k
    positional, unknown = [], False
    a = 0
    while a < len(args):
        w = args[a]
        if w in ("--all", "--mirror", "--branches") or w.startswith("--repo"):
            unknown = True
        elif w in ("-o", "--push-option", "--receive-pack", "--exec"):
            a += 1
        elif not w.startswith("-"):
            positional.append(w)
        a += 1
    if unknown:
        targets.append("? ? ?")
        continue
    remote = positional[0] if positional else "-"
    specs = positional[1:]
    if not specs:
        targets.append(remote + " - -")
    for s in specs:
        s = s.lstrip("+")
        if "*" in s:
            targets.append("? ? ?")
        elif ":" in s:
            src, dst = s.split(":", 1)
            targets.append(remote + " " + (src or "(delete)") + " " + (dst or "-"))
        else:
            targets.append(remote + " " + s + " " + s)
if gitdir:
    where = os.path.join(where, path(gitdir))
print(where)
print("\n".join(targets))
' 2>/dev/null) || exit 0
dir=$(printf '%s\n' "$parsed" | head -n 1)
[ -n "$dir" ] || exit 0
cd "$dir" 2>/dev/null || exit 0
git rev-parse --git-dir >/dev/null 2>&1 || exit 0

# A push to `staging` or `main` sends the decisions that differ between the commit pushed
# and the remote's present head of that branch, as the remote-tracking ref last fetched
# records it. The diff runs from the commits' merge base, so a remote-tracking ref that
# lags behind the remote overstates the decisions sent and never understates them, and a
# commit that does not hold the branch's head is not charged with decisions the branch
# changed since. Whether a feature branch is already on the remote makes no difference.
# A clone without the remote-tracking ref fetches that branch, and a push whose ref is
# still missing after the fetch is refused, since nothing then says which decisions it sends.
pairs=
missing=
add() { # <remote> <branch> <commit>
  local remote=$1 branch=$2 commit=$3 base f
  git remote | grep -qx -- "$remote" || remote=origin
  base=$(git rev-parse --verify --quiet "refs/remotes/$remote/$branch") ||
    { git fetch --quiet "$remote" "$branch" >/dev/null 2>&1 </dev/null
      base=$(git rev-parse --verify --quiet "refs/remotes/$remote/$branch"); } ||
    { missing="$missing$remote/$branch "; return 0; }
  commit=$(git rev-parse --verify --quiet "$commit^{commit}") || commit=HEAD
  for f in $(git diff --name-only --diff-filter=AMR "$base...$commit" -- docs/decisions/ 2>/dev/null |
    grep -E '^docs/decisions/D-[0-9]{3}-[^/]*\.md$'); do
    pairs="$pairs$commit:$f "
  done
}
unknown() { # checks the push as one to staging, or to main when no staging is known
  if git rev-parse --verify --quiet refs/remotes/origin/staging >/dev/null; then
    add origin staging HEAD
  else
    add origin main HEAD
  fi
}
# For a push that names no destination, git takes the remote and the branch from the
# current branch's configuration, as `git help push` and `git help config` describe for
# push.default. This sets `where` to "<remote> <branch>", and fails where the result is
# not one branch, such as for push.default=matching or a remote with push refspecs of its
# own. `@{push}` would answer the same, but only once the remote-tracking ref exists, so a
# feature branch's first push would be checked.
configured() { # <remote named in the command, or ->
  local b r mode up
  b=$(git symbolic-ref --quiet --short HEAD) || return 1
  r=$1
  [ "$r" = "-" ] && r=$(git config "branch.$b.pushRemote" || git config remote.pushDefault ||
    git config "branch.$b.remote" || echo origin)
  [ -z "$(git config --get-all "remote.$r.push")" ] || return 1
  up=$(git config "branch.$b.merge"); up=${up#refs/heads/}
  mode=$(git config push.default || echo simple)
  case "$mode" in
    current) ;;
    upstream|tracking) [ -n "$up" ] || return 1; b=$up ;;
    simple) [ -z "$up" ] || [ "$up" = "$b" ] || [ "$r" != "$(git config "branch.$b.remote")" ] || return 1 ;;
    *) return 1 ;;
  esac
  where="$r $b"
}
while read -r remote src dst; do
  [ -n "$remote" ] || continue
  if [ "$remote" = "?" ]; then unknown; continue; fi
  [ "$src" = "(delete)" ] && continue
  if [ "$dst" = "-" ]; then
    configured "$remote" || { unknown; continue; }
    remote=${where%% *} dst=${where#* }
  elif [ "$dst" = HEAD ] || [ "$dst" = "@" ]; then
    dst=$(git symbolic-ref --quiet --short HEAD) || { unknown; continue; }
  fi
  [ "$remote" = "-" ] && remote=origin
  [ "$src" = "-" ] && src=HEAD
  case "${dst#refs/heads/}" in
    staging|main) add "$remote" "${dst#refs/heads/}" "$src" ;;
  esac
done <<<"$(printf '%s\n' "$parsed" | tail -n +2)"

# The check is recorded for each decision under the hash of the text it read, and the hook
# looks for the hash of the decision's blob in the commit pushed, so a decision whose text
# has not changed since its check keeps it whatever else changes, and one edited after its
# check needs another. The record is in the clone's common git directory, which every
# worktree of the clone shares.
record="$(git rev-parse --git-common-dir)/decision-consistency"
list=
for p in $pairs; do
  blob=$(git rev-parse --verify --quiet "$p") || continue
  f=${p#*:}
  [ -e "$record/$blob" ] || case " $list" in *" $f "*) ;; *) list="$list$f " ;; esac
done
if [ -n "$missing" ]; then
  reason="This push from $(pwd) updates ${missing% }, and the clone has no remote-tracking ref for it even after fetching that branch, so the decisions it sends cannot be told. Fetch the branch from the remote so that the ref exists, then push again."
elif [ -n "$list" ]; then
  reason="This push from $(pwd) sends to staging or main decisions whose present text has not been checked against the other active decisions: ${list% }. Run the decision-consistency skill once in $(pwd) for this push, which runs in a subagent and records the text it checked. Fix its clear findings, push again once a check of the final text leaves nothing open, and give the person a short summary of its findings."
else
  exit 0
fi
python3 -I -c 'import json,sys; print(json.dumps({"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"deny","permissionDecisionReason":sys.argv[1]}}))' "$reason"
