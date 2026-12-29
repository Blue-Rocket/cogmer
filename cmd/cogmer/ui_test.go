package main

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func uiDaemon(t *testing.T) *Daemon {
	t.Helper()
	d, _ := testDaemon(t)
	return d
}

// The UI is local-only. It reads the whole conversation, so serving it to peers
// would hand the room to anyone who can reach the sync port (§25, D-030).
func TestUIIsNotServedToPeers(t *testing.T) {
	d := uiDaemon(t)
	for _, path := range []string{"/", "/stream", "/export", "/room/anything", "/events", "/rooms", "/rooms/stream"} {
		rec := httptest.NewRecorder()
		d.PeerRoutes().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 404 {
			t.Errorf("peer listener serves %s (status %d)", path, rec.Code)
		}
	}
}

// Each room has its own URL, so the address handed over at `create` is a stable
// link to that room rather than a window that can change identity (D-077).
func TestEachRoomHasItsOwnURL(t *testing.T) {
	d, room := testDaemon(t)

	rec := httptest.NewRecorder()
	d.LocalRoutes().ServeHTTP(rec, httptest.NewRequest("GET", "/room/"+room.RoomName, nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "cogmer") {
		t.Errorf("a room's own URL does not serve the page (status %d)", rec.Code)
	}

	// A room nobody has does not resolve to somebody else's room.
	rec = httptest.NewRecorder()
	d.LocalRoutes().ServeHTTP(rec, httptest.NewRequest("GET", "/room/no-such-room", nil))
	if rec.Code != 404 {
		t.Errorf("an unknown room answered %d rather than 404", rec.Code)
	}

	// The front page is the room page with no room picked, the same with one room as
	// with two, and goes to neither, so a reader's bookmark never changes what it opens
	// (D-289).
	for i := 0; i < 2; i++ {
		rec = httptest.NewRecorder()
		d.LocalRoutes().ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
		if rec.Code != 200 || rec.Header().Get("Location") != "" || !strings.Contains(rec.Body.String(), "/rooms/stream") {
			t.Errorf("with %d room(s) the front page gave %d → %q", i+1, rec.Code, rec.Header().Get("Location"))
		}
		if _, err := createTestRoom(d.members, d.id.Peer(), false); err != nil {
			t.Fatal(err)
		}
	}
}

// The events endpoint serves the room it was asked for, and does not fall back to
// one when the question is unanswerable.
func TestEventsServeTheRoomAsked(t *testing.T) {
	d, room := testDaemon(t)
	store, err := d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	id := testMachine(t)
	ev := Event{PeerSequence: 1, RoomID: room.RoomID,
		Timestamp: "2026-09-20T00:00:00Z", EventType: EventUserPrompt, Content: "hello"}
	signFor(&ev, id)
	if _, err := store.Insert(&ev); err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	d.LocalRoutes().ServeHTTP(rec, httptest.NewRequest("GET", "/events?room="+room.RoomName, nil))
	if !strings.Contains(rec.Body.String(), "hello") {
		t.Errorf("the named room's events are missing: %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	d.LocalRoutes().ServeHTTP(rec, httptest.NewRequest("GET", "/events", nil))
	if strings.Contains(rec.Body.String(), "hello") {
		t.Error("with no room named, events were served from a room nobody asked for")
	}
}

// Attribution anchors on the derived peer name. Display names are self-asserted
// and collided during the first two-peer run, so the UI must not rely on them
// alone to tell two people apart (D-021).
func TestSnapshotDistinguishesPeersClaimingOneName(t *testing.T) {
	d, room := testDaemon(t)
	store, err := d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	for i, p := range []string{"peer-aaa", "peer-bbb"} {
		if _, err := store.Append(int64(i+1), &Identity{PeerID: p, UserDisplayName: "David", NameChosen: true},
			room.RoomID, "s", EventUserPrompt, "hello from "+p, nil); err != nil {
			t.Fatal(err)
		}
	}
	st, err := d.snapshot(room)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Events) != 2 {
		t.Fatalf("want 2 events, got %d", len(st.Events))
	}
	if st.Events[0].PeerName == st.Events[1].PeerName {
		t.Error("two peers claiming one display name are indistinguishable in the UI")
	}
	for _, e := range st.Events {
		if e.PeerName == "" {
			t.Error("event carries no derived peer name")
		}
	}
}

// Room content arrives from other peers. It must reach the browser as data, never
// as markup the server has pre-rendered.
func TestSnapshotCarriesContentAsData(t *testing.T) {
	d, room := testDaemon(t)
	store, err := d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	hostile := `<script>alert(1)</script>`
	if _, err := store.Append(1, d.id, room.RoomID, "s", EventUserPrompt, hostile, nil); err != nil {
		t.Fatal(err)
	}
	st, _ := d.snapshot(room)
	if len(st.Events) == 0 || st.Events[0].Content != hostile {
		t.Errorf("content was altered in transit: %q", st.Events[0].Content)
	}
	buf, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	// JSON-encoded, so the payload cannot break out of the SSE data frame.
	if strings.Contains(string(buf), "\n") {
		t.Error("snapshot JSON contains a newline; it would truncate the SSE frame")
	}
}

// A teammate's message becomes script in everyone else's browser if the page turns its
// text into markup. The daemon renders it (D-211), and the page writes only what the
// daemon rendered, or the text escaped.
func TestPageWritesOnlyWhatTheDaemonRenderedOrEscapedText(t *testing.T) {
	src := string(uiPage)
	for _, want := range []string{"e.html", "esc(e.content)"} {
		if !strings.Contains(src, want) {
			t.Errorf("the page no longer uses %q for a turn's body", want)
		}
	}
	for _, frag := range []string{"innerHTML=e.content", "innerHTML = e.content", "+e.content+", "render(e.content)"} {
		if strings.Contains(src, frag) {
			t.Errorf("page writes a turn's text to the page as markup: %q", frag)
		}
	}
}

// A reader that has not drained a previous wake-up must not block the daemon.
func TestNotifyDoesNotBlockOnASlowReader(t *testing.T) {
	d := uiDaemon(t)
	ch := d.subscribe()
	defer d.unsubscribe(ch)
	for i := 0; i < 100; i++ {
		d.notify() // never drained
	}
	if len(ch) != 1 {
		t.Errorf("wake-ups accumulated (%d); a slow reader would stall publishing", len(ch))
	}
}

// The label is the only name that is both memorable and bound to one key: a display
// name is the peer's own claim, and a derived name means nothing to anybody weeks
// later. It lived in the database and reached neither the view nor the model
// (D-094).
func TestTheViewCarriesTheNameYouChose(t *testing.T) {
	d, room := testDaemon(t)
	store, err := d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	named := testUserID(t)
	unnamed := testUserID(t)
	if err := d.members.Allow(named, "alice"); err != nil {
		t.Fatal(err)
	}
	if err := d.members.MarkVerified(named); err != nil {
		t.Fatal(err)
	}
	// Recorded with no label of its own, as a script would (D-165).
	if err := d.members.Allow(unnamed, ""); err != nil {
		t.Fatal(err)
	}
	for i, p := range []string{named, unnamed} {
		if _, err := store.Append(int64(i+1), &Identity{PeerID: p, UserDisplayName: "Ec2-user", NameChosen: true},
			room.RoomID, "s", EventUserPrompt, "hello", nil); err != nil {
			t.Fatal(err)
		}
	}

	st, err := d.snapshot(room)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Events) != 2 {
		t.Fatalf("want 2 events, got %d", len(st.Events))
	}
	if got := eventFrom(t, st, named).Label; got != "alice" {
		t.Errorf("label is %q, want alice; the name chosen at pairing did not reach the view", got)
	}
	// A colleague the user has not named is shown by their claim with the end of their
	// key, never by the derived placeholder offered as a chosen name (D-316).
	if got := eventFrom(t, st, unnamed).Label; got != "Ec2-user\u00b7"+keyEnd(unnamed, 4) {
		t.Errorf("an unnamed peer carries label %q, want their claim with the end of their key", got)
	}
	// The fingerprint computed from the key is beside the colleague who is not
	// verified, and not beside the verified one's turn (D-198).
	if got := eventFrom(t, st, named).PeerName; got != "" {
		t.Errorf("a verified colleague's turn carries the fingerprint %q", got)
	}
	if got := eventFrom(t, st, unnamed).PeerName; got != PeerName(unnamed) {
		t.Errorf("an unverified colleague's turn carries %q, not the fingerprint %q", got, PeerName(unnamed))
	}
}

// The marker used to be rendered on every remote turn, because the view had no way
// to ask. D-054 refuses an unverified peer's events outright, so anything displayed
// is verified -- and a warning that is always on is not a warning.
func TestTheUnverifiedMarkerInTheViewIsAFact(t *testing.T) {
	d, room := testDaemon(t)
	store, err := d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	verified := testUserID(t)
	stranger := testUserID(t)
	if err := d.members.Allow(verified, "alice"); err != nil {
		t.Fatal(err)
	}
	if err := d.members.MarkVerified(verified); err != nil {
		t.Fatal(err)
	}
	if err := d.members.Allow(stranger, "bob"); err != nil {
		t.Fatal(err)
	}
	for i, p := range []string{verified, stranger} {
		if _, err := store.Append(int64(i+1), &Identity{PeerID: p, UserDisplayName: "X", NameChosen: true},
			room.RoomID, "s", EventUserPrompt, "hello", nil); err != nil {
			t.Fatal(err)
		}
	}
	st, err := d.snapshot(room)
	if err != nil {
		t.Fatal(err)
	}
	if !eventFrom(t, st, verified).Verified {
		t.Error("a verified peer's turn is still marked unverified, so the marker says nothing")
	}
	if eventFrom(t, st, stranger).Verified {
		t.Error("an unverified peer's turn is reported verified; the marker is the backstop for a failed filter")
	}
	// Your own turns need no marker and no anchor (D-021).
	if _, err := store.Append(3, d.id, room.RoomID, "s", EventUserPrompt, "mine", nil); err != nil {
		t.Fatal(err)
	}
	st, _ = d.snapshot(room)
	own := eventFrom(t, st, d.id.Peer())
	if !own.Mine || !own.Verified {
		t.Error("your own turn is reported as somebody else's, or as unverified")
	}
}

// eventFrom finds the event a peer wrote. Events are ordered by timestamp and then
// by peer, and a test appends its events within one second under random peer
// identifiers, so their position in a snapshot varies from run to run.
func eventFrom(t *testing.T, st uiState, peerID string) uiEvent {
	t.Helper()
	for _, e := range st.Events {
		if e.PeerID == peerID {
			return e
		}
	}
	t.Fatalf("the snapshot holds no event from %s", peerID)
	return uiEvent{}
}

// The page of a room held only for its structure names colleagues and what they changed, and it
// builds every element of it as text, never as markup, so that a name a colleague chose cannot run
// on the page, whose policy allows inline script. Its other places that name a colleague escape
// what they write, which the browser tests in hostilenames_chrome_test.go hold.
func TestTheStructurePageWritesColleaguesNamesOnlyAsText(t *testing.T) {
	src := string(uiPage)
	start := strings.Index(src, "const structureEl=")
	end := strings.Index(src, "structureEl.hidden=false")
	if start < 0 || end < start {
		t.Fatal("the structure page's code is not where this test looks for it")
	}
	body := src[start:end]
	for _, frag := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write"} {
		if strings.Contains(body, frag) {
			t.Errorf("the structure page writes markup with %s", frag)
		}
	}
	if !strings.Contains(body, "e.textContent=text") {
		t.Error("the structure page's elements are no longer made with their text as text")
	}
}
