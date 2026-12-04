package main

import (
	"os"
	"path/filepath"
	"testing"
)

// The move release finishes a move with two renames of whole directories, and a machine that
// stopped between them has no state directory and a complete new one beside it, which the next
// start puts in place rather than making a fresh identity (D-256, D-331).
func TestAStagedStateDirectoryIsPutInPlaceWhenTheStateDirectoryIsMissing(t *testing.T) {
	home := filepath.Join(t.TempDir(), ".cogmer")
	if err := os.MkdirAll(movingPath(home), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(movingPath(home), "identity.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	resumeMove(home)
	if _, err := os.Stat(filepath.Join(home, "identity.json")); err != nil {
		t.Fatalf("the staged directory was not put in place: %v", err)
	}
	if _, err := os.Stat(movingPath(home)); !os.IsNotExist(err) {
		t.Errorf("the staged directory is still beside the state directory: %v", err)
	}

	// A state directory that exists is left as it is, staged directory or not.
	if err := os.MkdirAll(movingPath(home), 0o700); err != nil {
		t.Fatal(err)
	}
	resumeMove(home)
	if _, err := os.Stat(movingPath(home)); err != nil {
		t.Errorf("a staged directory beside an existing state directory was moved: %v", err)
	}
}

// The passkey identity a move made takes in the rooms the move invited it into, the identity it
// moved from as a verified colleague under the name the user gave, and the users of the machine
// keys the old identity knew, once, at its daemon's start.
func TestAMovedIdentityTakesInItsRoomsAndTheIdentityItMovedFrom(t *testing.T) {
	const movedRoomID = "a-room-the-move-invited-it-into"
	d, _ := testDaemon(t)
	home := d.homeDirectory()
	former := newTestUser(t)
	writeFile(t, filepath.Join(home, "rooms.json"), []byte(`[{"roomId":"`+movedRoomID+`","roomName":"quiet-otter"}]`))
	writeFile(t, filepath.Join(home, "moved-from.json"), []byte(`{"user":"`+former.id+`","name":"Ada (before the passkey)"}`))
	// The old identity's machine key, which signed turns before its user existed.
	oldKey := testIdentity(t).PeerID
	writeFile(t, filepath.Join(home, "moved-links.json"), []byte(`{"`+oldKey+`":"`+former.id+`"}`))
	d.importMoved()
	if u, ok := d.members.LinkedUser(oldKey); !ok || u != former.id || !d.members.IsVerified(oldKey) {
		t.Errorf("a turn the old identity's machine key signed before its user existed does not count as the verified old identity's: %q %v", u, ok)
	}
	if _, ok := d.members.RoomByID(movedRoomID); !ok {
		t.Error("the room the move invited the identity into was not recorded")
	}
	if !d.members.IsVerified(former.id) {
		t.Error("the identity moved from is not a verified colleague")
	}
	for _, f := range []string{"rooms.json", "moved-from.json", "moved-links.json"} {
		if _, err := os.Stat(filepath.Join(home, f)); !os.IsNotExist(err) {
			t.Errorf("%s was left to be taken in again", f)
		}
	}
}
