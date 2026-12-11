# D-430 — The passkey pages load their typefaces from their own origin

**Date:** 2026-12-09 · **Status:** active · **Areas:** view, release, trust

**Decision.** The signing page, the link page beside it and the daemon's identity page, which share one look (D-428, the passkey pages put the action first, and what they disclose below it behind one control), set headings in Quicksand and text in Inter from font files served at the page's own origin, and set keys in the system's monospace face. A domain serves the files under `/sign/fonts/`, where `scripts/build-sign.sh` copies them from `web/sign/fonts/` with each font's SIL Open Font License, so the hashes each release publishes cover them as they cover the page's scripts (D-349, each release publishes the hashes of a hosted user's page and of the signing pages), and the daemon serves the same two files from its binary at `/font/`. Each page's policy allows `font-src 'self'` and no other source of fonts, so no party but the one serving the page sees the user's network address when it opens. The maintainer answered "yes" on 2026-12-09 when asked whether to "host Quicksand for headings and Inter for body text on both pages, and leave the monospace font to the system".

Inter is the Latin characters and the weights 400 to 700 of the variable font in the google/fonts repository, with its optical size fixed at 14, 32,932 bytes as WOFF2. Quicksand is that repository's variable font unchanged, 124,824 bytes, because its license reserves the name Quicksand for the original font.

**Rejected.**
- *Naming the brand's typefaces ahead of the system's and loading no font.* A page that names a typeface it does not load shows that typeface only on a computer where it is installed, and the system's on every other. Fonts served from the page's own origin show the brand's typefaces on every computer, and add no party that sees the user's address and no file the release does not hash.
- *Loading the fonts from a font service.* The service would see the user's network address on every visit, and would serve bytes no release hashed.
- *Cutting Quicksand to its Latin characters, as Inter is.* The font's license makes a cut copy a modified version, which may not carry the reserved name Quicksand.
- *Serving JetBrains Mono for keys.* A third font file adds to each page load and to the binary, and a key reads the same in the system's monospace face.

**Limits.** Serving the fonts from a domain's `/sign/fonts/` rests on D-309 (a user's master key is a passkey for their domain's site), which is not built.
