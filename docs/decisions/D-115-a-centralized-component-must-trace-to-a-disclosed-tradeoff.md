# D-115 — A centralized component must trace to a disclosed tradeoff that benefits the users it affects

**Date:** 2026-09-21 · **Status:** active · **Areas:** project, trust, transport

**Decision.** A compromise to privacy or to decentralization is acceptable when all three hold. It
traces, in that a recorded decision says what was given up and why. It is disclosed, in that each
user it affects, a user's colleagues included, is told in something they actually read. It benefits
the users it affects, in that the gain accrues to them and not to those building the system, so a
gain to one user does not justify what the compromise costs that user's colleagues. Failing a test says that the
thing is not yet defensible and names the part that is missing, and it does not forbid building it.
Cogmer discloses what it does, such as sending a colleague's turn to the user's model provider by
injecting it, and what is exposed where cogmer chooses to put a user's data or secrets, as far as
cogmer knows it when it makes that choice, such as the model's shell in a cloud sandbox, which can read
the key of the task cogmer runs there (D-386, a cloud task is certified by one passkey assertion that
also approves it for its first room). Cogmer is not obliged to describe how hosts and model providers behave otherwise.

**Support.**
- A list of things not to build cannot govern a component that has to be built, so the count of
  such components should be as small as the problem allows and whatever remains should be
  explicable. §32 (explicit non-goals).
- A compromise that buys the builders convenience, operational simplicity or data is not one that
  benefits the users it affects, however small. W-82 in `docs/writing.md`.
- The relay is forced and not chosen, since two people behind strict NAT cannot reach each other
  otherwise, so the alternative is not a purer system and is no collaboration. D-338 (a dialer reaches
  a machine through the relay by its key).
- The model provider is the least obvious of the three, since a colleague's words reach the
  user's provider on the user's subscription, which nobody would assume. §28 (configuration).


**Rejected.**
- *An obligation to describe how hosts and model providers behave.* Cogmer cannot keep such a
  description true, since the behavior is not cogmer's and can change without notice, and a
  disclosure that has gone wrong misleads the person it was meant to inform. Where cogmer chooses
  the place, what it discloses is what it knows when it chooses, and a later change by the host is
  not cogmer's to follow. This rests on an assumption the
  maintainer holds and has not settled: "I'm not sure our disclosure duty includes model provider
  behaviors that we have no control over and which may change without notice".
- *Treating centralization as a prohibition.* A prohibition that reality overrules teaches people
  to ignore the document, and the relay is both central in part and necessary.
- *Requiring disclosure only where a person could notice the compromise.* The model-provider case
  is the one nobody would notice and the one most worth being told.

**Limits.** The rule does not forbid a version check. Running a stale build with a known defect is
a harm, so a check plausibly benefits the users it affects, and the rule conditions it: decide it in
the open, disclose it, and be able to say what those users get.

**Revisit when** a fourth centralized component is proposed, or when one of the existing ones
passes all three tests, and the question is whether the rule was applied or only satisfied on
paper.
