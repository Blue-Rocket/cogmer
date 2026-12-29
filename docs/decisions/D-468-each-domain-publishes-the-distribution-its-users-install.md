# D-468 — Each domain publishes the distribution its users install from beside the newest release's version

**Date:** 2026-12-29 · **Status:** active · **Areas:** release, view, trust

**Decision.** Each domain publishes, in the document from which every daemon reads the newest release's version (D-455, every daemon reads the newest release's version from its domain), the distribution its users install cogmer from, both the marketplace they add and the install script published with it (D-427, the install script is published at the root of the distribution repository with each release). Every page that names the marketplace or the line that installs cogmer takes them from its user's domain when it runs, through its own origin, so that each page is the same files at every domain (D-369, a hosted page reaches every service through its own origin) and a user of a staging or operator's domain is given that domain's release. A page shows them only in the one form a distribution has, a GitHub repository and the install script at that repository's root on GitHub's file host, and otherwise names neither and sends the user to the start page (D-405, wherever a user is told how to start, they are sent to the start page of their domain), since the line is one the user runs in a terminal.

**Why a decision.** It governs every page that tells a user what to add or run to install cogmer, now and later, what a domain's operator publishes at each release, and what a reader of the document does with a value it does not take. It spans every component that publishes, reads or shows the distribution, so no test, code or comment at one place could hold it.

**The maintainer's words.** On 2026-12-29: "yes do this", to the proposal that each domain publish its own distribution details, its marketplace name and installer address, in the small release document every machine reads, and that pages and the installer read them from there.

**Rejected.**
- *Building each page for each domain, with that domain's names written in.* The files a release hashes would differ at every domain, so no release could publish the hashes of the pages every domain serves (D-349, each release publishes the hashes of a hosted user's page and of the signing pages), and each domain's copy would be kept in step with its release by hand.
- *Writing cogmer's own repository into the pages.* A staging tester or an operator's user would be given production's release to install, which is not the release their domain runs.
- *A page reading the document at the name its daemons read it at, with the page's policy widened to reach it.* The policy would have to name each domain or allow any host, while the pages beside the signing page read what they need at their own origin and a hosted machine's page reaches every service through its own.
- *Taking the marketplace from the plugin of the machine that shows the page.* A user new to cogmer has no machine, a hosted machine has no plugin, and a page beside the signing page reaches no machine before the user's identity exists.
- *A document the root signs.* The page that reads it is served by the same operator, over a connection to the same domain, and a user trusts that operator with the script their signing page runs (D-448, a user trusts their domain's signing page and the operator that serves it), so a signature would add a key to every release step and keep out no party the user does not trust with more.

**Limits.** It does not decide what the install script names, which is the repository it is published to (D-427). It does not decide what the start page says, which its domain serves for itself.

**Revisit when** cogmer is installed from somewhere other than a GitHub repository, or Anthropic's plugin directory lists cogmer, so that adding it needs no marketplace name.
