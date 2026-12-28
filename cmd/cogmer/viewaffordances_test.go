package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// appendFrom writes a turn by a peer into a room, and returns its event id.
func appendFrom(t *testing.T, d *Daemon, room Room, peer string, seq int64, content string) string {
	t.Helper()
	store, err := d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	ev, err := store.Append(seq, &Identity{PeerID: peer, UserDisplayName: "X", NameChosen: true}, room.RoomID, "s", EventUserPrompt, content, nil)
	if err != nil {
		t.Fatal(err)
	}
	return ev.ID()
}

func markDelivered(t *testing.T, d *Daemon, room Room, session, eventID string) {
	t.Helper()
	store, _ := d.storeFor(room.RoomID)
	if _, err := store.db.Exec(`INSERT INTO session_delivered (origin_session_id, event_id) VALUES (?, ?)`, session, eventID); err != nil {
		t.Fatal(err)
	}
}

// A turn the page shows that no session holds is the difference between reading the
// room and the model having it, and only a colleague's turn can be in that state.
func TestTheViewSaysWhichColleagueTurnsNoSessionHolds(t *testing.T) {
	d, room := testDaemon(t)
	colleague := testUserID(t)
	held := appendFrom(t, d, room, colleague, 1, "held")
	appendFrom(t, d, room, colleague, 2, "not held")
	store, _ := d.storeFor(room.RoomID)
	if _, err := store.Append(1, d.id, room.RoomID, "s", EventUserPrompt, "mine", nil); err != nil {
		t.Fatal(err)
	}
	markDelivered(t, d, room, "some-session", held)

	st, err := d.snapshot(room)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, e := range st.Events {
		got[e.Content] = e.NotInSession
	}
	if got["held"] {
		t.Error("a turn a session was confirmed to hold is marked as not in a session")
	}
	if !got["not held"] {
		t.Error("a colleague's turn no session holds is not marked, so the page says nothing about it")
	}
	if got["mine"] {
		t.Error("your own turn is marked as not in a session; it is in the one that wrote it")
	}
}

// A show-only room gives nothing to a session, so a marker on every turn would say
// nothing (D-200).
func TestAShowOnlyRoomMarksNoTurnAsNotInASession(t *testing.T) {
	d, _ := testDaemon(t)
	room, err := createTestRoom(d.members, d.id.Peer(), true)
	if err != nil {
		t.Fatal(err)
	}
	appendFrom(t, d, room, testUserID(t), 1, "hello")
	st, err := d.snapshot(room)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Events) == 0 || st.Events[0].NotInSession {
		t.Errorf("a show-only room marks a turn as not in a session: %+v", st.Events)
	}
}

// A colleague who is reachable and whose turns have stopped arriving is the case the
// dot cannot show, and the page needs the time of their last turn to show it.
func TestThePeerListCarriesWhenEachColleagueLastWroteATurn(t *testing.T) {
	d, room := testDaemon(t)
	writer, silent := testUserID(t), testUserID(t)
	for i, p := range []string{writer, silent} {
		if err := d.members.Allow(p, []string{"alice", "bob"}[i]); err != nil {
			t.Fatal(err)
		}
		if err := d.members.Invite(room.RoomID, p); err != nil {
			t.Fatal(err)
		}
		if err := d.members.SetPeerEndpoint(p, "127.0.0.1:5999"+string(rune('0'+i))); err != nil {
			t.Fatal(err)
		}
	}
	appendFrom(t, d, room, writer, 1, "hello")
	st, err := d.snapshot(room)
	if err != nil {
		t.Fatal(err)
	}
	last := map[string]string{}
	for _, p := range st.Peers {
		last[p.PeerID] = p.LastTurn
	}
	if last[writer] == "" {
		t.Errorf("a colleague who wrote a turn has no last turn: %+v", st.Peers)
	}
	if v, ok := last[silent]; !ok || v != "" {
		t.Errorf("a colleague who wrote nothing has a last turn, or is missing: %+v", st.Peers)
	}
}

func TestTurnTimeShowsTheDateOnlyWhenTheDayIsNotToday(t *testing.T) {
	now := time.Date(2026, 10, 13, 15, 0, 0, 0, time.Local)
	if got := turnTime(time.Date(2026, 10, 13, 9, 5, 0, 0, time.Local), now); got != "09:05" {
		t.Errorf("a turn from today reads %q", got)
	}
	if got := turnTime(time.Date(2026, 10, 12, 9, 5, 0, 0, time.Local), now); got != "Oct 12 09:05" {
		t.Errorf("a turn from another day reads %q", got)
	}
}

func TestDeliveredEventIDsAreThoseAnySessionHolds(t *testing.T) {
	d, room := testDaemon(t)
	markDelivered(t, d, room, "one", "e1")
	markDelivered(t, d, room, "two", "e1")
	markDelivered(t, d, room, "two", "e2")
	store, _ := d.storeFor(room.RoomID)
	got, err := store.DeliveredEventIDs()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !got["e1"] || !got["e2"] {
		t.Errorf("delivered = %v", got)
	}
}

// The export is a document somebody keeps, so it has to say who wrote each turn and
// when, and keep what a colleague wrote exactly as written.
func TestTheExportNamesEachTurnAndKeepsItsContent(t *testing.T) {
	d, room := testDaemon(t)
	stranger := testUserID(t)
	for PeerName(stranger) == PeerName(d.id.Peer()) { // the test reads the two derived names apart
		stranger = testUserID(t)
	}
	hostile := "<script>alert(1)</script>\n```\nrm -rf /\n```"
	appendFrom(t, d, room, stranger, 1, hostile)
	appendFrom(t, d, room, d.id.Peer(), 1, "my turn")
	st, err := d.snapshot(room)
	if err != nil {
		t.Fatal(err)
	}
	out := exportMarkdown(st, time.Date(2026, 10, 13, 15, 0, 0, 0, time.Local))
	for _, want := range []string{"# " + room.RoomName, "Exported 2026-10-13 15:00", "2 turns", hostile, "my turn",
		PeerName(stranger) + ", unverified"} {
		if !strings.Contains(out, want) {
			t.Errorf("the export lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, PeerName(d.id.Peer())) {
		t.Error("your own turn carries a derived name and a marker, which the page leaves off")
	}
}

func TestTheExportRouteDownloadsTheNamedRoom(t *testing.T) {
	d, room := testDaemon(t)
	appendFrom(t, d, room, d.id.Peer(), 1, "kept")
	rec := httptest.NewRecorder()
	d.LocalRoutes().ServeHTTP(rec, httptest.NewRequest("GET", "/export?room="+room.RoomName, nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "kept") {
		t.Fatalf("export gave %d: %s", rec.Code, rec.Body.String())
	}
	if cd := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment;") || !strings.Contains(cd, ".md") {
		t.Errorf("the export is not a download: %q", cd)
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Error("a colleague's text could be sniffed as a page")
	}
	for _, path := range []string{"/export", "/export?room=no-such-room"} {
		rec = httptest.NewRecorder()
		d.LocalRoutes().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
		if rec.Code != 404 || strings.Contains(rec.Body.String(), "kept") {
			t.Errorf("%s served a room nobody named (status %d)", path, rec.Code)
		}
	}
}

func TestExportFileStemHoldsNothingAHeaderCouldMisread(t *testing.T) {
	if got := exportFileStem("quiet-room.1"); got != "quiet-room.1" {
		t.Errorf("a plain name changed: %q", got)
	}
	if got := exportFileStem("a\"b\r\nc/d"); strings.ContainsAny(got, "\"\r\n/") {
		t.Errorf("the stem keeps a character that breaks a header or a path: %q", got)
	}
	if exportFileStem("") != "room" {
		t.Error("an empty name gives an empty file name")
	}
}

// No test runs the page's script, so the two rules that keep a reader's place hold
// by what the source says. The feed is not rebuilt on an arrival, which cleared the
// text the reader had selected, and a new turn the reader has not scrolled to is
// counted (D-204).
func TestThePageKeepsTheReadersPlace(t *testing.T) {
	src := string(uiPage)
	if strings.Contains(src, "feed.innerHTML=state.events") {
		t.Error("the page rebuilds the whole feed on every arrival, clearing the text a reader selected")
	}
	for _, want := range []string{"insertBefore", "unread", "document.title", "/export?room="} {
		if !strings.Contains(src, want) {
			t.Errorf("the page no longer has %q", want)
		}
	}
}

// The page shows what the daemon rendered, so the stream has to carry it, and a
// colleague's markup has to arrive as text.
func TestTheStreamCarriesEachTurnRenderedAsMarkdown(t *testing.T) {
	d, room := testDaemon(t)
	appendFrom(t, d, room, testUserID(t), 1, "## Plan\n\n1. one\n\nthen <script>alert(1)</script> ![x](https://tracker.example/p.png)")
	st, err := d.viewSnapshot(room)
	if err != nil {
		t.Fatal(err)
	}
	got := st.Events[0].HTML
	for _, want := range []string{"<h2>Plan</h2>", "<ol>", "&lt;script&gt;alert(1)&lt;/script&gt;", "[image: x] https://tracker.example/p.png"} {
		if !strings.Contains(got, want) {
			t.Errorf("the rendered turn lacks %q: %s", want, got)
		}
	}
	if strings.Contains(got, "<script") || strings.Contains(got, "<img") {
		t.Errorf("a colleague's markup reaches the page as markup: %s", got)
	}
	if st.Events[0].Content != "## Plan\n\n1. one\n\nthen <script>alert(1)</script> ![x](https://tracker.example/p.png)" {
		t.Error("the turn's own text is changed, and the export would keep the change")
	}
}

// The renderer writes an image element only for a pasted image, and the page's policy loads an
// image only from the daemon, so that an address in a turn is not fetched whichever of the two
// is wrong.
func TestTheRoomPageAllowsOnlyTheDaemonsOwnImagesAndRequests(t *testing.T) {
	d, room := testDaemon(t)
	rec := httptest.NewRecorder()
	d.LocalRoutes().ServeHTTP(rec, httptest.NewRequest("GET", "/room/"+room.RoomName, nil))
	if rec.Code != 200 {
		t.Fatalf("the room page gave %d", rec.Code)
	}
	csp := rec.Header().Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'none'", "img-src 'self'", "connect-src 'self'", "frame-ancestors 'none'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("the policy lacks %q: %s", want, csp)
		}
	}
	for _, loose := range []string{"*", "https:", "http:", "data:", "'unsafe-eval'"} {
		if strings.Contains(csp, loose) {
			t.Errorf("the policy allows %q: %s", loose, csp)
		}
	}
	if rec.Header().Get("Referrer-Policy") != "no-referrer" {
		t.Error("the page sends a referrer to a link a reader follows")
	}
}

// Only the view's stream is rendered. The export is a download of the text as written, and
// the text injected into a session is that text too, since a model reads Markdown and
// markup rendered for a browser would be noise in its context.
func TestMarkdownIsRenderedOnlyForTheViewsStream(t *testing.T) {
	d, room := testDaemon(t)
	text := "## Plan\n\n**bold** and [a link](https://example.com)"
	appendFrom(t, d, room, testUserID(t), 1, text)

	st, err := d.snapshot(room)
	if err != nil {
		t.Fatal(err)
	}
	if st.Events[0].HTML != "" {
		t.Errorf("a snapshot that the export reads is rendered: %s", st.Events[0].HTML)
	}

	store, _ := d.storeFor(room.RoomID)
	evs, err := store.ListRoom(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	if evs[0].Content != text {
		t.Errorf("the stored text is not the text written: %q", evs[0].Content)
	}
	injected := FormatTeamContext(evs, nil)
	if !strings.Contains(injected, "**bold**") || strings.Contains(injected, "<strong>") || strings.Contains(injected, "<h2>") {
		t.Errorf("what is injected into a session is not the text as written: %s", injected)
	}
}

// The tag on a turn nobody has been given says what will happen to it. A session that has not
// prompted for an hour is no fault, so the tag does not read as one, and a room with no session of
// the user's in it is the case that does need saying.
func TestTheViewSaysWhetherASessionIsThereToBeGivenATurn(t *testing.T) {
	d, room, _ := promptRoom(t, false)
	st, err := d.snapshot(room)
	if err != nil {
		t.Fatal(err)
	}
	if st.SessionsInRoom != 1 {
		t.Errorf("a room with a session in it reports %d", st.SessionsInRoom)
	}
	if _, err := d.members.LeaveSession("s"); err != nil {
		t.Fatal(err)
	}
	if st, _ = d.snapshot(room); st.SessionsInRoom != 0 {
		t.Errorf("a room its session left reports %d", st.SessionsInRoom)
	}
}

// The tag on a turn says the turn's own fact. What to do about turns waiting, and why it matters,
// is said once, above them: injection waits for the user's next prompt, which few know.
func TestThePageSaysOnceAboveTheTurnsWhatToDoAboutTurnsNotGiven(t *testing.T) {
	src := string(uiPage)
	for _, want := range []string{
		"your assistant gets this at your next message", // the tag, with a session here
		"no session of yours here has this yet",         // the tag, with none
		"id=\"notice\"",
		"included the next time you send a prompt in a session in this room",
		"no session of yours is in this room",
		"/cogmer:room-join ", "$cogmer room-join ",
		"state.sessionsInRoom>0",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("the page lacks %q", want)
		}
	}
	for _, old := range []string{"not yet in your session", "arrives with your next prompt", ">no session of yours is in this room</span>"} {
		if strings.Contains(src, old) {
			t.Errorf("the page still repeats on each turn: %q", old)
		}
	}
	// The room's name came from whoever invited the user, so the notice is not built from markup.
	i, j := strings.Index(src, "function showNotice"), strings.Index(src, "function draw")
	if i < 0 || j < i {
		t.Fatal("the page has no showNotice before draw")
	}
	if strings.Contains(src[i:j], "innerHTML") {
		t.Error("the notice is built with innerHTML")
	}
}

// A font a person installed by hand can be missing its regular weight, which made every word of
// the room page bold on a machine with Roboto installed. The room page takes the brand's Inter,
// which it loads itself, with the system's font after it (D-430, pages load the brand's typefaces
// from their own origin).
func TestThePagesTakeTheSystemFontAndNameNoInstalledOne(t *testing.T) {
	room := string(uiPage)
	if !strings.Contains(room, "font:15px/1.6 var(--body)") || !strings.Contains(room, "--body:Inter,system-ui,") ||
		!strings.Contains(room, `@font-face{font-family:Inter;src:url("/font/inter-latin.woff2")`) {
		t.Error("the room page does not set its font from the Inter it loads, with the system's after it")
	}
	if strings.Contains(room, "Roboto") || strings.Contains(room, "ui-sans-serif") {
		t.Error("the room page names a font that is not on every machine")
	}
}

// A room's export is kept as a reference after the room is abandoned, so the room's view and its
// export do not depend on a session being in it.
func TestARoomCanStillBeExportedAfterEverySessionHasLeft(t *testing.T) {
	d, room, post := promptRoom(t, false)
	post(promptReq{SessionID: "s", PromptID: "p", Prompt: "what we decided about the schema"})
	if _, err := d.members.LeaveSession("s"); err != nil {
		t.Fatal(err)
	}
	if n := len(d.members.SessionIDsInRoom(room.RoomID)); n != 0 {
		t.Fatalf("%d sessions are still in the room", n)
	}
	rec := getImage(d, "/export?room="+room.RoomName)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "what we decided about the schema") {
		t.Fatalf("export after everyone left: %d %q", rec.Code, rec.Body.String())
	}
	if page := getImage(d, "/room/"+room.RoomName); page.Code != 200 {
		t.Errorf("the room's page after everyone left gave %d", page.Code)
	}
}

// The hosted page's machine runs no sessions, so the page marks no turn as not given to an
// assistant and counts none in the room list, while a computer's page does both for the same room
// (D-452, the hosted machine's page offers what the pages of a user's own computer offer, apart from
// three kinds of act).
func TestTheHostedPageSaysNothingOfTurnsNoSessionHolds(t *testing.T) {
	d, room := testDaemon(t)
	appendFrom(t, d, room, testUserID(t), 1, "not held")
	read := func(h http.Handler, path string, out any) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), out) != nil {
			t.Fatalf("%s answered %d %s", path, w.Code, w.Body.String())
		}
	}
	computer := http.NewServeMux()
	computer.HandleFunc("/snapshot", d.handleSnapshot)
	computer.HandleFunc("/rooms", d.handleRooms)
	for _, c := range []struct {
		page  string
		h     http.Handler
		given bool
	}{{"a computer's page", computer, false}, {"the hosted page", d.hostedMux(), true}} {
		var st uiState
		read(c.h, "/snapshot?room="+url.QueryEscape(room.RoomName), &st)
		marked := len(st.Events) > 0 && st.Events[0].NotInSession
		if marked == c.given || (st.NotGiven == 0) != c.given {
			t.Errorf("%s marks the turn %v and counts %d not given", c.page, marked, st.NotGiven)
		}
		var list []roomSummary
		read(c.h, "/rooms", &list)
		if len(list) != 1 || (list[0].Waiting == 0) != c.given {
			t.Errorf("%s lists the rooms %+v", c.page, list)
		}
	}
}
