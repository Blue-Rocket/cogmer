# D-349 — Each release publishes the hashes of a hosted user's page, which anyone can rebuild to the same bytes, and the page has no loader and cannot be installed

**Date:** 2026-11-29 · **Status:** not built · **Areas:** release, view, trust

**Decision.** `scripts/release.sh` builds the hosted page of D-348 (a hosted user's page is the view built as static files whose policy runs only the page's own scripts) twice, in two places, refuses the release when the two builds differ, and writes the SHA-256 of each of the page's files to `plugin/page-checksums.txt` beside `plugin/checksums.txt`, so that the commit a release is made from names the files every operator serves at each of its hosted pages (D-369, a hosted page reaches every service through its own origin). `scripts/check-page.sh` rebuilds the page from any commit with that commit's own build script and compares each file with the commit's hashes, and, given a page's address, with the files the address serves, so that anyone can check afterwards that what they were served is what a release published. The build reads only the files of the tree and writes text it copies or fixed lines, so it depends on no compiler, no package and no clock. The page is these files and nothing else: no loader fetches its code, and it has no service worker or manifest that would let a browser install it.

**Rejected.**
- *A loader that fetches the page's code and checks it against the published hashes before running it.* The loader is itself code cogmer serves, so a user would trust the loader in place of the page, and a check of what the address serves would see the loader and not the code it ran.
- *An installable page, whose service worker keeps the page's code in the browser.* A service worker runs before the network and updates itself by its own rules, so a browser could run code that no release hashed for as long as it keeps it, and a check of what the address serves would not show it.

**Limits.** A check shows what the address served to whoever checked. A server can serve another user other files, so the hashes let a user who keeps what they were served show that it differed, and do not stop it being served.

**Revisit when** browsers can hold a page to published hashes themselves.
