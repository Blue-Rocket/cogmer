package main

import (
	"log"
)

// --- handing the default's rooms to a new default ---
//
// When the user designates another default, the machine that kept a room as the default, with no
// session there, keeps it until the new default has said it holds the room's turns, and then holds
// it only for its structure, so that no room is held by none of the user's machines in between and
// a room's conversation does not stay on a computer the user chose to stop holding it (D-443, the
// user's first machine is their default machine until the user designates another). The new
// default says what it holds in its polls of this machine, which keeps what the default's last poll
// of each room said it held as a hosted machine keeps every machine's (D-351, a hosted machine
// keeps a file that says whether any machine lacks what it holds). A room a session joined here is
// never kept, so a hand-over leaves it as it is (D-449, a machine whose last session leaves a room
// keeps its turns). A machine that took itself for the default under a designation that lost to
// one made at the same time holds kept rooms it is not the default for, and hands them over the
// same way.

// handOverIfHeld holds a room this machine keeps, and is not the default for, only for its
// structure once the user's default machine, polling it whole, has said it holds every turn this
// machine holds and serves there. machine is the machine that polled, and held and outlines are
// what its poll said, as notePolledHeld recorded them.
func (d *Daemon) handOverIfHeld(store *Store, room Room, machine, user string, held map[string]int64, outlines bool) {
	id := d.id
	if !room.kept() || outlines || id == nil || !id.HasUser() || user != id.User || machine == id.PeerID {
		return
	}
	def := d.members.defaultMachine(id.User)
	if def == id.PeerID || def != machine {
		return
	}
	evs, err := store.EventsSince(room.RoomID, held)
	if err != nil {
		log.Printf("default: could not read what %s lacks of %s: %v", PeerName(machine), room.RoomName, err)
		return
	}
	for _, e := range d.onlyServed(room.RoomID, evs) {
		if !e.Outline {
			return
		}
	}
	if err := d.dropKeptTurns(store, room); err != nil {
		log.Printf("default: %s was not handed to %s: %v", room.RoomName, PeerName(machine), err)
		return
	}
	log.Printf("default: %s holds the turns of %s, which this machine now holds only for its structure", PeerName(machine), room.RoomName)
}

// dropKeptTurns makes a room this machine keeps one it holds only for its structure: every event
// but the room's changes to its guest list and its cutoffs keeps its outline and loses its text and
// metadata, and the images no event names any longer are deleted with their files (D-442, every
// non-cloud machine of a user holds the structure of the user's ordinary rooms, and a room's turns
// are held where a session joined it and on the default machine). The room's state changes first,
// and only from kept, so that a session that joined the room meanwhile keeps it, and a session that
// joins it after fetches its turns again from their outlines as any structure holder's does.
func (d *Daemon) dropKeptTurns(store *Store, room Room) error {
	changed, err := d.members.structureFromKept(room.RoomID)
	if err != nil || !changed {
		return err
	}
	d.mu.Lock()
	err = store.dropText(room.RoomID)
	d.mu.Unlock()
	if err != nil {
		return err
	}
	if err := store.dropUnnamedImages(); err != nil {
		log.Printf("default: could not delete the images of %s: %v", room.RoomName, err)
	}
	return nil
}

// structureFromKept holds a room this machine keeps as the default only for its structure, and
// says whether it was kept.
func (m *Membership) structureFromKept(roomID string) (bool, error) {
	res, err := m.db.Exec(`UPDATE rooms SET state = ? WHERE room_id = ? AND state = ?`, roomStructure, roomID, roomKept)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

// dropText keeps of every event of room but its changes to the guest list and its cutoffs only the
// outline, and forgets the runs a poll read as held with their text, so that a session that joins
// the room later asks for those events whole.
func (s *Store) dropText(room string) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`UPDATE events SET content = NULL, metadata = NULL WHERE room_id = ? AND content IS NOT NULL
		AND event_type NOT IN `+structureTypesSQL, room); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM held_runs WHERE room_id = ?`, room); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM image_names WHERE NOT EXISTS (SELECT 1 FROM events WHERE events.signer = image_names.signer
		AND events.peer_sequence = image_names.peer_sequence AND events.content IS NOT NULL)`); err != nil {
		return err
	}
	return tx.Commit()
}
