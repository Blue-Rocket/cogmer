package main

import (
	"testing"
	"time"
)

// Reading rooms and machine keys from before user identities, which only a build before this release
// links and carries (D-242, a machine key from before the user identity carries its verification, label
// and turns to the first user it proves it belongs to; D-243, a room from before user identities
// takes one guest list, founded by the users whose machines wrote its turns).

const oldRoom, oldRoomName = "11111111-2222-4333-8444-555555555555", "old-harbor"

// legacyTurn writes into the room of on's store, and of each store in at, a turn that key
// signed under the scheme from before user identities, as a release before them left it, with
// the sequence on reserves for key.
func legacyTurn(t *testing.T, key *Identity, on *offlinePeer, text string, at ...*offlinePeer) {
	t.Helper()
	if key.HasUser() {
		t.Fatal("a turn from before user identities is signed by a key that speaks for no user")
	}
	seq, err := on.d.members.ReserveSequence(oldRoom, key.PeerID)
	if err != nil {
		t.Fatal(err)
	}
	ev, err := on.store.Append(seq, key, oldRoom, "s", EventUserPrompt, text, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range at {
		if _, err := p.store.Insert(ev); err != nil {
			t.Fatal(err)
		}
	}
}

// legacyKeyOf is p's machine key as a release before user identities held it, speaking for
// no user.
func legacyKeyOf(p *offlinePeer) *Identity {
	return &Identity{PeerID: p.d.id.PeerID, PeerName: p.d.id.PeerName, private: p.d.id.private}
}

// linkAsAnEarlierBuildDid records that key is a machine of user, as a build before this release records it
// when the machine presents its chain, and gives the machine's rows to the user.
func linkAsAnEarlierBuildDid(t *testing.T, m *Membership, key, user string) {
	t.Helper()
	if _, err := m.db.Exec(`INSERT INTO machine_links (machine_key, user, linked_at) VALUES (?,?,?)`,
		key, user, time.Now().UTC().Format(time.RFC3339)); err != nil {
		t.Fatal(err)
	}
	if err := m.AssignMachineUser(key, user); err != nil {
		t.Fatal(err)
	}
}

// A room from before user identities is read with the founders its turns name, each machine key
// read as the user the state's links give it, and a turn a key signed before its user existed
// counts as that user's. Nothing on this release makes a link or carries the room: its list is
// computed only from what the store and the links hold.
func TestARoomFromBeforeUserIdentitiesIsFoundedByTheUsersItsLinksName(t *testing.T) {
	a := newOfflinePeer(t, oldRoom, oldRoomName)
	colleague := testIdentity(t)
	legacyTurn(t, legacyKeyOf(a), a, "from a before its user")
	legacyTurn(t, colleague, a, "from b before its user")
	aKey, bKey := a.d.id.PeerID, colleague.PeerID

	ub := newTestUser(t)
	linkAsAnEarlierBuildDid(t, a.d.members, bKey, ub.id)
	a.d.mu.Lock()
	g, err := a.d.refreshGuestList(a.store, oldRoom)
	a.d.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if !g.Admitted[a.d.id.User] || !g.Admitted[ub.id] || len(g.Admitted) != 2 {
		t.Fatalf("the room's founders are %+v, want the two users whose keys wrote its turns", g.Admitted)
	}
	if !g.Counts(aKey, aKey, 1) || !g.Counts(bKey, bKey, 1) {
		t.Error("a turn a key signed before its user existed does not count as the user's")
	}
}

// A machine given to its user keeps the rooms it joined as sync targets, in a room
// whose list is room_guests and in one whose list is kept as events.
func TestAMachineGivenToItsUserStaysARoomsSyncTarget(t *testing.T) {
	m := testMembership(t)
	self := testIdentity(t)
	room, err := m.CreateRoom(self.PeerID, false)
	if err != nil {
		t.Fatal(err)
	}
	key := testIdentity(t)
	if err := m.Allow(key.PeerID, "bob"); err != nil {
		t.Fatal(err)
	}
	if err := m.Invite(room.RoomID, key.PeerID); err != nil {
		t.Fatal(err)
	}
	const bobAt = "cr://bobs-machine@relay.example.test"
	if err := m.SetPeerEndpoint(key.PeerID, bobAt); err != nil {
		t.Fatal(err)
	}
	if err := m.RecordRoomMachine(room.RoomID, key.PeerID, key.PeerID); err != nil {
		t.Fatal(err)
	}
	u := newTestUser(t)
	linkAsAnEarlierBuildDid(t, m, key.PeerID, u.id)
	if got := m.RoomPeers(room.RoomID, self.PeerID); len(got) != 1 || got[0] != bobAt {
		t.Fatalf("the room's targets are %v once the machine is its user's", got)
	}
	if !m.IsGuest(room.RoomID, u.id) {
		t.Fatal("the user is not a guest where their machine key is")
	}
	if err := m.CacheGuestList(&GuestList{Room: room.RoomID, Admitted: map[string]bool{u.id: true, self.PeerID: true}}); err != nil {
		t.Fatal(err)
	}
	if got := m.RoomPeers(room.RoomID, self.PeerID); len(got) != 1 || got[0] != bobAt {
		t.Fatalf("the room's targets are %v once its list is kept as events", got)
	}
}

// Recording a peer with no name keeps the name the user gave them, so joining a room
// from an invitation leaves the inviter's label.
func TestAllowWithNoNameKeepsTheLabel(t *testing.T) {
	m := testMembership(t)
	p := testIdentity(t)
	if err := m.Allow(p.PeerID, "bob"); err != nil {
		t.Fatal(err)
	}
	if err := m.Allow(p.PeerID, ""); err != nil {
		t.Fatal(err)
	}
	if got := m.Label(p.PeerID); got != "bob" {
		t.Fatalf("the label is %q after recording the peer again with no name", got)
	}
	if err := m.Allow(p.PeerID, "robert"); err != nil {
		t.Fatal(err)
	}
	if got := m.Label(p.PeerID); got != "robert" {
		t.Fatalf("a name given replaced nothing: %q", got)
	}
}
