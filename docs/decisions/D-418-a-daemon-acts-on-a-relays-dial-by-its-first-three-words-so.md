# D-418 — A daemon acts on a relay's dial by its first three words, so that a relay can add words to a dial

**Date:** 2026-12-03 · **Status:** active · **Areas:** transport, daemon

**Decision.** A daemon acts on a frame from its relay whose first word is `dial` and which has three words or more (D-338, a dialer reaches a machine through the relay by its key, and first at a public name when it knows one), by its first three. A relay of a later design can then add words to a dial and still reach the daemons in use, which do what their own release does until their users upgrade them.

**Rejected.**
- *A dial acted on only when it has three words and no more.* A relay could then add nothing to a dial, since a daemon would pass over every dial that carried a fourth word and its dialer would wait out the relay's limit and be closed, and the protocol carries no version number by which a relay could tell which daemons read more.

**Limits.** A daemon of an earlier release passes over a dial of more than three words, so a relay serves such a daemon only with three-word dials.
