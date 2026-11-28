# D-316 — A colleague the user has not named is shown by their claim with the end of their key, and the view asks once to name them

**Date:** 2026-11-28 · **Status:** active · **Areas:** identity, view, commands

**Decision.** A colleague the user has not named is shown by the display name on their latest turn in any room on this machine, followed by the last four characters of their key as the key is written, such as Sam·3f9A, computed each time it is shown and never stored, and lengthened only where two names this machine shows for its colleagues would be identical (D-315, a name the user gave more than one key is shown with the end of each key). With no claim known, they are shown by the name derived from their key, and a message the user may type back names them by key. A command takes the claim with the end of the key as a way to reach them, and refuses it when it fits more than one key. The mark between a name and the end of a key is reserved for telling colleagues apart: a name the user types holding it is refused, so that no name copies how another colleague is shown. The mark may be typed as a full stop, which a name the user gave may also hold, so a form that reads both as a name the user gave and as a name with the end of another key is refused as naming nobody, and the mark typed as shown reaches the colleague with the end of a key. The view asks the user once to name each such colleague, offering their claim as the name so that naming them is one action, with a way to put it off, and never asks about a key whose pairing ended in a mismatch (D-184, a pairing's three endings leave different state). A claim is never a name: it travels to no other machine, and the block given to the model marks it as the colleague's own claim (D-099, the injected block carries the label and says it is the name to use).

**Rejected.**
- *Naming them from their claim when the daemon starts.* It is the automatic adoption D-313 (a colleague has a name only when the user gives one) rejects.
- *Asking at every view until they are named.* A question that never goes away is one a user learns to ignore.
- *Showing their claim alone.* Two keys can claim one name, and nothing on screen would tell them apart.

**Revisit when** a user is found to take a claim with the end of a key for a name they gave.
