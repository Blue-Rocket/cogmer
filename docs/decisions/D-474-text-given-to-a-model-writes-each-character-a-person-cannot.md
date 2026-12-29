# D-474 — Text given to a model writes each character a person cannot see as an escape

**Date:** 2026-12-29 · **Status:** active · **Areas:** trust, capture

**Decision.** Wherever cogmer gives a model text that another machine wrote, each character a person reading it would not see is written inside the encoding as a visible escape, and the text read out of the encoding is the text that went into it. A colleague's words reach the model as written (D-040, the injected block is fenced with an unforgeable value), and a turn cannot carry words that the model reads and that the user, reading the same turn, does not see. It is not the escaping by hand that D-081 (untrusted turns in the injected block are JSON) rejects: it changes characters only inside the encoder's strings, and the text read out of them is identical.

**Why a decision.** It governs every way text from another machine reaches a model, now and later. Those ways are written in different places, so no test, code or comment at one place could hold the rule for the next one.

**Rejected.**
- *Removing the characters from a turn.* A colleague's words are not the system's to edit, and a turn about such characters would lose what it names.
- *Leaving the characters as they are and relying on the framing around the turns.* The framing tells the model what it is reading, and the user, who cannot see the characters, cannot tell what the model read.

**Limits.** It does not decide what the view shows of such characters, since the view is read by a person and not given to a model. Characters that join or steer the shaping of visible text, as in some emoji and some scripts, are escaped too, which makes such text harder for a person to read in what the model was given, and leaves what the model reads unchanged.

**Revisit when** a model is found to read an escape as the character it stands for, or a host is found to show these characters to the person reading the session.
