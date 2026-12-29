# D-475 — A name in cogmer's own words to a model is written as a quotation

**Date:** 2026-12-29 · **Status:** active · **Areas:** trust, commands, identity

**Decision.** Wherever cogmer's own words to a model name a colleague by a name a person chose, the name the colleague gives themselves or the name the user gave them, the name is written as a quotation that the name cannot close. A colleague sets their own name as free text, and the user may give a colleague the name that colleague offered, so a name written into one of cogmer's sentences as it stands could read as part of the sentence, which the model takes as cogmer's. A quotation marks where the name starts and ends, and it holds no line break, since a line break inside it is written as an escape, so the name cannot carry a passage that stands apart from the sentence around it; a turn, which holds passages of its own, needs the fence (D-040, the injected block is fenced with an unforgeable value). A name derived from a key, and a key, which nobody chose, are written as they stand.

**Why a decision.** It governs every sentence of cogmer's that names a colleague to a model, wherever it is given, now and later. Those are written in many places, each by somebody thinking about what the sentence says rather than about who chose the name inside it, so no test, code or comment at one place could hold it.

**Rejected.**
- *Putting a command's whole output inside the fence that holds colleagues' turns.* The output carries cogmer's own instructions to the model, and inside the fence they would read as a colleague's words.
- *Removing from a name the characters that could make it read as an instruction.* No set of characters tells a name from an instruction, since an instruction can be written in letters and spaces.
- *Quoting only the name a colleague gives themselves.* The name the user gave can be that same name, offered to the user as the name to give, and telling the two apart at each place would make every place a judgment.

**Limits.** It does not decide which of a colleague's names a sentence uses (D-467, a session is told at its next prompt what its user changed about its room outside it), what a name may hold, or how the view shows a name, since the view is read by a person and not given to a model.

**Revisit when** a model is found to take an instruction written inside a quoted name as one addressed to it.
