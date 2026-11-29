package main

import (
	"crypto/x509"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// An identity made from a recovery phrase moves to a passkey on one machine: the passkey
// identity is made with a machine key and a state directory of its own, the old identity
// invites it into its rooms, the move finishes only once a colleague's machine holds each
// invitation, the old state directory is archived read-only, and the new identity, once
// the colleague has verified it, receives the room's earlier turns, which stay under the
// old identity (D-331).
func TestAPhraseIdentityMovesToAPasskeyAndItsRoomsFollow(t *testing.T) {
	a := newMachine(t)
	createUser(t, a, fixedPhrase(), "Dana", "laptop")
	old := a.d.id.User
	room := foundAndSay(t, a, "BEFORE THE MOVE")
	ben := newTestUser(t)
	bp := newUserPeer(t, room.RoomID, room.RoomName, ben.machine(t, "desktop"), ben)
	for _, pair := range []struct {
		m    *Membership
		peer string
	}{{a.d.members, ben.id}, {bp.d.members, old}} {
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
	if _, err := bp.d.pullFrom(a.addr); err != nil || !has(t, bp, room.RoomID, "BEFORE THE MOVE") {
		t.Fatalf("the colleague did not receive the room before the move: %v", err)
	}

	var st identityState
	a.local(t, "/identity/state", struct{}{}, &st)
	if st.Move == nil || st.Move.Started || !strings.Contains(st.Move.Advice, "Move to a passkey") {
		t.Fatalf("the page does not tell a phrase identity to move: %+v", st.Move)
	}

	// The move makes the passkey identity through the signing page.
	p := newSoftPasskey(t)
	var start passkeyPage
	a.local(t, "/identity/move/start", createRequest{}, &start)
	if start.Status != "create" {
		t.Fatalf("the move did not start making a passkey: %+v", start)
	}
	spki, _ := x509.MarshalPKIXPublicKey(&p.key.PublicKey)
	var first passkeyPage
	a.local(t, "/identity/passkey/created", passkeyCreated{Credential: "Y3JlZA", PublicKey: b64Strict.EncodeToString(spki)}, &first)
	var made identityResult
	a.local(t, "/identity/passkey/signed", signedBy(t, p, "Y3JlZA", first), &made)
	if made.Status != "moving" || !IsP256ID(made.User) || a.d.id.User != old {
		t.Fatalf("the move did not make the passkey identity beside the old one: %+v, now %s", made, a.d.id.User)
	}
	newUser := made.User
	a.local(t, "/identity/state", struct{}{}, &st)
	if !st.Move.Started || st.Move.Rooms != 1 || st.Move.Delivered != 0 || st.Move.Ready {
		t.Fatalf("the move stands as %+v, want one room not yet delivered", st.Move)
	}
	var early identityResult
	a.local(t, "/identity/move/finish", struct{}{}, &early)
	if !strings.Contains(early.Error, "wait for the rest") {
		t.Fatalf("the move finished before a guest held the invitation: %+v", early)
	}

	// The colleague's first pull takes the invitation; its next says it holds it.
	for i := 0; i < 2; i++ {
		if _, err := bp.d.pullFrom(a.addr); err != nil {
			t.Fatal(err)
		}
	}
	a.local(t, "/identity/state", struct{}{}, &st)
	if !st.Move.Ready {
		t.Fatalf("the colleague holds the invitation and the move is not ready: %+v", st.Move)
	}
	moved := false
	a.d.afterMove = func() { moved = true }
	var fin identityResult
	a.local(t, "/identity/move/finish", struct{}{}, &fin)
	if fin.Status != "moved" || !moved {
		t.Fatalf("the move did not finish: %+v", fin)
	}
	archive := filepath.Join(a.d.home, fin.User)
	info, err := os.Stat(filepath.Join(archive, "shared.key"))
	if err != nil || info.Mode().Perm()&0o222 != 0 {
		t.Fatalf("the old identity's shared key is not archived read-only: %v %v", info, err)
	}

	// The daemon starts again in the same state directory, as the passkey identity.
	setHome(t, a.home)
	id, err := LoadIdentity()
	if err != nil || id.User != newUser || id.PeerID == a.d.id.PeerID || id.Passkey != "Y3JlZA" {
		t.Fatalf("the state directory is not the passkey identity's with a key of its own: %+v %v", id, err)
	}
	m, err := OpenMembership()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	n := &Daemon{id: id, members: m, stores: map[string]*Store{}, home: a.d.home}
	n.askRooms = func(_ string, rooms []Room) []Room { return rooms }
	t.Cleanup(n.closeStores)
	n.storeOwnChain()
	n.importMoved()
	if _, ok := n.members.RoomByID(room.RoomID); !ok {
		t.Fatal("the new identity does not hold the room it was invited into")
	}
	nAddr := servePeerTLSHandler(t, n, n.PeerRoutes())
	n.advertise = nAddr

	// The colleague verifies the new identity, as pairing again does, and the new identity
	// receives the room's earlier turns, under the old identity.
	for _, pair := range []struct {
		m    *Membership
		peer string
	}{{n.members, ben.id}, {bp.d.members, newUser}} {
		if err := pair.m.Allow(pair.peer, ""); err != nil {
			t.Fatal(err)
		}
		if err := pair.m.MarkVerified(pair.peer); err != nil {
			t.Fatal(err)
		}
	}
	if err := n.members.RecordMachineAddress(bp.d.id.PeerID, ben.id, bp.addr); err != nil {
		t.Fatal(err)
	}
	if _, err := n.pullFrom(bp.addr); err != nil {
		t.Fatalf("the new identity could not pull the room from the colleague: %v", err)
	}
	store, err := n.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	evs, _ := store.ListRoom(room.RoomID)
	found := false
	for _, e := range evs {
		if e.Content == "BEFORE THE MOVE" {
			found = true
			if e.PeerID != old {
				t.Errorf("an earlier turn is under %s, not the old identity", e.PeerID)
			}
		}
	}
	if !found {
		t.Fatalf("the new identity did not receive the room's earlier turn; it holds %d events", len(evs))
	}
}

// A room whose only guest is the identity that moves has nobody to hold its invitation,
// so the move does not wait on it (D-331).
func TestAMoveDoesNotWaitOnARoomWithNoOtherGuest(t *testing.T) {
	a := newMachine(t)
	createUser(t, a, fixedPhrase(), "Dana", "laptop")
	foundAndSay(t, a, "ALONE")
	p := newSoftPasskey(t)
	var start passkeyPage
	a.local(t, "/identity/move/start", createRequest{}, &start)
	spki, _ := x509.MarshalPKIXPublicKey(&p.key.PublicKey)
	var first passkeyPage
	a.local(t, "/identity/passkey/created", passkeyCreated{Credential: "Y3JlZA", PublicKey: b64Strict.EncodeToString(spki)}, &first)
	var made identityResult
	a.local(t, "/identity/passkey/signed", signedBy(t, p, "Y3JlZA", first), &made)
	var st identityState
	a.local(t, "/identity/state", struct{}{}, &st)
	if st.Move == nil || st.Move.Rooms != 1 || !st.Move.Ready {
		t.Fatalf("a move waits on a room with no other guest: %+v", st.Move)
	}
}
