# D-318 — A stop reads its session's transcript from where the session's last stop finished

**Date:** 2026-11-28 · **Status:** active · **Areas:** capture, storage

**Decision.** The daemon keeps a cursor for each session in the room's store: the transcript's path, the byte after the last complete line the session's last stop read, and the SHA-256 of the 1,024 bytes before that byte. A stop reads the turn and the injected blocks (D-014, delivery state is derived from transcript evidence) from the complete lines after the cursor, so a stop's work grows with its turn and not with the session. The stop reads the whole transcript when the cursor names another path, when the file is shorter than the cursor or the hashed bytes differ, and when the lines after the cursor hold no start of the turn, which is a human prompt for Claude Code and the turn's `task_started` for Codex. A line with no newline yet is left for the next stop, and the cursor moves only once the stop has recorded the delivery it found and stored the turn, so a block a stop read and did not record is read again. Rereading a line confirms nothing twice, and a skipped line could leave an injection pending for good, so every case the cursor cannot vouch for reads more.

The evidence D-131 (delivery is trusted without evidence only once the evidence is known broken) looks for is the lines after the cursor. The evidence a stop needs is for the injection offered at its own prompt, whose block is written after the cursor, and a block before the cursor was offered at an earlier prompt and says nothing about this one. The daemon logs that a stop found no evidence only when the stop's own prompt was offered turns, so a stop whose prompt was offered nothing logs nothing, whatever older injections are pending. A Codex rollout names a subagent in its first line, so a stop that reads a rollout from a cursor also reads that line, and a subagent's rollout is refused whether or not a cursor exists.

**Rejected.**
- *Reading the whole transcript at every stop.* A block before the cursor was read by an earlier stop that recorded it, so the whole read finds nothing more, and its cost grows with every turn of a session.
- *Telling a rewritten transcript by its length alone.* A rewrite longer than the cursor would be read from a byte in the middle of its lines, and a block before that byte would never be read.
- *Reading back from the end of the transcript to the turn's start.* It bounds the turn's reassembly and not delivery, since a block missed at its own stop lies before the turn that finds it.

**Revisit when** a host rewrites its transcript at compaction or at any other routine point, so that most stops read the whole file, or a host keeps a session's transcript in more than one file.
