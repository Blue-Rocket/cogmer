package main

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// testDaemon builds a daemon the way the real one is now built: no room of its
// own, a membership store, and rooms opened on demand. It is a machine of a passkey
// user of its own, as every machine that takes part with another is (D-370, a passkey
// user counts only with a stamp from cogmer's stamp service), and its room holds the
// user on room_guests (createTestRoom).
func testDaemon(t *testing.T) (*Daemon, Room) {
	t.Helper()
	m := testMembership(t)
	id := testMachine(t)
	room, err := createTestRoom(m, id.Peer(), false)
	if err != nil {
		t.Fatal(err)
	}
	d := &Daemon{id: id, members: m}
	t.Cleanup(d.closeStores)
	// Registered last, so it runs first: work a request left running must finish
	// before the stores close and the state directory is removed.
	t.Cleanup(d.background.Wait)
	return d, room
}

func testMembership(t *testing.T) *Membership {
	t.Helper()
	setHome(t, t.TempDir())
	m, err := OpenMembership()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	return m
}

// Admission is the decision authentication cannot make. A stranger with a valid
// key authenticates correctly and must still be refused (D-044).
func TestGuestListDecidesAdmission(t *testing.T) {
	m := testMembership(t)
	host, guest, stranger := testMachine(t), testMachine(t), testMachine(t)

	room, err := createTestRoom(m, host.Peer(), false)
	if err != nil {
		t.Fatal(err)
	}
	if !m.IsGuest(room.RoomID, host.Peer()) {
		t.Error("a room's creator is not its first guest")
	}
	if m.IsGuest(room.RoomID, stranger.Peer()) {
		t.Error("an uninvited peer is a guest")
	}
	if err := m.Invite(room.RoomID, guest.Peer()); err != nil {
		t.Fatal(err)
	}
	if !m.IsGuest(room.RoomID, guest.Peer()) {
		t.Error("an invited peer is not a guest")
	}
	if m.IsGuest(room.RoomID, stranger.Peer()) {
		t.Error("inviting one peer admitted another")
	}
}

// An identifier that names no key cannot be admitted: nothing could ever prove
// possession of it, so recording it would be recording a hope.
func TestOnlyKeysCanBeAdmitted(t *testing.T) {
	m := testMembership(t)
	room, _ := createTestRoom(m, testUserID(t), false)
	for _, bad := range []string{"peer-852ffe6408339bcada91", "alice", "ed25519:notbase64!!"} {
		if err := m.Invite(room.RoomID, bad); err == nil {
			t.Errorf("admitted %q, which names no key", bad)
		}
		if err := m.Allow(bad, "x"); err == nil {
			t.Errorf("recorded %q as a known peer", bad)
		}
	}
}

// Revoking withdraws admission to one room; forgetting discards the identity so a
// later meeting is a first meeting (§12). They are not the same act.
func TestRevokeAndForgetDiffer(t *testing.T) {
	m := testMembership(t)
	host, guest := testMachine(t), testMachine(t)
	a, _ := createTestRoom(m, host.Peer(), false)
	b, _ := createTestRoom(m, host.Peer(), false)
	_ = m.Allow(guest.Peer(), "alice")
	_ = m.Invite(a.RoomID, guest.Peer())
	_ = m.Invite(b.RoomID, guest.Peer())

	if err := m.Revoke(a.RoomID, guest.Peer()); err != nil {
		t.Fatal(err)
	}
	if m.IsGuest(a.RoomID, guest.Peer()) {
		t.Error("revoke did not withdraw admission")
	}
	if !m.IsGuest(b.RoomID, guest.Peer()) {
		t.Error("revoking one room withdrew admission to another")
	}
	known, _ := m.KnownPeers()
	if len(known) != 1 {
		t.Error("revoking a room forgot the peer entirely")
	}

	if err := m.Forget(guest.Peer()); err != nil {
		t.Fatal(err)
	}
	if known, _ = m.KnownPeers(); len(known) != 0 {
		t.Error("forget did not discard the identity")
	}
}

// Room names are generated and need be unique only among this peer's rooms (§12).
func TestRoomNamesAreGeneratedAndLocallyUnique(t *testing.T) {
	m := testMembership(t)
	self := testMachine(t)
	seen := map[string]bool{}
	for i := 0; i < 40; i++ {
		r, err := createTestRoom(m, self.Peer(), false)
		if err != nil {
			t.Fatalf("could not create room %d: %v", i, err)
		}
		if seen[r.RoomName] {
			t.Fatalf("two rooms on one machine share the name %q", r.RoomName)
		}
		seen[r.RoomName] = true
		if r.RoomID == r.RoomName {
			t.Error("identity and name are the same value")
		}
	}
}

// A person typing a room should not have to know whether they hold its name or
// its identity (§3.2).
func TestRoomResolvesByEitherIdentifier(t *testing.T) {
	m := testMembership(t)
	r, _ := createTestRoom(m, testUserID(t), false)
	for _, key := range []string{r.RoomName, r.RoomID} {
		got, err := m.FindRoom(key)
		if err != nil || got.RoomID != r.RoomID {
			t.Errorf("room did not resolve by %q: %v", key, err)
		}
	}
	if _, err := m.FindRoom("no-such-room"); !errors.Is(err, errNoSuchRoom) {
		t.Errorf("an unknown name gave %v, want errNoSuchRoom", err)
	}
}

// The bug this pair exists for: joining a room named the same as one already held
// hit a UNIQUE index and failed the join. A name is a mnemonic drawn from 7,656
// combinations, the rooms are named by whoever created them, and this table
// accumulates every room ever recorded — so the clash was a question of when.
func TestJoiningTwoRoomsWithOneNameSucceeds(t *testing.T) {
	m := testMembership(t)
	first, err := createTestRoom(m, testUserID(t), false)
	if err != nil {
		t.Fatal(err)
	}
	// A different room, hosted elsewhere, that happens to carry the same name.
	other := uuidV4()
	if err := m.RecordRoom(other, first.RoomName, false); err != nil {
		t.Fatalf("recording a second room named %q failed: %v", first.RoomName, err)
	}
	for _, id := range []string{first.RoomID, other} {
		if _, ok := m.RoomByID(id); !ok {
			t.Errorf("room %s was not recorded", id)
		}
	}
}

// Having allowed the clash, the name must stop being an answer. Picking one
// silently would act on a room the person did not name.
func TestAnAmbiguousNameIsReportedNotGuessed(t *testing.T) {
	m := testMembership(t)
	first, _ := createTestRoom(m, testUserID(t), false)
	other := uuidV4()
	if err := m.RecordRoom(other, first.RoomName, false); err != nil {
		t.Fatal(err)
	}

	_, err := m.FindRoom(first.RoomName)
	if err == nil {
		t.Fatal("an ambiguous name resolved to a room")
	}
	if errors.Is(err, errNoSuchRoom) {
		t.Fatal("an ambiguous name was reported as unknown, which sends someone looking for a room they hold")
	}
	// The message has to be actionable: both identities, so the person can say
	// which they meant.
	for _, want := range []string{first.RoomID, other} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("message does not name %s: %s", want, err)
		}
	}

	// And each is still reachable by the identifier that does not collide.
	for _, id := range []string{first.RoomID, other} {
		got, err := m.FindRoom(id)
		if err != nil || got.RoomID != id {
			t.Errorf("room %s did not resolve by id: %v", id, err)
		}
	}
}

// A membership.db written before the constraint was relaxed still enforces it:
// CREATE TABLE IF NOT EXISTS leaves the old table exactly as it was.
func TestMigrationDropsTheNameConstraint(t *testing.T) {
	setHome(t, t.TempDir())
	path := filepath.Join(homeDir(), "membership.db")
	if err := os.MkdirAll(homeDir(), 0o700); err != nil {
		t.Fatal(err)
	}

	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`CREATE TABLE rooms (
	  room_id         TEXT PRIMARY KEY,
	  room_name       TEXT NOT NULL UNIQUE,
	  state           TEXT NOT NULL,
	  issued_sequence INTEGER NOT NULL DEFAULT 0,
	  created_at      TEXT NOT NULL
	)`); err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`INSERT INTO rooms (room_id, room_name, state, created_at)
		VALUES ('room-a','misty-canyon','joined','2026-09-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	m, err := OpenMembership()
	if err != nil {
		t.Fatalf("opening a database from before the change: %v", err)
	}
	t.Cleanup(func() { m.Close() })

	// Migrated, not orphaned: what was there is still there.
	if r, ok := m.RoomByID("room-a"); !ok || r.RoomName != "misty-canyon" {
		t.Fatalf("the existing room did not survive: %+v", r)
	}
	if err := m.RecordRoom("room-b", "misty-canyon", false); err != nil {
		t.Errorf("the constraint is still enforced after migration: %v", err)
	}
}

// Pairing is machine scope and outlives every room; a guest list is room scope.
// Collapsing them would make it impossible to know six colleagues and admit two
// to a room about customer data (§12).
func TestPairingOutlivesTheRoomsItEnables(t *testing.T) {
	m := testMembership(t)
	self, alice := testMachine(t), testMachine(t)
	if err := m.Allow(alice.Peer(), "alice"); err != nil {
		t.Fatal(err)
	}
	if err := m.MarkVerified(alice.Peer()); err != nil {
		t.Fatal(err)
	}

	room, err := createTestRoom(m, self.Peer(), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Invite(room.RoomID, alice.Peer()); err != nil {
		t.Fatal(err)
	}
	// Withdrawing admission to a room says nothing about knowing the person.
	if err := m.Revoke(room.RoomID, alice.Peer()); err != nil {
		t.Fatal(err)
	}
	if m.IsGuest(room.RoomID, alice.Peer()) {
		t.Error("revoke did not withdraw admission")
	}
	if !m.Knows(alice.Peer()) {
		t.Error("revoking a room's guest discarded the pairing")
	}
	if !m.IsVerified(alice.Peer()) {
		t.Error("revoking a room's guest discarded the verification")
	}

	// Forgetting the peer is the other direction, and does discard it.
	if err := m.Forget(alice.Peer()); err != nil {
		t.Fatal(err)
	}
	if m.Knows(alice.Peer()) || m.IsVerified(alice.Peer()) {
		t.Error("forget left the peer or its verification behind")
	}
}

// A paired peer who is in no room is not asked for anything, since a request for a room
// goes only to a guest of it (D-103), and verification still reaches the peer at the
// address recorded for it, which is how it precedes admission.
func TestAPeerInNoRoomIsNotPolled(t *testing.T) {
	m := testMembership(t)
	alice := testMachine(t)
	if err := m.Allow(alice.Peer(), "alice"); err != nil {
		t.Fatal(err)
	}
	if err := m.SetPeerEndpoint(alice.Peer(), "198.51.100.7:4783"); err != nil {
		t.Fatal(err)
	}

	t.Setenv("COGMER_PEERS", "")
	d := &Daemon{id: testMachine(t), members: m}
	t.Cleanup(d.closeStores)
	for _, a := range d.syncTargets() {
		if a == "198.51.100.7:4783" {
			t.Error("a peer in no room is asked for a room's turns")
		}
	}
}

// A session is in a room because somebody put it there, and never because a
// machine-level setting happened to point somewhere when it started (D-064).
//
// The behavior this replaces bound any session on its first prompt to whatever
// room was last created or joined. A room created and forgotten was therefore
// silently joined weeks later by a session in an unrelated repository, which began
// capturing and publishing without anyone doing anything — and nothing derives a
// room from a directory (D-015), so nothing else would have caught it.
func TestASessionJoinsARoomOnlyWhenPutInOne(t *testing.T) {
	m := testMembership(t)
	self := testMachine(t)
	room, err := createTestRoom(m, self.Peer(), false)
	if err != nil {
		t.Fatal(err)
	}
	// Current room is set, as `create` sets it for command-line convenience.

	if got, ok := m.RoomForSession("session-a"); ok {
		t.Errorf("a session nobody put in a room is in %s", got.RoomName)
	}

	if err := m.BindSession("session-a", room.RoomID); err != nil {
		t.Fatal(err)
	}
	if got, ok := m.RoomForSession("session-a"); !ok || got.RoomID != room.RoomID {
		t.Fatalf("a session that was put in a room is not in it: %+v", got)
	}
	// Still nothing happens to a session nobody touched.
	if _, ok := m.RoomForSession("session-b"); ok {
		t.Error("binding one session bound another")
	}
}

// §12a forbids moving a session once it has been told something, and what it was
// told cannot be withdrawn — so the refusal is the mechanism, not a warning.
func TestABoundSessionCannotBeMoved(t *testing.T) {
	m := testMembership(t)
	self := testMachine(t)
	first, _ := createTestRoom(m, self.Peer(), false)
	second, _ := createTestRoom(m, self.Peer(), false)

	if err := m.BindSession("session-a", first.RoomID); err != nil {
		t.Fatal(err)
	}
	// Binding it to the same room again is not a move, and must not be an error:
	// running /team-join twice in one session is an ordinary thing to do.
	if err := m.BindSession("session-a", first.RoomID); err != nil {
		t.Errorf("rebinding a session to the room it is already in failed: %v", err)
	}

	err := m.BindSession("session-a", second.RoomID)
	if err == nil {
		t.Fatal("a session was moved to a second room")
	}
	if !strings.Contains(err.Error(), first.RoomName) {
		t.Errorf("the refusal does not say which room it is in: %v", err)
	}
	if got, _ := m.RoomForSession("session-a"); got.RoomID != first.RoomID {
		t.Error("a refused move changed the binding anyway")
	}
}

// The column is removed from databases that predate the change, not merely ignored.
func TestMigrationDropsTheInjectedColumn(t *testing.T) {
	setHome(t, t.TempDir())
	if err := os.MkdirAll(homeDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	old, err := sql.Open("sqlite", filepath.Join(homeDir(), "membership.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`CREATE TABLE session_rooms (
	  session_id TEXT PRIMARY KEY,
	  room_id    TEXT NOT NULL,
	  joined_at  TEXT NOT NULL,
	  injected   INTEGER NOT NULL DEFAULT 0
	);
	INSERT INTO session_rooms (session_id, room_id, joined_at, injected)
	  VALUES ('s1','r1','2026-09-01T00:00:00Z',1)`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	m, err := OpenMembership()
	if err != nil {
		t.Fatalf("opening a database from before the change: %v", err)
	}
	t.Cleanup(func() { m.Close() })

	var n int
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('session_rooms') WHERE name = 'injected'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Error("the injected column survived migration")
	}
	// Migrated, not orphaned: the binding it carried is still there.
	var room string
	if err := m.db.QueryRow(`SELECT room_id FROM session_rooms WHERE session_id = 's1'`).Scan(&room); err != nil {
		t.Fatalf("the existing binding did not survive: %v", err)
	}
	if room != "r1" {
		t.Errorf("binding became %q, want r1", room)
	}
}

// A store that recorded when a colleague's key failed a verification loses that column and keeps
// the colleague (D-166, a column that encodes a rule the system does not hold is dropped by
// migration).
func TestMigrationDropsTheMismatchedColumn(t *testing.T) {
	setHome(t, t.TempDir())
	if err := os.MkdirAll(homeDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	old, err := sql.Open("sqlite", filepath.Join(homeDir(), "membership.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(`CREATE TABLE known_peers (
	  peer_id       TEXT PRIMARY KEY,
	  name          TEXT NOT NULL,
	  added_at      TEXT NOT NULL,
	  mismatched_at TEXT
	);
	INSERT INTO known_peers (peer_id, name, added_at, mismatched_at)
	  VALUES ('p1','sam','2026-09-01T00:00:00Z','2026-09-02T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	m, err := OpenMembership()
	if err != nil {
		t.Fatalf("opening a database that has the column: %v", err)
	}
	t.Cleanup(func() { m.Close() })

	var n int
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('known_peers') WHERE name = 'mismatched_at'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Error("the mismatched_at column survived migration")
	}
	var name string
	if err := m.db.QueryRow(`SELECT name FROM known_peers WHERE peer_id = 'p1'`).Scan(&name); err != nil || name != "sam" {
		t.Errorf("the colleague did not survive: %q, %v", name, err)
	}
}

// The hazard D-064 removes, stated as a test so it cannot come back: a room that
// was created and forgotten must not collect sessions.
func TestAForgottenRoomDoesNotCollectSessions(t *testing.T) {
	m := testMembership(t)
	self := testMachine(t)
	if _, err := createTestRoom(m, self.Peer(), false); err != nil {
		t.Fatal(err)
	}

	// Weeks pass. A session starts in an unrelated repository and submits prompts.
	// Nothing can put it in a room now that the pointer is gone (D-080), which is
	// the same guarantee D-064 made by refusing to consult one.
	for _, s := range []string{"much-later-1", "much-later-2", "much-later-3"} {
		if got, ok := m.RoomForSession(s); ok {
			t.Fatalf("session %s was silently put in %s and would begin publishing", s, got.RoomName)
		}
	}
}

// Leaving is not a door closing behind you (D-071): the session may come back to the
// room it left. Three things it must not do, each stated because each was either wrong
// or nearly wrong.
func TestLeavingDoesNotForecloseReturn(t *testing.T) {
	m := testMembership(t)
	self := testMachine(t)
	room, err := createTestRoom(m, self.Peer(), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.BindSession("s1", room.RoomID); err != nil {
		t.Fatal(err)
	}

	left, err := m.LeaveSession("s1")
	if err != nil {
		t.Fatal(err)
	}
	if left.RoomID != room.RoomID {
		t.Errorf("leave reported %s, want %s", left.RoomName, room.RoomName)
	}
	// Stops participating.
	if got, ok := m.RoomForSession("s1"); ok {
		t.Errorf("a session that left is still in %s", got.RoomName)
	}
	// And is not counted as present.
	if n := m.SessionsInRoom(room.RoomID); n != 0 {
		t.Errorf("%d sessions present after the only one left", n)
	}

	// May return to the SAME room: §12a forbids moving to another, and coming
	// back to the one you were in is not a move.
	if err := m.BindSession("s1", room.RoomID); err != nil {
		t.Fatalf("a session could not rejoin the room it left: %v", err)
	}
	if got, ok := m.RoomForSession("s1"); !ok || got.RoomID != room.RoomID {
		t.Error("rejoining did not restore membership")
	}
}

// The trap that makes the tombstone necessary: if leaving deleted the row, then
// leave-then-join would be the move §12a exists to prevent, with two extra
// keystrokes. The session still holds the first room's turns in its context.
func TestLeavingIsNotALaunderedMove(t *testing.T) {
	m := testMembership(t)
	self := testMachine(t)
	first, _ := createTestRoom(m, self.Peer(), false)
	second, _ := createTestRoom(m, self.Peer(), false)

	if err := m.BindSession("s1", first.RoomID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.LeaveSession("s1"); err != nil {
		t.Fatal(err)
	}

	err := m.BindSession("s1", second.RoomID)
	if err == nil {
		t.Fatal("a session left one room and joined another; leaving laundered the move")
	}
	if !strings.Contains(err.Error(), first.RoomName) {
		t.Errorf("the refusal does not name the room it had been in: %v", err)
	}
	if got, ok := m.RoomForSession("s1"); ok {
		t.Errorf("the refused join bound the session to %s anyway", got.RoomName)
	}
}

// Leaving must not obscure the history, and must not change what the browser view
// or the command line are looking at. Clearing the current room used to be the
// whole of leaving, and it blanked the view.
func TestLeavingLeavesTheRoomVisible(t *testing.T) {
	m := testMembership(t)
	self := testMachine(t)
	room, _ := createTestRoom(m, self.Peer(), false)
	if err := m.BindSession("s1", room.RoomID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.LeaveSession("s1"); err != nil {
		t.Fatal(err)
	}

	// Leaving must not remove the room or its history; there is no longer a
	// pointer to disturb, which is the simpler form of the same guarantee.
	if _, ok := m.RoomByID(room.RoomID); !ok {
		t.Error("leaving removed the room")
	}
}

// The refusal has to be explainable, so it is a typed error carrying both rooms
// rather than a formatted string. A caller that cannot name the room a person was
// trying to reach cannot tell them what to do instead (D-072).
func TestARefusedJoinCanBeExplained(t *testing.T) {
	m := testMembership(t)
	self := testMachine(t)
	first, _ := createTestRoom(m, self.Peer(), false)
	second, _ := createTestRoom(m, self.Peer(), false)

	if err := m.BindSession("s1", first.RoomID); err != nil {
		t.Fatal(err)
	}
	err := m.BindSession("s1", second.RoomID)

	var bound *BoundElsewhereError
	if !errors.As(err, &bound) {
		t.Fatalf("refusal is not distinguishable from any other failure: %v", err)
	}
	if bound.Was.RoomID != first.RoomID {
		t.Errorf("the error names %s as the prior room, want %s", bound.Was.RoomName, first.RoomName)
	}
	if bound.Wanted.RoomID != second.RoomID {
		t.Errorf("the error names %s as the wanted room, want %s", bound.Wanted.RoomName, second.RoomName)
	}
	// Both names are what let the explanation say "start a second session to work
	// in X" and "this one can still rejoin Y".
	if bound.Was.RoomName == "" || bound.Wanted.RoomName == "" {
		t.Error("a room name is missing, so the explanation cannot name both rooms")
	}
}

// Forgetting a colleague is the forgetting user's act alone and leaves every room's
// guest list as it is, since a room's list belongs to the room (D-073, forgetting a
// peer changes no room's guest list). The colleague's turns stop reaching this user
// because the colleague is unknown here, and so unverified (D-054, verification gates
// synchronization and injection), and meeting them again is a first meeting: known
// again and unverified again.
func TestForgettingLeavesEveryRoomsGuestListAloneAndStopsTheColleaguesTurns(t *testing.T) {
	m := testMembership(t)
	self, peer := testMachine(t), testMachine(t)
	a, _ := createTestRoom(m, self.Peer(), false)
	b, _ := createTestRoom(m, self.Peer(), false)
	d := &Daemon{id: self, members: m}
	t.Cleanup(d.closeStores)

	if err := m.Allow(peer.Peer(), "colleague"); err != nil {
		t.Fatal(err)
	}
	if err := m.MarkVerified(peer.Peer()); err != nil {
		t.Fatal(err)
	}
	for _, r := range []Room{a, b} {
		if err := m.Invite(r.RoomID, peer.Peer()); err != nil {
			t.Fatal(err)
		}
	}

	if err := m.Forget(peer.Peer()); err != nil {
		t.Fatal(err)
	}
	for _, r := range []Room{a, b} {
		if !m.IsGuest(r.RoomID, peer.Peer()) {
			t.Errorf("forgetting a colleague took them off the guest list of %s", r.RoomName)
		}
	}
	if m.Knows(peer.Peer()) || d.authorVerified(peer.Peer()) {
		t.Error("a forgotten colleague is still known or verified here")
	}
	turn := Event{PeerID: peer.Peer(), EventType: EventUserPrompt, Content: "after forgetting"}
	if got := onlyVerified([]Event{turn}, self.Peer(), d.authorVerified); len(got) != 0 {
		t.Error("a forgotten colleague's turn would still be given to an assistant")
	}

	// A later meeting is a first meeting: known again and unverified again, so
	// nothing of theirs passes until the two verify.
	if err := m.Allow(peer.Peer(), "colleague"); err != nil {
		t.Fatal(err)
	}
	if m.IsVerified(peer.Peer()) {
		t.Error("meeting again carried the old verification forward")
	}
}

// And forgetting one peer must not disturb another, including the peer's own
// membership of its own rooms.
func TestForgettingIsNarrow(t *testing.T) {
	m := testMembership(t)
	self, one, two := testMachine(t), testMachine(t), testMachine(t)
	room, _ := createTestRoom(m, self.Peer(), false)
	for _, p := range []*Identity{one, two} {
		if err := m.Allow(p.Peer(), testLabel(p.Peer())); err != nil {
			t.Fatal(err)
		}
		if err := m.Invite(room.RoomID, p.Peer()); err != nil {
			t.Fatal(err)
		}
	}

	if err := m.Forget(one.Peer()); err != nil {
		t.Fatal(err)
	}
	if !m.Knows(two.Peer()) || !m.IsGuest(room.RoomID, two.Peer()) {
		t.Error("forgetting one peer disturbed another")
	}
	// The room's creator is its first guest and must survive.
	if !m.IsGuest(room.RoomID, self.Peer()) {
		t.Error("forgetting a peer removed the room's own creator")
	}
}

// A peerId IS a key (D-042), so "the same person with a new key" is not
// expressible — to this machine it is a peer it has never seen. The one moment the
// two can be connected is when somebody records the new key under a name they
// already use, which is exactly what a substitution looks like from the host's
// side (D-074).
func TestANameMeansOneKey(t *testing.T) {
	m := testMembership(t)
	alice, impostor := testMachine(t), testMachine(t)

	if err := m.Allow(alice.Peer(), "alice"); err != nil {
		t.Fatal(err)
	}

	err := m.Allow(impostor.Peer(), "alice")
	var taken *NameTakenError
	if !errors.As(err, &taken) {
		t.Fatalf("a second key was recorded under a name already in use: %v", err)
	}
	// Both keys, because the explanation has to show what changed.
	if taken.Existing != alice.Peer() || taken.Offered != impostor.Peer() {
		t.Errorf("the error does not carry both keys: %+v", taken)
	}
	// And nothing was written.
	if m.Knows(impostor.Peer()) {
		t.Error("the refused key was recorded anyway")
	}

	// Renaming the peer already known is not a collision with itself.
	if err := m.Allow(alice.Peer(), "alice"); err != nil {
		t.Errorf("re-recording the same peer under its own name failed: %v", err)
	}
	// And forgetting frees the name, which is the documented way to accept a
	// genuinely new key.
	if err := m.Forget(alice.Peer()); err != nil {
		t.Fatal(err)
	}
	if err := m.Allow(impostor.Peer(), "alice"); err != nil {
		t.Errorf("the name was not freed by forgetting: %v", err)
	}
}

// The watch line names a room or admits there is none. "Watch this room" was
// printed on a machine with no rooms at all — an invented fact in the one line
// whose job is to send somebody somewhere.
func TestTheWatchLineDoesNotInventARoom(t *testing.T) {
	none := watchLine("")
	if strings.Contains(none, "this room") {
		t.Errorf("with no room, the line still refers to one: %s", none)
	}
	if !strings.Contains(none, "http://") {
		t.Errorf("the address is missing, which is the only part that matters: %s", none)
	}

	named := watchLine("misty-canyon")
	if !strings.Contains(named, "misty-canyon") {
		t.Errorf("a named room is not named: %s", named)
	}
}

// A command run from inside a session acts on that session's room, before
// anything else is consulted. currentRoom went straight to the machine-level
// pointer, so /cogmer:room-invite inside a session in one room admitted people to
// whichever room was last created — silently, and to the wrong people (D-076).
//
// A room-scoped command resolves one way: the room the invoking session is in.
// There is nowhere else to look since D-080 removed the machine-level pointer,
// which is what answered with the wrong room three separate times.
//
// The resolvers exit on failure, so the rule is asserted on what they depend on.
func TestARoomResolvesOnlyThroughTheSession(t *testing.T) {
	m := testMembership(t)
	self := testMachine(t)
	mine, _ := createTestRoom(m, self.Peer(), false)
	if _, err := createTestRoom(m, self.Peer(), false); err != nil {
		t.Fatal(err)
	}

	if err := m.BindSession("sess-A", mine.RoomID); err != nil {
		t.Fatal(err)
	}
	got, ok := m.RoomForSession("sess-A")
	if !ok || got.RoomID != mine.RoomID {
		t.Fatalf("the session's room resolved to %+v, want %s", got, mine.RoomName)
	}

	// A session in no room has no room, however many rooms the machine holds.
	if r, ok := m.RoomForSession("sess-Z"); ok {
		t.Errorf("a session in no room resolved to %s", r.RoomName)
	}
}

// An environment variable is ambient: exported once in a profile, or inherited by
// every session a machine starts, it answers for sessions that are in other rooms.
// COGMER_ROOM was consulted ahead of the session's own room, which quietly
// reinstated the failure D-064 removed, at higher precedence (D-080).
func TestNoAmbientRoomOverride(t *testing.T) {
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	// It may be named in a comment explaining its absence; it may not be read.
	if strings.Contains(string(src), `os.Getenv("COGMER_ROOM")`) {
		t.Error("COGMER_ROOM is read again; an ambient value must not decide which room a command acts on")
	}
	for _, f := range []string{"identity.go", "daemon.go", "sync.go"} {
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(src), `os.Getenv("COGMER_ROOM")`) {
			t.Errorf("%s reads COGMER_ROOM", f)
		}
	}
}

// Standing, not choice. A room's guest list is its members' concern, and §3.6 puts
// membership in a session — so a terminal has no room to admit anybody to, and
// naming one would be reaching into a room that belongs to a session you are not
// in (D-079).
//
// roomToChange exits rather than returning an error, so the rule is asserted on
// what it depends on: a session id, and that session being in a room.
func TestOnlyASessionInTheRoomCanChangeIt(t *testing.T) {
	m := testMembership(t)
	self := testMachine(t)
	room, err := createTestRoom(m, self.Peer(), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.BindSession("in-the-room", room.RoomID); err != nil {
		t.Fatal(err)
	}

	// The session that is in it has standing.
	if got, ok := m.RoomForSession("in-the-room"); !ok || got.RoomID != room.RoomID {
		t.Fatalf("the room's own session cannot resolve it: %+v", got)
	}
	// A session that is not in it has none, and the pointer must not lend it any.
	if got, ok := m.RoomForSession("elsewhere"); ok {
		t.Errorf("a session in no room resolved to %s", got.RoomName)
	}
}

// Every room-scoped slash command must map to a subcommand that exists, and every
// subcommand a person could want must be reachable from a session.
//
// The plugin and the binary version together (D-120), so a command file naming a
// subcommand the binary lacks is a release that half works — which is exactly what
// v0.2.0 shipped, where /cogmer:room-status called `where` and got usage back.
func TestEverySlashCommandNamesARealSubcommand(t *testing.T) {
	files, err := filepath.Glob("../../plugin/commands/*.md")
	if err != nil || len(files) == 0 {
		t.Skipf("plugin commands not found from here: %v", err)
	}
	known := map[string]bool{}
	src, err := os.ReadFile("main.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`case "([a-z-]+)":`).FindAllStringSubmatch(string(src), -1) {
		known[m[1]] = true
	}

	// A few subcommands are the script's own, such as `restart`, which stops a daemon and
	// starts one with a shell function and so is not a case of main.go. They are found
	// where the script tests for them, so a command naming one the script lacks fails.
	script, err := os.ReadFile("../../plugin/cli.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile(`"\$\{1:-\}" = ([a-z]+)`).FindAllStringSubmatch(string(script), -1) {
		known[m[1]] = true
	}

	sub := regexp.MustCompile(`cli\.sh" ([a-z-]+)`)
	for _, f := range files {
		body, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range sub.FindAllStringSubmatch(string(body), -1) {
			if !known[m[1]] {
				t.Errorf("%s invokes %q, which is not a subcommand", filepath.Base(f), m[1])
			}
		}
	}
}

// An address belongs to a machine and is recorded once (D-103). The table it used to
// share with rooms had no peer column, so none of this could be asked.
func TestAnAddressBelongsToAPeer(t *testing.T) {
	m := testMembership(t)
	alice := testUserID(t)
	bob := testUserID(t)
	// Fixed, distinct names: two random keys can derive the same name, and Allow
	// refuses a name that already means another key.
	for p, name := range map[string]string{alice: "alice", bob: "bob"} {
		if err := m.Allow(p, name); err != nil {
			t.Fatal(err)
		}
	}

	if err := m.SetPeerEndpoint(alice, "tc://alice-one"); err != nil {
		t.Fatal(err)
	}
	if got := m.PeerEndpoint(alice); got != "tc://alice-one" {
		t.Fatalf("PeerEndpoint = %q", got)
	}
	if got := m.PeerEndpoint(bob); got != "" {
		t.Errorf("bob has an address he was never given: %q", got)
	}

	// A peer that moves overwrites its own row rather than adding one. The old
	// table appended, so a colleague's every network stayed on the list for ever.
	if err := m.SetPeerEndpoint(alice, "tc://alice-two"); err != nil {
		t.Fatal(err)
	}
	if got := m.PeerEndpoint(alice); got != "tc://alice-two" {
		t.Fatalf("a move did not replace the address: %q", got)
	}
	if all := m.PeerEndpoints(); len(all) != 1 {
		t.Errorf("%d addresses recorded for one peer that moved once; want 1", len(all))
	}
}

// Where to reach a room's members is its guest list joined to their addresses,
// with self excluded by saying so rather than by having no row (D-103).
func TestRoomPeersAreItsGuests(t *testing.T) {
	m := testMembership(t)
	self := testMachine(t)
	room, err := createTestRoom(m, self.Peer(), false)
	if err != nil {
		t.Fatal(err)
	}
	guest := testUserID(t)
	stranger := testUserID(t)
	for _, p := range []string{guest, stranger} {
		if err := m.Allow(p, testLabel(p)); err != nil {
			t.Fatal(err)
		}
		if err := m.SetPeerEndpoint(p, "tc://"+testLabel(p)); err != nil {
			t.Fatal(err)
		}
	}
	if err := m.Invite(room.RoomID, guest); err != nil {
		t.Fatal(err)
	}

	peers := m.RoomPeers(room.RoomID, self.PeerID)
	if len(peers) != 1 || peers[0] != "tc://"+testLabel(guest) {
		t.Fatalf("room peers = %v; want only the guest's address", peers)
	}

	// Self is a guest of its own room. Give this machine an address and it must still
	// not appear, or a daemon polls itself.
	if err := m.SetMachineEndpoint(self.PeerID, self.User, "tc://myself"); err != nil {
		t.Fatal(err)
	}
	for _, p := range m.RoomPeers(room.RoomID, self.PeerID) {
		if p == "tc://myself" {
			t.Error("a daemon would poll itself")
		}
	}
}

// A machine given to its user keeps the rooms it joined as sync targets, in a room
// whose list is room_guests and in one whose list is kept as events.
func TestAMachineGivenToItsUserStaysARoomsSyncTarget(t *testing.T) {
	m := testMembership(t)
	self := testMachine(t)
	room, err := createTestRoom(m, self.Peer(), false)
	if err != nil {
		t.Fatal(err)
	}
	u := newTestUser(t)
	key := u.machine(t, "bob")
	// The machine is recorded under its own key, as a host is before its own request names it.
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
	if err := m.AssignMachineUser(key.PeerID, u.id); err != nil {
		t.Fatal(err)
	}
	if got := m.RoomPeers(room.RoomID, self.PeerID); len(got) != 1 || got[0] != bobAt {
		t.Fatalf("the room's targets are %v once the machine is its user's", got)
	}
	if err := m.CacheGuestList(&GuestList{Room: room.RoomID, Admitted: map[string]bool{u.id: true, self.Peer(): true}}); err != nil {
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
	p := testMachine(t)
	if err := m.Allow(p.Peer(), "bob"); err != nil {
		t.Fatal(err)
	}
	if err := m.Allow(p.Peer(), ""); err != nil {
		t.Fatal(err)
	}
	if got := m.Label(p.Peer()); got != "bob" {
		t.Fatalf("the label is %q after recording the peer again with no name", got)
	}
	if err := m.Allow(p.Peer(), "robert"); err != nil {
		t.Fatal(err)
	}
	if got := m.Label(p.Peer()); got != "robert" {
		t.Fatalf("a name given replaced nothing: %q", got)
	}
}

// MarkVerified records peerID as verified with no record of how, as a test needs a verified
// colleague without confirming an invitation link and its reply.
func (m *Membership) MarkVerified(peerID string) error {
	res, err := m.db.Exec(`UPDATE known_peers SET verified_at = ?, verified_by = NULL WHERE peer_id = ?`,
		time.Now().UTC().Format(time.RFC3339), peerID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%s is not a peer this machine knows", PeerName(peerID))
	}
	return nil
}
