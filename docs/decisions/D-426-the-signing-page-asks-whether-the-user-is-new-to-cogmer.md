# D-426 — The signing page asks whether the user is new to cogmer before it asks for a passkey

**Date:** 2026-12-09 · **Status:** active · **Areas:** identity, view

**Decision.** When a machine with no user sends the user to the signing page, the page first offers two choices, that the user is new to cogmer or that they have a cogmer passkey. A new user's passkey is made at once, with no request for an existing passkey first, and signs the first run's records (D-397, a first run's records are signed by one passkey assertion over a record that names each of their hashes). A user with a passkey is asked for it, and it signs where the new machine runs (D-398, a machine is added with the user's passkey alone). A browser that remembers the user's passkey (D-389, a task finds its user and the user's machines from the domain's copy of chains and from what the browser on the domain remembers) offers that passkey first, for one tap, beside a different cogmer passkey and a new cogmer identity. A passkey request or a signature that is cancelled or fails brings the user back to the choices, with what happened, and the page makes nothing in its place. Asked for a passkey the site does not hold, Chrome on macOS shows a QR code and a request for a security key (seen on 2026-12-09, installing on a Mac against the staging domain), which a user new to cogmer would have to know to cancel. A page that offered only a remembered passkey would leave a user who had deleted that passkey with the same dialog and no other way on.

**Rejected.**
- *Asking the browser for a passkey first, and making one when the user cancels, so that the page never asks whether the user has used cogmer before.* A new user is shown a request for a passkey they do not have, and has to know that cancelling it is the way on.
- *Making a passkey whenever a request for an existing one fails.* A user who cancelled by mistake, or whose phone did not answer, would be given a second identity, and colleagues would meet them as a second peer.

**Limits.** A user who has used cogmer before and chooses that they are new makes a second identity, which colleagues meet as a second peer. The words of the two choices are what stand against that. The signing page rests on D-309 (a user's master key is a passkey for their domain's site), which is not built.

**Revisit when** browsers let a page ask whether the user holds a passkey for the site without showing a dialog when they hold none.
