---
name: decision-consistency
description: Check the decisions a push to staging or main adds or changes against the other active decisions they touch, for contradictions, revived rejected alternatives and earlier entries left unrewritten. Use once for each candidate, at its merge into staging, when the push hook asks for it, or when asked to check a decision's consistency. Runs in a subagent and reports; it edits no decision.
context: fork
agent: general-purpose
model: sonnet
background: false
---

# Decision consistency

No test reads two decisions against each other: the tests check that each entry is
well formed and that what it cites exists. This check reads the decisions a push
changes beside the active decisions they touch, and reports where they disagree. It
reports and never edits a decision. The agent that acts on the report settles each
finding and records why, except a change to `docs/values.md` or the reversal of a
decision that records the person's words, which it leaves to the person.

Run it once for each candidate, when its branches are merged into `staging`, over every
decision the candidate changes, and not for each branch or after each edit to a decision.
The merge into `staging` is where one branch's decisions are first read beside another's. The push hook asks
for it only before a push to `staging` or `main`, and a run records the text it read, so a
decision checked and edited again is checked again at the push.

## 1. Find the changed decisions

Run every command in the checkout being pushed, which the push hook names, since each
worktree has its own HEAD. If the arguments name decision files or numbers, check
those. Otherwise take the decisions that differ between HEAD and the remote's head of the
branch the push updates, `origin/staging` for a candidate or `origin/main` for a release,
counted from their merge base as the hook counts them, and any decision changed in the
working tree:

```
b=origin/staging   # origin/main for a push to main
{ git diff --name-only --diff-filter=AMR "$b...HEAD" -- docs/decisions/
  git diff --name-only --diff-filter=AMR HEAD -- docs/decisions/; } |
  sort -u | grep -E '^docs/decisions/D-[0-9]{3}-[^/]*\.md$'
```

Leave out any file the working tree no longer holds, and any whose present text a run has
already checked, which has a record named for its hash:

```
d="$(git rev-parse --git-common-dir)/decision-consistency"
[ -e "$d/$(git hash-object <file>)" ] && echo checked
```

If nothing is left, say so and stop.

## 2. Gather what each one touches

For each changed decision, read it whole, then gather only these:

- every decision it cites, read in full;
- every decision that cites it, found with `rg -l 'D-NNN\b' docs/decisions --glob '!index.md'`,
  read in full;
- the lines of `docs/decisions/index.md` under each of its areas, which give each active
  decision's number and title. Open in full only the entries whose titles bear on the
  changed decision: those deciding the same question, or one it depends on or rules out.
  Never read every decision in an area;
- where the decision is built: `rg -l 'D-NNN\b' cmd plugin scripts`, which finds the code and
  tests that cite it, and the open items that name it, with `rg -n 'D-NNN\b' docs/open.md`.

Read the **Decision.**, **Why a decision.**, **Rejected.** and **Limits.** of each entry
opened.

## 3. Look for each of these

1. **Contradiction.** The changed decision and an active one cannot both hold: one
   says the system does something the other says it does not, or both decide the same
   question differently.
2. **A revived rejection.** The changed decision does what another active decision
   lists under **Rejected.**, and does not answer that decision's reason.
3. **A rejection now done elsewhere.** An alternative the changed decision rejects is
   what another active decision does.
4. **An earlier entry left as it was.** The changed decision reverses an earlier one
   and the earlier entry is not a tombstone (W-37 in `docs/writing.md`), or it changes
   part of what an earlier one decides and the earlier entry is not rewritten to what
   still holds (W-38). Read W-37 and W-38 in `docs/writing.md` before judging this, in
   full. A decision that makes an exception to an earlier one for a narrower case
   changes no part of it, and W-38 says the earlier entry is left as it is: never
   report that the earlier entry should name the exception, point to the later
   decision, or be rewritten, and never ask whether it should. The question is only
   whether the later entry says it is an exception and cites the earlier one, and
   whether it states only how it departs from it.
5. **A citation whose words do not match.** The fact attributed to a cited decision is
   not what that decision says (W-18), or the few words of a citation of an old-form
   decision do not describe that decision. `TestLaterDecisionsFollowTemplate` and
   `TestCitationsOfNewFormDecisionsUseTheirTitles` check that the few words in a
   new-form entry, and given for a new-form decision anywhere the citation check reads, are
   words of the cited
   title (W-45), so do not report those.
6. **A limit crossed.** The changed decision relies on something another decision's
   **Limits.** says does not hold.
7. **A status the code does not bear out.** A changed or cited decision says "not built"
   and the code does what it decides, or says "active" and code that does what it decides
   is missing, as the paragraph after the decision template in `docs/writing.md` defines
   the two. A decision that waits only on a step outside the program, such as a key the
   root signs or a file a domain serves, is active, and an open item names that step; an
   open item that says such a decision becomes active once the step is taken is a finding.
   A decision that says "active" and that nothing in the code, the tests or `docs/open.md`
   bears on is a question and not a finding, since a decision can govern a choice that no
   code names. Whether a decision is built in full is for the agent acting on the report to judge:
   say what the code covers and what the decision says, and stop there.
8. **An old-form entry edited and left in the old form.** A changed decision that is not
   a tombstone has no
   **Why a decision.**, and the change edits more than its citations' numbers and few
   words. W-46 in `docs/writing.md` has a change that edits an old-form entry judge it
   against W-43 first and rewrite, merge or retire it. Quote the edited text from
   `git diff` and the entry's status line.
9. **A new decision that may not clear the bar.** A decision the push adds, or rewrites in
   the new form, has a **Why a decision.** that does not say which later changes it
   governs, or why no test, code or comment at one place could hold it (W-43); or it would
   change if a page, a value or a list of places changed, in words the test cannot see,
   such as a count spelled out (W-44). Report it as a question, with the text.
10. **A "not built" decision nothing tracks.** A changed decision that is "not built", or a
   "not built" decision a changed one cites or relies on, is named by no open item. An
   open item that mentions it only in passing does not track it: the item must say what
   would build it or why it waits. Report it as a question, with the lines of any item
   that mentions it. A changed decision that relies on a "not built" one, and does not say
   so, is a question too.
11. **A decision made moot.** An existing active decision that the changed decision leaves
    with nothing to govern, or that rests on something the changed decision removes. List
    each as a finding, with the quote from each text, so that the moot decision is
     withdrawn in the same change and does not wait for a later commit to find it.

Look at only the changed decisions and the "not built" ones they cite or rely on. Do not
sweep the status of every decision on each run.

## 4. List old-form entries due a continuance judgment

In each area of the changed decisions, list the active old-form entries that nothing outside
the log cites, since a choice the code, the tests and the other documents never mention may
not clear W-43 any longer:

```
for f in $(rg -l 'Status:\*\* (active|not built).*Areas:.*\b<area>\b' docs/decisions); do
  rg -q '^\*\*Why a decision\.\*\*' "$f" && continue
  id=$(basename "$f" | cut -c1-5)
  rg -q --hidden -g '!.git' -g '!docs/decisions/**' -g '!docs/open.md' -g '!docs/work/**' \
    -g '!internal/citetitle/**' -g '!cmd/cogmer/{writing,citations,structure,pushhook}_test.go' \
    "\b$id\b" . && continue
  rg -q -g "!$(basename "$f")" "\b$id\b" docs/decisions && echo "$id cited only by decisions" || echo "$id cited by nothing"
done
```

The search leaves out open work, which cites what it concerns and is deleted, and the tests
that use decision numbers as sample cases. These are candidates, not findings. Name each with
its title from the index, and for each say in one sentence whether it reads as still clearing
W-43, judging by the title and opening the entry only where the title leaves it open. Never rewrite or retire one: a change that
has to edit an entry judges it (W-46), and the agent acting on the report decides whether to make such a change.

Report a finding only when you can quote both texts. Report a reading that is
arguable as a question. Do not report wording or style; the writing-review skill
covers those.

## 5. Record what the check read, and report

Record the check for each changed decision it read, whatever it found, so that the push
hook lets the push through while that decision's text is unchanged. The record is named for
the hash of the decision's text, so an edit after the check needs another check and nothing
else does, and it is kept in the git directory every worktree of the clone shares. For each
changed decision file `<file>`:

```
d="$(git rev-parse --git-common-dir)/decision-consistency" && mkdir -p "$d" &&
  printf '%s\n' "<file>" > "$d/$(git hash-object <file>)"
```

The hook compares the record with the decision's text in the commit pushed, so a decision checked while
uncommitted passes once it is committed as it was read.

Then report, grouped by changed decision: each finding's kind from section 3, the two
quotes with their files, and one or two sentences on what disagrees. Say which
decisions were opened in full and how many. List the candidates from section 4 after the findings,
under their own heading. End with the questions, if any.
