package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// storeOutline stores, in room, a colleague's turn with the given text whole and another held only
// as its outline, and returns the two.
func storeOutline(t *testing.T, s *Store, room string) (whole, outline Event) {
	t.Helper()
	id := testIdentity(t)
	id.UserDisplayName = "Alice"
	for i, text := range []string{"the turn whose text is here", "the turn held as an outline"} {
		e := Event{EventID: "evt-" + text, PeerID: id.PeerID, PeerSequence: int64(i + 1), RoomID: room,
			Timestamp: fmt.Sprintf("2026-12-15T00:00:0%dZ", i+1), UserDisplayName: id.UserDisplayName,
			OriginSessionID: "alice-session", EventType: EventUserPrompt, Content: text}
		e.Sign(id.private)
		if i == 1 {
			e = outlineOf(t, e)
			outline = e
		} else {
			whole = e
		}
		if res, err := s.Insert(&e); err != nil || res != InsertStored {
			t.Fatalf("storing %q was %v: %v", text, res, err)
		}
	}
	return whole, outline
}

// A row that holds only a turn's outline has no text, so it is never offered to a session, and
// room-log, whose output is inlined into a prompt, does not print it (D-441, an event is signed
// over a digest of its text and metadata, so that its outline verifies without them).
func TestAnOutlineRowIsNeverGivenToAnAssistant(t *testing.T) {
	s := testStore(t)
	whole, outline := storeOutline(t, s, "test")

	offered, err := s.UndeliveredFor("test", "mine")
	if err != nil {
		t.Fatal(err)
	}
	if len(offered) != 1 || offered[0].EventID != whole.EventID {
		t.Fatalf("a session is offered %+v, want only the turn whose text is here", offered)
	}

	evs, err := s.ListRoom("test")
	if err != nil {
		t.Fatal(err)
	}
	out := formatRoomLog(Room{RoomID: "test", RoomName: "misty-canyon"}, evs, func(Event) standing { return standingCounts }, "f3nc3")
	if !strings.Contains(out, `"turns":1`) || strings.Contains(out, fmt.Sprintf(`"sequence":%d`, outline.PeerSequence)) {
		t.Errorf("room-log printed the outline of %s:\n%s", outline.EventID, out)
	}
}

// The view shows a turn held only as its outline as written, by whom and when, with no text and a
// tag that says its text has not reached this machine, and does not count it among the turns
// waiting for the user's assistant, which cannot be given it yet.
func TestTheViewShowsAnOutlineRowAsATurnNotYetFetched(t *testing.T) {
	d, room := testDaemon(t)
	store, err := d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	whole, outline := storeOutline(t, store, room.RoomID)
	st, err := d.viewSnapshot(room)
	if err != nil {
		t.Fatal(err)
	}
	shown := map[string]uiEvent{}
	for _, e := range st.Events {
		shown[e.EventID] = e
	}
	o, ok := shown[outline.EventID]
	if !ok {
		t.Fatalf("the view leaves out the turn held as an outline: %+v", st.Events)
	}
	if o.NotFetched != notFetchedText || o.Content != "" || o.HTML != "" || o.NotInSession || o.Display != "Alice" || o.At == "" {
		t.Errorf("the turn held as an outline is shown as %+v", o)
	}
	if w := shown[whole.EventID]; w.NotFetched != "" || w.Content != whole.Content || !w.NotInSession {
		t.Errorf("the turn whose text is here is shown as %+v", w)
	}
}

// The export shows text, so it leaves out a turn held only as its outline and says how many it left
// out, and the removal page's list of a machine's turns lists it by its time, marked as an outline
// with no text, so that a cutoff can still name it (D-442, every non-cloud machine of a user holds
// the structure of the user's ordinary rooms).
func TestTheExportLeavesOutAnOutlineRowAndTheRemovalPageListsItWithoutText(t *testing.T) {
	d, room := testDaemon(t)
	store, err := d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	whole, outline := storeOutline(t, store, room.RoomID)
	st, err := d.snapshot(room)
	if err != nil {
		t.Fatal(err)
	}
	exp := exportMarkdown(st, time.Date(2026, 12, 15, 12, 0, 0, 0, time.Local))
	if strings.Count(exp, "\n## ") != 1 || !strings.Contains(exp, whole.Content) || !strings.Contains(exp, "1 turns.") ||
		!strings.Contains(exp, notFetchedExportText(1)) {
		t.Errorf("the export of a room holding one outline reads:\n%s", exp)
	}

	turns := store.recentTurnsBy(room.RoomID, outline.signerKey(), 30)
	if len(turns) != 2 || turns[0].Sequence != outline.PeerSequence || !turns[0].Outline || turns[0].Text != "" || turns[0].At != outline.Timestamp ||
		turns[1].Sequence != whole.PeerSequence || turns[1].Outline || turns[1].Text != whole.Content {
		t.Errorf("the removal page lists %+v, want the outline by its time with no text, then the turn whose text is here", turns)
	}
}
