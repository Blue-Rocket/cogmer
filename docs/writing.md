# Writing

How every document in this repository is written. Each kind of item has a template
below. The rules before the templates apply to all of them.

Every rule has an ID, and a failing check ends its message with the ID of the rule
it enforces, so a failure leads to the rule. Each rule is either checked, meaning a
test fails when the rule is broken, or judgment, meaning no program can tell and
the writer applies it. The `writing-review` skill reviews the judgment rules. IDs
are grouped by section, with gaps, so that a new rule never renumbers an old one.

## Rule index

| ID | rule | enforcement |
|---|---|---|
| W-01 | the words for the people involved | judgment |
| W-02 | put the answer first, in each item, paragraph and list item | judgment |
| W-03 | plain, complete sentences, one idea each | judgment |
| W-04 | state the fact, not a saying about it | judgment |
| W-05 | leave out the process | judgment |
| W-06 | describe the system, not the change | judgment |
| W-07 | numbers with units, dates for observations | judgment |
| W-08 | name a mechanism by what it does | judgment |
| W-09 | cite only what exists | checked |
| W-10 | § names a section of the specification | checked |
| W-11 | give every reference a few words | judgment |
| W-12 | bullets only for real lists | judgment |
| W-13 | backticks only for code | judgment |
| W-14 | bold only for template fields, and openers in `open.md` and `CLAUDE.md` | checked |
| W-15 | no header over a section of three lines or fewer | checked |
| W-16 | do not restate in a closing sentence | judgment |
| W-17 | keep an item short by leaving out kinds of detail | judgment |
| W-18 | every claim is true of what it names | judgment |
| W-19 | nothing durable cites working material | checked |
| W-20 | no em-dash | checked |
| W-21 | none of the words in the table | checked |
| W-22 | a permitted judgment word carries a marker | checked |
| W-23 | none of the other listed words | checked |
| W-24 | no status decoration | checked |
| W-25 | each fact is written in one document | judgment |
| W-26 | a file loaded every session holds what no check covers | judgment |
| W-27 | a present defect is written only in `open.md` | judgment |
| W-28 | the decision log holds only decisions about the system | judgment |
| W-29 | a rule says what to do and why | judgment |
| W-30 | a decision has its fields, in order | checked |
| W-31 | a decision's title states the decision | judgment |
| W-32 | a decision describes only the present | judgment |
| W-33 | a decision uses none of the history words | checked |
| W-34 | an older entry's supporting facts each name a source | checked |
| W-36 | **Rejected.** names only an alternative likely to be proposed again | judgment |
| W-37 | a reversed decision becomes a tombstone | checked |
| W-38 | a partial change rewrites the earlier entry | judgment |
| W-39 | a rewrite keeps every fact | judgment |
| W-40 | an entry records one decision | judgment |
| W-41 | a decision never points to open work | checked |
| W-42 | evidence is cited by the commit that recorded it | judgment |
| W-43 | a new decision clears the bar, and says how in **Why a decision.** | judgment |
| W-44 | a new-form decision names no mechanism, and its title no count or value | checked |
| W-45 | a citation's few words are words of the cited decision's title | checked |
| W-46 | an old-form entry a change must edit is judged against the bar first | judgment |
| W-47 | a choice a test, a comment or the specification could hold takes no decision | judgment |
| W-50 | an `open.md` item names the problem | judgment |
| W-51 | a long `open.md` item holds detail of another kind | judgment |
| W-52 | delete a finished `open.md` item, and say in the deleting commit what it found | judgment |
| W-53 | `open.md` groups items by milestone, and a finished one leaves no record | judgment |
| W-54 | each pattern is followed by a paragraph opening "For example" | checked |
| W-55 | a pattern applies beyond this project, this project follows it, and only a surprising one is loaded every session | judgment |
| W-56 | a pattern names nothing in this repository | checked |
| W-57 | a pattern states one rule, then its reason, then one or two examples | judgment |
| W-58 | a value states a commitment, not a technique | judgment |
| W-59 | nothing cites a value or a pattern | checked |
| W-65 | an explanation cites nothing | checked |
| W-70 | a behavior's `Title` is an observed fact | judgment |
| W-71 | a behavior's `Reliance` starts with what breaks | checked |
| W-72 | a behavior check's error says what changed | judgment |
| W-75 | `README.md` is what somebody should know before installing it | judgment |
| W-76 | `plugin/README.md` is for somebody who has | judgment |
| W-80 | one requirement per paragraph of the specification | judgment |
| W-81 | the specification carries no dates | checked |
| W-82 | every requirement is grounded in a benefit | judgment |
| W-83 | the specification carries no status and no plan | judgment |
| W-84 | the specification cites no decision | checked |
| W-85 | a change to what the user experiences changes the specification with it | judgment |
| W-86 | the specification names no field | judgment |
| W-90 | the form of a commit message | judgment |
| W-91 | a commit that records evidence says how it was run | judgment |
| W-92 | a Claude Code or Cowork conversation is a session, never a task | judgment |
| W-93 | a commit that withdraws a decision says how the reversal was found | judgment |

## The reader

The reader was not here when the work was done. They may be reading months later,
with no memory of the session, looking for one answer. They may not write code.

W-01. Say "user" for someone using cogmer, "colleague" for another user in the same
room, and "maintainer" for someone changing cogmer. Say "person" only where what
matters is a human as distinct from the model or a program: "a person sees only
what the model says". Never say "developer", since a user may not write code. Where
"user" could be read as the role of a message in an agent conversation, as in
a user turn, say which is meant. Say "peer" for a user as cogmer knows them, identified by
the user's key, and "machine" for one of a user's devices, which signs, listens and syncs
for its user. Never say "peer" for a machine.

W-92. In text a user reads, call a Claude Code or Cowork conversation a "session", never a
"task", whichever host it runs in, so that one word names it wherever the user works. Say
"cloud session" only where the text has to tell it apart from a session on the user's own
computer. "Task" keeps its other meanings, such as a scheduled task, and a host's own label is
quoted as the host shows it.

## Rules

W-02. Put the answer first. The first sentence of any item, and of each paragraph
and list item within it, says what is true, what was decided or what is wrong.
Background, evidence and history come after it, and only if the reader needs them to
trust or apply the answer. Never make the reader infer the point of a paragraph from
its supporting details: state the point, then say why it is true.

W-03. Write plain, complete sentences in paragraphs. Use one idea per sentence and
the active voice. When a sentence needs a second reading, split it. Use a pronoun only
where it can refer to one thing. Where it could refer to more than one, repeat the
noun. This holds inside a sentence as much as between sentences: where a sentence
holds a subject, an object or a noun in an earlier phrase, and the pronoun could mean
any of them, write the noun.

W-04. State the fact rather than a saying about it. "A check that cannot fail reads
as protection" makes the reader work out the rule. "Every behavior check has a
test that makes it fail" states the rule.

W-05. Leave out the process. Do not describe how you got to the answer ("Asked
whether…", "Reading it closely turned up…", "The honest result is…"). If the route
matters, because something was tried and failed, record what was tried and what
happened.

W-06. Describe what the system is, not what you changed. "The parser reads the
config at startup", not "Updated the parser to read the config at startup". Change
history belongs in commit messages.

W-07. Give numbers with units, and dates for observations. "16s on 09-22", not "a
few seconds". Say whether something was observed or only read from the code.

W-08. Name a mechanism by what it does, not by our word for it. If a term of our
own has to appear ("watermark", "fence", "the view"), say what it is the first time
it appears in that item.

W-09. Cite only what you have checked exists.

W-10. The mark § always names a section of the specification. Refer to a section of
the same document in words: "section 4", not "§4".

W-11. Give every reference a few words. "D-054 (verification gates
synchronization)", not "D-054". W-45 says where a decision's few words have to be words of its title.

W-12. Use bullets only for real lists: options, steps in order, items to compare.
Do not break an explanation into bullets.

W-13. Use backticks only for things that appear in code or at a terminal:
identifiers, file names, commands, environment variables. Not for emphasis.

W-14. Use bold only for an item's opening sentence in `open.md`, for the opening
sentence of a paragraph or a list item in `CLAUDE.md`, and for the field names the
templates define. Nowhere else. In particular, do not open a paragraph with a bold
label and a fragment ("**Where the code lives.** Signaling needs…"), and do not use
bold for emphasis inside a sentence. If a thing needs a name and an explanation,
write a sentence. `CLAUDE.md` is read by the model at the start of every session,
and a bold opening sentence lets the model and a maintainer who skims pick out each
rule from its reasons.

W-15. Use headers only on sections long enough to need one. A three-line section
does not.

W-16. Stop when the item has said what it needs to. Do not restate it in a closing
sentence.

W-17. Keep an item short by leaving out kinds of detail, never by compressing what
belongs in it. Each template says what an item holds, and process, history and
restated decisions are not among them. An item that holds only what belongs is not
too long, whatever its length. An allusion or an aphorism in place of an
explanation makes an item shorter and fails the reader.

W-18. Every claim is true of what it names. A count, a line number, a quotation, and
what a citation says its source holds must each match the source. When the source
can change, as a line number or a count can, say which version the claim describes:
a commit, or a date. A citation that resolves to a real entry but attributes to it
something it does not say breaks this rule, although W-09's test passes.

W-19. Working material lives in `docs/work/`. It serves one open item, such as a
checkpoint of a rewrite in progress, and is deleted with that item. It may use the
**Run:** and **Result:** fields to record a run. Nothing durable cites it, because
the citation would outlive it: only `docs/open.md` and other working material may.
A fact in it that stays true after its item is done moves to a durable record or an
open item before it is deleted.

## Words and marks to avoid

W-20. Do not use an em-dash. The one allowed is the one in a decision's heading,
`# D-NNN — <title>`. The em-dash is banned for what it usually does here: it lets
a finished sentence carry a second idea, often as a twist or a reveal ("handshakes
— seconds of work"), or holds a sentence open around an aside. Replacing it with a
comma or a semicolon keeps that structure and defeats the rule. Split the sentence
instead: use two sentences, or a colon only when what follows explains or lists what
came before.

W-21. Do not use the words in this table.

| avoid | use instead |
|---|---|
| "load-bearing" | say what depends on it |
| "honest", "honestly" | drop it; state the fact |
| "the point", "is the point" | say what the thing is for |
| "not merely" | "also", or two sentences |
| a British spelling, such as "behaviour", "judgement" or "recognise" | the American spelling |

W-22. Use "precisely" and "exactly" only where the word carries meaning, and
"deliberately" only where it contrasts with an accident; otherwise
drop it. A use that stays carries a marker directly after the word, giving the
reason it stays. The marker is an HTML comment, so it does not show when the
document is rendered:

```markdown
The relay was chosen deliberately<!-- writing: contrasts with an accident -->.
```

No other word takes a marker. Nothing in the text separates a permitted use from an
emphatic one, so without a marker the test could only fail every use or none. A list
of exceptions by file and line in the test would move with every edit above them,
and would keep the reason away from the word it excuses. Nothing checks that a
marker's reason is true.

W-23. Also avoid: leverage, utilize, robust, seamless, comprehensive, ensure,
nuanced, testament, tapestry, delve, crucial. Say what actually happens.

W-24. No status decoration: no check marks, emoji, "Note:" or "Important:".

## Where a thing is written

The table in `CLAUDE.md`, "Where a thing gets written down", names each document and
the question it answers.

W-25. Write each fact in the one document whose question it answers, and nowhere
else.

W-26. A file loaded into every session, such as `CLAUDE.md`, holds only what no check
covers: a prohibition, a judgment, a residual risk. Where a test or a behavior
check covers a fact, the file points at the check and states the rule that depends
on it, because the unchecked copy is the one that goes wrong without anybody seeing.

W-27. A defect in the present code is written only in `open.md`. A sentence about
what the code gets wrong is false once the defect is fixed, and in a decision or the
specification it makes the text around it false with it.

W-28. The decision log holds only decisions about the system: what it does, and the
detail beneath the specification. How a document is written, where a thing is
written, and how the documents are checked are rules in this guide, where a rule and
its reason can be corrected together. The log is the directory `docs/decisions/`, one file
for each decision, which every check of decisions reads.

W-29. A rule in this guide states what to do. It gives a reason only where the rule
would surprise a reader, and the reason says what the rule protects, in general
terms, never what happened while the rule was absent. It names an alternative only
where a maintainer would otherwise be likely to propose it again, in one sentence.

## Templates

### A decision (a file in `docs/decisions/`)

A decision entry reminds a reader what was chosen and what persuaded us, in under a
minute. It is not the story of how the decision was reached, and what was observed
on the way is cited under W-42.

W-84 says how a decision relates to the specification.

The log holds entries in two forms. An entry is in the new form when it holds **Why a
decision.**, and every entry numbered above 455 is. The new form holds a choice and
nothing that changes when the code carrying it out changes, because, in the
maintainer's words on 2026-12-21, "The measure of a decision's fitness is its
timelessness." An entry in the old form keeps the old form until a change has to edit
the entry, and W-46 then decides whether the entry is rewritten in the new form, merged
into another entry, or retired.

```markdown
# D-NNN — <the choice, as a statement, with no count or value>

**Date:** YYYY-MM-DD · **Status:** active | not built · **Areas:** <one or more>

**Decision.** <What is chosen and the reason that persuaded us, in two or three plain
sentences, in the terms the specification uses. The first sentence must make sense on
its own.>

**Why a decision.** <Which later changes this governs, and why no test, no code, no
comment at one place and no line of the specification could hold it instead.>

**The maintainer's words.** <Where the choice was the maintainer's: their words, quoted,
with the date, and the question when the words answer one.>

**Rejected.**
- *<Alternative.>* <Why not, in one or two sentences.>

**Limits.** <What this does not decide.>

**Revisit when** <a condition somebody could observe>.
```

A decision is not built when the program built from the commit that holds it lacks code that
does what it decides, and active when that code is written and tested. A decision whose code is
written and tested is active even while what it decides waits on a step outside the program,
such as a key the root signs, a file a domain serves, a page published or a hosting service
run, and `docs/open.md` names that step. Code that is tested and has not been seen working
for users, such as between two machines or at a real domain, is active too, and `docs/open.md`
says what has not been seen. A status read this way changes with the code, and not with the
step that lets users reach the code.

Only an old-form entry has **Support.**, and an old-form entry that has the field keeps
it until the entry is rewritten.
**Limits.** is rare: an entry has one only when something that nothing checks could hurt
a reader who did not know it, and it states only scope, what the entry does not decide.

W-30. An entry follows its form's template. Every entry opens with a **Date:** line
whose status is "active" or "not built" and which ends with **Areas:**, a
comma-separated list of one or more areas from `docs/decisions/areas.md`, and then has
**Decision.** An entry in the new form then has **Why a decision.**, an optional **The
maintainer's words.**, **Rejected.**, an optional **Limits.** and an optional **Revisit
when**, in that order, and no **Support.** An entry in the old form has, after
**Decision.**, an optional **Support.**, an optional **Rejected.**, an optional
**Limits.** and an optional **Revisit when**, in that order. Omit an optional field when it has nothing to hold. Every entry numbered
above 455 is in the new form, so that a new entry cannot be written in the old form by
leaving out **Why a decision.**

W-31. The title is the decision, not the topic: "`stop` finds a daemon by the
addresses it holds", not "Stopping the daemon".

W-32. An entry describes the decision as it stands now, so that a reader can
understand what we do with as little to hold in mind as possible. It says nothing
about what was there before: not what the system used to do, not what this
replaced, not who asked or what happened on the way. A decision states only what it
decides. Something decided elsewhere appears only when the reader needs it to apply
this one, and then as a citation with a few words, not restated.

W-33. Words that describe the system as it stood when the decision was made
("stays", "is kept", "continues to", "already", "no longer", "used to",
"previously", "replaced") are history whatever their tense, and an entry uses none
of them.

W-34. Every item under an older entry's **Support.** has a source, and the source is where the fact
is kept: a § section of the specification, a decision, a behavior such as B04, a
file named in backticks, a commit, or a URL. A commit is cited as `<commit>` for its
message, or as `<commit>:<path>` for a file as that commit holds it. If the only
record of a fact would be the decision itself, commit it first, usually in a commit
message under W-91, and cite that commit.

W-36. **Rejected.** names an alternative only where a maintainer would otherwise be
likely to propose it again, which is the test W-29 sets for a rule. An alternative
that nobody would propose again is left out. An old-form entry with none omits the
field, and a new-form entry always has one, since W-43 records no choice without such
an alternative.

W-37. When a decision reverses an earlier one, the earlier entry is replaced by a
tombstone. A tombstone keeps the number and the title, so that references to it
still resolve, and nothing else:

```markdown
# D-NNN — <original title>

**Status:** withdrawn YYYY-MM-DD. Replaced by D-MMM (<words>).
```

The replacing decision's **Rejected.** names the withdrawn approach in words, not
by its number, and says why it does not hold, citing the evidence under W-42. A
withdrawn decision is the alternative most likely to be proposed again, and the
reason against it has to stay where it can be corrected.

A decision that W-28 places in this guide becomes a tombstone of a second kind,
naming the rule that holds it, or the section when no one rule does:

```markdown
**Status:** moved YYYY-MM-DD to `docs/writing.md`, W-NN (<words>).
**Status:** moved YYYY-MM-DD to `docs/writing.md`, "<heading>".
```

A decision that is a plan for the work rather than a decision about the system, such as
an order to do things in, becomes a tombstone of a third kind. A plan is ephemeral
(W-53), so nothing replaces it and nothing records it elsewhere:

```markdown
**Status:** removed YYYY-MM-DD: a plan for the work, not a decision about the system (W-53).
```

An entry that W-46 does not carry into the new form becomes a tombstone of a fourth or
fifth kind. Neither reverses anything, so neither needs a **Rejected.** elsewhere, and
each names the commit that holds the entry's last full text, for a reader holding a
citation written against it:

```markdown
**Status:** merged YYYY-MM-DD into D-MMM (<words of its title>). Last full text: `<commit>:docs/decisions/<file>`.
**Status:** retired YYYY-MM-DD to the code and tests that cite it. Last full text: `<commit>:docs/decisions/<file>`.
```

An entry is merged only into an entry in the new form that holds the merged entry's
principle. A
retired entry is cited by the code, the tests, the scripts or the plugin that now hold
what it decided, each with a comment giving the reason, and a reader of that comment
reaches the old text through the tombstone.

W-38. When a later decision changes only part of an earlier one, rewrite the earlier
entry so that it states only what still holds, and name the removed part in the
later decision's **Rejected.** in the same way. A later decision that makes an
exception to an earlier one for a narrower case changes no part of it, so the earlier
entry is left as it is, and the later one says it is an exception, citing the earlier
one. The later entry states only how it departs from the earlier one, and neither
restates the earlier one nor says where else it holds. An earlier entry then never has
to name every exception made after it.

W-39. When rewriting an entry in its own form, keep every fact, reference and number
from the original, either in the entry or in the commit it now cites. Remove one only
by saying in the commit message what was removed and why. A rewrite into the new form
keeps the choice, its reason, every alternative a maintainer would still propose and
the maintainer's words, and leaves out what W-44 keeps out of the new form, once each
fact it leaves out is held where W-43 sends it. Its commit message names the kinds of
text left out and where each went, not each fact. The rewrite drops **Support.**, and the
commit message names it among the kinds left out.

W-40. An entry records one decision. A second decision, one that has alternatives
of its own and could be reversed without reversing the first, gets its own entry.
Two signs that an entry holds more than one: a title joining two statements with a
semicolon or "and", and a paragraph opening with a bold statement that is not a
template field. When an entry is split, the decision most citations mean keeps the
number, each other decision takes the next number, and every
citation of the old number is checked against its few words (W-11) and pointed at
the entry that now holds what it describes. A second decision that another entry
already holds folds into that entry rather than taking a number. An entry that a later
decision has changed in part is rewritten to what still holds (W-38) before it is
split, so that nothing reversed is copied into a new entry.

W-41. A decision never points to open work: not to `docs/open.md`, not to working
material in `docs/work/`, and not to a task in a tracker. Open work is deleted or closed when it is resolved, so a pointer to it
is written knowing it will go stale. **Limits.** states the decision's scope, what it
does not decide, which stays true after a later decision settles the question. The
open item points the other way, citing the decision it concerns: "D-123 (finding a
daemon by the addresses it holds) leaves undecided whether…". The same holds for the
specification, which W-83 keeps free of plans.

W-42. Evidence of a past run is cited by the commit that recorded it, as
`<commit>:<path>` for a file or `<commit>` for a message, and no document retells it.
What someone else's software does is a behavior in `cmd/cogmer/behaviors.go`, and
what cogmer's own code does is a test. A commit never changes, so a citation of it
needs no upkeep, while a retelling is a new set of claims about the run that every
edit has to check against the original again. A findings document kept in the tree
is that retelling. A reader has to run `git show` to read the evidence, and evidence
has to be committed before anything can cite it.

W-43. A new decision is recorded only when it clears all four of these tests, and its
**Why a decision.** says how it clears the first and the third:

1. It governs more than one later change. A choice that one change makes and no later
   change needs to know is that change's, and its commit message holds it.
2. A maintainer would plausibly propose an alternative again, and **Rejected.** answers
   it with a reason that still holds (W-36).
3. Nothing at one place can hold it instead: not a test, not the code, not a comment
   beside the code it concerns, and not a line of the specification (W-47). What one
   function, one file or one test carries is held
   there, where the maintainer about to change it reads it.
4. It stays true after the mechanism carrying it out is replaced. A statement that
   changes when a value, a file, a page or a list of places changes is mechanism, which
   W-44 keeps out.

A choice that fails a test is not lost. It is written where its kind is kept: the reason
for a value, a name or a step in a comment at the code, citing the decision it serves if
one does; what the code must keep doing in a test whose name states it; what someone
else's software does in the behavior registry; what a run showed in the commit that
recorded it (W-42); a flow walked through step by step in `docs/explanations/`; a plan
in `docs/open.md`. A choice that applies a decision already recorded, such as a new page
following a rule the log holds, is an instance of that decision and takes no entry: the
code that carries it out cites the decision. The bar answers what the maintainer asked
for on 2026-12-21: "we need more gravity around why a new decision is justified and why
an old decision's continuance is justified".

W-44. An entry in the new form names no mechanism. Its title and its fields, other than
the **Date:** line and **The maintainer's words.**, name no file, path, URL, flag, environment variable,
function or other code, and hold no numeral outside a citation of a section, a decision,
a behavior or a commit. A count, a value, a version, a date and a list of the places a
rule covers each change while the choice stands, and each one written in an entry turns
a change to the mechanism into a change to the decision. A value that is itself the
choice is described by what it does, and the code holds it. A count spelled out in words
breaks this rule as a numeral does, although the test cannot see it. The rule answers
what the maintainer said on 2026-12-21: "I feel like the decisions are too granular,
too prescriptive, to[o] enumerative."

W-45. The few words of a citation of a decision (W-11) are words of the cited decision's
title, in its order, with none added: "D-054 (verification gates synchronization)",
whose title opens with those three words. A reader then finds the entry by its words,
and a renamed title shows every citation that still glosses the old one. A commit that
changes a decision's title, or rewrites an entry into the new form, runs
`go run ./cmd/citetitles D-NNN` for that decision before the change is staged. The
program replaces the few words of each citation this rule fails with the title itself,
or adds the title where a new-form entry's first citation of a decision has none,
reading the files and the citations as the checks below do. It lists each citation it
leaves for a person: one that names a tombstone, one inside a quotation, one of a title
holding a parenthesis, and, in a new-form entry, one of a title holding code or a
number, which W-44 keeps out of it. A second run changes nothing. A
person edits few words by hand only to shorten a replaced title to fewer of its words.
The maintainer chose the replacement on 2026-12-22: "let's switch to your recommended
new approach to decision recording, including use of deterministic replacement of
citation titles". A new-form entry gives
the few words at the first citation of each decision it cites, and cites no tombstone,
but the entry that holds the tombstone's substance. Wherever else a new-form decision is
cited with few words in parentheses, the same holds. A citation of an old-form decision
outside a new-form entry answers only to W-11 and W-18 until that decision is rewritten.

W-46. An old-form entry continues only while it would clear W-43 today. When a change
has to edit one, because the change reverses it or part of it (W-37, W-38), splits it (W-40)
or contradicts it, the entry is judged against W-43 first:

- If it clears the bar, the same commit rewrites it in the new form under its own
  number, together with each other decision the change has to edit for the same reason.
  Entries that state the same principle are merged: the one most citations mean holds the
  principle, and each other becomes a merged tombstone (W-37).
- If it fails, what it holds moves where W-43 sends a choice that fails the bar, and the
  entry becomes a retired tombstone, or a merged one when another entry holds what is
  left of it (W-37).

The commit says, for each entry judged, which way the judgment went and why. Nothing is
rewritten only because it is old, and a change rewrites only the entries it has to
edit. An edit that only keeps a citation resolving, or its few words true, does not
change the entry and needs no judgment. The rule follows what the maintainer proposed on
2026-12-21: "change the way we write decisions and the criteria for a new decision but
only change the existing ones gradually as we run into conflicts that would best be
solved by rewriting the decisions involved to match newer standards".

W-47. Where a choice could be held is settled before W-43's tests are applied. A choice
that one test pins down is recorded in that test's name and a comment in the test, citing
the decision it serves if one does. A choice that is a requirement the user sees is a line
of the specification (W-85). A choice that one comment beside the code it concerns can
carry is that comment. Only a choice that binds several places at once, which none of
these could hold alone, goes on to W-43's tests. The rule protects every later change to
an area, since each one reads the entries there, and an entry that a test could hold costs
each of those changes while guarding nothing the test does not. It governs a new decision,
and an existing entry is judged against it only when W-46 has a change judge that entry.

### An item in `docs/open.md`

```markdown
**<The problem or task, in one sentence a reader could act on.>** <What happens
now, observed or read from the code, with the date. Who it affects and how.>

<What would fix it. If there are several options, list them, each with its cost.
If something is unknown, say what would answer it.>
```

W-50. The opening sentence names the problem, not the fix: "`/cogmer:self-status`
on first use fails instead of answering", not "Make cli.sh exit 0".

W-51. An item past about 25 lines usually holds detail of another kind: the record
of a run belongs in a commit message (W-42), and the reasoning for a choice in a
decision. A finding is something learned that bears on the item's problem, whether
from a run, a document, the code or reasoning. A finding that says why the item is
open, why a path is blocked or what an option costs stays in the item, with its
source.

W-52. Delete an item when it is done; never mark it done. The commit that deletes an
item says what the item's findings were and what ended the item, and cites the
commits that recorded the runs those findings rest on. A decision the item produced
cites the deleting commit.

W-53. `docs/open.md` groups its items by milestone: a set of related functionality,
named in a sentence that opens the milestone's section. The section is deleted with
its last item, and nothing records or refers to a milestone once it is gone. An order for the remaining work, when one helps, is the
order of the sections, and changes as the work does. A plan is ephemeral: the more
of it is done, and the more the work teaches, the less of it still holds.

### A pattern (`docs/patterns.md` or `docs/patterns-standard.md`)

```markdown
<The rule, as an instruction any project could follow.> <Why it holds, in general
terms.> <Its common name, when it has one: "This is often called ...".>

For example, <how the rule plays out in a project of another kind, such as a web
shop or a notes app.> <A second example, when one alone would leave the rule
unclear.>
```

W-55. The patterns are a selection: general techniques, each of which could apply to
hundreds of other projects, chosen because they suit this project and followed by it.
A pattern is stated in neutral, general terms, so that its rule, its reason and its
examples would read the same in any project that chose it. A pattern is a technique:
a way of building, with a mechanism a reader can apply to code or data. A commitment
about whom the project serves is a value, in `docs/values.md`. A choice that makes
sense only here is a decision, in `docs/decisions/`. A pattern this project does not
follow belongs in no list of its. Other documents may apply a pattern to this
project; a pattern never refers to anything specific to this project.

A pattern goes in `docs/patterns.md` when it changes what a maintainer would do by
default, because this project's choice differs from common practice or from a first
instinct. `CLAUDE.md` imports that file, so every session reads it, and a pattern
there corrects a default the session would otherwise follow. Every other selected
pattern is a standard practice and goes in `docs/patterns-standard.md`, which a
session reads when designing a change. No pattern is in both. A session follows the
standard practices without being told, so loading them into every session would spend
its context for nothing.

W-56. A pattern names nothing in this repository: no decision, no section of the
specification, no behavior, and not the project's name. A pattern stated in this
project's terms goes stale when those terms change, and cannot be read in another
project.

W-57. A pattern states one rule, as an instruction, and then the reason it holds. It
then gives one or two short examples of how the rule plays out in a hypothetical
project of another kind, such as a web shop or a mobile app that syncs notes. An
example never refers to this project: not its code, its components, its terms or its
name, and not a situation a reader would recognize as this project's. An example
shows a reader how to apply the rule, and one drawn from this project would tie the
pattern to terms that change and to a design the reader may not share. A pattern
whose rule has a common name in published catalogs may give it, in the form "This is
often called fail-safe defaults.", after the reason. A pattern holds one rule, so two
techniques that are often used together are two patterns. A pattern has no ID.

W-54. Each pattern is followed by its examples, in a paragraph of its own that opens
"For example,". The first paragraph of each patterns document introduces it and is
not a pattern. A reader finds where a rule ends by that opening, and a pattern with no
example leaves the reader to work out how the rule applies.

### A value (`docs/values.md`)

```markdown
<The commitment, as a statement of what this project holds itself to.>
```

W-58. A value states a commitment about whom this project serves and what it owes
them. It is not a technique, so no mechanism follows from it alone, and it may name
this project. A value has no ID.

W-59. Nothing cites a value or a pattern. No decision, specification
section, open item or line of code refers to one: `CLAUDE.md` imports
`docs/values.md` and `docs/patterns.md`, so every session reads them whole, and
names `docs/patterns-standard.md` for a session designing a change.

### An explanation (`docs/explanations/`)

An explanation walks a reader through how something works, in whatever form
teaches it best. W-65 is the only rule in this guide that applies to it.

W-65. An explanation cites nothing: no decision, no section of the specification
and no behavior. It says what the cited entry would have held instead. A citation
has to be kept in step with the entry it names, and an explanation is written once
and read long after.

### A behavior-registry entry (`cmd/cogmer/behaviors.go`)

W-70. `Title` states the behavior as an observed fact, in the present tense:
"UserPromptSubmit stdout is injected into the pending turn".

W-71. `Reliance` is for somebody debugging at 2am. It starts with what breaks: "If
this changes, <what breaks>. <How it shows up, or that it fails silently>."

W-72. The error the check returns says what changed and where to look next.

### The two READMEs

W-75. `README.md` is what somebody should know to use cogmer or to work on it, before
they have installed it. It must say whether cogmer is ready for general use, what
cogmer is, how to install it, and what it does not do. It holds no history: what was
tried, and what it showed, is in the commits (W-42). A README that serves both
audiences serves neither in its first screen, since one reader wants the install
lines and the other wants what is unfinished.

W-76. `plugin/README.md` is for somebody who has installed cogmer. It must include
the command reference and where the hooks look for the binary. Neither README
repeats the other. Apart from whether cogmer is ready for general use, neither says
what is built or unfinished, which is in `open.md` (W-25).

### A requirement in the specification (`Shared Claude Sessions.md`)

W-80. State one requirement per paragraph, in the present tense: "The daemon stops
only a process it has identified as a cogmer daemon." Give at most one sentence of
reason. No evidence and no history. Evidence has a method, a date and a version,
and a requirement has none, so evidence written as a requirement reads as timeless
and goes stale without anything in the sentence saying so.

W-81. The specification carries no dates.

W-83. The specification carries no status and no plan. Nothing in it says what is
built, finished, partial, deferred or next, and nothing orders the work: actions not
yet taken are in `docs/open.md`, and what has been built is the code. A requirement is stated the same
way whether or not it is met yet. Status in the specification goes stale with every
commit, and a reader cannot tell a requirement from a report.

W-84. The specification is upstream of the decisions, and cites none of them. It is
more concerned with describing the system as the user experiences it, constraining
the system's boundaries, and avoiding negative outcomes. Decisions are smaller
grained: they record the choices beneath the specification that are too mundane or too
technical for it, stated so that they outlast the mechanism carrying them out (W-44).
A decision need not relate to the specification; one
that does extends a requirement's implementation detail or details a necessary
exception to it, and cites the requirement's § section. Nothing in this rule requires
detail to be moved out of the specification. A requirement that pointed to a
decision for its reason would read as unfinished wherever the log says more, and
would point at a tombstone once the decision was withdrawn. Restating decisions in
the specification instead fills it with detail no user experiences, and the two
copies drift apart.

W-85. A change to what the user experiences changes the specification in the same
commit as the decision or the code that makes it.

W-86. The specification names no field. It describes what a thing carries, such as
a room's identifier or the session a turn came from, and the code names the fields.

W-82. Every requirement is grounded in a benefit to the user or to the product
owner, and its sentence of reason says what the benefit is and whose it is. A
requirement that benefits neither does not belong in the specification. Where a
requirement gives up privacy or decentralization, the benefit must be to the users it
affects, a user's colleagues included, and a benefit to the product owner alone does not
justify it (D-115, a centralized component must trace to a disclosed tradeoff that
benefits the users it affects).

### A commit message

```text
<What changed, in the imperative, under about 60 characters>

<What was wrong or missing, and how it showed. What changed. How it was
checked, if it was.>

Co-Authored-By: …
```

W-90. Write for somebody reading `git log` who wants to know whether this commit
matters to them. Wrap at 72 columns. The body is usually 3 to 10 lines.

W-91. A commit that records evidence for a decision to cite says, in its message or
in a file it adds, when the run happened and on what machines and versions, what was
done, enough to repeat it, what was seen, and what the run does not show. It records
observations, never instructions: what to do about them goes in `docs/open.md`.

W-93. A commit that withdraws a decision says in one plain sentence how the reversal
was found: by a probe, the user, a usability run, a test, an adversarial review, or a
later decision. Counting reversals by cause is then a search of `git log`, which
the decision's **Rejected.** cannot serve, since W-36 limits it to alternatives likely
to be proposed again.

## Enforcement

`scripts/check-docs.sh` runs the tests below that read documents, and the tests of those
checks and of the programs that rewrite citations and write the index of decisions, in
about 6s once the test program is built, as observed on 2026-12-30. Run it after editing any document and before any
suite, since the suite reports the same failures minutes later.

`TestDocumentsFollowWritingGuide`, in `cmd/cogmer/writing_test.go`, checks every
document a person reads: the Markdown files at the repository root, in `docs/` and
in `plugin/`. It reports each word and mark listed above, with its line, except that working material
is not checked for spelling, since it quotes earlier text. The files
in `plugin/commands/` are instructions to the model and are not checked.

The test parses each document with `github.com/yuin/goldmark` and checks only the
prose, because the rules govern prose and the documents quote code that breaks them:
the decision template's own heading, with its em-dash, sits in a fenced block. Code
spans, code blocks and text inside HTML blocks are not checked. goldmark is pure Go,
so every target still builds with `CGO_ENABLED=0`. The daemon also uses it, to render the
Markdown in a turn for the view. goldmark can split one sentence into several text
nodes, so the test joins a document's prose before matching a phrase. Scanning lines
with regular expressions would need its own handling for indented code, code spans
and table cells, and each one missed reports a problem in text no rule governs.

A use of "precisely", "exactly" or "deliberately" passes only with a marker
directly after it (W-22). The test also reports a marker that gives no reason, and a
marker that follows no word it can excuse.

Documents not yet rewritten are listed in `writingNotYetRewritten` and exempt. The
test fails when a listed document passes, so that it comes off the list in the
commit that rewrote it. This guide is never checked, because it quotes every word
it bans. The word and structure checks skip `docs/explanations/`.
`TestExplanationsCiteNothing`, in `structure_test.go`, checks only W-65 there,
reading code spans as well as prose.

`TestCitationsNameThingsThatExist`, in `cmd/cogmer/citations_test.go`, checks
every citation in the documents, the Go sources, the scripts and the plugin. Each
D-NNN must have a file in `docs/decisions/`, each § a numbered heading or
numbered step in the specification, each BNN an entry in the behavior
registry, and each `<commit>:<path>` a file that commit holds. No document is exempt. A decision that was withdrawn keeps its tombstone,
so citations of it still resolve.

`structure_test.go` checks the structure the templates set. Bold appears only as a
template's field names, in decisions and working material, as the opening of an item
in `open.md`, and as the opening of a paragraph or list item in `CLAUDE.md`. No header sits over a section of three
lines or fewer; a document's title, the headers a template defines, the
specification's numbered headings, which § citations name, and the area headers of the
index of decisions are exempt.
The specification carries no dates and cites no decision. No document other than `open.md` and working
material cites `docs/work/`. Neither patterns document names a decision, a section,
a behavior or the project itself. Each pattern in them, which is every paragraph
after the first that does not open "For example", is followed by one that does. No
document other than `CLAUDE.md` names the values document or either patterns
document. These checks share the exemption list with the
word check. No length limit is checked, because a limit is met most cheaply by
compressing, which is the failure W-17 describes. The header rule is not such a
limit: what it asks for is removing the header.

`TestBehaviorRelianceStartsWithWhatBreaks`, in `structure_test.go`, checks that
each behavior's `Reliance` starts "If this changes".

`TestLaterDecisionsFollowTemplate`, in `structure_test.go`, checks every decision,
reading the log as Markdown so that a field name inside code does not count as the
field. It checks W-30, W-33, W-34 and W-41 on each, reading each area against
`docs/decisions/areas.md`; for W-41 it
rejects a mention of `open.md` or `docs/work/`, or a link to a ClickUp, GitHub issue,
Jira or Linear task. Every tombstone,
whatever its number, must hold only its status line. A withdrawn entry must name the
decision that replaced it, and that decision must have a **Rejected.**. A moved
entry must name a rule or a heading this guide holds. A removed entry must say that it
was a plan, with W-53. A merged entry must be merged into a new-form entry, with words
of its title, and a retired entry must be cited by the code, the tests, the scripts or
the plugin; each must name its own file as its last full text. On a new-form entry the
test also checks W-44, reading code spans and links as well as prose and leaving out
**The maintainer's words.**, and W-45. A new-form entry is required to have
**Rejected.**, and no other part of W-43 is checked.

`TestCitationsOfNewFormDecisionsUseTheirTitles`, in `citations_test.go`, checks W-45
wherever else the citation check reads, joining a comment's lines so that a citation
wrapped across them reads whole. Both tests read citations through
`internal/citetitle`, which `cmd/citetitles` uses to rewrite them, so the program
rewrites what the tests report and nothing else. The tests of both packages show the
program rewriting each kind of failure that needs no judgment, and changing nothing on a
second run.


`TestDecisionFilesAreNamedForTheirHeadings`, in `cmd/cogmer/decisionlog_test.go`, checks
that each file under `docs/decisions/` holds one decision, that its name carries that
decision's number and a slug of its title, and that no number appears twice.
`TestAreasEachSayWhatTheyCover`, in the same file, checks that each row of
`docs/decisions/areas.md` says what its area covers.
`TestTheDecisionIndexIsWhatTheCommandWrites`, in the same file, checks that
`docs/decisions/index.md` is what `go run ./cmd/decisionindex` writes from the decisions'
headings and date lines: each active or not built decision under each of its areas, by
number and title. A change that adds a decision, changes a title, an area or a status, or
makes an entry a tombstone runs the command in the same commit, and nobody edits the index
by hand.

`TestWritingRulesAreIndexed`, in `cmd/cogmer/writingrules_test.go`, checks that
the rule index above and the checks agree. Every rule in the index has a paragraph
starting with its ID. Every rule marked checked is cited by some check's message,
and every ID a check cites is in the index and marked checked.

The `decision-consistency` skill runs once for each candidate, when its branches are merged
into `staging`, over every decision that differs from the remote's `staging`, and not after
each edit or for each branch. The merge into `staging` is where one branch's decisions are
first read beside another's. It reads each changed decision beside the
decisions it cites, those that cite it, and the index lines of its areas, opening only the
entries whose titles bear on it. It records the text it read under that text's hash, and the
push hook asks for it only before a push to `staging` or `main`, and only for a decision
whose present text no run has read. It also reads
the judgment rules for decisions that no test can: whether a changed old-form entry was
judged under W-46, and which old-form entries in the changed decisions' areas nothing
outside the log cites, as candidates for that judgment. It reports and changes nothing.

The rules no test can decide are reviewed by the `writing-review` skill in
`.claude/skills/writing-review/`, which a maintainer runs. Run it on a document
before taking it off the exemption list, and on a change to a document before
committing it. It runs the checks above on the named documents whether or not they
are exempt, reviews the rest, and reports findings without changing anything. It
reads this guide in full each time and restates none of its rules. Every finding
quotes the text it is about, and `TestReviewFindingsQuoteTheirDocuments` in
`review_test.go` drops any finding whose quote is not in the file, because a model's
review can name text that does not exist. The review is not part of `go test`,
because it would need the network and a model, cost money on every run, and give
different results from run to run. Its judgment is not reproducible, and nothing
runs it unless somebody asks.
