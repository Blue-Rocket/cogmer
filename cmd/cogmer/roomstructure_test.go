package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// Every non-cloud machine of a user holds the structure of each room on the user's lists that
// one of the user's machines joined, and a session there joins it as it would any room on the
// lists (D-442, every non-cloud machine of a user holds the structure of the user's ordinary
// rooms).

// structureRoomIDs is the rooms m holds only for their structure.
func structureRoomIDs(t *testing.T, m *Membership) []string {
	t.Helper()
	rooms, err := m.StructureRooms()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, r := range rooms {
		out = append(out, r.RoomID)
	}
	return out
}

func TestEveryOrdinaryRoomOnTheListsIsHeldAsStructureWhereNoSessionJoinedIt(t *testing.T) {
	a, b := twoMachines(t)
	room := foundAndSay(t, a, "SAID ON THE FIRST MACHINE")
	// A room offered to the user and joined by none of the user's machines has no structure
	// any machine of the user's holds, so it waits as an offer.
	offered := "an-offered-room"
	if err := a.d.members.RecordRoomOnList(a.d.id, offered, "offered-room", func(v *roomEntry) {
		v.OfferedBy, v.Endpoint = testUserID(t), "127.0.0.1:1"
	}); err != nil {
		t.Fatal(err)
	}
	a.d.exchangeSelfLists()

	if got := structureRoomIDs(t, b.d.members); !reflect.DeepEqual(got, []string{room.RoomID}) {
		t.Fatalf("the second machine holds %v for their structure, want only %s", got, room.RoomID)
	}
	if got := structureRoomIDs(t, a.d.members); len(got) != 0 {
		t.Errorf("the machine whose session joined the room holds %v for their structure only", got)
	}
	if _, ok := b.d.members.RoomByID(room.RoomID); ok {
		t.Error("the second machine holds the room as one a session there joined")
	}
	toJoin := b.d.members.RoomsToJoin(b.d.id.User)
	if !slices.ContainsFunc(toJoin, func(r listedRoom) bool { return r.RoomID == room.RoomID }) {
		t.Errorf("the room held for its structure is not among the rooms to join: %+v", toJoin)
	}
	if !b.d.askedOnlyForStructure(a.addr) {
		t.Errorf("the second machine asks the first for the turns of a room no session there joined")
	}

	// A session there joins it by name, and the machine then holds the room's turns.
	joined := joinByName(t, b, room.RoomName, "b-session")
	if joined.RoomID != room.RoomID || joined.State != "joined" {
		t.Fatalf("joining by name gave %+v", joined)
	}
	if got := structureRoomIDs(t, b.d.members); len(got) != 0 {
		t.Errorf("the joined room is still held only for its structure: %v", got)
	}
	b.use(t)
	if _, err := b.d.pullFrom(a.addr); err != nil {
		t.Fatal(err)
	}
	if !holds(t, b, room, "SAID ON THE FIRST MACHINE") {
		t.Error("the machine did not receive the turns of the room its session joined")
	}
}

func TestACloudSessionHoldsNoRoomsStructure(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	room := foundAndSay(t, a, "FROM THE LAPTOP")
	c := approvedTask(t, a, "")
	c.use(t)
	if err := c.d.fetchListsFrom(cloudMachine{Machine: a.d.id.PeerID, Endpoint: a.addr}); err != nil {
		t.Fatalf("fetching the lists: %v", err)
	}
	if _, _, ok := c.d.members.RoomOnList(c.d.id.User, room.RoomName); !ok {
		t.Fatal("the task's lists do not hold the room")
	}
	if got := structureRoomIDs(t, c.d.members); len(got) != 0 {
		t.Errorf("a cloud session holds %v for their structure", got)
	}
	if c.d.members.holdsRoom(room.RoomID) {
		t.Error("a cloud session holds a room no session there joined")
	}
}

func TestAnEnclaveThatDoesNotAdmitTheMachineIsNotHeldAsStructure(t *testing.T) {
	a, b := twoMachines(t)
	ordinary := foundAndSay(t, a, "ORDINARY")
	a.use(t)
	enclave, err := a.d.FoundRoom(false, true)
	if err != nil {
		t.Fatal(err)
	}
	a.d.exchangeSelfLists()
	if got := structureRoomIDs(t, b.d.members); len(got) != 2 {
		t.Fatalf("the second machine, which the enclave admits, holds %v for their structure, want both rooms", got)
	}

	// The same lists applied on a machine that has not said where it runs, which no enclave
	// admits.
	if _, err := b.d.members.db.Exec(`DELETE FROM rooms WHERE state = 'structure'`); err != nil {
		t.Fatal(err)
	}
	refused := *b.d.id
	chain := *refused.Chain
	chain.Custody = nil
	refused.Chain = &chain
	if enclaveRefusalOf(&refused, false, nil) == "" {
		t.Fatal("the test's machine is admitted to an enclave")
	}
	if err := b.d.members.ApplyUserLists(&refused); err != nil {
		t.Fatal(err)
	}
	if got := structureRoomIDs(t, b.d.members); !reflect.DeepEqual(got, []string{ordinary.RoomID}) {
		t.Errorf("a machine the enclave does not admit holds %v for their structure, want only the ordinary room %s and not the enclave %s",
			got, ordinary.RoomID, enclave.RoomID)
	}
}

// sessionFacing is what a session, the commands and the page are told about this machine's rooms.
type sessionFacing struct {
	Next     string
	Shared   sharedReport
	Health   float64
	Steps    nextStepView
	Rooms    []string
	Find     bool
	Summary  []string
	JoinList []listedRoom
}

func sessionFacingOf(t *testing.T, m *machine, room Room) sessionFacing {
	t.Helper()
	m.use(t)
	var f sessionFacing
	f.Next = nextStepLine(m.d.members, m.d.id)
	var err error
	if f.Shared, err = sharedState(m.d.members, m.d.id); err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	m.d.health(w, httptest.NewRequest(http.MethodGet, "/health", nil))
	var h map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &h); err != nil {
		t.Fatal(err)
	}
	f.Health, _ = h["rooms"].(float64)
	f.Steps = m.d.identitySteps(time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC))
	rooms, err := m.d.members.Rooms()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range rooms {
		f.Rooms = append(f.Rooms, r.RoomID)
	}
	_, err = m.d.members.FindRoom(room.RoomName)
	f.Find = err == nil
	sums, err := m.d.roomSummaries()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range sums {
		// The pane links a room held for its structure to the page of that structure, which is the
		// one thing holding it changes on the page.
		s.Structure = false
		b, _ := json.Marshal(s)
		f.Summary = append(f.Summary, string(b))
	}
	f.JoinList = m.d.members.RoomsToJoin(m.d.id.User)
	return f
}

// A session in no room is never made noisy by cogmer, so a machine that holds a room only for
// its structure tells its sessions and its commands what it would without it, and its page lists
// the room as it would, linked to the page of the room's structure.
func TestASessionInNoRoomOnAMachineHoldingStructureIsToldNothingNew(t *testing.T) {
	a, b := twoMachines(t)
	room := foundAndSay(t, a, "SAID ON THE FIRST MACHINE")
	a.d.exchangeSelfLists()
	if got := structureRoomIDs(t, b.d.members); len(got) != 1 {
		t.Fatalf("the second machine holds %v for their structure", got)
	}
	with := sessionFacingOf(t, b, room)
	if _, err := b.d.members.db.Exec(`DELETE FROM rooms WHERE state = 'structure'`); err != nil {
		t.Fatal(err)
	}
	without := sessionFacingOf(t, b, room)
	if !reflect.DeepEqual(with, without) {
		t.Errorf("holding the room's structure changed what the machine says:\nwith    %+v\nwithout %+v", with, without)
	}
	if with.Health != 0 || len(with.Rooms) != 0 || with.Find || with.Shared.Rooms != 0 {
		t.Errorf("a machine whose sessions joined no room says it is in one: %+v", with)
	}
	if strings.Contains(with.Next, room.RoomName) {
		t.Errorf("the session is told of the room: %q", with.Next)
	}
}

// The first session to join a room on a machine that holds it for its structure makes the
// machine's show-only choice for it, which is then fixed (D-200, each machine joins a room
// show-only or not, and its choice never changes for that room).
func TestJoiningARoomHeldAsStructureTakesTheSessionsShowOnlyChoice(t *testing.T) {
	a, b := twoMachines(t)
	room := foundAndSay(t, a, "SAID ON THE FIRST MACHINE")
	a.d.exchangeSelfLists()
	if got := structureRoomIDs(t, b.d.members); len(got) != 1 {
		t.Fatalf("the second machine holds %v for their structure", got)
	}
	b.use(t)
	if err := b.d.members.CheckShowOnly(room.RoomID, true); err != nil {
		t.Fatalf("a room no session here joined was refused a show-only join: %v", err)
	}
	found, err := joinFromList(b.d.members, b.d.id, room.RoomName, true)
	if err != nil || !found {
		t.Fatalf("joining by name: %v, found %v", err, found)
	}
	got, ok := b.d.members.RoomByID(room.RoomID)
	if !ok || !got.ShowOnly || got.State != "joined" {
		t.Fatalf("the room joined show-only reads back as %+v, %v", got, ok)
	}
	if err := b.d.members.CheckShowOnly(room.RoomID, false); err == nil {
		t.Error("the setting the joining session chose can be changed")
	}
	if _, err := b.d.members.db.Exec(`UPDATE rooms SET show_only = 0 WHERE room_id = ?`, room.RoomID); err == nil {
		t.Error("the store let the setting change once a session joined")
	}
	if _, err := b.d.members.db.Exec(`UPDATE rooms SET state = 'structure' WHERE room_id = ?`, room.RoomID); err == nil {
		t.Error("the store let a joined room go back to being held for its structure, where its setting could change")
	}
}

// A machine whose last session leaves a room keeps the room's turns, and stays named on the
// user's room list as one that joined it (D-449, a machine whose last session leaves a room
// keeps its turns and its place on the user's room list).
func TestLeavingTheLastSessionKeepsTheRoomsTurnsAndItsEntryInTheLists(t *testing.T) {
	a, b := twoMachines(t)
	room := foundAndSay(t, a, "SAID BEFORE LEAVING")
	a.use(t)
	t.Setenv("COGMER_HOST", "claude")
	t.Setenv("CLAUDE_CODE_SESSION_ID", "a-leaving-session")
	// The user asked to leave in their own message (D-479, an act that starts or widens the user's own sharing, or changes a name they give, completes only when their own message in its turn names it).
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	writeTranscript(t, config, "a-leaving-session", userPrompt("u-leave", "typed", "please leave the room"), pendingCall("leave"))
	sid := sessionID()
	if err := a.d.members.BindSession(sid, room.RoomID); err != nil {
		t.Fatal(err)
	}
	// The command loads the machine's identity from its state directory, so the test machine's
	// key is written there.
	if err := os.WriteFile(keyPath(), []byte(base64.RawStdEncoding.EncodeToString(a.d.id.private)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if disk, err := LoadIdentity(); err != nil || disk.PeerID != a.d.id.PeerID || disk.User != a.d.id.User {
		t.Fatalf("the command would run as another machine: %v", err)
	}
	runLeave()
	if _, ok := a.d.members.RoomForSession(sid); ok {
		t.Fatal("the session did not leave")
	}
	if a.d.members.SessionsInRoom(room.RoomID) != 0 {
		t.Fatal("a session is still in the room")
	}
	if _, ok := a.d.members.RoomByID(room.RoomID); !ok || !holds(t, a, room, "SAID BEFORE LEAVING") {
		t.Error("the machine whose last session left does not keep the room's turns")
	}
	a.d.exchangeSelfLists()
	for name, m := range map[string]*machine{"leaving": a, "other": b} {
		_, v, ok := m.d.members.RoomOnList(m.d.id.User, room.RoomName)
		if !ok || !slices.Contains(v.Machines, a.d.id.PeerID) {
			t.Errorf("the %s machine's lists hold the room as joined by %v, without the machine whose session left", name, v.Machines)
		}
	}
}
