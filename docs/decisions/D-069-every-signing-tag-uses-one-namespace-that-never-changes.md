# D-069 — Every signing tag uses one namespace that never changes

**Date:** 2026-09-19 · **Status:** active · **Areas:** identity, trust

**Decision.** Every signature covers a domain-separation tag that begins with
`protocolNamespace`, which is `peer-room`, arbitrary on purpose, and never changes, so that
no signing tag names the product. A signed record can still carry the domain `cogmer.ai` as
data, which this decision does not govern. A record that a passkey or the root signs covers
the SHA-256 of the WebAuthn site the signing credential belongs to, the user's domain or
`root.cogmer.ai`, and the origin of the page that signed, `https://sign.<domain>` or
`https://root.cogmer.ai` (D-411, a passkey's assertion counts only when made at `sign.` under
the user's domain; D-309, a user's master key is a passkey for their
domain's site; D-330, a record the passkey signs is a WebAuthn assertion over the hash of its
fields; D-361, cogmer's root is an AWS KMS key and a security key kept offline, either of
which signs). An operator's certificate carries the domain of its machines' public names,
and a hosted machine's certificate carries its public name (D-356, the root certifies an
operator's domain and key for a period; D-357, a hosted machine is marked by a
certificate from its operator's key). A hosted page's sign-in record carries the page's
address (D-345, a hosted page gets its authority from its session with the machine and a
passkey sign-in). WebAuthn binds a credential to one site for life, and a host name says
where a machine or a page is reached, so none of these can be an arbitrary constant as
`protocolNamespace` is.

**Support.**
- Domain separation needs stability and uniqueness and does not need meaning. A tag that
  carried the product name would have to be carried forever once real events existed,
  because an event is immutable and cannot be re-signed. D-058 (a released signature
  scheme is current while its records are read), D-029 (losing a room database does not end membership).
- The event tag, the sync-request tag, the offer tag and the verification tags all begin
  with it. `cmd/cogmer/keys.go`, `cmd/cogmer/auth.go`, `cmd/cogmer/offer.go`.
- A tag that protects a live exchange, such as a sync request or a verification, needs no
  new version when it changes, since nothing signed under it outlives the exchange.
  `cmd/cogmer/auth.go`.

**Rejected.**
- *A namespace that names the product.* A rename would then force a new signing scheme
  that every machine must carry for good.
