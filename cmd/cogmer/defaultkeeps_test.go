package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// The user's default machine keeps the turns of every ordinary room the user is in, with no
// session there, and is one of each ordinary room's sync targets on the user's other machines and
// cloud sessions (D-443, the user's first machine is their default machine until the user
// designates another; D-103, an address belongs to a machine, and a room's sync targets include the
// default machine of each guest).

// keptOn says whether m keeps room as the default, with no session there.
func keptOn(t *testing.T, m *machine, roomID string) bool {
	t.Helper()
	r, ok := m.d.members.RoomByID(roomID)
	return ok && r.kept()
}

// exchangeOn has m exchange the user's lists with its other machines, applying what they answer
// in m's own state directory.
func exchangeOn(t *testing.T, m *machine) {
	t.Helper()
	m.use(t)
	m.d.exchangeSelfLists()
}

func TestTheDefaultJoinsEveryOrdinaryRoomAndFetchesItsTurns(t *testing.T) {
	a, b := twoMachines(t)
	keepAddresses(t, a, b)
	if a.d.members.defaultMachine(a.d.id.User) != a.d.id.PeerID {
		t.Fatal("the first machine is not the default, so this test shows nothing")
	}
	first := foundAndSay(t, b, "FIRST ROOM FROM THE DESK")
	second := foundAndSay(t, b, "SECOND ROOM FROM THE DESK")
	exchangeOn(t, a)

	for _, room := range []Room{first, second} {
		if !keptOn(t, a, room.RoomID) {
			t.Errorf("the default does not keep %s", room.RoomName)
		}
		if _, ok := a.d.members.StructureRoomByID(room.RoomID); ok {
			t.Errorf("the default holds %s only for its structure", room.RoomName)
		}
	}
	for i := 0; i < 2; i++ {
		pullOn(t, a, b.addr)
	}
	for room, say := range map[Room]string{first: "FIRST ROOM FROM THE DESK", second: "SECOND ROOM FROM THE DESK"} {
		w := turnOn(t, b, room, say)
		got := rowAt(t, a, room, w.signerKey(), w.PeerSequence)
		if got == nil || got.Outline || got.Content != say {
			t.Errorf("the default holds %+v for %q", got, say)
		}
	}
	// No session is in either room, and none was told anything of it.
	if rooms, err := a.d.members.SessionRooms(); err != nil || len(rooms) != 0 {
		t.Errorf("the default lists %v as rooms a session joined (%v)", rooms, err)
	}
	if n := a.d.members.SessionsInRoom(first.RoomID); n != 0 {
		t.Errorf("the default has %d sessions in the room", n)
	}
	// The default is one of the room's sync targets on the machine that founded it.
	exchangeOn(t, b)
	b.d.settleDefault()
	if !slices.Contains(b.d.members.RoomPeers(first.RoomID, b.d.id.PeerID), a.addr) {
		t.Errorf("the desk's sync targets for the room are %v, without the default at %s", b.d.members.RoomPeers(first.RoomID, b.d.id.PeerID), a.addr)
	}
}

func TestTheDefaultJoinsNoEnclaveForBeingTheDefault(t *testing.T) {
	a, b := twoMachines(t)
	keepAddresses(t, a, b)
	b.use(t)
	enclave, err := b.d.FoundRoom(false, true)
	if err != nil {
		t.Fatal(err)
	}
	say1(t, b, enclave, "IN THE ENCLAVE")
	ordinary := foundAndSay(t, b, "IN THE ORDINARY ROOM")
	exchangeOn(t, a)
	a.d.settleDefault()

	if !keptOn(t, a, ordinary.RoomID) {
		t.Fatal("the default does not keep the ordinary room, so this test shows nothing")
	}
	if _, ok := a.d.members.StructureRoomByID(enclave.RoomID); !ok {
		t.Fatal("the default does not hold the enclave for its structure, so this test shows nothing")
	}
	if _, ok := a.d.members.RoomByID(enclave.RoomID); ok {
		t.Error("the default holds the enclave's turns for being the default")
	}
	exchangeOn(t, b)
	b.d.settleDefault()
	if b.d.members.IsRoomMachine(enclave.RoomID, a.d.id.PeerID) {
		t.Error("the desk asks the default for the enclave's turns")
	}
	if !b.d.members.IsRoomMachine(ordinary.RoomID, a.d.id.PeerID) {
		t.Error("the desk does not ask the default for the ordinary room's turns")
	}
}

// structureHolder is three machines of one user: a, the default; b, where a session founded a
// room and wrote say; and c, which holds the room only for its structure.
func structureHolder(t *testing.T, say string) (a, b, c *machine, room Room) {
	t.Helper()
	a, b, _ = twoPasskeyMachines(t)
	c = newMachine(t)
	addMachine(t, a, c, "tablet")
	keepAddresses(t, a, b, c)
	room = foundAndSay(t, b, say)
	exchangeOn(t, a)
	exchangeOn(t, c)
	if _, ok := c.d.members.StructureRoomByID(room.RoomID); !ok {
		t.Fatal("the third machine does not hold the room for its structure, so this test shows nothing")
	}
	return a, b, c, room
}

func TestAStructureHolderPollsTheDefault(t *testing.T) {
	a, b, c, room := structureHolder(t, "FROM THE DESK")
	c.use(t)
	r, _ := c.d.members.StructureRoomByID(room.RoomID)
	if got := c.d.roomAddresses(r); !slices.Contains(got, a.addr) {
		t.Fatalf("the structure holder asks %v for the room, without the default at %s", got, a.addr)
	}
	for i := 0; i < 2; i++ {
		pullOn(t, a, b.addr)
	}
	for i := 0; i < 2; i++ {
		pullOn(t, c, a.addr)
	}
	w := turnOn(t, b, room, "FROM THE DESK")
	if o := rowAt(t, c, room, w.signerKey(), w.PeerSequence); o == nil || !o.Outline || o.Digest != w.Digest {
		t.Errorf("the structure holder took %+v from the default, not the turn's outline", o)
	}
}

// cloudRoom is a room a's user's cloud session c founded and wrote say in, which only c holds and
// the lists name as joined only from a cloud session.
func cloudRoom(t *testing.T, a *machine, say string) (c *machine, room Room) {
	t.Helper()
	nonce := newNonce(t)
	c = foundingTask(t, a, nonce)
	c.d.cloudRound(time.Now())
	c.use(t)
	founded, err := c.d.foundRoom(false, false, nonce, nil)
	if err != nil {
		t.Fatal(err)
	}
	say1(t, c, founded, say)
	c.d.cloudRound(time.Now())
	// Whichever of the user's machines answered the fetch, the lists reach the default.
	exchangeOn(t, a)
	if v, ok := a.d.members.roomEntryOf(a.d.id.User, founded.RoomID); !ok || !v.Cloud || len(v.Machines) != 0 {
		t.Fatalf("the lists hold the task's room as %+v, %v, so this test shows nothing", v, ok)
	}
	return c, founded
}

func TestARoomOnlyACloudSessionJoinedReachesTheStructureHoldersThroughTheDefault(t *testing.T) {
	a, b := twoCloudMachines(t)
	keepAddresses(t, a, b)
	c, room := cloudRoom(t, a, "FROM THE CLOUD SESSION")
	if !keptOn(t, a, room.RoomID) {
		t.Fatal("the default does not keep the room only a cloud session joined")
	}
	// The cloud session asks the default for the room, which so learns where the session listens.
	if !slices.Contains(c.d.members.RoomPeers(room.RoomID, c.d.id.PeerID), a.addr) {
		t.Fatalf("the cloud session's sync targets are %v, without the default at %s", c.d.members.RoomPeers(room.RoomID, c.d.id.PeerID), a.addr)
	}
	pullOn(t, c, a.addr)
	for i := 0; i < 2; i++ {
		pullOn(t, a, c.addr)
	}
	if !holds(t, a, room, "FROM THE CLOUD SESSION") {
		t.Fatal("the default did not take the cloud session's turn")
	}

	exchangeOn(t, b)
	if _, ok := b.d.members.StructureRoomByID(room.RoomID); !ok {
		t.Fatal("the other machine does not hold the room for its structure")
	}
	for i := 0; i < 2; i++ {
		pullOn(t, b, a.addr)
	}
	w := turnOn(t, c, room, "FROM THE CLOUD SESSION")
	if o := rowAt(t, b, room, w.signerKey(), w.PeerSequence); o == nil || !o.Outline || o.Digest != w.Digest {
		t.Errorf("the structure holder holds %+v, not the cloud session's turn as an outline", o)
	}
}

// A turn a cloud session wrote reaches, through the default, a machine that never asked the
// session for anything, once the session is gone. The machine here is another of the user's,
// joined by name; a colleague's machine asks the default as it asks any machine of a guest
// (D-045, rooms are records with a guest list, and a sync request is refused unless its user is
// a guest).
func TestACloudSessionsTurnReachesTheUsersOtherMachinesThroughTheDefaultAfterTheSessionStops(t *testing.T) {
	a, b := twoCloudMachines(t)
	keepAddresses(t, a, b)
	c, room := cloudRoom(t, a, "WRITTEN BEFORE THE SESSION ENDED")
	pullOn(t, c, a.addr)
	for i := 0; i < 2; i++ {
		pullOn(t, a, c.addr)
	}
	// The session ends: nothing asks it again, and the other machine never learned of it.
	exchangeOn(t, b)
	joinByName(t, b, room.RoomName, "desk-session")
	if slices.Contains(b.d.members.RoomPeers(room.RoomID, b.d.id.PeerID), c.addr) {
		t.Fatal("the other machine asks the cloud session itself, so this test shows nothing")
	}
	for i := 0; i < 2; i++ {
		pullOn(t, b, a.addr)
	}
	if !holds(t, b, room, "WRITTEN BEFORE THE SESSION ENDED") {
		t.Error("the cloud session's turn did not reach the other machine through the default")
	}
}

// A session in no room on the default is an ordinary session: its prompt is given nothing and
// captured nowhere, and the next step it is told is the one a machine keeping no room tells.
func TestASessionInNoRoomOnTheDefaultIsToldNothingNew(t *testing.T) {
	a, b := twoMachines(t)
	keepAddresses(t, a, b)
	a.use(t)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "no-room-session")
	before := nextStepLine(a.d.members, a.d.id)
	room := foundAndSay(t, b, "A TURN THE DEFAULT KEEPS")
	exchangeOn(t, a)
	for i := 0; i < 2; i++ {
		pullOn(t, a, b.addr)
	}
	if !keptOn(t, a, room.RoomID) || !holds(t, a, room, "A TURN THE DEFAULT KEEPS") {
		t.Fatal("the default does not keep the room's turn, so this test shows nothing")
	}
	held := len(rowsOn(t, a, room))

	if got := promptOn(t, a, "no-room-session", "p1", "AN ORDINARY PROMPT"); got != "" {
		t.Errorf("a session in no room was given %q", got)
	}
	if n := len(rowsOn(t, a, room)); n != held {
		t.Errorf("the room holds %d rows after the prompt, %d before", n, held)
	}
	a.use(t)
	if after := nextStepLine(a.d.members, a.d.id); after != before {
		t.Errorf("the session is told %q, where it was told %q before the default kept a room", after, before)
	}
	if toJoin := a.d.members.RoomsToJoin(a.d.id.User); !slices.ContainsFunc(toJoin, func(r listedRoom) bool { return r.RoomID == room.RoomID }) {
		t.Errorf("the kept room is not among the rooms to join: %+v", toJoin)
	}
}

func TestASessionJoiningAKeptRoomMakesItsShowOnlyChoice(t *testing.T) {
	a, b := twoMachines(t)
	keepAddresses(t, a, b)
	showOnly := foundAndSay(t, b, "FOR A SHOW-ONLY SESSION")
	given := foundAndSay(t, b, "FOR A SESSION THAT IS GIVEN TURNS")
	exchangeOn(t, a)
	if !keptOn(t, a, showOnly.RoomID) || !keptOn(t, a, given.RoomID) {
		t.Fatal("the default does not keep both rooms, so this test shows nothing")
	}
	if err := a.d.members.CheckShowOnly(showOnly.RoomID, true); err != nil {
		t.Fatalf("a kept room refused a session's first choice: %v", err)
	}

	a.use(t)
	for _, j := range []struct {
		room Room
		want bool
	}{{showOnly, true}, {given, false}} {
		found, err := joinFromList(a.d.members, a.d.id, j.room.RoomName, j.want)
		if err != nil || !found {
			t.Fatalf("joining %s by name: %v, %v", j.room.RoomName, found, err)
		}
		r, ok := a.d.members.RoomByID(j.room.RoomID)
		if !ok || r.kept() || r.ShowOnly != j.want {
			t.Errorf("after a session joined %s the room is %+v, want show-only %v", j.room.RoomName, r, j.want)
		}
		// The choice is fixed from then on.
		var fixed *ShowOnlyFixedError
		if err := a.d.members.CheckShowOnly(j.room.RoomID, !j.want); !errors.As(err, &fixed) {
			t.Errorf("a request for the other setting in %s was answered %v", j.room.RoomName, err)
		}
		if _, err := a.d.members.db.Exec(`UPDATE rooms SET state = 'kept' WHERE room_id = ?`, j.room.RoomID); err == nil || !strings.Contains(err.Error(), "fixed") {
			t.Errorf("a joined room was made kept again: %v", err)
		}
	}
}

// When the user's lists come to name another default, the old one goes on keeping the rooms it
// kept, and serving them, until the new one, which keeps those it held only for their structure,
// has fetched their turns, and then holds them only for their structure (D-443, the user's first
// machine is their default machine until the user designates another).
func TestAnOldDefaultKeepsItsRoomsWhenTheListsNameAnother(t *testing.T) {
	a, b, c, room := structureHolder(t, "FROM THE DESK")
	for i := 0; i < 2; i++ {
		pullOn(t, a, b.addr)
	}
	if err := a.d.members.designateDefault(a.d.id, c.d.id.PeerID); err != nil {
		t.Fatal(err)
	}
	exchangeOn(t, a)
	exchangeOn(t, c)
	c.d.settleDefault()
	a.d.settleDefault()
	if got := c.d.members.defaultMachine(c.d.id.User); got != c.d.id.PeerID {
		t.Fatalf("the default is %q, not the designated machine", got)
	}
	if !keptOn(t, a, room.RoomID) || !holds(t, a, room, "FROM THE DESK") {
		t.Error("the old default gave up the room's turns before the new default held them")
	}
	// A poll by a machine that is not the default hands nothing over.
	pullOn(t, b, a.addr)
	if !keptOn(t, a, room.RoomID) || !holds(t, a, room, "FROM THE DESK") {
		t.Error("the old default gave up the room's turns on a poll by a machine that is not the default")
	}
	if !keptOn(t, c, room.RoomID) {
		t.Fatal("the new default does not keep the room")
	}
	for i := 0; i < 2; i++ {
		pullOn(t, c, a.addr)
	}
	if !holds(t, c, room, "FROM THE DESK") {
		t.Error("the new default did not fetch the room's turns")
	}
	if keptOn(t, a, room.RoomID) || holds(t, a, room, "FROM THE DESK") {
		t.Error("the old default still keeps the room's turns once the new default holds them")
	}
}
