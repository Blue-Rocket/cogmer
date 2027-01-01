package main

import (
	"bytes"
	"fmt"
	"log"
	"os"
	"strings"
	"testing"
)

// Everything a prompt is given counts against the cap: the notices and their wrappers as much as the
// colleagues' turns, since the host stores a hook's output over its limit as a preview, whatever part
// of the output made it long (§21, B34).
func TestEverythingAPromptIsGivenFitsUnderTheCapNoticesIncluded(t *testing.T) {
	r := newPauseRig(t)
	for i := 0; i < 12; i++ {
		r.colleagueSays(fmt.Sprintf("turn-%02d ", i) + strings.Repeat("a long plan for the week, ", 130))
	}
	// A paused session is told so at every prompt, which is a notice above the turns.
	if _, err := r.d.members.PauseSession("mine"); err != nil {
		t.Fatal(err)
	}
	got := r.prompt("p1", "what did alice say?")
	if !strings.Contains(got, "<cogmer-notice>") || !strings.Contains(got, "<team-conversation") {
		t.Fatalf("the prompt was not given both a notice and turns:\n%.400s", got)
	}
	if len(got) > defaultMaxInjectedBlock {
		t.Errorf("the prompt was given %d characters, notices and turns together, over the cap of %d", len(got), defaultMaxInjectedBlock)
	}
	if !strings.Contains(got, "turn-11") {
		t.Error("the newest turn is not among those given")
	}
}

// An offer the host stored as a preview is followed by a smaller one, so that the same turns cannot
// be offered again and again, each time stored as a preview, while nothing new arrives (§21).
func TestAnOfferTheHostStoredAsAPreviewIsFollowedByASmallerOne(t *testing.T) {
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)
	r := newPauseRig(t)
	for i := 0; i < 12; i++ {
		r.colleagueSays(fmt.Sprintf("turn-%02d ", i) + strings.Repeat("a long plan for the week, ", 130))
	}
	first := r.prompt("p1", "what did alice say?")
	preview := persistedOutputMark + "\nOutput too large (9.9KB). Full output saved to: /x\n\nPreview (first 2KB):\n" + first[:2000] + "\n</persisted-output>"
	r.post("/hook/stop", stopReq{Host: "claude", SessionID: "mine", PromptID: "p1",
		TranscriptPath: transcriptTurn(t, "what did alice say?", preview, "a preview"), LastAssistantMessage: "a preview"})
	if !strings.Contains(logged.String(), "stored a block of session") {
		t.Fatalf("the preview was not noticed: %s", logged.String())
	}
	for i, id := range []string{"p2", "p3"} {
		next := r.prompt(id, "and then?")
		if len(next) >= len(first) {
			t.Fatalf("prompt %d after a preview was given %d characters, no fewer than the %d the host stored as a preview", i+1, len(next), len(first))
		}
		if !strings.Contains(next, "<team-conversation") {
			t.Fatalf("prompt %d after a preview was given no turns:\n%.400s", i+1, next)
		}
		if len(next) > len(first)*3/4 {
			t.Errorf("prompt %d after a preview was given %d characters, more than three quarters of the %d stored as a preview", i+1, len(next), len(first))
		}
	}
}

// A block uses the room it has: the room the kept turns leave goes to the newest turn left out,
// shortened to fit, so that a backlog of long turns drains at more than one turn a prompt (§21).
func TestABlockUsesTheRoomItHas(t *testing.T) {
	var evs []Event
	for i := 0; i < 20; i++ {
		evs = append(evs, Event{PeerID: "ed25519:x", UserDisplayName: "Alice", EventType: EventAssistantMessage,
			Timestamp: "2026-10-14T10:00:00Z", Content: fmt.Sprintf("turn-%02d ", i) + strings.Repeat("y", 3300)})
	}
	out, kept := formatTeamContextWithin(evs, fixedFacts{verified: true, label: "Alice"}, defaultMaxInjectedBlock)
	if len(out) > defaultMaxInjectedBlock {
		t.Fatalf("the block is %d characters, over the budget of %d", len(out), defaultMaxInjectedBlock)
	}
	if room := defaultMaxInjectedBlock - len(out); room > minInjectedChars+len(cutMarker)+400 {
		t.Errorf("the block leaves %d characters unused while %d turns wait", room, len(evs)-len(kept))
	}
	if len(kept) < 2 {
		t.Errorf("the block holds %d turns of about 3,300 characters under a budget of %d", len(kept), defaultMaxInjectedBlock)
	}
	if kept[len(kept)-1].Content != evs[len(evs)-1].Content {
		t.Error("the newest turn is not the last the block holds")
	}
}
