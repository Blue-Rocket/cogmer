package main

import (
	"crypto/ed25519"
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
	a.local(t, "/identity/move/start", moveStartRequest{FormerName: "Dana's phrase"}, &start)
	if start.Status != "create" {
		t.Fatalf("the move did not start making a passkey: %+v", start)
	}
	spki, _ := x509.MarshalPKIXPublicKey(&p.key.PublicKey)
	_ = spki
	var made identityResult
	a.local(t, "/identity/passkey/created", createdBy(t, p, "Y3JlZA", start), &made)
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
	archive := fin.User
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
	if got := n.members.Label(old); got != "Dana's phrase" {
		t.Errorf("the identity moved from is called %q, not the name the user gave it", got)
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
	a.local(t, "/identity/move/start", moveStartRequest{FormerName: "Dana's phrase"}, &start)
	spki, _ := x509.MarshalPKIXPublicKey(&p.key.PublicKey)
	_ = spki
	var made identityResult
	a.local(t, "/identity/passkey/created", createdBy(t, p, "Y3JlZA", start), &made)
	var st identityState
	a.local(t, "/identity/state", struct{}{}, &st)
	if st.Move == nil || st.Move.Rooms != 1 || !st.Move.Ready {
		t.Fatalf("a move waits on a room with no other guest: %+v", st.Move)
	}
}

// moveStartRequest is the move page's request, with the name the user gives the turns of
// the identity made from the phrase.
type moveStartRequest struct {
	DisplayName string `json:"displayName,omitempty"`
	MachineName string `json:"machineName,omitempty"`
	FormerName  string `json:"formerName"`
}

// startMove makes the passkey identity of a move on m, up to the old identity's
// invitations.
func startMove(t *testing.T, m *machine) string {
	t.Helper()
	p := newSoftPasskey(t)
	var start passkeyPage
	m.local(t, "/identity/move/start", moveStartRequest{FormerName: "before"}, &start)
	if start.Status != "create" {
		t.Fatalf("the move did not start: %+v", start)
	}
	spki, _ := x509.MarshalPKIXPublicKey(&p.key.PublicKey)
	_ = spki
	var made identityResult
	m.local(t, "/identity/passkey/created", createdBy(t, p, "Y3JlZA", start), &made)
	if made.Status != "moving" {
		t.Fatalf("the move made no passkey identity: %+v", made)
	}
	return made.User
}

// The move's page asks what to call the earlier identity, and a move without a name is
// refused (D-313, a colleague has a name only when the user gives one).
func TestAMoveAsksWhatToCallTheEarlierIdentity(t *testing.T) {
	a := newMachine(t)
	createUser(t, a, fixedPhrase(), "Dana", "laptop")
	var st identityState
	a.local(t, "/identity/state", struct{}{}, &st)
	if st.Move == nil || st.Move.FormerName != "Dana (before the passkey)" {
		t.Fatalf("the page offers no name for the earlier identity: %+v", st.Move)
	}
	var res passkeyPage
	a.local(t, "/identity/move/start", moveStartRequest{}, &res)
	if res.Error == "" {
		t.Fatal("a move started with no name for the earlier identity")
	}
}

// Finishing a move is two renames of whole directories, so a failure at either leaves one
// state directory complete: the old one in place after the first, and after the second a
// new one beside it that the next start puts in place (D-256; D-331).
func TestAMoveThatFailsAtEitherRenameLeavesOneCompleteStateDirectory(t *testing.T) {
	for step := 1; step <= 2; step++ {
		a := newMachine(t)
		createUser(t, a, fixedPhrase(), "Dana", "laptop")
		old := a.d.id.User
		newUser := startMove(t, a)
		n := 0
		moveRename = func(from, to string) error {
			n++
			if n == step {
				return os.ErrPermission
			}
			return os.Rename(from, to)
		}
		_, err := a.d.finishMove()
		moveRename = os.Rename
		if err == nil {
			t.Fatalf("step %d: the move finished through a failed rename", step)
		}
		a.use(t)
		raw, _ := os.ReadFile(filepath.Join(a.d.home, "identity.json"))
		switch step {
		case 1:
			if !strings.Contains(string(raw), old) {
				t.Fatalf("after a failed archive the state directory is not the old identity's: %s", raw)
			}
			if _, err := os.Stat(movingPath(a.d.home)); err != nil {
				t.Fatalf("after a failed archive the new identity is not still staged: %v", err)
			}
		case 2:
			if _, err := os.Stat(a.d.home); !os.IsNotExist(err) {
				t.Fatalf("after a failed second rename the state directory is there: %v", err)
			}
			id, err := LoadIdentity()
			if err != nil || id.User != newUser {
				t.Fatalf("the next start did not put the new identity in place: %+v %v", id, err)
			}
		}
	}
}

// Once the user moved on one machine, the user's other machines of the identity made from
// the phrase are told so through the user's lists, refuse a second move, and start afresh
// to be added to the passkey identity as new machines (D-229; D-331).
func TestAnotherMachineOfAMovedIdentityStartsAfreshAndRefusesASecondMove(t *testing.T) {
	a, b := twoPhraseMachines(t)
	newUser := startMove(t, a)
	a.d.exchangeSelfLists()
	var st identityState
	b.local(t, "/identity/state", struct{}{}, &st)
	if st.Move == nil || st.Move.MovedTo != newUser || !strings.Contains(st.Move.Advice, "start this machine afresh") {
		t.Fatalf("the other machine is not told the user moved: %+v", st.Move)
	}
	var second passkeyPage
	b.local(t, "/identity/move/start", moveStartRequest{FormerName: "x"}, &second)
	if !strings.Contains(second.Error, "another machine") {
		t.Fatalf("a second move was not refused: %+v", second)
	}
	b.d.afterMove = func() {}
	var res identityResult
	b.local(t, "/identity/move/afresh", struct{}{}, &res)
	if res.Status != "moved" {
		t.Fatalf("the machine did not start afresh: %+v", res)
	}
	b.use(t)
	id, err := LoadIdentity()
	if err != nil || id.HasUser() {
		t.Fatalf("the machine started afresh still speaks for a user: %+v %v", id, err)
	}
	if _, err := os.Stat(filepath.Join(res.User, "identity.json")); err != nil {
		t.Fatalf("the earlier identity is not archived: %v", err)
	}
}

// When two machines of the user move at once, the user's lists settle on one passkey
// identity, and the machine whose move lost revokes its own new identity from the rooms it
// invited it into and offers to start afresh (D-331).
func TestAMoveThatLosesToAnotherRevokesItsIdentityAndStartsAfresh(t *testing.T) {
	a, b := twoPhraseMachines(t)
	room := foundAndSay(t, a, "BEFORE BOTH MOVES")
	a.d.exchangeSelfLists()
	joinByName(t, b, room.RoomName, "b-session")
	pullOn(t, b, a.addr)
	fromA := startMove(t, a)
	fromB := startMove(t, b)
	a.d.exchangeSelfLists()
	b.d.exchangeSelfLists()
	winner := movedToIn(a.d.members, a.d.id.User)
	if winner != fromA && winner != fromB || winner != movedToIn(b.d.members, b.d.id.User) {
		t.Fatalf("the two machines' lists settled on %s and %s", winner, movedToIn(b.d.members, b.d.id.User))
	}
	loser, lost := b, fromB
	if winner == fromB {
		loser, lost = a, fromA
	}
	var st identityState
	loser.local(t, "/identity/state", struct{}{}, &st)
	if st.Move == nil || st.Move.Started || st.Move.MovedTo != winner {
		t.Fatalf("the machine whose move lost is not offered to start afresh: %+v", st.Move)
	}
	if _, err := os.Stat(movingPath(loser.d.home)); !os.IsNotExist(err) {
		t.Fatalf("the staged identity of the move that lost is still there: %v", err)
	}
	loser.use(t)
	if loser.d.members.IsGuest(room.RoomID, lost) {
		t.Fatal("the passkey identity of the move that lost is still a guest of the room")
	}
}

// twoPhraseMachines is a user made from a recovery phrase on a and certified on b as well, as a
// release before the move release left the two machines of such a user: b's key is certified under
// the shared key a holds, and each machine holds the other's certificate and address.
func twoPhraseMachines(t *testing.T) (a, b *machine) {
	t.Helper()
	a, b = newMachine(t), newMachine(t)
	createUser(t, a, fixedPhrase(), "Dana", "laptop")
	user := a.d.id.User
	shared, version, ok, err := loadSharedKeyIn(a.d.home)
	if err != nil || !ok {
		t.Fatalf("the first machine holds no shared key: %v", err)
	}
	chain := Chain{Shared: a.d.id.Chain.Shared,
		Machine: CertifyMachine(shared, user, version, b.d.id.private.Public().(ed25519.PublicKey), KindMachine, "desk", 2)}
	b.use(t)
	if err := b.d.becomeUser(user, "Dana", chain, shared, version); err != nil {
		t.Fatalf("the second machine was not certified: %v", err)
	}
	for _, x := range []struct {
		m     *machine
		other *machine
	}{{a, b}, {b, a}} {
		x.m.use(t)
		if err := x.m.d.members.StoreChain(*x.other.d.id.Chain); err != nil {
			t.Fatal(err)
		}
		if err := x.m.d.members.RecordMachineAddress(x.other.d.id.PeerID, user, x.other.addr); err != nil {
			t.Fatal(err)
		}
	}
	return a, b
}
