package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

// A machine that holds a room's structure and not its turns shows the room's name, its guests and
// whether each is verified, when each guest's machines last wrote and how many turns, every removal
// and revocation, and which of the user's machines keeps its turns, with a link that reads them
// there, and no turn's text (D-442, every non-cloud machine of a user holds the structure of the
// user's ordinary rooms).

// structureOnSecond founds a room on the user's first machine, writes say there, and has the second
// machine take the room's structure from the first.
func structureOnSecond(t *testing.T, say ...string) (a, b *machine, room Room) {
	t.Helper()
	a, b = twoMachines(t)
	room = foundAndSay(t, a, say[0])
	for _, s := range say[1:] {
		say1(t, a, room, s)
	}
	a.d.exchangeSelfLists()
	keepAddresses(t, a, b)
	pullOn(t, b, a.addr)
	if _, ok := b.d.members.StructureRoomByID(room.RoomID); !ok {
		t.Fatal("the second machine does not hold the room for its structure, so this test shows nothing")
	}
	return a, b, room
}

// streamOnce is the first message the view's stream of room sends from m, and its raw text.
func streamOnce(t *testing.T, m *machine, room string) (uiState, string) {
	t.Helper()
	m.use(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := httptest.NewRequest(http.MethodGet, "/stream?room="+url.QueryEscape(room), nil).WithContext(ctx)
	w := httptest.NewRecorder()
	m.d.LocalRoutes().ServeHTTP(w, r)
	body := w.Body.String()
	if w.Code != http.StatusOK || !strings.HasPrefix(body, "data: ") {
		t.Fatalf("the stream of %s is %d %.300s", room, w.Code, body)
	}
	line, _, _ := strings.Cut(strings.TrimPrefix(body, "data: "), "\n")
	var st uiState
	if err := json.Unmarshal([]byte(line), &st); err != nil {
		t.Fatal(err)
	}
	return st, body
}

func TestAStructureOnlyRoomsPageShowsItsGuestsTurnCountsAndWhereItsTurnsAreKept(t *testing.T) {
	a, b, room := structureOnSecond(t, "THE FIRST TURN", "THE SECOND TURN")
	cal := newTestUser(t)
	for _, m := range []*machine{a, b} {
		if err := m.d.members.Allow(cal.id, "cal"); err != nil {
			t.Fatal(err)
		}
		if err := m.d.members.MarkVerified(cal.id); err != nil {
			t.Fatal(err)
		}
	}
	a.use(t)
	if err := a.d.InviteUser(room.RoomID, cal.id); err != nil {
		t.Fatal(err)
	}
	if err := a.d.RevokeUser(room.RoomID, cal.id); err != nil {
		t.Fatal(err)
	}
	pullOn(t, b, a.addr)

	st, _ := streamOnce(t, b, room.RoomName)
	s := st.Structure
	if s == nil || st.RoomName != room.RoomName {
		t.Fatalf("the page of the room held for its structure is %+v", st)
	}
	var you, them *structureGuest
	for i := range s.Guests {
		switch s.Guests[i].PeerID {
		case b.d.id.User:
			you = &s.Guests[i]
		case cal.id:
			them = &s.Guests[i]
		}
	}
	if you == nil || !you.Self || you.Turns != 2 || you.LastWrote == "" {
		t.Errorf("the user is shown as %+v among %+v, want two turns and when the last was written", you, s.Guests)
	}
	if them == nil || !them.Verified || them.Name != "cal" || them.State != "removed" || them.Turns != 0 {
		t.Errorf("the revoked colleague is shown as %+v among %+v", them, s.Guests)
	}
	if len(s.Changes) != 1 || s.Changes[0].By != "you" || !strings.Contains(s.Changes[0].Text, "revoked cal") || s.Changes[0].At == "" {
		t.Errorf("the removals and revocations are %+v, want the one revocation", s.Changes)
	}
	if len(s.Keepers) != 1 || s.Keepers[0].Key != machineKeyOf(a) || s.Keepers[0].Name != "laptop" || !s.Readable || s.Enclave {
		t.Errorf("the machines that keep the turns are %+v, readable %v", s.Keepers, s.Readable)
	}
	// The link reads the room's turns at its own address, where the daemon reads them from the
	// machine that keeps them.
	if !b.d.readsElsewhere(room.RoomName) {
		t.Error("the room's own address does not read its turns from the machine that keeps them")
	}
	page := string(uiPage)
	if !strings.Contains(page, "if(s.readable){ const a=el('a','Read them there'); a.href='/room/'+encodeURIComponent(state.roomName);") ||
		!strings.Contains(page, "None of your machines keeps its turns yet.") {
		t.Error("the page does not link to where the turns are read, or say when none of the user's machines keeps them")
	}
}

// A room only the user's cloud sessions joined is held for its structure on a machine that is not
// the default, with no machine the room list names, and its page names the user's default machine as
// keeping its turns and reads them there (D-443, the user's first machine is their default machine,
// which joins every ordinary room and keeps its turns).
func TestThePageOfARoomOnlyCloudSessionsJoinedNamesTheDefaultAsKeepingItsTurns(t *testing.T) {
	a, b := twoCloudMachines(t)
	c := approvedTask(t, a, "room-of-the-task")
	c.use(t)
	if err := c.d.members.RecordRoom("room-of-the-task", "misty-canyon", false); err != nil {
		t.Fatal(err)
	}
	fetchFrom(t, c, a)
	keepAddresses(t, a, b)
	b.use(t)
	b.d.exchangeSelfLists()
	if def := b.d.members.defaultMachine(b.d.id.User); def != a.d.id.PeerID {
		t.Fatalf("the default is %s, not the user's first machine, so this test shows nothing", PeerName(def))
	}
	if v, _ := b.d.members.roomEntryOf(b.d.id.User, "room-of-the-task"); len(v.Machines) != 0 {
		t.Fatalf("the room list names %v as having joined the room, so this test shows nothing", v.Machines)
	}
	st, _ := streamOnce(t, b, "misty-canyon")
	s := st.Structure
	if s == nil || len(s.Keepers) != 1 || s.Keepers[0].Key != machineKeyOf(a) || s.Keepers[0].Here || !s.Readable {
		t.Fatalf("the page of a room only the default keeps is %+v", s)
	}
	if !b.d.readsElsewhere("misty-canyon") {
		t.Error("the room's own address does not read its turns from the default")
	}
	// The page's machine signs a read of the room from the default, and the default, which keeps the
	// room, takes it.
	hash, now := [32]byte{4, 5, 6}, time.Now()
	q, err := b.d.signRoomRead(roomReadAsk{Room: "misty-canyon", Machine: machineKeyOf(a), Session: sessionOf(hash)}, now)
	if err != nil {
		t.Fatalf("the page's machine did not sign a read of the room from the default: %v", err)
	}
	a.use(t)
	if room, err := a.d.checkRoomRead(*q, hash, now); err != nil || room.RoomID != "room-of-the-task" {
		t.Errorf("the default refused the read of the room it keeps: %v", err)
	}
	// When no machine keeps the turns, the page says so and offers no link to read them, which it
	// draws only beside the machines that keep them.
	page := string(uiPage)
	none := strings.Index(page, "if(!on) where.append('None of your machines keeps its turns yet.');\n    else if(s.enclave)")
	link := strings.Index(page, "if(s.readable){ const a=el('a','Read them there');")
	if none < 0 || link < none || strings.Count(page, "'Read them there'") != 1 {
		t.Error("the page does not keep its link to the turns out of the branch where no machine keeps them")
	}
}

func TestAStructureOnlyRoomsPageShowsNoTurnText(t *testing.T) {
	_, b, room := structureOnSecond(t, "THE TURN KEPT ELSEWHERE")
	// A turn whose text the machine holds all the same, as a row stored whole, is not shown either.
	b.use(t)
	store, err := b.d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	storeOutline(t, store, room.RoomID)

	st, body := streamOnce(t, b, room.RoomName)
	for _, text := range []string{"THE TURN KEPT ELSEWHERE", "the turn whose text is here", "the turn held as an outline"} {
		if strings.Contains(body, text) {
			t.Errorf("the page of the room held for its structure carries %q", text)
		}
	}
	if st.Structure == nil || len(st.Events) != 0 {
		t.Errorf("the page of the room held for its structure sends %d turns, structure %+v", len(st.Events), st.Structure)
	}
	// The export, which is text, is not made here.
	w := httptest.NewRecorder()
	b.d.LocalRoutes().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/export?room="+url.QueryEscape(room.RoomName), nil))
	if w.Code == http.StatusOK {
		t.Errorf("the export of a room held for its structure is %d %.200s", w.Code, w.Body.String())
	}
}

func TestTheRoomsPaneLinksARoomHeldOnlyForItsStructureToItsPage(t *testing.T) {
	_, b, room := structureOnSecond(t, "LINKED")
	b.use(t)
	rooms, err := b.d.roomSummaries()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(rooms, func(r roomSummary) bool { return r.RoomID == room.RoomID })
	if i < 0 || !rooms[i].Structure {
		t.Fatalf("the pane lists %+v, without the room as one held for its structure", rooms)
	}
	page := string(uiPage)
	for what, want := range map[string]string{
		"the link":                      "a.href=structure?'/structure/'+encodeURIComponent(r.name):",
		"on the daemon's own page only": "const structure=r.structure&&!VIEW;",
		"the room it shows":             "location.pathname.startsWith('/structure/') ? decodeURIComponent(location.pathname.slice(11))",
	} {
		if strings.Count(page, want) != 1 {
			t.Errorf("%s: the page holds %q %d times, want once", what, want, strings.Count(page, want))
		}
	}
	w := httptest.NewRecorder()
	b.d.LocalRoutes().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/structure/"+url.PathEscape(room.RoomName), nil))
	if w.Code != http.StatusOK || w.Body.String() != string(uiPage) || w.Header().Get("Content-Security-Policy") != roomPagePolicy {
		t.Errorf("the page the pane links to is %d %q %.100s", w.Code, w.Header().Get("Content-Security-Policy"), w.Body.String())
	}
	w = httptest.NewRecorder()
	b.d.LocalRoutes().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/structure/no-such-room", nil))
	if w.Code != http.StatusNotFound {
		t.Errorf("the page of a room not held for its structure is %d", w.Code)
	}
}
