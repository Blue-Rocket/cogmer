# D-369 — A hosted page reaches every service through its own origin

**Date:** 2026-12-01 · **Status:** not built · **Areas:** view, trust, transport

**Decision.** A hosted user's page (D-346, a hosted user's page is at `<id>` under its operator's domain, a name that tells nothing of the user, under one wildcard certificate) reaches its relay, its wake ping and its account service through paths under its own origin: `/.cogmer/relay`, `/.cogmer/wake` and `/.cogmer/account/`. The operator's edge proxy forwards each path to the service it names. The page's policy then allows connections to `'self'` alone, and the page's files name no domain, so the files a release builds and hashes are the same files at every operator's domain (D-349, each release publishes the hashes of a hosted user's page, which anyone can rebuild to the same bytes, and the page has no loader and cannot be installed), and the policy of D-348 (a hosted user's page is the view built as static files whose policy runs only the page's own scripts) narrows rather than widens. The page sends a user who has no identity yet to the signing page of the domain its own name is under, `https://<parent>/sign/`, so a hosted machine's new user is a user of its operator's domain, and once the machine's user exists the page sends the user to the signing page of the domain the user's identifier names (D-368, a user's identifier names the domain their passkey belongs to). The account service's requests from the page carry a claim token or an assertion and no cookie (D-360, a new hosted machine makes its first identity only for the page that holds its claim token), so they need no cookie on the page's origin.

**Rejected.**
- *A policy that names each service's host, built for each domain.* The page's hashes would differ for each operator, so no release could publish the files every operator serves.
- *A policy that allows any `https:` and `wss:` host.* It would let code in the page reach any server.
- *The edge proxy sending the policy as a header, with a looser one in the page.* The hashes cover the page and not a header, so a check of what a release published would not show the policy.

**Revisit when** a service the page needs cannot be reached through its edge proxy.
