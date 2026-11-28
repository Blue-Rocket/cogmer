# D-317 — A derived name is a fingerprint that nobody types, shown beside a colleague not verified or not named and in the colleague list

**Date:** 2026-11-28 · **Status:** active · **Areas:** identity, commands, view

**Decision.** A command finds a colleague by the name the user gives them, by key, or by the name with the end of their key that a colleague whose name another key holds is shown by (D-315, a colleague given a name another key holds is shown with the end of their key), and a name derived from a key finds nobody (D-021, peer names are word pairs derived from the identity, never chosen). The view shows the derived name beside a colleague who is not verified or has no label, on their turns, in a room's guest list and in what it says about colleagues' names, and the colleague list shows it for every colleague as the fingerprint from their key; beside the label of a verified colleague it is left out. A colleague with no label is otherwise shown only by the name they claim, which is not bound to a key (D-094, the name you chose leads in the view, with the derived name beside a colleague not verified or not named). A derived name holds no place among the names a user gives, so a colleague may be given a name that is another key's derived name, and is never given their own, which beside the fingerprint would say nothing. The injected block carries it on every turn, for the model to anchor attribution on (D-090, attribution in the injected block is structured, and nothing of ours is joined to a peer's text).

**Rejected.**
- *Finding a colleague by the derived name.* A colleague given no name was found by it, and once a key was made to derive a verified colleague's name, the name shown beside that colleague reached the other key. `dfce064`.
- *Refusing a name that is another key's derived name.* Nothing types a derived name, so it competes with no name, and the refusal turned a chance match of two word pairs into a name the user could not give.
- *The derived name given as a name, clearing the one the user gave.* Every colleague keeps a name (D-313, every colleague has a name from the moment they are recorded, or is asked about once when none is known).
- *The derived name beside every colleague's turn.* A verified colleague is known by the name the user gave them, and a second name on each of their turns names nobody the user does not know.
- *The derived name beside an unverified colleague only.* A verified colleague with no label would be shown by the name they claim alone, which two keys can claim alike.

**Revisit when** a user is found to tell two verified colleagues apart by the fingerprint, since the view would then need it beside them.
