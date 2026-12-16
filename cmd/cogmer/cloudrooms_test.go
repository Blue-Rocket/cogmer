package main

import (
	"crypto/rand"
	"encoding/base64"
	"slices"
	"testing"
	"time"
)

// The machine that answers a cloud task's fetch of the user's lists writes onto them, with its own
// key, each room the task's chain approves it for, as joined from a cloud session and by none of the
// user's machines, so that the user's machines know a room only a cloud session held (D-450, the
// machine that answers a cloud task's fetch of the lists writes the task's rooms onto them).

// listChangeCount is how many changes to user's lists m holds.
func listChangeCount(t *testing.T, m *Membership, user string) int {
	t.Helper()
	_, changes, err := m.IdentityRecords(user)
	if err != nil {
		t.Fatal(err)
	}
	return len(changes)
}

// fetchFrom has the task c fetch its user's lists from a.
func fetchFrom(t *testing.T, c, a *machine) {
	t.Helper()
	c.use(t)
	if err := c.d.fetchListsFrom(cloudMachine{Machine: a.d.id.PeerID, Endpoint: a.addr}); err != nil {
		t.Fatalf("the task's fetch of the lists failed: %v", err)
	}
}

func TestAMachineAnsweringItsUsersTasksListsFetchWritesTheTasksRoomOntoTheLists(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	user := a.d.id.User
	first, joined, unheld := "room-first", "room-joined", "room-not-held"
	c := approvedTask(t, a, first)
	c.use(t)
	for _, r := range []struct{ id, name string }{{first, "misty-canyon"}, {joined, "amber-harbor"}} {
		if err := c.d.members.RecordRoom(r.id, r.name, false); err != nil {
			t.Fatal(err)
		}
	}
	for _, room := range []string{joined, unheld} {
		if room == unheld {
			// A join record of a room the task does not hold verifies all the same, so the task's
			// chain carries it directly.
			c.d.mu.Lock()
			chain := *c.d.id.Chain
			chain.Joins = append(chain.Joins, testJoin(t, passkeyOf(a), user, c.d.id.PeerID, room))
			c.d.id.Chain = &chain
			c.d.mu.Unlock()
			continue
		}
		if err := c.d.setOwnJoin(testJoin(t, passkeyOf(a), user, c.d.id.PeerID, room)); err != nil {
			t.Fatal(err)
		}
	}

	fetchFrom(t, c, a)
	for room, name := range map[string]string{first: "misty-canyon", joined: "amber-harbor"} {
		v, ok := a.d.members.roomEntryOf(user, room)
		if !ok || !v.Cloud || len(v.Machines) != 0 || v.Name != name {
			t.Errorf("the lists hold %s as %+v, %v; want it joined from a cloud session as %s", room, v, ok, name)
		}
	}
	if v, ok := a.d.members.roomEntryOf(user, unheld); ok {
		t.Errorf("the lists hold a room the task does not hold: %+v", v)
	}
	if _, v, ok := c.d.members.RoomOnList(user, "misty-canyon"); !ok || !v.Cloud {
		t.Errorf("the answer did not carry the task's room to the task: %+v, %v", v, ok)
	}

	// The room is written once, and a later fetch writes nothing.
	n := listChangeCount(t, a.d.members, user)
	fetchFrom(t, c, a)
	if again := listChangeCount(t, a.d.members, user); again != n {
		t.Errorf("a second fetch wrote %d more changes to the lists", again-n)
	}
}

// foundingTask is a task of a's user whose passkey's certificate approves it for the room it founds
// with nonce, which knows a as its user's one machine and fetches the lists every hour.
func foundingTask(t *testing.T, a *machine, nonce []byte) *machine {
	t.Helper()
	user := a.d.id.User
	founds := base64.RawURLEncoding.EncodeToString(nonce)
	realLookup := taskLookup
	taskLookup = func(*Daemon, string) ([]filedChain, error) {
		return []filedChain{{User: user, Stamp: a.d.id.Chain.Stamp}}, nil
	}
	t.Cleanup(func() { taskLookup = realLookup })
	c := pendingTask(t)
	c.d.mu.Lock()
	st := c.d.loadTask()
	st.Intent = &taskIntent{Op: "create", Founds: founds, Done: "created"}
	_ = c.d.saveTask(st)
	c.d.mu.Unlock()
	rec := taskRecord(t, passkeyOf(a), c.d.id.PeerID, time.Now().Add(taskCertTTL), "", founds)
	if _, err := c.d.takeTaskRecord(taskSigned{Record: rec, Credential: "the-credential"}, time.Now()); err != nil {
		t.Fatalf("the task did not take its certificate: %v", err)
	}
	m := cloudMachine{Machine: a.d.id.PeerID, Name: a.d.id.MachineID, Endpoint: a.addr}
	c.d.cloud.mu.Lock()
	c.d.cloud.setup.machines = []cloudMachine{m}
	c.d.cloud.listsEvery = time.Hour
	c.d.cloud.mu.Unlock()
	c.use(t)
	if err := c.d.members.SetMachineEndpoint(m.Machine, user, m.Endpoint); err != nil {
		t.Fatal(err)
	}
	return c
}

func newNonce(t *testing.T) []byte {
	t.Helper()
	nonce := make([]byte, taskNonceSize)
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	return nonce
}

// A room the task founds reaches the lists at the round after it is founded, though the next fetch
// is not due for an hour, by the identifier every receiver computes from the user and the nonce
// (D-240, a room's identifier is the hash of its creator and a random value).
func TestARoomACloudTaskFoundedReachesTheListsAtItsFirstFetch(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	user := a.d.id.User
	nonce := newNonce(t)
	c := foundingTask(t, a, nonce)
	c.d.cloudRound(time.Now())

	c.use(t)
	founded, err := c.d.foundRoom(false, false, nonce, nil)
	if err != nil {
		t.Fatal(err)
	}
	room := RoomIDFor(user, nonce)
	if founded.RoomID != room {
		t.Fatalf("the task founded %s, want %s", founded.RoomID, room)
	}
	c.d.cloudRound(time.Now())
	v, ok := a.d.members.roomEntryOf(user, room)
	if !ok || !v.Cloud || len(v.Machines) != 0 || v.Name != founded.RoomName {
		t.Fatalf("the lists hold the founded room %s as %+v, %v", room, v, ok)
	}
	// The answering machine is the user's only one, and so their default, which keeps the room
	// (D-443, the user's first machine is their default machine until the user designates another).
	if r, ok := a.d.members.RoomByID(room); !ok || !r.kept() {
		t.Errorf("the answering machine, the user's default, does not keep the founded room: %+v, %v", r, ok)
	}
}

// A founding nonce whose room the task never founded, as when its create failed, writes nothing,
// so that no machine of the user's holds a room that does not exist.
func TestAFoundingNonceWhoseRoomTheTaskNeverFoundedWritesNothing(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	user := a.d.id.User
	nonce := newNonce(t)
	c := foundingTask(t, a, nonce)
	before := listChangeCount(t, a.d.members, user)
	fetchFrom(t, c, a)
	room := RoomIDFor(user, nonce)
	if v, ok := a.d.members.roomEntryOf(user, room); ok {
		t.Errorf("the lists hold a room the task never founded: %+v", v)
	}
	if after := listChangeCount(t, a.d.members, user); after != before {
		t.Errorf("the fetch wrote %d changes to the lists", after-before)
	}
	if got := structureRoomIDs(t, a.d.members); slices.Contains(got, room) {
		t.Error("the answering machine holds the structure of a room that does not exist")
	}
}

func TestATaskOfAnotherUserGetsNoRoomWritten(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	user := a.d.id.User
	e := newMachine(t)
	newCloudUser(t, e)
	theirs := approvedTask(t, e, "their-room")
	theirs.use(t)
	if err := theirs.d.members.RecordRoom("their-room", "quiet-meadow", false); err != nil {
		t.Fatal(err)
	}
	held := theirs.d.heldTaskRooms()
	before := listChangeCount(t, a.d.members, user)

	// The machine's route refuses another user's task before reading what it holds.
	if err := theirs.d.fetchListsFrom(cloudMachine{Machine: a.d.id.PeerID, Endpoint: a.addr}); err == nil {
		t.Error("a machine answered another user's task")
	}
	// And the writing itself takes no chain of another user's.
	a.use(t)
	if err := a.d.recordTaskRooms(*theirs.d.id.Chain, theirs.d.id.PeerID, held); err == nil {
		t.Error("another user's task's chain passed as one of this machine's user's")
	}
	// Nor a task of the user's whose chain carries a join record a colleague's passkey signed.
	mine := approvedTask(t, a, "my-room")
	mine.use(t)
	if err := mine.d.members.RecordRoom("my-room", "misty-canyon", false); err != nil {
		t.Fatal(err)
	}
	chain := *mine.d.id.Chain
	chain.Joins = append(chain.Joins, testJoin(t, passkeyOf(e), e.d.id.User, mine.d.id.PeerID, "their-room"))
	a.use(t)
	if err := a.d.recordTaskRooms(chain, mine.d.id.PeerID, append(mine.d.heldTaskRooms(), held...)); err == nil {
		t.Error("a chain carrying a colleague's join record passed")
	}
	if after := listChangeCount(t, a.d.members, user); after != before {
		t.Errorf("the lists took %d changes from another user's task", after-before)
	}
	for _, room := range []string{"their-room", "my-room"} {
		if v, ok := a.d.members.roomEntryOf(user, room); ok {
			t.Errorf("the lists hold %s as %+v", room, v)
		}
	}
}

// Every other machine of the user's that is not a cloud session records a room a cloud task joined
// as held for its structure once the lists reach it (D-442, every non-cloud machine of a user holds
// the structure of the user's ordinary rooms).
func TestAMachineHoldingStructureRecordsARoomOnlyACloudTaskJoined(t *testing.T) {
	a, b := twoCloudMachines(t)
	room := "room-of-the-task"
	c := approvedTask(t, a, room)
	c.use(t)
	if err := c.d.members.RecordRoom(room, "misty-canyon", false); err != nil {
		t.Fatal(err)
	}
	fetchFrom(t, c, a)
	a.use(t)
	a.d.exchangeSelfLists()
	if got := structureRoomIDs(t, b.d.members); !slices.Contains(got, room) {
		t.Fatalf("the other machine holds %v for their structure, without the task's room", got)
	}
	toJoin := b.d.members.RoomsToJoin(b.d.id.User)
	if !slices.ContainsFunc(toJoin, func(r listedRoom) bool { return r.RoomID == room && r.Name == "misty-canyon" }) {
		t.Errorf("the task's room is not among the rooms to join by its name: %+v", toJoin)
	}
}

// An enclave a task joined is written with the founding that proves it one, and a founding that
// does not found the room writes nothing, so that no machine takes an enclave for an ordinary room
// or an ordinary room for an enclave (D-374, an enclave is a room type fixed at creation).
func TestATasksEnclaveIsWrittenOnlyWithTheFoundingThatProvesIt(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	user := a.d.id.User
	nonce := []byte("sixteen bytes!!!")
	custodians := []string{"example.com"}
	founding := &EnclaveFounding{Founder: testUserID(t), Nonce: nonce, Custodians: custodians}
	room := RoomIDForEnclave(founding.Founder, nonce, custodians)
	c := approvedTask(t, a, room)
	a.use(t)
	wrong := &EnclaveFounding{Founder: founding.Founder, Nonce: []byte("another sixteen!"), Custodians: custodians}
	if err := a.d.recordTaskRooms(*c.d.id.Chain, c.d.id.PeerID, []taskRoom{{Room: room, Name: "misty-canyon", Enclave: wrong}}); err != nil {
		t.Fatal(err)
	}
	if v, ok := a.d.members.roomEntryOf(user, room); ok {
		t.Fatalf("a founding that does not found the room wrote it as %+v", v)
	}
	if err := a.d.recordTaskRooms(*c.d.id.Chain, c.d.id.PeerID, []taskRoom{{Room: room, Name: "misty-canyon", Enclave: founding}}); err != nil {
		t.Fatal(err)
	}
	if v, ok := a.d.members.roomEntryOf(user, room); !ok || !v.Cloud || !v.Enclave.founds(room) {
		t.Errorf("the task's enclave is on the lists as %+v, %v", v, ok)
	}
	// An enclave only cloud sessions joined is recorded for its structure by no machine of the
	// user's, which could never fill it (D-442, every non-cloud machine of a user holds the structure
	// of the user's ordinary rooms).
	if enclaveRefusalOf(a.d.id, false, custodians) != "" {
		t.Fatal("the machine is not one the enclave admits, so the test shows nothing")
	}
	if got := structureRoomIDs(t, a.d.members); slices.Contains(got, room) {
		t.Errorf("the machine holds an enclave only cloud sessions joined for its structure: %v", got)
	}
}

// A task whose certificate has run out is paused, and its fetch of the lists writes none of its
// rooms (D-387, the user's machines renew a cloud task's certificate for three days at a time, and a
// task none renews pauses its sharing).
func TestAPausedTasksFetchWritesNoRoom(t *testing.T) {
	a := newMachine(t)
	newCloudUser(t, a)
	user := a.d.id.User
	room := "room-of-the-paused-task"
	realLookup := taskLookup
	taskLookup = func(*Daemon, string) ([]filedChain, error) {
		return []filedChain{{User: user, Stamp: a.d.id.Chain.Stamp}}, nil
	}
	t.Cleanup(func() { taskLookup = realLookup })
	c := pendingTask(t)
	c.d.mu.Lock()
	st := c.d.loadTask()
	st.Intent = &taskIntent{Op: "join", Room: room, Done: "joined"}
	_ = c.d.saveTask(st)
	c.d.mu.Unlock()
	rec := taskRecord(t, passkeyOf(a), c.d.id.PeerID, time.Now().Add(2*time.Second), room, "")
	if _, err := c.d.takeTaskRecord(taskSigned{Record: rec, Credential: "the-credential"}, time.Now()); err != nil {
		t.Fatal(err)
	}
	c.use(t)
	if err := c.d.members.RecordRoom(room, "misty-canyon", false); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2100 * time.Millisecond)
	fetchFrom(t, c, a)
	if v, ok := a.d.members.roomEntryOf(user, room); ok {
		t.Errorf("a paused task's fetch wrote its room as %+v", v)
	}
}

// The rooms pane of a machine that is not the default lists a room only the user's cloud sessions
// joined, which the room list names no machine for, as kept on the user's default machine, from
// which the page reads it (D-443, the user's first machine is their default machine, which joins
// every ordinary room and keeps its turns; D-375, a user's page reads each ordinary room of theirs
// from a machine of theirs that holds it).
func TestTheRoomsPaneListsARoomOnlyACloudSessionJoinedAsKeptOnTheDefault(t *testing.T) {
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
	rooms, err := b.d.roomSummaries()
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(rooms, func(r roomSummary) bool { return r.RoomID == "room-of-the-task" })
	if i < 0 {
		t.Fatalf("the pane lists %+v, without the room a cloud session joined", rooms)
	}
	r := rooms[i]
	if !r.Elsewhere || r.Cloud || r.Name != "misty-canyon" || len(r.Machines) != 1 || r.Machines[0].Key != machineKeyOf(a) || r.Machines[0].Here {
		t.Errorf("the pane lists the room as %+v, want it kept on the default", r)
	}
}
