# D-423 — A proof that the user holds their passkey may be made at the page that asks, for one challenge

**Date:** 2026-12-05 · **Status:** active · **Areas:** identity, trust

**Decision.** A passkey assertion that answers a service's challenge, to show that the user holds the passkey, may be made on the page of the user's domain that asks for it, as §6 (identity) requires. This is an exception to D-411 (a passkey's assertion counts only when made at `sign.` under the user's domain) for an assertion that no machine keeps. The service takes each such assertion only as the answer to the one challenge the service issued, and only once. No machine keeps the assertion, since D-330's verifier (a record the passkey signs is a WebAuthn assertion over the hash of its fields) refuses an assertion made anywhere but `https://sign.<domain>`. Two pages make such an assertion:

- the hosted page at `https://<id>.<domain>`, which finishes a claim whose answer it lost by having the passkey sign the account service's challenge (D-360, a new hosted machine makes its first identity only for the page that holds its claim token);
- the hosting service's own sign-in at `https://account.<domain>` (D-346, a hosted user's page is at `<id>` under its operator's domain).

The gain is one tap on the page the user is on, with no record created. The cost is that a script on any page under the domain can get such a proof by asking the user to tap, and that proof answers only the one challenge it was made for.

**Rejected.**
- *Every sign-in tap goes through `sign.<domain>`.* Each claim and each sign-in would send the user to another page and back, for an assertion that no machine keeps.

**Revisit when** a service needs a passkey assertion made outside `https://sign.<domain>` to authorize more than the one request its challenge was issued for.
