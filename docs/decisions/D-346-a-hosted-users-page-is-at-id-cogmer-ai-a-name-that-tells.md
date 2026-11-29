# D-346 — A hosted user's page is at `<id>.cogmer.ai`, a name that tells nothing of the user, under one wildcard certificate

**Date:** 2026-11-29 · **Status:** active · **Areas:** view, trust, project

**Decision.** Each hosted user's page (D-285, a user with no computer of their own has a machine hosted for them) is at `https://<id>.cogmer.ai`, where `<id>` is chosen for the user and is derived from nothing about them, and every such name is served under one wildcard certificate for `*.cogmer.ai` by the proxy in front of the hosted machines. A user signs in to the hosting service at `cogmer.ai` with the passkey and is sent on to their own page, with the machine's key in the part of the address after `#`, which the page keeps in the browser and the page's host never receives. A name derived from the user's identifier would let anyone who knows the identifier learn whether the user is hosted, and Let's Encrypt submits every certificate it issues to the Certificate Transparency logs (https://letsencrypt.org/docs/ct-logs/, read on 2026-11-20), so a certificate for each page would publish a list of hosted users, where one wildcard publishes only the domain. TLS ends at the proxy, and the page reaches its machine end to end inside it (D-345, a hosted page gets its authority from its session with the machine and a passkey sign-in that admits a key the page keeps), so ending TLS there gives the proxy no room and no act of the user's.

**Rejected.**
- *A name made from the user's handle, email address or identifier.* It tells whoever sees the name who the user is, and a name the user chose would be one more thing to keep unique and to change.
- *A certificate for each page, or TLS ended in each machine.* Each certificate names a hosted user in the public logs, and each machine would need a certificate of its own or a copy of the wildcard's key.

**Limits.** Whatever renews the wildcard certificate holds a token for cogmer's DNS provider, since a wildcard needs Let's Encrypt's DNS challenge (https://letsencrypt.org/docs/challenge-types/, read on 2026-11-20). The proxy sees which page connects to which machine and when.
