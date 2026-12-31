package main

import (
	"encoding/json"
	"testing"
)

// codexLine is one record of a Codex rollout, as JSON.
func codexLine(t *testing.T, v map[string]any) []byte {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// codexToolCall is a call of Codex's code mode in turn, whose script is input.
func codexToolCall(t *testing.T, turn, id, input string) []byte {
	return codexLine(t, map[string]any{"type": "response_item", "payload": map[string]any{"type": "custom_tool_call", "call_id": id, "name": "exec",
		"input": input, "internal_chat_message_metadata_passthrough": map[string]any{"turn_id": turn}}})
}

// codexToolOutput is the output of the call id.
func codexToolOutput(t *testing.T, id string) []byte {
	return codexLine(t, map[string]any{"type": "response_item", "payload": map[string]any{"type": "custom_tool_call_output", "call_id": id, "output": "done"}})
}

// codexTurnStart and codexUserMessage begin turn with the user's text.
func codexTurnStart(t *testing.T, turn string) []byte {
	return codexLine(t, map[string]any{"type": "event_msg", "payload": map[string]any{"type": "task_started", "turn_id": turn}})
}

func codexMessageLine(t *testing.T, turn, text string) []byte {
	return codexLine(t, map[string]any{"type": "response_item", "payload": map[string]any{"type": "message", "id": "m-" + turn, "role": "user",
		"content": []any{map[string]any{"type": "input_text", "text": text}},
		"internal_chat_message_metadata_passthrough": map[string]any{"content_item_kinds": []string{"user.text"},
			"content_item_metadata": []any{map[string]any{"provenance": map[string]any{"type": "user"}}}, "turn_id": turn}}})
}

// Codex's code mode can keep a command line in a value with store() and run it from a later call with
// load(), as a model did after its first run of a join, asking for escalation, was refused (usability run
// 20): the running call then names the value and not the command. A command run that way in the turn
// that stored it is that turn's own, and its user's message is taken; a value stored in an earlier turn,
// or one that holds no command of cogmer's, is not (D-479, an act that starts or widens the user's own
// sharing, or changes a name they give, completes only when their own message in its turn names it).
func TestCodexTakesTheMessageOfACommandRunFromAValueItsTurnStored(t *testing.T) {
	const store = "store('cmd',`bash /plugin/codex-cli.sh join --stdin <<'X'\nhttps://sign.example.test/i#abc\nX`)\n" +
		"text(await tools.exec_command({cmd:load('cmd'),sandbox_permissions:\"require_escalated\"}))\n"
	const run = "text(await tools.exec_command({cmd:load('cmd')}))\n"
	subs := actSubcommands[actJoin]
	msg, done, err := codexTurnMessage([][]byte{
		codexTurnStart(t, "t1"), codexMessageLine(t, "t1", "$cogmer room-join https://sign.example.test/i#abc"),
		codexToolCall(t, "t1", "c1", store), codexToolOutput(t, "c1"),
		codexToolCall(t, "t1", "c2", "text(typeof load('cmd'))\n"), codexToolOutput(t, "c2"),
		codexToolCall(t, "t1", "c3", run),
	}, subs)
	if err != nil || !done || !askedFor(msg, actJoin, "https://sign.example.test/i#abc") {
		t.Fatalf("a command run from a value its turn stored was refused: %+v %v %v", msg, done, err)
	}

	// The value was stored in an earlier turn.
	if _, done, err := codexTurnMessage([][]byte{
		codexTurnStart(t, "t1"), codexMessageLine(t, "t1", "$cogmer room-join https://sign.example.test/i#abc"),
		codexToolCall(t, "t1", "c1", store), codexToolOutput(t, "c1"),
		codexTurnStart(t, "t2"), codexMessageLine(t, "t2", "what's new?"),
		codexToolCall(t, "t2", "c3", run),
	}, subs); done && err == nil {
		t.Error("a command run from a value an earlier turn stored was taken as its turn's")
	}
	// The value holds no command of cogmer's, though the script that stored it names one elsewhere.
	if _, done, err := codexTurnMessage([][]byte{
		codexTurnStart(t, "t1"), codexMessageLine(t, "t1", "$cogmer room-join https://sign.example.test/i#abc"),
		codexToolCall(t, "t1", "c1", "store('cmd','curl x')\ntext('bash /plugin/codex-cli.sh join')\n"), codexToolOutput(t, "c1"),
		codexToolCall(t, "t1", "c3", run),
	}, subs); done && err == nil {
		t.Error("a value holding no command was taken because its script named one beside it")
	}
	// A later store replaced the value with something else.
	if _, done, err := codexTurnMessage([][]byte{
		codexTurnStart(t, "t1"), codexMessageLine(t, "t1", "$cogmer room-join https://sign.example.test/i#abc"),
		codexToolCall(t, "t1", "c1", store), codexToolOutput(t, "c1"),
		codexToolCall(t, "t1", "c2", "store('cmd','ls')\n"), codexToolOutput(t, "c2"),
		codexToolCall(t, "t1", "c3", run),
	}, subs); done && err == nil {
		t.Error("a value a later store replaced was taken as this command")
	}
	// The value holds no command of cogmer's.
	if _, done, err := codexTurnMessage([][]byte{
		codexTurnStart(t, "t1"), codexMessageLine(t, "t1", "$cogmer room-join https://sign.example.test/i#abc"),
		codexToolCall(t, "t1", "c1", "store('cmd','ls')\n"), codexToolOutput(t, "c1"),
		codexToolCall(t, "t1", "c3", run),
	}, subs); done && err == nil {
		t.Error("a call running a value that names no command of cogmer's was taken as this command")
	}
}
