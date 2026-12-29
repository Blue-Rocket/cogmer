# D-480 — A prompt that opens off the record is held back from the room with its answer

**Date:** 2026-12-29 · **Status:** active · **Areas:** capture, rooms

**Decision.** A prompt whose text, after what the host puts before what the user typed (D-300, a prompt is judged and recorded without the text its host puts before what the user typed), opens off the record is never sent to the room, and neither is the answer to it. cogmer recognizes the form when the prompt is submitted, before anything is stored, tells the assistant that the turn is not shared, and sends the session's next prompt as usual, with no state to end. A user can ask one question their colleagues should not read without pausing and remembering to resume.

**Why a decision.** It governs what the prompt hook stores, what the assistant is told of the turn, and every later way to keep one turn private, which a maintainer would otherwise build as a pause or leave to the model. The rule spans capture, the stop of the turn and what the assistant is told, so no test, code or comment at one of them could hold it.

**The maintainer's words.** On 2026-12-29, "yes" to drafting this design, and "yes to both" to approving it with its choices, which included holding the whole turn back at the prompt, with no pause state and nothing to resume.

**Rejected.**
- *The model carrying out a request to keep a question off the record.* The prompt is stored as a turn of the room before the model reads it, so the question would have reached the room before the model could act.
- *A pause that ends by itself after the turn.* It holds back the same turn with a state to keep and to clear, and a pause asked for in words is the model's to run after the prompt has gone.
