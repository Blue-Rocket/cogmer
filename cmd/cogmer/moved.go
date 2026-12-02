package main

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
)

// Finishing a move of an identity made from a recovery phrase to a passkey that the move release
// began (D-372, an identity made from a recovery phrase runs only in the move release, which moves
// it to a passkey identity). The move release stages the passkey identity's state directory beside
// this one, renames this one to an archive and renames the staged one into its place, and the
// passkey identity takes in what the move left for it when its daemon starts. A machine that takes
// this release between those steps finishes them here, so that it never makes a fresh identity in
// place of the staged one and never loses the rooms the move invited it into.

// movingSuffix names the directory beside the state directory that holds the new one,
// complete, until the move finishes.
const movingSuffix = ".moving"

// movingPath is the directory the new identity is staged in, beside home.
func movingPath(home string) string { return home + movingSuffix }

// moveRename renames one whole directory; a test replaces it to fail at a step.
var moveRename = os.Rename

// resumeMove finishes a move that stopped between its two renames, which leaves no state
// directory and a complete new one beside it, by putting the new one in place. Anything
// that reads the state directory calls it first, so that nothing makes a fresh one in the
// meantime.
func resumeMove(home string) {
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		return
	}
	if _, err := os.Stat(movingPath(home)); err != nil {
		return
	}
	if err := moveRename(movingPath(home), home); err != nil {
		log.Printf("move: the new identity beside %s could not be put in place: %v", home, err)
	}
}

// movedFrom is the identity the new one moved from, which the new identity takes as a
// verified colleague: both were on this machine, so no key was substituted between
// them, and the old identity's turns in the rooms are shown and given to the assistant
// as a verified colleague's. Name is the label the user gave the earlier identity on the
// move's page, with the user present (D-313, a colleague has a name only when the user
// gives one).
type movedFrom struct {
	User string `json:"user"`
	Name string `json:"name"`
}

// movedRoom is a room the new identity is invited into, for it to join after the move.
type movedRoom struct {
	RoomID   string `json:"roomId"`
	RoomName string `json:"roomName"`
	ShowOnly bool   `json:"showOnly,omitempty"`
}

// importMoved takes in the records and rooms a move left for the new identity, once, at
// the daemon's start: the new identity's own certificates, and each room it was invited
// into, which it syncs from the room's guests once they have verified it.
func (d *Daemon) importMoved() {
	home := d.homeDirectory()
	recPath, roomsPath := filepath.Join(home, "records.json"), filepath.Join(home, "rooms.json")
	if raw, err := os.ReadFile(recPath); err == nil && d.id.HasUser() {
		var recs []selfRecord
		if json.Unmarshal(raw, &recs) == nil {
			for _, r := range recs {
				if _, _, err := d.members.PutIdentityRecord(r.Kind, d.id.User, r.Body); err != nil {
					log.Printf("move: a record of the new identity was not kept: %v", err)
				}
			}
			d.members.markKeyNotice(d.id.User, d.id.Chain.Shared.Hash(), "made")
		}
		_ = os.Remove(recPath)
	}
	fromPath := filepath.Join(home, "moved-from.json")
	if raw, err := os.ReadFile(fromPath); err == nil {
		var f movedFrom
		if json.Unmarshal(raw, &f) == nil && CheckUserID(f.User) == nil {
			if err := d.members.Allow(f.User, sanitizeName(f.Name)); err != nil {
				log.Printf("move: the identity moved from was not recorded: %v", err)
			} else if err := d.members.MarkVerified(f.User); err != nil {
				log.Printf("move: the identity moved from was not verified: %v", err)
			}
		}
		_ = os.Remove(fromPath)
	}
	if raw, err := os.ReadFile(roomsPath); err == nil {
		var rooms []movedRoom
		if json.Unmarshal(raw, &rooms) == nil {
			for _, r := range rooms {
				if err := d.members.RecordRoom(r.RoomID, r.RoomName, r.ShowOnly); err != nil {
					log.Printf("move: room %s was not recorded: %v", r.RoomName, err)
				}
			}
		}
		_ = os.Remove(roomsPath)
	}
}
