# D-170 — Injected context has a character budget for the whole block

**Date:** 2026-09-18 · **Status:** active · **Areas:** capture

**Decision.** After the cap on events and the cap on characters in one turn, a budget on
the characters of everything a prompt is given applies, counting cogmer's notices and their
wrappers with the block as it is written. The turns take the room the notices leave: the oldest are
dropped first, the newest turn left out is shortened to fill what room is left, and a single turn
that is still over is shortened. The budget is 9,000 characters and a turn is cut to 5,000, which
keeps the output under the 10,000 characters at which Claude Code stops injecting a hook's output
whole. An output the host stored as a preview is followed by one three quarters its length, so
that the same output is never offered twice to be stored again. The framing explains a field of the
turns only when a turn in the block carries it.
Each of the three limits is read from `COGMER_MAX_EVENTS`, `COGMER_MAX_EVENT_CHARS` or
`COGMER_MAX_BLOCK_CHARS` each time context is injected, and a value that is zero or not a
number is ignored.

**Support.**
- The other two limits do not bound the block, since forty turns of ten thousand
  characters each pass both and the block holds four hundred thousand. `cmd/cogmer/delivery_test.go`,
  `TestTheInjectedBlockIsBounded`.
- The budget is measured on the block as written and not estimated from its inputs, since the
  framing and the escaping in JSON add to the turns, and so it bounds what reaches the context
  window. `cmd/cogmer/daemon.go`, `FormatTeamContext`, `cmd/cogmer/delivery_test.go`,
  `TestTheBlockIsKeptUnderWhatTheHostInjectsWholeWhateverTheTurnsHold`.
- The host limits the whole of a hook's output, so notices counted outside the budget can push a
  block at the budget over the limit, and the same output would then be offered and stored as a
  preview at every prompt while the turns wait. `cmd/cogmer/outputcap_test.go`,
  `TestEverythingAPromptIsGivenFitsUnderTheCapNoticesIncluded` and
  `TestAnOfferTheHostStoredAsAPreviewIsFollowedByASmallerOne`.
- The framing is about 5,000 characters when it explains every field, which leaves a block at the
  budget room for one or two turns of a few thousand characters, so that a backlog of long turns
  would drain at one or two turns a prompt. `cmd/cogmer/outputcap_test.go`, `TestABlockUsesTheRoomItHas`.
- Codex takes a hook's added context at the budget whole. B51 (Codex gives the model a hook's added
  context as long as cogmer's cap on what a prompt is given, whole).
- Claude Code stores a hook's output of more than about 10,000 characters in a file and gives the
  model a preview of its first part, and the newest turns are at the end of a block. The transcript
  records the preview, which is not the block that was offered, so the block is never confirmed
  delivered. B34 (a hook's output as long as the daemon's cap on what a prompt is given is recorded
  whole and not stored as a preview).
- The newest turns survive, because a referent is most likely to point at recent
  conversation, and a note says that earlier turns were left out. §21 (context window
  management), `cmd/cogmer/delivery_test.go`, `TestTheInjectedBlockIsBounded`.
- A limit of zero would inject nothing, which looks like a room where nobody is talking,
  so it is ignored along with a value that does not parse. `cmd/cogmer/delivery_test.go`,
  `TestLimitsAreConfigurable`.

**Rejected.**
- *The caps on events and on one turn alone.* Neither bounds what the block holds.
- *Deriving an estimate of the tokens from the character count.* Nothing reads the figure, and a
  tokenizer would have to follow whichever model the session uses, which cogmer does not choose,
  so the limits are counted in characters and nothing is derived from them.
  `655f0bf:docs/decisions/D-171-the-token-count-of-injected-context-is-estimated-from.md`.

**Revisit when** B34 or B51 fails, or a room routinely exceeds the block budget. A room is scoped to a session,
so hitting a limit means an unusually long pairing, and hitting one often means rooms are
not as session-scoped in practice as D-015 (rooms are scoped to sessions, not to
projects) assumes.
