# D-209 — A command in a session is no turn of the room

**Date:** 2026-10-14 · **Status:** active · **Areas:** capture, commands, hosts

**Decision.** A prompt that is a cogmer command the user typed is not captured as a turn of the room, after the text its host puts before what the user typed is set aside (D-300, a prompt is judged and recorded without the text its host puts before what the user typed), and no colleague's turn is offered with it. What the model says in a turn whose prompt was a command, or in a turn in which the session ran a cogmer command, is not sent to the room either (D-477, the model may run any cogmer command, and cogmer decides whether each act happens). The prompt of a turn in which the session ran a command enters the room when it is submitted, so a placeholder saying that the answer was kept out of the room because the assistant ran a cogmer command takes the answer's place, and neither colleagues nor the user read the prompt as unanswered. What a command prints, and what the model says about it, can hold an invitation, a link or a room's guests, which the user asked to see and did not mean to share, and a command is an instruction to cogmer that is of no use to a colleague's model.

**Why a decision.** It governs what capture stores for every command, those there are and any added later, in each host, and what the stop of a turn stores once a command has run in it, which a maintainer would otherwise judge command by command. The rule spans the prompt hook, the commands and the stop of the turn, so no test, code or comment at one of them could hold it. A project command typed in a non-interactive session reached the prompt hook with its text as typed (`a2f6dde`, B33, a project or plugin command reaches UserPromptSubmit with the text as typed).

**Rejected.**
- *Publishing a command with the turn that carries it.* The room would hold every command a user typed and every account the model gave of one.
- *Publishing the answer of a turn in which the model ran a command, with what the command printed taken out.* The model's account of a command it ran holds what the command printed, in its own words as often as quoted, which is what holding back a typed command keeps from the room, and nothing tells the one from the other.
- *Storing nothing in the answer's place.* The room then holds a question that nobody answers, colleagues take the gap for a fault, and the user who asked never learns that colleagues did not see the answer.

**Limits.** A turn in which the session ran a command still shares its prompt, which is sent when it is submitted, before cogmer can know that a command will run. Which prompts were typed commands lasts only as long as the daemon that heard them, so the stop of a turn that reaches a daemon started since its prompt stores the model's account of a typed command, while that a session ran a command outlasts a restart. Codex's prompt for its skill was not observed, so its command form is the text a user types and nothing more is assumed. A command of a plugin with another name is not held back.

**Revisit when** B33 fails, or a command should be seen by the room.
