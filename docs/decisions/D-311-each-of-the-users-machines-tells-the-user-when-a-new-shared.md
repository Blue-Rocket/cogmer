# D-311 — Each of the user's machines tells the user when a new shared key is certified

**Date:** 2026-11-28 · **Status:** not built · **Areas:** identity, view

**Decision.** Each of the user's machines that receives the certificate of a new shared key tells the user when the key was certified, and a machine that does not hold the new key says that this machine is suspended until it is added again (D-234, a machine not certified under the current shared key is suspended until it is certified again; D-229, a machine is added from another of the user's machines, with the two-word check), and that a user who did not make the key signs a new one from a machine they trust (D-310, a shared key's version is the length of the chain of certificates that leads to it). A passkey's prompt never shows what it signs, so a hostile page that the user answers can certify a shared key of its own (D-309, a user's master key is a passkey for the site cogmer.ai). No machine can tell such a key from one the user made, and the user can, so every machine says that a key was made and the user decides. The notice is shown in the view, and once in each interactive Claude Code session through a hook's `systemMessage`, which the person sees and the model does not (`11b1294`).

**Rejected.**
- *A machine that sees a current shared key it does not hold telling the user that none of their machines made it.* After a new key every machine but the one that made it lacks it, no machine knows what the others did, and a field naming the machine that made it says whatever the page that had it signed chose.
- *A new shared key co-signed by a machine certified under the one before, so the notice can name the machine that made it.* It costs a field and a signature, and a hosted machine's operator holds a machine that could co-sign, so it helps only against a hostile page, which the chain and the notice undo.

**Revisit when** a passkey's prompt can show the user what it signs.
