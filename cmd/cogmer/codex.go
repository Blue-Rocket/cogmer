package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// These are observed rollout fields, not a stable Codex API. doctor --host codex
// checks them against a real session. In particular, event_msg duplicates many
// response_item records and must never be used as a second source of messages.
type codexRecord struct {
	Type    string `json:"type"`
	Payload struct {
		Type    string          `json:"type"`
		TurnID  string          `json:"turn_id"`
		Role    string          `json:"role"`
		ID      string          `json:"id"`
		Name    string          `json:"name"`
		CallID  string          `json:"call_id"`
		Source  json.RawMessage `json:"source"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		Metadata struct {
			TurnID string   `json:"turn_id"`
			Kinds  []string `json:"content_item_kinds"`
		} `json:"internal_chat_message_metadata_passthrough"`
	} `json:"payload"`
}

func readCodexRecords(path string) ([]codexRecord, error) {
	f, err := openTranscript(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return codexRecords(f)
}

// codexRecords is readCodexRecords over the lines in holds.
func codexRecords(in io.Reader) ([]codexRecord, error) {
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 1024*1024), 64*1024*1024)
	var records []codexRecord
	for sc.Scan() {
		var r codexRecord
		if json.Unmarshal(sc.Bytes(), &r) == nil {
			records = append(records, r)
		}
	}
	return records, sc.Err()
}

// ReassembleCodexTurn reads only the requested turn, using task_started rather
// than user-role messages: Codex also records environment context as user text.
// Explicit turn metadata, when available, excludes traffic from other turns.
// Reasoning, tool arguments/results, and event-message copies are never shared.
func ReassembleCodexTurn(path, lastMessage, turnID string) (*AssistantTurn, error) {
	if turnID == "" {
		return nil, fmt.Errorf("cannot capture a Codex turn without turn_id")
	}
	records, err := readCodexRecords(path)
	if err != nil {
		return nil, err
	}
	return reassembleCodexTurn(records, lastMessage, turnID)
}

// errCodexSubagent refuses a subagent's rollout, which is a nested session and not the room's.
var errCodexSubagent = errors.New("a Codex subagent transcript is not a room session")

// isCodexSubagent reports whether a record is the session_meta of a subagent's rollout.
func isCodexSubagent(r codexRecord) bool {
	return r.Type == "session_meta" && strings.Contains(string(r.Payload.Source), `"subagent"`)
}

// codexFirstRecord is the first line of a rollout, which is its session_meta.
func codexFirstRecord(in io.Reader) (codexRecord, error) {
	var r codexRecord
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 0, 1024*1024), 64*1024*1024)
	if sc.Scan() {
		_ = json.Unmarshal(sc.Bytes(), &r)
	}
	return r, sc.Err()
}

// errTurnStartNotRead marks a Codex turn whose task_started is not among the records read.
var errTurnStartNotRead = errors.New("the turn's task_started was not read")

// reassembleCodexTurn is ReassembleCodexTurn over records already read.
func reassembleCodexTurn(records []codexRecord, lastMessage, turnID string) (*AssistantTurn, error) {
	start := -1
	for i, r := range records {
		if isCodexSubagent(r) {
			return nil, errCodexSubagent
		}
		if r.Type == "event_msg" && r.Payload.Type == "task_started" && r.Payload.TurnID == turnID {
			start = i
		}
	}
	if start < 0 {
		return nil, fmt.Errorf("%w: Codex transcript has no task_started for turn %q; run doctor --host codex", errTurnStartNotRead, turnID)
	}
	turn := &AssistantTurn{}
	var parts []string
	seen := map[string]bool{}
	for _, r := range records[start+1:] {
		p := r.Payload
		if r.Type == "event_msg" && p.Type == "task_started" && p.TurnID != turnID {
			break
		}
		if r.Type != "response_item" || (p.Metadata.TurnID != "" && p.Metadata.TurnID != turnID) {
			continue
		}
		key := p.ID
		if p.Type == "function_call" || p.Type == "custom_tool_call" {
			key = p.CallID
		}
		if key != "" {
			key = p.Type + ":" + key
			if seen[key] {
				continue
			}
			seen[key] = true
		}
		switch p.Type {
		case "message":
			if p.Role == "assistant" {
				for _, c := range p.Content {
					if c.Type == "output_text" && strings.TrimSpace(c.Text) != "" {
						parts = append(parts, strings.TrimSpace(c.Text))
					}
				}
			}
		case "function_call", "custom_tool_call":
			turn.ToolCalls = append(turn.ToolCalls, p.Name)
		}
	}
	turn.Text = mergeTail(strings.Join(parts, "\n\n"), lastMessage)
	return turn, nil
}

// CodexInjectedBlocks accepts only developer messages that Codex marks as hook
// context. A peer's text echoed by the assistant, or pasted by the user, is not
// evidence of delivery. A format we cannot recognize leaves injections pending.
func CodexInjectedBlocks(path string) ([]string, error) {
	records, err := readCodexRecords(path)
	if err != nil {
		return nil, err
	}
	return codexInjectedBlocks(records), nil
}

// codexInjectedBlocks is CodexInjectedBlocks over records already read.
func codexInjectedBlocks(records []codexRecord) []string {
	var blocks []string
	for _, r := range records {
		p := r.Payload
		if r.Type != "response_item" || p.Type != "message" || p.Role != "developer" {
			continue
		}
		hook := false
		for _, kind := range p.Metadata.Kinds {
			hook = hook || kind == "hooks.additional_context"
		}
		if !hook {
			continue
		}
		for _, c := range p.Content {
			if c.Type == "input_text" && strings.TrimSpace(c.Text) != "" {
				blocks = append(blocks, c.Text)
			}
		}
	}
	return blocks
}
