# D-405 — Wherever a user is told how to start, they are sent to the start page of their domain

**Date:** 2026-12-02 · **Status:** active · **Areas:** release, commands, view, project

**Decision.** Every place that tells a user how to start with cogmer, `README.md`, `plugin/README.md`, the cloud task's page and the page an invitation link opens, links to the start page at `https://<domain>/start`, `https://cogmer.ai/start` for cogmer, which the user's domain serves and which gives the repository name to copy, the path to the account's plugin settings in words for a cloud session, since no address of that page is confirmed, the button that installs cogmer from a Code tab session for a user of Claude's desktop app alone (D-454, Claude's desktop app installs cogmer from a prompt that a start page's button fills in a new Code tab session), and, on a Team plan, an owner's way to publish the plugin to the organization. Where a page or README shows the steps for a computer, it shows them beside the link, so that a user who cannot reach the start page has them. The user, asked whether to start from links: "yes".

**Rejected.**
- *Each page and README carrying its own complete steps.* Every change to how cogmer is installed would have to reach each copy, and copies drift apart in their wording, where one page the domain serves changes once.

**Limits.** The page is served by the domain, not built from this repository, so whoever runs the domain keeps what it says in step with the plugin.
