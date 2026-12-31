package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"sync"
	"time"
)

// A hosted machine keeps a file in its state directory that says only whether any
// machine lacks something this one holds: an event of a room, judged from what each
// machine's last poll of the room said it held, or a removal or a pushed cutoff not yet
// acknowledged (D-225, a machine sends each removal to every colleague it knows until each
// acknowledges; D-444, each machine of the user that finds no cutoff following from a removal
// notice in a room whose structure it holds posts one). What starts and stops hosted machines
// reads it when the machine stops, so that a machine that owes something is woken by a
// poll that would otherwise find it asleep. A file that is missing or unreadable counts
// as owing (D-351, a hosted machine keeps a file that says whether any machine lacks
// what it holds).

// owedFile is the file's name in the state directory.
const owedFile = "owed"

// The file holds one of these, and anything else counts as owing.
var (
	owedYes = []byte("1\n")
	owedNo  = []byte("0\n")
)

// owedPushFor is how long after it was first owed a removal or a pushed cutoff counts
// as owed here. Attempts are made only while the machine runs, so a record owed to a
// target that never answers, such as a cloud session that has ended, would otherwise
// keep a machine that is mostly stopped owing for much longer than the week of attempts
// that bound a record under D-268 (a record is owed to no removed machine and for a bounded run
// of failed attempts).
const owedPushFor = 7 * 24 * time.Hour

// owedSettle is how long a change waits before the answer is judged again, so that a
// burst of polls and stored events costs one judgment.
const owedSettle = 500 * time.Millisecond

type owedState struct {
	once sync.Once
	poke chan struct{}
	// writing is held while the answer is judged and written, so that the write before
	// the daemon stops and one a change asked for do not interleave.
	writing sync.Mutex
	// last is what each machine's last poll of each room said it held, as written, so
	// that a poll that says what the one before it said writes nothing.
	mu   sync.Mutex
	last map[string][]byte
}

// readOwed says whether the file at path says that the machine owes something. A file
// that is missing, unreadable or holds anything but the answer "no" says it does.
func readOwed(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return true
	}
	return !bytes.Equal(b, owedNo)
}

// keepsOwed says whether this daemon keeps the file, which only a hosted machine does,
// one whose chain carries its operator's certificates, since only what stops a hosted
// machine reads it (D-357, a hosted machine is marked by a certificate from its
// operator's key, carried in its chain with the operator's certificate).
func (d *Daemon) keepsOwed() bool {
	id := d.id
	return id != nil && id.Chain != nil && id.Chain.Hosting != nil
}

// owedChanged asks for the answer to be judged again, and written when it differs from
// what the file says.
func (d *Daemon) owedChanged() {
	if !d.keepsOwed() {
		return
	}
	o := &d.owed
	o.once.Do(func() {
		o.poke = make(chan struct{}, 1)
		go func() {
			for range o.poke {
				time.Sleep(owedSettle)
				d.writeOwed(false)
			}
		}()
	})
	select {
	case o.poke <- struct{}{}:
	default:
	}
}

// writeOwed judges whether this machine owes anything and writes the answer when the
// file says otherwise, or always when force is set, as before the daemon stops. The
// file is replaced whole, so a reader finds the old answer or the new one.
func (d *Daemon) writeOwed(force bool) {
	d.owed.writing.Lock()
	defer d.owed.writing.Unlock()
	path := filepath.Join(d.homeDirectory(), owedFile)
	owes := d.owesAnything()
	if !force && readOwed(path) == owes {
		return
	}
	body := owedNo
	if owes {
		body = owedYes
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, body, 0o600); err != nil {
		log.Printf("owed: could not write %s: %v", path, err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		log.Printf("owed: could not write %s: %v", path, err)
	}
}

// writeOwedAtStop writes the answer whatever the file says, on a hosted machine, which
// the daemon does as it stops so that what stops the machine reads a current answer.
func (d *Daemon) writeOwedAtStop() {
	if d.keepsOwed() {
		d.writeOwed(true)
	}
}

// notePolledHeld records what a machine's poll of a room said it held, and whether it asked
// for outlines, and asks for the answer to be judged again when that differs from its last
// poll. A machine that is not hosted records it only in a room it keeps as the default with no
// session, and only for the user's default machine, whose polls say when the room is held there
// (handOverIfHeld; D-443, the user's first machine is their default machine until the user
// designates another).
func (d *Daemon) notePolledHeld(store *Store, room Room, machine, user string, have map[string]int64, outlines bool) {
	if machine == "" {
		return
	}
	if !d.keepsOwed() && (!room.kept() || d.id == nil || !d.id.HasUser() || user != d.id.User || machine != d.members.defaultMachine(user)) {
		return
	}
	roomID := room.RoomID
	key := roomID + "\x00" + machine
	enc, _ := json.Marshal(have) // a map encodes with its keys in order
	if outlines {
		enc = append(enc, 'o')
	}
	o := &d.owed
	o.mu.Lock()
	same := bytes.Equal(o.last[key], enc)
	o.mu.Unlock()
	if same {
		return
	}
	if err := store.SetPolledHeld(roomID, machine, user, have, outlines); err != nil {
		log.Printf("owed: could not record what %s holds: %v", PeerName(machine), err)
		return
	}
	o.mu.Lock()
	if o.last == nil {
		o.last = map[string][]byte{}
	}
	o.last[key] = enc
	o.mu.Unlock()
	d.owedChanged()
}

// defaultHeld is what the user's default machine's last poll of a room said it held, and whether
// it asked for outlines, as notePolledHeld recorded it, and false when it recorded no poll of the
// default's.
func (d *Daemon) defaultHeld(store *Store, roomID string) (map[string]int64, bool, bool) {
	if d.id == nil || !d.id.HasUser() {
		return nil, false, false
	}
	def := d.members.defaultMachine(d.id.User)
	rows, err := store.PolledHeld(roomID)
	if def == "" || err != nil {
		return nil, false, false
	}
	have, outlines, found := map[string]int64{}, false, false
	for _, h := range rows {
		if h.Machine != def || h.User != d.id.User {
			continue
		}
		found, outlines = true, h.Outlines
		if h.Signer != "" {
			have[h.Signer] = h.Through
		}
	}
	return have, outlines, found
}

// owesAnything says whether any machine lacks something this machine holds. An offer owed to a
// colleague counts until a machine of theirs takes it or the invitation's time ends. A record
// owed to a target that has not acknowledged it counts until D-268 (a record is owed to no removed machine and for a bounded run of failed attempts) ends it, or a week
// after it was first owed, whichever is sooner. An event
// counts when this machine holds and serves the next event of a signer after what
// every machine of a user that has polled the room said it held, since one machine of
// a user holding an event passes it to the user's others. A user no longer admitted to
// the room and a removed machine count for nothing.
//
// A machine that asked for a room's outlines, and every machine that polls a room this
// machine holds only for its structure, is owed only the room's changes to the guest list and
// its cutoffs, never a turn or its outline, so that the machines that hold a room's structure
// never keep a hosted machine running (D-442, every non-cloud machine of a user holds the
// structure of the user's ordinary rooms). What such a machine holds says nothing of the
// turns a machine of the same user that holds them lacks.
func (d *Daemon) owesAnything() bool {
	var one int
	err := d.members.db.QueryRow(`SELECT 1 FROM identity_push WHERE acked_at IS NULL AND attempts < ?
		AND (queued_at IS NULL OR queued_at > ?) LIMIT 1`,
		pushAttemptLimit, time.Now().Add(-owedPushFor).UTC().Format(time.RFC3339)).Scan(&one)
	if err == nil {
		return true
	}
	if err != sql.ErrNoRows {
		return true
	}
	if d.members.anyOfferOwed(time.Now()) {
		return true
	}
	rooms, err := d.heldRooms()
	if err != nil {
		return true
	}
	for _, r := range rooms {
		if d.expelledFrom(r.RoomID) {
			continue
		}
		store, err := d.storeFor(r.RoomID)
		if err != nil {
			return true
		}
		held, err := store.PolledHeld(r.RoomID)
		if err != nil {
			return true
		}
		if !r.heldForStructure() {
			whole := slices.DeleteFunc(slices.Clone(held), func(h polledHeld) bool { return h.Outlines })
			for _, have := range d.heldByUser(r.RoomID, whole) {
				if owes, err := d.lacksNext(store, r.RoomID, have); err != nil || owes {
					return true
				}
			}
		}
		for _, have := range d.heldByUser(r.RoomID, held) {
			if owes, err := d.lacksStructure(store, r.RoomID, have); err != nil || owes {
				return true
			}
		}
	}
	return false
}

// lacksStructure says whether this machine holds and serves, for any signer, a change to the
// guest list or a cutoff past what have says is held, and every event of the signer between
// them, which a poll then brings: whole, or as outlines to a machine that holds the room's
// structure.
func (d *Daemon) lacksStructure(store *Store, roomID string, have map[string]int64) (bool, error) {
	evs, err := store.EventsSince(roomID, have)
	if err != nil {
		return false, err
	}
	runs := map[string]int64{}
	for _, e := range d.onlyServed(roomID, evs) {
		if !isStructureEventType(e.EventType) {
			continue
		}
		k := e.signerKey()
		run, ok := runs[k]
		if !ok {
			if run, err = store.runFrom(roomID, k, have[k], heldOutlines); err != nil {
				return false, err
			}
			runs[k] = run
		}
		if e.PeerSequence <= run {
			return true, nil
		}
	}
	return false, nil
}

// heldByUser joins what the machines of each user said they held, signer by signer,
// leaving out a removed machine and a user the room does not admit.
func (d *Daemon) heldByUser(roomID string, held []polledHeld) map[string]map[string]int64 {
	out := map[string]map[string]int64{}
	states := map[string]*UserState{}
	for _, h := range held {
		if h.User != d.id.User && !d.members.IsGuest(roomID, h.User) {
			continue
		}
		st, ok := states[h.User]
		if !ok {
			st = d.members.UserState(h.User, nil)
			states[h.User] = st
		}
		if ms, ok := st.Machines[h.Machine]; ok && ms.Removed {
			continue
		}
		have := out[h.User]
		if have == nil {
			have = map[string]int64{}
			out[h.User] = have
		}
		if h.Signer != "" && h.Through > have[h.Signer] {
			have[h.Signer] = h.Through
		}
	}
	return out
}

// lacksNext says whether this machine holds and serves, for any signer, the event that
// follows what have says is held. An event past a gap that this machine also lacks is
// not counted, since the machine that has it cannot take it into its run from here.
func (d *Daemon) lacksNext(store *Store, roomID string, have map[string]int64) (bool, error) {
	evs, err := store.EventsSince(roomID, have)
	if err != nil {
		return false, err
	}
	for _, e := range d.onlyServed(roomID, evs) {
		// A row held only as an outline is served to no machine that takes events whole.
		if e.Outline {
			continue
		}
		if e.PeerSequence == have[e.signerKey()]+1 {
			return true, nil
		}
	}
	return false, nil
}

type polledHeld struct {
	Machine, User, Signer string
	Through               int64
	// Outlines says the machine asked for the room's outlines.
	Outlines bool
}

// SetPolledHeld replaces what a machine's last poll of a room said it held, and whether it
// asked for outlines.
func (s *Store) SetPolledHeld(roomID, machine, user string, have map[string]int64, outlines bool) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM polled_held WHERE room_id = ? AND machine = ?`, roomID, machine); err != nil {
		return err
	}
	signers := make([]string, 0, len(have))
	for k := range have {
		signers = append(signers, k)
	}
	sort.Strings(signers)
	for _, k := range append([]string{""}, signers...) {
		if _, err := tx.Exec(`INSERT INTO polled_held (room_id, machine, user, signer, through, outlines) VALUES (?,?,?,?,?,?)`,
			roomID, machine, user, k, have[k], boolInt(outlines)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// PolledHeld is every row of what machines' last polls of a room said they held.
func (s *Store) PolledHeld(roomID string) ([]polledHeld, error) {
	rows, err := s.db.Query(`SELECT machine, user, signer, through, outlines FROM polled_held WHERE room_id = ?`, roomID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []polledHeld
	for rows.Next() {
		var h polledHeld
		if err := rows.Scan(&h.Machine, &h.User, &h.Signer, &h.Through, &h.Outlines); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}
