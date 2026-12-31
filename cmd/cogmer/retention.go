package main

import (
	"database/sql"
	"fmt"
	"log"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// A daemon whose operator's configuration file sets a retention keeps of each room only its
// newest turns up to that many bytes (D-364, a daemon keeps of each room only the newest
// history its operator's configuration file allows). Each pass deletes, for each signer, the
// turns up to a sequence, and records that sequence, which then counts as held, so that sync
// never asks for a deleted turn again. Changes to the guest list are never deleted.

// retentionSchema is the tables retention keeps in each room's database. A store made before
// them gains them, empty, when it opens.
const retentionSchema = `
-- For each signer of the room, the sequence through which this machine deleted the signer's
-- turns, which counts as held.
CREATE TABLE IF NOT EXISTS dropped_turns (
  room_id TEXT NOT NULL,
  signer  TEXT NOT NULL,
  through INTEGER NOT NULL,
  PRIMARY KEY (room_id, signer)
);
-- For each machine that polled the room since this machine deleted turns, whether its last
-- poll said it holds every turn deleted here, which the page names.
CREATE TABLE IF NOT EXISTS dropped_holders (
  room_id TEXT NOT NULL,
  machine TEXT NOT NULL,
  user    TEXT NOT NULL,
  holds   INTEGER NOT NULL,
  PRIMARY KEY (room_id, machine)
);`

// turnTypesSQL is the event types of a room's turns and the images shown after them.
var turnTypesSQL = fmt.Sprintf("('%s','%s','%s')", EventUserPrompt, EventAssistantMessage, EventUserImage)

func isTurnType(t string) bool {
	return t == EventUserPrompt || t == EventAssistantMessage || t == EventUserImage
}

// isKnownEventType reports whether this build knows what an event of type t means. An event of any
// other type is a later release's, signed and verified as every event is: it is stored, passed on,
// withheld from a newcomer to an enclave and deleted by a retention as a turn is, and it is never
// shown, counted among a colleague's turns or given to an assistant, since this build cannot say
// what it means (D-513, an event of a type a
// machine does not know is kept and passed on, and never shown or given to an assistant).
// TestAnEventOfATypeThisBuildDoesNotKnowIsKeptAndPassedOnAndNeverShownOrGiven holds it.
func isKnownEventType(t string) bool {
	return isTurnType(t) || isStructureEventType(t) || t == EventSessionLeft
}

// retainedSQL is the condition on an event's type for the events a retention counts and deletes:
// every event that is not a change to the room's structure, which is kept since the guest list and
// the cutoffs are computed from it. An event of a type this build does not know is counted and
// deleted as a turn is, since it is kept as a turn is and may hold what a retention bounds (D-513,
// an event of a type a machine does not know is kept and passed on).
// TestARetentionDeletesAnEventOfATypeThisBuildDoesNotKnowAsATurn holds it.
var retainedSQL = `event_type NOT IN ` + structureTypesSQL

// isRetainedType is retainedSQL for one event's type.
func isRetainedType(t string) bool { return !isStructureEventType(t) }

// sizeOf is the bytes a stored turn's row counts for against the bound: its text, its metadata
// and its signer's certificate chain, which Insert records. windowCuts adds the images the turn names.
const sizeOf = `size`

// Dropped is, for each signer of room, the sequence through which this machine deleted its
// turns.
func (s *Store) Dropped(room string) (map[string]int64, error) {
	rows, err := s.db.Query(`SELECT signer, through FROM dropped_turns WHERE room_id = ?`, room)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var k string
		var n int64
		if err := rows.Scan(&k, &n); err != nil {
			return nil, err
		}
		out[k] = n
	}
	return out, rows.Err()
}

// windowCuts is, for each signer of room, the highest sequence of the signer's turns that falls
// outside the newest bound bytes of the room's turns, in the order the room lists them, for each
// signer that has one. The newest turn is always inside. A turn also counts the size of each image
// it names that a machine stores, as its signed metadata gives it, once for the newest turn that
// names the image, whether or not the file has arrived, so that the machine that asks and the
// machine that answers cut the same turns, and a cut does not move as images arrive. A row that
// holds only a turn's outline counts for nothing, since a retention bounds the text a machine
// holds (D-442, every non-cloud machine of a user holds the structure of the user's ordinary
// rooms).
func (s *Store) windowCuts(room string, bound int64) (map[string]int64, error) {
	rows, err := s.db.Query(`SELECT timestamp, `+sizeOf+`, CASE WHEN metadata LIKE '%"images"%' THEN metadata END
		FROM events INDEXED BY idx_events_room_time WHERE room_id = ? AND `+retainedSQL+`
		AND content IS NOT NULL ORDER BY timestamp DESC`, room)
	if err != nil {
		return nil, err
	}
	var total int64
	var cut string
	kept := 0
	counted := map[string]bool{}
	for rows.Next() {
		var ts string
		var n int64
		var meta sql.NullString
		if err := rows.Scan(&ts, &n, &meta); err != nil {
			rows.Close()
			return nil, err
		}
		for _, ref := range imageRefs([]byte(meta.String)) {
			if ref.stored() && !counted[ref.SHA256] {
				counted[ref.SHA256] = true
				n += ref.Size
			}
		}
		total += n
		if total > bound && kept > 0 {
			cut = ts
			break
		}
		kept++
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if cut == "" {
		return nil, nil
	}
	signers, err := s.signers(room)
	if err != nil {
		return nil, err
	}
	// A signer numbers its events in the order it writes them, so the last of its events
	// written at or before the cut is where its turns outside the window end.
	out := map[string]int64{}
	for _, k := range signers {
		var seq int64
		err := s.db.QueryRow(`SELECT peer_sequence FROM events WHERE room_id = ? AND signer = ? AND timestamp <= ?
			ORDER BY timestamp DESC, peer_sequence DESC LIMIT 1`, room, k, cut).Scan(&seq)
		if err == sql.ErrNoRows {
			continue
		}
		if err != nil {
			return nil, err
		}
		out[k] = seq
	}
	return out, nil
}

// RecordDropped records that this machine holds none of each signer's turns through the
// sequence given and never will, and deletes any it holds whole. A row that holds only a turn's
// outline is left as it is, and a signer's mark stops below its lowest such row, so that no
// row that lacks its text lies under a mark that says the turn will never be held (D-442, every non-cloud machine of a user holds the structure of the user's ordinary rooms).
func (s *Store) RecordDropped(room string, cuts map[string]int64) (int, error) {
	if len(cuts) == 0 {
		return 0, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	deleted := 0
	for k, through := range cuts {
		var outline sql.NullInt64
		if err := tx.QueryRow(`SELECT MIN(peer_sequence) FROM events WHERE room_id = ? AND signer = ? AND content IS NULL`,
			room, k).Scan(&outline); err != nil {
			return 0, err
		}
		if outline.Valid && outline.Int64 <= through {
			through = outline.Int64 - 1
		}
		if through <= 0 {
			continue
		}
		res, err := tx.Exec(`DELETE FROM events WHERE room_id = ? AND signer = ? AND peer_sequence <= ?
			AND `+retainedSQL+` AND content IS NOT NULL`, room, k, through)
		if err != nil {
			return 0, err
		}
		n, _ := res.RowsAffected()
		deleted += int(n)
		if _, err := tx.Exec(`DELETE FROM image_names WHERE signer = ? AND peer_sequence <= ? AND NOT EXISTS
			(SELECT 1 FROM events WHERE events.signer = image_names.signer AND events.peer_sequence = image_names.peer_sequence)`,
			k, through); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(`INSERT INTO dropped_turns (room_id, signer, through) VALUES (?,?,?)
			ON CONFLICT(room_id, signer) DO UPDATE SET through = MAX(through, excluded.through)`, room, k, through); err != nil {
			return 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if deleted > 0 {
		if err := s.dropUnnamedImages(); err != nil {
			log.Printf("retention: could not delete the images no kept turn names: %v", err)
		}
	}
	return deleted, nil
}

// Prune deletes the turns of room outside its newest bound bytes, and says how many it deleted.
func (s *Store) Prune(room string, bound int64) (int, error) {
	cuts, err := s.windowCuts(room, bound)
	if err != nil {
		return 0, err
	}
	return s.RecordDropped(room, cuts)
}

// dropUnnamedImages deletes each image that no event the room still holds names, with its file.
func (s *Store) dropUnnamedImages() error {
	rows, err := s.db.Query(`SELECT metadata FROM events WHERE metadata LIKE '%"images"%'`)
	if err != nil {
		return err
	}
	named := map[string]bool{}
	for rows.Next() {
		var meta sql.NullString
		if err := rows.Scan(&meta); err != nil {
			rows.Close()
			return err
		}
		for _, r := range imageRefs([]byte(meta.String)) {
			named[r.SHA256] = true
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	held, err := s.ImageRows()
	if err != nil {
		return err
	}
	for sha := range held {
		if named[sha] {
			continue
		}
		if _, err := s.db.Exec(`DELETE FROM images WHERE sha256 = ?`, sha); err != nil {
			return err
		}
		if path, err := s.imagePath(sha); err == nil {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				log.Printf("retention: could not delete image %.12s: %v", sha, err)
			}
		}
	}
	return nil
}

// SetDroppedHolder records whether a machine's last poll said it holds every turn this machine
// deleted from room.
func (s *Store) SetDroppedHolder(room, machine, user string, holds bool) error {
	_, err := s.db.Exec(`INSERT INTO dropped_holders (room_id, machine, user, holds) VALUES (?,?,?,?)
		ON CONFLICT(room_id, machine) DO UPDATE SET user = excluded.user, holds = excluded.holds`,
		room, machine, user, boolInt(holds))
	return err
}

// droppedHolders is, by machine, the user of each machine whose last poll said it holds every
// turn this machine deleted from room.
func (s *Store) droppedHolders(room string) (map[string]string, error) {
	rows, err := s.db.Query(`SELECT machine, user FROM dropped_holders WHERE room_id = ? AND holds = 1`, room)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var m, u string
		if err := rows.Scan(&m, &u); err != nil {
			return nil, err
		}
		out[m] = u
	}
	return out, rows.Err()
}

// retentionState is what the daemon knows of its own retention between passes.
type retentionState struct {
	mu sync.Mutex
	// text is the retention the last pass read, as the file wrote it, or "" for none.
	text string
	// bytes is that retention in bytes, or 0 for none.
	bytes int64
	// peerDropped is, by address and room, what each peer's last answer said it deleted.
	peerDropped map[string]map[string]int64
	// holders is what each machine's last poll said, by room and machine, so that a poll
	// that says what the last one said writes nothing.
	holders map[string]bool
}

// retentionEvery is how often the daemon reads the operator's configuration file and deletes
// the turns past its retention.
var retentionEvery = 10 * time.Minute

// RunRetention applies the operator's retention at each interval, after the pass the daemon
// makes as it starts.
func (d *Daemon) RunRetention(every time.Duration) {
	for {
		time.Sleep(every)
		d.retainPass()
	}
}

// retainPass reads the operator's configuration file and deletes, in every room, the turns past
// the retention it sets, if it sets one.
func (d *Daemon) retainPass() {
	cfg := d.operatorConfig()
	d.retention.mu.Lock()
	d.retention.text, d.retention.bytes = cfg.RetentionText, cfg.Retention
	d.retention.mu.Unlock()
	if cfg.Retention <= 0 {
		return
	}
	rooms, err := d.members.Rooms()
	if err != nil {
		log.Printf("retention: could not list the rooms: %v", err)
		return
	}
	for _, r := range rooms {
		store, err := d.storeFor(r.RoomID)
		if err != nil {
			continue
		}
		d.mu.Lock()
		n, err := store.Prune(r.RoomID, cfg.Retention)
		d.mu.Unlock()
		if err != nil {
			log.Printf("retention: could not delete the earlier turns of %s: %v", r.RoomName, err)
			continue
		}
		if n > 0 {
			log.Printf("retention: deleted %d earlier turn(s) of %s, which keeps its newest %s", n, r.RoomName, cfg.RetentionText)
			d.notify()
		}
	}
}

// retentionBytes is the retention the last pass read, or 0.
func (d *Daemon) retentionBytes() int64 {
	d.retention.mu.Lock()
	defer d.retention.mu.Unlock()
	return d.retention.bytes
}

// skipFor is what a request to addr for room names as the run this machine holds past what
// that peer deleted, for each signer whose turns the peer deleted beyond what this machine
// holds from the start, so that the peer sends only what follows that run.
func (d *Daemon) skipFor(store *Store, addr, room string, have map[string]int64) (map[string]int64, error) {
	d.retention.mu.Lock()
	dropped := d.retention.peerDropped[addr+"\x00"+room]
	d.retention.mu.Unlock()
	var out map[string]int64
	for k, p := range dropped {
		if have[k] >= p {
			continue
		}
		run, err := store.runFrom(room, k, p, heldWhole)
		if err != nil {
			return nil, err
		}
		if out == nil {
			out = map[string]int64{}
		}
		out[k] = run
	}
	return out, nil
}

// notePeerDropped keeps what a peer's answer said it deleted from room.
func (d *Daemon) notePeerDropped(addr, room string, dropped map[string]int64) {
	d.retention.mu.Lock()
	defer d.retention.mu.Unlock()
	if d.retention.peerDropped == nil {
		d.retention.peerDropped = map[string]map[string]int64{}
	}
	if len(dropped) == 0 {
		delete(d.retention.peerDropped, addr+"\x00"+room)
		return
	}
	d.retention.peerDropped[addr+"\x00"+room] = dropped
}

// noteDroppedHolder records whether a machine that polled room holds every turn this machine
// deleted from it, as have says, when this machine deleted any.
func (d *Daemon) noteDroppedHolder(store *Store, room, machine, user string, have, dropped map[string]int64) {
	if len(dropped) == 0 || machine == "" {
		return
	}
	holds := true
	for k, through := range dropped {
		if have[k] < through {
			holds = false
			break
		}
	}
	key := room + "\x00" + machine
	d.retention.mu.Lock()
	last, seen := d.retention.holders[key]
	d.retention.mu.Unlock()
	if seen && last == holds {
		return
	}
	if err := store.SetDroppedHolder(room, machine, user, holds); err != nil {
		log.Printf("retention: could not record what %s holds: %v", PeerName(machine), err)
		return
	}
	d.retention.mu.Lock()
	if d.retention.holders == nil {
		d.retention.holders = map[string]bool{}
	}
	d.retention.holders[key] = holds
	d.retention.mu.Unlock()
}

// keptView tells the page about the turns before the oldest this machine holds: that this
// machine deleted them, under what retention, and which colleagues' machines said they hold
// them, or that some have not reached this machine.
type keptView struct {
	// Retention is the retention this machine keeps, as the operator's file wrote it.
	Retention string `json:"retention,omitempty"`
	// Dropped says this machine deleted earlier turns of the room.
	Dropped bool `json:"dropped,omitempty"`
	// HeldBy is the users whose machines said at their last poll that they hold every turn
	// this machine deleted.
	HeldBy []string `json:"heldBy,omitempty"`
	// Missing says earlier turns of the room, which this machine did not delete, have not
	// reached it.
	Missing bool `json:"missing,omitempty"`
}

// keptText is what a page or an export says of the turns before the oldest this machine holds,
// or "" when it holds every one. The page writes the same sentences in ui.html.
func keptText(st uiState) string {
	k := st.Kept
	if k == nil {
		return ""
	}
	if !k.Dropped {
		return "Earlier turns of this room have not reached this machine."
	}
	retention := k.Retention
	if retention == "" {
		retention = "part"
	}
	t := "Earlier turns of this room are not kept on this machine, which keeps the newest " + retention + " of each room. "
	if len(k.HeldBy) == 0 {
		return t + "No machine that has asked this one for the room says it holds them."
	}
	names := map[string]string{}
	for _, g := range st.Guests {
		names[g.PeerID] = g.Name
	}
	var who []string
	for _, u := range k.HeldBy {
		switch {
		case u == st.SelfPeerID:
			who = append(who, "another machine of yours")
		case names[u] != "":
			who = append(who, names[u])
		default:
			who = append(who, "a colleague")
		}
	}
	return t + "They are held by the machines of: " + strings.Join(who, ", ") + "."
}

// keptFor is what the page is told of the turns before the oldest this machine holds of room,
// or nil when it holds every one.
func (d *Daemon) keptFor(store *Store, room string) *keptView {
	dropped, err := store.Dropped(room)
	if err != nil {
		return nil
	}
	v := &keptView{}
	if len(dropped) > 0 {
		v.Dropped = true
		d.retention.mu.Lock()
		v.Retention = d.retention.text
		d.retention.mu.Unlock()
		holders, _ := store.droppedHolders(room)
		users := map[string]bool{}
		for _, u := range holders {
			if u == d.id.Peer() || d.members.IsGuest(room, u) {
				users[u] = true
			}
		}
		for u := range users {
			v.HeldBy = append(v.HeldBy, u)
		}
		sort.Strings(v.HeldBy)
	}
	if missing, err := store.lacksEarlier(room); err == nil && missing {
		v.Missing = true
	}
	if !v.Dropped && !v.Missing {
		return nil
	}
	return v
}

// lacksEarlier says whether, for some signer, this machine holds a turn of the signer and not
// every sequence before its oldest, counting a deleted, refused or quarantined one as held.
func (s *Store) lacksEarlier(room string) (bool, error) {
	have, err := s.SyncState(room)
	if err != nil {
		return false, err
	}
	rows, err := s.db.Query(`SELECT signer, MIN(peer_sequence) FROM events WHERE room_id = ? AND `+retainedSQL+` GROUP BY signer`, room)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var low int64
		if err := rows.Scan(&k, &low); err != nil {
			return false, err
		}
		if have[k] < low-1 {
			return true, nil
		}
	}
	return false, rows.Err()
}
