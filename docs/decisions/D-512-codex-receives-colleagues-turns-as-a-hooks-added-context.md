# D-512 — Codex receives colleagues' turns as a hook's added context, the only channel it offers a hook

**Date:** 2026-12-31 · **Status:** active · **Areas:** capture, hosts, trust

**Decision.** cogmer hands Codex the block of colleagues' turns as the prompt hook's added context, which Codex gives the model as a message of the developer role, because Codex offers a prompt hook no other output the model reads unasked: plain output and the structured field reach the model the same way (B50, Codex gives the model a hook's added context only as a developer message). The developer role ranks above the user's own words, so the block's unforgeable fence and its framing, which say that nothing in it is addressed to the model, are what keep a colleague's words from reading as instructions there (D-040, the injected block is fenced with an unforgeable value; D-149, the injected block frames its content by classification, not by authority), and whether an act happens never rests on the model (D-477, the model may run any cogmer command, and cogmer decides whether each act happens).

**Why a decision.** It governs how room content reaches every Codex session, and what to change when Codex offers a channel of less authority. A maintainer would otherwise move the block to whatever channel seems quieter without weighing what the model does with it.

**Rejected.**
- *A stop hook that holds the turn open with the block as its reason, which Codex gives the model as a user's message.* It makes the session take a turn nobody asked for (§3.1, first, do no harm).
- *Leaving the turns in a file or a tool for the model to read, so that they reach it as a tool's output.* The model reads them only when it chooses to call the tool, so a colleague's turns would reach it only sometimes, and each read spends a call in the user's turn.
- *The instructions file Codex reads at a session's start, which it gives the model as a user's message.* Codex reads it once, at the start, so it cannot carry turns that arrive during the session.

**Revisit when** Codex gives a hook's added context in a role of less authority than the developer's, or offers a hook another channel the model reads unasked.
