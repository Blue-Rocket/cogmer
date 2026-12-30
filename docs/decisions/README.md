# Decisions

Each file here records one decision as it stands now: what we chose and why, the
alternatives rejected and why, and the condition that would reopen it. An entry in the
new form also says why the choice needed an entry, and names no mechanism, and an older
entry may list facts that support it with their sources. The rejected alternatives stop
a later reader from proposing something already ruled out. `docs/writing.md` gives the
template, the bar a new decision clears, and how an older entry is judged when a change
has to edit it. A choice that one test, one comment or one line of the specification could
hold is written there and takes no entry.

A file is named for the decision's number and a slug of its title, such as
`D-048-verification-is-a-live-commit-then-reveal-exchange.md`. A new decision takes the
next number, and a number is never reused.

An entry's revisit condition names what would show it wrong. Where an automated check
would, it names the check by what it checks or by its behavior's number in the registry. When that condition occurs, the decision is due for review.
It is not automatically wrong.

Each active decision names the areas it belongs to, and `docs/decisions/areas.md` lists
them with what each covers. `index.md` lists each active or not built decision under each
of its areas, by number and title, and `go run ./cmd/decisionindex` writes it from the
entries, so read it before opening any entry, and never edit it.
