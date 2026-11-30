# D-117 — The product is named `cogmer`, and the name reaches only eight places

**Date:** 2026-09-22 · **Status:** active · **Areas:** commands, release, project

**Decision.** The name `cogmer` reaches the module path, the binary, the command directory, the
plugin manifest, the state directory, the local API header, the environment variable prefix and the
release path, and nowhere else. Nothing cryptographic carries it, apart from a WebAuthn site name,
`cogmer.ai` for a user's passkey and `root.cogmer.ai` for the root, which WebAuthn binds to a
credential for life, so a site name cannot be an arbitrary constant as `protocolNamespace` is
(D-309, a user's master key is a passkey for the site cogmer.ai; D-330, a record the passkey signs
is a WebAuthn assertion over the hash of its fields; D-361, cogmer's root is an AWS KMS key and a
security key kept offline, either of which signs).

**Support.**
- Signing uses `protocolNamespace`, which is `peer-room` and arbitrary on purpose, so a rename moved
  nothing a signature covers. D-069 (every signing tag uses one namespace that never changes).
- The module path in `go.mod` carries the organization's actual casing, which a path that had never
  resolved was free to leave and one that names a real repository is not.
  `plugin/hooks-handlers/install.sh`.
- The plugin manifest name is what a user types before every colon, so it is the command namespace.
  D-118 (the plugin manifest name is the command namespace, and commands keep their prefixes under
  it).
