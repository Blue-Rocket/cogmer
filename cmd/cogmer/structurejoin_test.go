package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// A session that joins a room its machine holds only for its structure makes the machine fetch
// the turns of the outlines it holds, and the machine takes each turn only when its text and
// metadata hash to its outline's digest (D-442, every non-cloud machine of a user holds the
// structure of the user's ordinary rooms; D-441, an event is signed over a digest of its text and
// metadata, so that its outline verifies without them).

// rowsOn is every row m holds of room.
func rowsOn(t *testing.T, m *machine, room Room) []Event {
	t.Helper()
	m.use(t)
	store, err := m.d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	evs, err := store.ListRoom(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	return evs
}

// rowAt is the row m holds of room for signer's sequence, or nil.
func rowAt(t *testing.T, m *machine, room Room, signer string, seq int64) *Event {
	t.Helper()
	for _, e := range rowsOn(t, m, room) {
		if e.signerKey() == signer && e.PeerSequence == seq {
			return &e
		}
	}
	return nil
}

// heldAsStructure is a room founded on a with the turns says, held on b as outlines of those
// turns.
func heldAsStructure(t *testing.T, a, b *machine, says ...string) Room {
	t.Helper()
	room := foundAndSay(t, a, says[0])
	for _, s := range says[1:] {
		say1(t, a, room, s)
	}
	a.d.exchangeSelfLists()
	keepAddresses(t, a, b)
	// A second poll finds the outlines held, as every later poll of the structure does.
	for i := 0; i < 2; i++ {
		pullOn(t, b, a.addr)
	}
	for _, s := range says {
		w := turnOn(t, a, room, s)
		if o := rowAt(t, b, room, w.signerKey(), w.PeerSequence); o == nil || !o.Outline || o.Digest != w.Digest {
			t.Fatalf("the second machine does not hold the outline of %q, so this test shows nothing: %+v", s, o)
		}
	}
	return room
}

// turnOn is the row m holds of room whose text is text.
func turnOn(t *testing.T, m *machine, room Room, text string) Event {
	t.Helper()
	for _, e := range rowsOn(t, m, room) {
		if e.Content == text {
			return e
		}
	}
	t.Fatalf("no row says %q", text)
	return Event{}
}

func TestASessionJoiningARoomHeldAsStructureFetchesEachTurnThatHashesToItsOutline(t *testing.T) {
	a, b := twoMachines(t)
	says := []string{"FIRST FROM THE LAPTOP", "SECOND FROM THE LAPTOP"}
	room := heldAsStructure(t, a, b, says...)

	joinByName(t, b, room.RoomName, "b-session")
	pullOn(t, b, a.addr)
	for _, s := range says {
		w := turnOn(t, a, room, s)
		got := rowAt(t, b, room, w.signerKey(), w.PeerSequence)
		if got == nil || got.Outline || got.Content != s || got.Digest != w.Digest {
			t.Errorf("once a session joined, the machine holds %+v for %q", got, s)
			continue
		}
		if err := got.Verify(); err != nil {
			t.Errorf("the fetched turn %q does not verify: %v", s, err)
		}
	}
	for _, e := range rowsOn(t, b, room) {
		if e.Outline {
			t.Errorf("the joined room still holds %s %d as an outline", e.EventType, e.PeerSequence)
		}
	}
}

func TestATurnWhoseTextHashesToAnotherDigestIsRefusedAndTheOutlineStays(t *testing.T) {
	a, b := twoMachines(t)
	room := heldAsStructure(t, a, b, "THE TURN AS FIRST SIGNED")
	held := turnOn(t, a, room, "THE TURN AS FIRST SIGNED")

	// The laptop now holds another turn at the same sequence, under its own key, as a machine
	// that lost its state and wrote again would.
	a.use(t)
	store, err := a.d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	other := held
	other.EventID, other.Content, other.Digest = held.EventID+"-again", "ANOTHER TEXT AT THAT SEQUENCE", ""
	other.SignForUser(a.d.id.private, *a.d.id.Chain, held.RemovalsSeen)
	if _, err := store.db.Exec(`DELETE FROM events WHERE event_id = ?`, held.EventID); err != nil {
		t.Fatal(err)
	}
	if res, err := store.Insert(&other); err != nil || res != InsertStored {
		t.Fatalf("the other turn was %v: %v", res, err)
	}

	joinByName(t, b, room.RoomName, "b-session")
	for i := 0; i < 2; i++ {
		pullOn(t, b, a.addr)
	}
	got := rowAt(t, b, room, held.signerKey(), held.PeerSequence)
	if got == nil || !got.Outline || got.Content != "" || got.Digest != held.Digest {
		t.Errorf("the machine holds %+v where the outline was", got)
	}
	b.use(t)
	bs, err := b.d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	conflicts, err := bs.ListConflicts()
	if err != nil {
		t.Fatal(err)
	}
	if len(conflicts) != 1 || conflicts[0].HeldEventID != held.EventID || conflicts[0].IncomingEventID != other.EventID {
		t.Errorf("the machine quarantined %+v, want the other turn once against the outline (D-027, a sequence conflict is quarantined, not dropped)", conflicts)
	}
	if have, err := bs.SyncState(room.RoomID); err != nil || have[held.signerKey()] < held.PeerSequence {
		t.Errorf("the quarantined sequence is not counted as held, so every poll asks for it again: %v %v", have, err)
	}
}

func TestARoomPromotedFromStructureFetchesFromAColleagueWhenNoneOfTheUsersMachinesIsOn(t *testing.T) {
	a, b := twoMachines(t)
	room := foundAndSay(t, a, "FROM THE LAPTOP")
	a.d.exchangeSelfLists()
	keepAddresses(t, a, b)
	ben := newTestUser(t)
	desk := newUserPeer(t, room.RoomID, room.RoomName, ben.machine(t, "desk"))
	user := a.d.id.User
	for _, pair := range []struct {
		m    *Membership
		peer string
	}{{a.d.members, ben.id}, {desk.d.members, user}, {b.d.members, ben.id}} {
		if err := pair.m.Allow(pair.peer, ""); err != nil {
			t.Fatal(err)
		}
		if err := pair.m.MarkVerified(pair.peer); err != nil {
			t.Fatal(err)
		}
	}
	a.use(t)
	if err := a.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	if _, err := desk.d.pullFrom(a.addr); err != nil {
		t.Fatal(err)
	}
	desk.say(t, room.RoomID, "ben-session", EventUserPrompt, "FROM BEN")
	pullOn(t, a, desk.addr)
	pullOn(t, b, a.addr)
	bens := turnOn(t, a, room, "FROM BEN")
	if o := rowAt(t, b, room, bens.signerKey(), bens.PeerSequence); o == nil || !o.Outline {
		t.Fatalf("the second machine does not hold the outline of ben's turn, so this test shows nothing: %+v", o)
	}

	// The laptop is off from here on: the second machine asks only the addresses its rooms
	// name, and ben's desk is reached at its domain's relay by its key until a request of its
	// own gives an address (D-103, an address belongs to a machine and is stored in one place).
	joinByName(t, b, room.RoomName, "b-session")
	b.use(t)
	b.d.askRooms = nil
	pub, err := PublicFromPeerID(desk.d.id.PeerID)
	if err != nil {
		t.Fatal(err)
	}
	_, domain, _ := splitUserID(ben.id)
	relay := relayEndpoint(pub, domain)
	if peers := b.d.members.RoomPeers(room.RoomID, b.d.id.PeerID); !slices.Contains(peers, relay) {
		t.Fatalf("the room's sync targets are %v, without ben's desk at its relay, %s", peers, relay)
	}
	// The relay reaches the desk, which a test stands in for with the desk's own address.
	if err := b.d.members.RecordMachineAddress(desk.d.id.PeerID, ben.id, desk.addr); err != nil {
		t.Fatal(err)
	}
	pullOn(t, b, desk.addr)
	for _, s := range []string{"FROM BEN", "FROM THE LAPTOP"} {
		if !holds(t, b, room, s) {
			t.Errorf("with the laptop off, the machine did not fetch %q from ben's desk", s)
		}
	}
}

// A machine that holds a room only for its structure posts cutoffs there and answers a
// colleague's poll with no event (D-442), so a machine that signed only a cutoff is not made one
// of the room's machines when a session joins the room.
func TestAMachineThatSignedOnlyACutoffIsNotMadeARoomMachineWhenTheRoomIsJoined(t *testing.T) {
	a, b := twoMachines(t)
	room := heldAsStructure(t, a, b, "A TURN FROM THE LAPTOP")
	ben := newTestUser(t)
	laptop := ben.machine(t, "laptop")
	content, _ := json.Marshal(cutoffContent{Format: cutoffFormat, Notice: strings.Repeat("ab", 32), Machine: ben.machine(t, "old").PeerID, Last: 0})
	cutoff := Event{EventID: "cutoff-from-bens-laptop", PeerID: laptop.Peer(), PeerSequence: 1, RoomID: room.RoomID,
		Timestamp: "2026-12-15T00:00:00Z", EventType: EventMachineCutoff, Content: string(content)}
	cutoff.SignForUser(laptop.private, *laptop.Chain, nil)
	b.use(t)
	if err := b.d.members.StoreChain(*cutoff.Chain); err != nil {
		t.Fatal(err)
	}
	if _, ok := b.d.members.UserState(ben.id, nil).Machines[laptop.PeerID]; !ok {
		t.Fatal("the second machine does not hold ben's laptop as a machine of ben's, so this test shows nothing")
	}
	store, err := b.d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	if res, err := store.Insert(&cutoff); err != nil || res != InsertStored {
		t.Fatalf("the cutoff was %v: %v", res, err)
	}

	joinByName(t, b, room.RoomName, "b-session")
	if b.d.members.IsRoomMachine(room.RoomID, laptop.PeerID) {
		t.Error("the machine that signed only a cutoff was made one of the room's machines")
	}
	if !b.d.members.IsRoomMachine(room.RoomID, a.d.id.PeerID) {
		t.Error("the machine that signed the room's turns is not one of its machines")
	}
}
