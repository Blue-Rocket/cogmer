package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// connectorTool is a tool name that says which service a user has connected and what the
// session did with it, which a turn never publishes (D-431, a turn records nothing about its
// tool calls).
const connectorTool = "mcp__claude_ai_Gmail__send_message"

// A turn captured now carries nothing about its tool calls for a colleague to read: no count
// and no tool's name (D-431).
func TestANewTurnRecordsNothingAboutItsToolCalls(t *testing.T) {
	m := testMembership(t)
	id := testIdentity(t)
	room, _ := m.CreateRoom(id.PeerID, false)
	if err := m.BindSession("s", room.RoomID); err != nil {
		t.Fatal(err)
	}
	d := &Daemon{id: id, members: m}
	t.Cleanup(d.closeStores)
	t.Cleanup(d.background.Wait)
	post := func(endpoint string, payload any) {
		t.Helper()
		b, _ := json.Marshal(payload)
		r := httptest.NewRequest(http.MethodPost, endpoint, bytes.NewReader(b))
		r.Header.Set(localGuardHeader, localGuardValue)
		w := httptest.NewRecorder()
		d.LocalRoutes().ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", endpoint, w.Code, w.Body.String())
		}
	}
	transcript := write(t, strings.ReplaceAll(raceTranscript, `"name":"Bash"`, `"name":"`+connectorTool+`"`))
	post("/hook/prompt", promptReq{Host: "claude", SessionID: "s", PromptID: "p", Prompt: "send it"})
	post("/hook/stop", stopReq{Host: "claude", SessionID: "s", PromptID: "p", TranscriptPath: transcript, LastAssistantMessage: "OMEGA"})

	store, err := d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	evs, err := store.ListRoom(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	for _, e := range evs {
		if e.EventType != EventAssistantMessage {
			continue
		}
		found = true
		var meta map[string]any
		if len(e.Metadata) > 0 {
			if err := json.Unmarshal(e.Metadata, &meta); err != nil {
				t.Fatalf("metadata %s: %v", e.Metadata, err)
			}
		}
		for _, key := range []string{"toolCalls", "tools"} {
			if _, ok := meta[key]; ok {
				t.Errorf("the turn's metadata carries %s: %s", key, e.Metadata)
			}
		}
		if strings.Contains(string(e.Metadata), connectorTool) || strings.Contains(e.Content, connectorTool) {
			t.Errorf("the turn carries the connector's name: %s %q", e.Metadata, e.Content)
		}
	}
	if !found {
		t.Fatal("no assistant turn was recorded")
	}
}

// A colleague's event signed with a count of tool calls and tool names cannot be rewritten, so
// it still verifies, and nothing cogmer shows of it, to the page, the export or the model,
// carries either.
func TestATurnSignedWithAToolCountAndNamesVerifiesAndShowsNeither(t *testing.T) {
	d, room := testDaemon(t)
	store, err := d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	colleague := testIdentity(t)
	ev := Event{EventID: "old", PeerID: colleague.PeerID, PeerSequence: 1, RoomID: room.RoomID,
		Timestamp: "2026-11-01T00:00:00Z", EventType: EventAssistantMessage, Content: "sent",
		Metadata: json.RawMessage(`{"toolCalls":2,"tools":["Bash","` + connectorTool + `"]}`)}
	ev.Sign(colleague.private)
	if err := ev.Verify(); err != nil {
		t.Fatalf("an event signed with tool names does not verify: %v", err)
	}
	if _, err := store.Insert(&ev); err != nil {
		t.Fatal(err)
	}
	evs, err := store.ListRoom(room.RoomID)
	if err != nil || len(evs) != 1 {
		t.Fatalf("stored %d events: %v", len(evs), err)
	}
	if err := evs[0].Verify(); err != nil {
		t.Errorf("the stored event no longer verifies: %v", err)
	}

	st, err := d.viewSnapshot(room)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Events) != 1 || st.Events[0].Content != "sent" {
		t.Fatalf("the view has %+v, want the one turn", st.Events)
	}
	streamed, _ := json.Marshal(st)
	rec := httptest.NewRecorder()
	d.viewMux(&viewSession{signedIn: true}).ServeHTTP(rec, httptest.NewRequest("GET", "/snapshot?room="+room.RoomName, nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "sent") {
		t.Fatalf("the snapshot gave %d: %s", rec.Code, rec.Body.String())
	}
	export := exportMarkdown(st, time.Now())
	if !strings.Contains(export, "sent") {
		t.Fatalf("the export lacks the turn:\n%s", export)
	}
	block := FormatTeamContext(evs, fixedFacts{verified: true})
	if !strings.Contains(block, "sent") {
		t.Fatalf("the injected block lacks the turn: %s", block)
	}
	for name, out := range map[string]string{
		"the stream": string(streamed), "the snapshot": rec.Body.String(),
		"the export": export, "the injected block": block, "the page": string(uiPage),
	} {
		for _, tool := range []string{"Bash", connectorTool} {
			if strings.Contains(out, tool) {
				t.Errorf("%s names the tool %s", name, tool)
			}
		}
		for _, count := range []string{"toolCalls", "tool operation", "tool call"} {
			if strings.Contains(out, count) {
				t.Errorf("%s carries the turn's count of tool calls (%q)", name, count)
			}
		}
	}
}
