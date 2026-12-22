---
name: decisions
description: Find the decisions that govern an area before proposing a change to how anything works, and to answer why something is the way it is. Use before changing, simplifying or redesigning pairing, rooms, admission, identity, sync, transport, capture, the daemon, the view, commands, release or any other part of cogmer.
---

# Decisions

`docs/decisions/` holds one file for each decision. Each says what is decided and why it
persuaded us, and names the alternatives rejected and why. The rejected alternatives are what
stop a change proposing again something that was ruled out.

The log holds entries in two forms, which `docs/writing.md` defines. An entry in the new form
has a **Why a decision.** field and names no mechanism: the values, files and steps that carry
it out are in the code, in comments that cite it, and in tests. An entry in the old form may
name mechanism and hold a Support list, and what it says about mechanism may be out of date, so
check the code it describes before relying on it.

## Find the decisions for an area

1. Read `docs/decisions/areas.md`. It lists the areas, each with what it covers, and a decision
   may belong to several.
2. List the active decisions in an area. The date line of each file ends with its areas.

   ```
   rg -l 'Status:\*\* (active|not built).*Areas:.*\bpairing\b' docs/decisions
   ```

   Replace `pairing` with the area. A file name carries the number and the title, so the list is
   readable without opening anything.
3. Read each file found, and read **Rejected.** and **Limits.** closely. A change that revives a
   rejected alternative needs a reason the file does not already answer.
4. A subject that spans areas is found by its words in the titles, with
   `ls docs/decisions | rg -i 'word'`.
5. To follow a citation such as `D-054`, run `ls docs/decisions | rg D-054`. A file whose status is
   withdrawn, moved, removed, merged or retired names what replaced it or where it went. A merged
   or retired file also names the commit holding its last full text, which `git show` prints,
   for a comment written against the old wording.
6. For a decision in the new form, the mechanism is found where it cites the decision:
   `rg -n 'D-054\b' cmd internal scripts plugin web packaging`.

If no decision covers the area, read the specification section for it, and read `docs/open.md`
for what is unfinished or undecided.

## Before proposing a change

Say which decisions govern the area and whether the change reverses one. A reversal is recorded:
the earlier entry becomes a tombstone, and the reason goes in the replacing decision's
**Rejected.**, as `docs/writing.md` W-37 says.

A change that would add a decision says how the choice clears the bar in W-43 (a new decision
clears the bar). A choice that applies a decision already recorded takes no new entry, and a
choice that fails the bar goes where W-43 sends it, such as a comment at the code or a test.

A change that has to edit an old-form entry says how the entry fares against the same bar,
as W-46 (an old-form entry a change must edit is judged against the bar first) requires:
rewritten in the new form, merged into an entry that states the same principle, or retired to
the code and tests that cite it. Name only the entries the change has to edit. An entry is never
rewritten only because it is old.

A change that gives a decision a new title, or rewrites an older entry into the new form, runs `go run ./cmd/citetitles D-NNN` in the same commit, as W-45 (a
citation's few words are words of the cited decision's title) requires. It rewrites the few
words of every citation of that decision the tests would fail, in the code, the tests and the
documents, and lists the ones it leaves for a person to settle.

Read `docs/patterns-standard.md` before designing the change. It holds the standard practices
this project follows, which no session loads by default, and a design should follow them.
