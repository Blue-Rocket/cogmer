package main

import (
	"fmt"
	"slices"
	"testing"
)

// A cloud task reports, with each ordinary room it holds, the colleagues' machines it syncs with
// there, and the machine that answers its fetch of the lists writes them onto the room's entry, so
// that the user's default machine fetches a room only cloud sessions wrote in from those machines,
// after every session has ended and though the default was off while they ran (D-450, the machine
// that answers a cloud task's fetch of the lists writes the task's rooms onto them; D-443, the
// user's first machine is their default machine, which fetches each room's turns from the user's
// machines that hold them or from the room's guests).

// knowEachOther has a and e, machines of two users, know and verify each other's user.
func knowEachOther(t *testing.T, a, e *machine) {
	t.Helper()
	for _, pair := range []struct{ m, o *machine }{{a, e}, {e, a}} {
		pair.m.use(t)
		if err := pair.m.d.members.Allow(pair.o.d.id.User, ""); err != nil {
			t.Fatal(err)
		}
		if err := pair.m.d.members.MarkVerified(pair.o.d.id.User); err != nil {
			t.Fatal(err)
		}
	}
}

// colleaguesRoom is a room the colleague's machine e founded and wrote in and invited a's user to, which
// a's user's cloud task c joined and wrote "FROM THE TASK" in, syncing only with e. The task knew of
// no machine of the user's but a, and never synced with any of the user's machines.
func colleaguesRoom(t *testing.T, a, e *machine) (c *machine, room Room) {
	t.Helper()
	knowEachOther(t, a, e)
	room = foundAndSay(t, e, "FROM THE COLLEAGUE")
	if err := e.d.InviteUser(room.RoomID, a.d.id.User); err != nil {
		t.Fatal(err)
	}
	c = approvedTask(t, a, room.RoomID)
	c.use(t)
	if err := c.d.members.RecordRoom(room.RoomID, room.RoomName, false); err != nil {
		t.Fatal(err)
	}
	for _, step := range []error{
		c.d.members.Allow(e.d.id.User, ""), c.d.members.MarkVerified(e.d.id.User),
		c.d.members.SetMachineEndpoint(e.d.id.PeerID, e.d.id.User, e.addr),
		c.d.members.Invite(room.RoomID, e.d.id.User),
		c.d.members.RecordRoomMachine(room.RoomID, e.d.id.PeerID, e.d.id.User),
	} {
		if step != nil {
			t.Fatal(step)
		}
	}
	pullOn(t, c, e.addr)
	if !holds(t, c, room, "FROM THE COLLEAGUE") {
		t.Fatal("the task did not take the colleague's turn, so this test shows nothing")
	}
	say1(t, c, room, "FROM THE TASK")
	e.use(t)
	if err := e.d.members.RecordMachineAddress(c.d.id.PeerID, a.d.id.User, c.addr); err != nil {
		t.Fatal(err)
	}
	if err := e.d.members.RecordRoomMachine(room.RoomID, c.d.id.PeerID, a.d.id.User); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		pullOn(t, e, c.addr)
	}
	if !holds(t, e, room, "FROM THE TASK") {
		t.Fatal("the colleague did not take the task's turn, so this test shows nothing")
	}
	return c, room
}

// pollRoomOn has m ask for room each address its poll asks the room of, twice.
func pollRoomOn(t *testing.T, m *machine, roomID string) {
	t.Helper()
	m.use(t)
	r, ok := m.d.members.RoomByID(roomID)
	if !ok {
		t.Fatalf("the machine holds no turns of %s", roomID)
	}
	addrs := m.d.roomAddresses(r)
	for i := 0; i < 2; i++ {
		for _, addr := range addrs {
			if _, err := m.d.pullFrom(addr); err != nil {
				t.Logf("a pull from %s failed: %v", addr, err)
			}
		}
	}
}

// taskRoomOf is the room roomID among the rooms c reports holding.
func taskRoomOf(t *testing.T, c *machine, roomID string) taskRoom {
	t.Helper()
	c.use(t)
	for _, r := range c.d.heldTaskRooms() {
		if r.Room == roomID {
			return r
		}
	}
	t.Fatalf("the task does not report holding %s", roomID)
	return taskRoom{}
}

func TestACloudSessionReportsTheColleagueMachinesOfEachRoomItHolds(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	user := a.d.id.User
	e := newMachine(t)
	newCloudUser(t, e)
	c, room := colleaguesRoom(t, a, e)

	r := taskRoomOf(t, c, room.RoomID)
	want := []guestMachine{{Machine: e.d.id.PeerID, User: e.d.id.User, Endpoint: e.addr}}
	if !slices.Equal(r.Guests, want) {
		t.Fatalf("the task reports %+v for the room, want the colleague's machine %+v", r.Guests, want)
	}

	// Its own user's machines, a row naming a colleague before their machine named itself, and a
	// machine no custody record certifies are not reported, and no more than the bound are.
	c.use(t)
	ben := newTestUser(t)
	if err := c.d.members.RecordRoomMachine(room.RoomID, a.d.id.PeerID, user); err != nil {
		t.Fatal(err)
	}
	if err := c.d.members.RecordRoomMachine(room.RoomID, ben.id, ben.id); err != nil {
		t.Fatal(err)
	}
	uncertified := ben.machine(t, "uncertified")
	if err := c.d.members.RecordRoomMachine(room.RoomID, uncertified.PeerID, ben.id); err != nil {
		t.Fatal(err)
	}
	// Ben is admitted to the room, so that only the bound and the checks leave his machines out.
	e.use(t)
	if err := e.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	pullOn(t, c, e.addr)
	c.use(t)
	for i := 0; i < maxRoomGuestMachines+2; i++ {
		m := ben.machine(t, fmt.Sprintf("machine-%d", i))
		if err := c.d.members.StoreChain(*m.Chain); err != nil {
			t.Fatal(err)
		}
		if err := c.d.members.RecordRoomMachine(room.RoomID, m.PeerID, ben.id); err != nil {
			t.Fatal(err)
		}
	}
	r = taskRoomOf(t, c, room.RoomID)
	if len(r.Guests) != maxRoomGuestMachines {
		t.Errorf("the task reports %d machines for the room, want the bound %d", len(r.Guests), maxRoomGuestMachines)
	}
	for _, g := range r.Guests {
		if g.User == user || g.Machine == ben.id || g.Machine == uncertified.PeerID {
			t.Errorf("the task reports %+v, which is no colleague's machine that counts", g)
		}
	}

	// The machine answering the fetch writes them onto the room's entry, and a second fetch that
	// reports the same machines writes nothing.
	fetchFrom(t, c, a)
	a.use(t)
	v, ok := a.d.members.roomEntryOf(user, room.RoomID)
	if !ok || !v.Cloud || len(v.Machines) != 0 || !slices.Equal(v.Guests, r.Guests) {
		t.Fatalf("the lists hold the room as %+v, %v, want it with the machines the task reported", v, ok)
	}
	n := listChangeCount(t, a.d.members, user)
	fetchFrom(t, c, a)
	if again := listChangeCount(t, a.d.members, user); again != n {
		t.Errorf("a second fetch reporting the same machines wrote %d more changes", again-n)
	}
}

// The default, which was off while the task ran and never heard from it, fetches the task's turn
// from the colleague's machine once the lists reach it from the machine that answered the task.
func TestTheDefaultFetchesARoomOnlyACloudSessionWroteInFromItsColleagues(t *testing.T) {
	a, b := twoCloudMachines(t)
	keepAddresses(t, a, b)
	e := newMachine(t)
	newCloudUser(t, e)
	c, room := colleaguesRoom(t, a, e)
	knowEachOther(t, b, e)
	fetchFrom(t, c, b)
	exchangeOn(t, a)
	if !keptOn(t, a, room.RoomID) {
		t.Fatal("the default does not keep the room, so this test shows nothing")
	}
	r, _ := a.d.members.RoomByID(room.RoomID)
	if got := a.d.roomAddresses(r); !slices.Contains(got, e.addr) {
		t.Fatalf("the default asks %v for the room, without the colleague's machine at %s", got, e.addr)
	}
	pollRoomOn(t, a, room.RoomID)
	if !holds(t, a, room, "FROM THE TASK") {
		t.Error("the default did not fetch the task's turn from the colleague's machine")
	}
}

// Once the user removes the task's key, the default, which holds the room's events from the
// colleague, posts the room's cutoff, and the colleague's machine takes it from the default (D-444,
// each machine of the user that finds no cutoff following from a removal notice in a room whose
// structure it holds posts one).
func TestARemovedCloudTasksRoomGetsItsCutoffWhenOnlyTheDefaultKeepsIt(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	e := newMachine(t)
	newCloudUser(t, e)
	c, room := colleaguesRoom(t, a, e)
	fetchFrom(t, c, a)
	if !keptOn(t, a, room.RoomID) {
		t.Fatal("the default does not keep the room, so this test shows nothing")
	}
	pollRoomOn(t, a, room.RoomID)
	if !holds(t, a, room, "FROM THE TASK") {
		t.Fatal("the default's poll did not fetch the task's turn")
	}

	removeTask(t, a, c)
	a.use(t)
	if n := a.d.postCutoffs(); n != 1 {
		t.Fatalf("the default posted %d cutoffs, not one in the task's room", n)
	}
	cs := heldCutoffs(t, a, room)
	if len(cs) != 1 || cs[0].Machine != c.d.id.PeerID {
		t.Fatalf("the default holds the cutoffs %+v, not one for the task's key", cs)
	}
	if owed := owedCutoffs(t, a); len(owed) != 0 {
		t.Errorf("the default, which keeps the room, owes its cutoff to colleagues: %+v", owed)
	}
	for i := 0; i < 2; i++ {
		pullOn(t, e, a.addr)
	}
	got := heldCutoffs(t, e, room)
	if !slices.ContainsFunc(got, func(h heldCutoff) bool { return h.Machine == c.d.id.PeerID }) {
		t.Errorf("the colleague's machine holds the cutoffs %+v, without the default's for the task", got)
	}
}

// The colleagues' machines on a room's entry are none of the user's machines: a machine of the
// user's that holds the room only for its structure asks none of them and lists none as keeping the
// room, and on the default they are no machine that keeps the room's turns for the user. An
// enclave's entry carries none.
func TestColleagueMachinesOnTheListsAreNotTakenForTheUsersOwn(t *testing.T) {
	a, b := twoCloudMachines(t)
	keepAddresses(t, a, b)
	e := newMachine(t)
	newCloudUser(t, e)
	c, room := colleaguesRoom(t, a, e)
	knowEachOther(t, b, e)
	fetchFrom(t, c, a)
	exchangeOn(t, b)

	b.use(t)
	v, _ := b.d.members.roomEntryOf(b.d.id.User, room.RoomID)
	if len(v.Guests) != 1 {
		t.Fatalf("the other machine's lists hold the room as %+v, without the colleague's machine, so this test shows nothing", v)
	}
	r, ok := b.d.members.StructureRoomByID(room.RoomID)
	if !ok {
		t.Fatal("the other machine does not hold the room for its structure, so this test shows nothing")
	}
	if got := b.d.roomAddresses(r); slices.Contains(got, e.addr) {
		t.Errorf("a machine holding the room for its structure asks the colleague's machine: %v", got)
	}
	if b.d.members.IsRoomMachine(room.RoomID, e.d.id.PeerID) {
		t.Error("a machine that is not the default recorded the colleague's machine as one of the room's")
	}
	if slices.Contains(v.Machines, e.d.id.PeerID) {
		t.Error("the room's entry names the colleague's machine as one of the user's that joined it")
	}
	if slices.Contains(b.d.turnHolders(r, ""), e.d.id.PeerID) {
		t.Error("the colleague's machine is counted as a machine of the user's that keeps the room")
	}
	rooms, err := b.d.roomSummaries()
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range rooms {
		if s.RoomID != room.RoomID {
			continue
		}
		for _, m := range s.Machines {
			if m.Key == machineKeyOf(e) {
				t.Errorf("the rooms pane lists the colleague's machine as keeping the room: %+v", s)
			}
		}
	}

	// A machine where a session joins the room is not the default, and records none of them.
	joinByName(t, b, room.RoomName, "desk-session")
	b.use(t)
	if err := b.d.members.ApplyUserLists(b.d.id); err != nil {
		t.Fatal(err)
	}
	if b.d.members.IsRoomMachine(room.RoomID, e.d.id.PeerID) {
		t.Error("a machine that is not the default recorded the colleague's machine once a session joined there")
	}

	a.use(t)
	if !a.d.members.IsRoomMachine(room.RoomID, e.d.id.PeerID) {
		t.Fatal("the default did not record the colleague's machine, so this test shows nothing")
	}
	ar, _ := a.d.members.RoomByID(room.RoomID)
	if slices.Contains(a.d.turnHolders(ar, ""), e.d.id.PeerID) {
		t.Error("the default counts the colleague's machine as a machine of the user's that keeps the room")
	}

	// An enclave's entry takes no guest machines from a task.
	founding := &EnclaveFounding{Founder: e.d.id.User, Nonce: []byte("sixteen bytes!!!"), Custodians: []string{"example.com"}}
	enclave := RoomIDForEnclave(founding.Founder, founding.Nonce, founding.Custodians)
	ce := approvedTask(t, a, enclave)
	a.use(t)
	guests := []guestMachine{{Machine: e.d.id.PeerID, User: e.d.id.User, Endpoint: e.addr}}
	if err := a.d.recordTaskRooms(*ce.d.id.Chain, ce.d.id.PeerID, []taskRoom{{Room: enclave, Name: "misty-canyon", Enclave: founding, Guests: guests}}); err != nil {
		t.Fatal(err)
	}
	if v, ok := a.d.members.roomEntryOf(a.d.id.User, enclave); !ok || len(v.Guests) != 0 {
		t.Errorf("the enclave is on the lists as %+v, %v, want it with no guest machines", v, ok)
	}
}
