package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
)

// --- a removed machine's cutoff, as an event of each room ---
//
// A removal notice names no room and no cutoff. In each room where the removed key signed an
// event, the last of its events that counts is named by a cutoff, an event of the room's structure
// that names the removed key, the notice it follows from and a sequence of the key's in the room,
// so that a colleague learns of the cutoffs of the rooms they are in and of no other (D-220, a
// removal is a notice, and each room's cutoff is an event the user's machines post). A cutoff is
// signed for the user by one of the user's machines, synchronized and relayed like a change to the
// guest list, and never given to an assistant.
//
// Each of the user's machines that is not a cloud session posts a cutoff for each notice that is
// not a retirement, in each room whose structure it holds where the removed key signed an event and
// no cutoff following from that notice counts yet, with no machine told to post it (D-444, each
// machine of the user that finds no cutoff following from a removal notice in a room whose
// structure it holds posts one). For a retirement, each such machine posts a cutoff of its own in
// every room whose structure it holds, at the last of the old key's events it holds there, once it
// has exchanged the room with a peer since it held the retirement, and the highest of these counts
// (D-367, a machine restored from a copy taken while it ran is given a new key, and its old key is
// retired). A machine holds a room's structure when a session there joined the
// room or it holds the room only for its structure (D-442, every non-cloud machine of a user holds
// the structure of the user's ordinary rooms), and in a room it holds only for its structure the
// cutoff counts the removed key's turns it holds as outlines.

// EventMachineCutoff is a removed key's cutoff in a room.
const EventMachineCutoff = "MACHINE_CUTOFF"

// cutoffFormat is the version of the content a cutoff carries. Every cutoff names it, and a format
// this build does not know is not a cutoff to it, so that a later format is added beside this one.
const cutoffFormat = 1

// cutoffContent is a cutoff event's content, as JSON.
type cutoffContent struct {
	Format int `json:"format"`
	// Notice is the hash of the removal notice the cutoff follows from, in lowercase hex.
	Notice string `json:"notice"`
	// Machine is the removed key: a machine's, or a cloud task's.
	Machine string `json:"machine"`
	// Last is the last of Machine's sequences in the room that counts, 0 for none.
	Last int64 `json:"last"`
}

// isStructureEventType reports whether an event type is part of a room's structure that is not a
// turn: a change to the guest list, a vouch, an acknowledgment or a cutoff, each of which is never
// given to an assistant.
func isStructureEventType(t string) bool {
	return isGuestEventType(t) || t == EventMachineCutoff
}

// structureTypesSQL is the event types of a room's structure that are not turns.
var structureTypesSQL = fmt.Sprintf("('%s','%s','%s','%s','%s')", GuestInvite, GuestRevoke, GuestAck, GuestVouch, EventMachineCutoff)

// heldCutoff is a cutoff this machine holds, with the user whose machine posted it, which is the
// user of the key it names.
type heldCutoff struct {
	User string
	RoomCutoff
}

// cutoffEventFrom reads a stored or received event as a cutoff. It reports false for any other
// event, for one not signed for a user, for content that does not decode as a cutoff, and for a
// key's cutoff of itself, which never counts. It checks no signature: the caller stores only events
// that verified.
func cutoffEventFrom(ev Event) (heldCutoff, bool) {
	if ev.EventType != EventMachineCutoff || !ev.forUser() {
		return heldCutoff{}, false
	}
	var c cutoffContent
	dec := json.NewDecoder(bytes.NewReader([]byte(ev.Content)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil || dec.More() || c.Format != cutoffFormat || c.Last < 0 {
		return heldCutoff{}, false
	}
	b, err := hex.DecodeString(c.Notice)
	if err != nil || len(b) != 32 || c.Notice != strings.ToLower(c.Notice) {
		return heldCutoff{}, false
	}
	if _, err := PublicFromPeerID(c.Machine); err != nil || c.Machine == ev.Signer {
		return heldCutoff{}, false
	}
	out := heldCutoff{User: ev.PeerID, RoomCutoff: RoomCutoff{
		Room: ev.RoomID, Machine: c.Machine, Last: c.Last, Poster: ev.Signer, PosterSeq: ev.PeerSequence,
	}}
	copy(out.Notice[:], b)
	return out, true
}

// validStructureEvent reports whether an event of a structure type reads as its kind.
func validStructureEvent(ev Event) bool {
	if ev.EventType == EventMachineCutoff {
		_, ok := cutoffEventFrom(ev)
		return ok
	}
	_, ok := guestEventFrom(ev)
	return ok
}

// roomCutoffs is every cutoff this store holds of room. A cutoff whose machine and sequence a
// different event also arrived with counts for nobody, as a change to the guest list does.
func (s *Store) roomCutoffs(room string) ([]heldCutoff, error) {
	rows, err := s.db.Query(`SELECT `+selectCols+` FROM events WHERE room_id = ? AND event_type = ?
		AND NOT EXISTS (SELECT 1 FROM event_conflicts c
		  WHERE c.signer = events.signer AND c.peer_sequence = events.peer_sequence) `+orderBy, room, EventMachineCutoff)
	if err != nil {
		return nil, err
	}
	evs, err := scanEvents(rows)
	if err != nil {
		return nil, err
	}
	var out []heldCutoff
	for _, e := range evs {
		if c, ok := cutoffEventFrom(e); ok {
			out = append(out, c)
		}
	}
	return out, nil
}

// signedIn reports whether key signed any event this store holds of room, a change to the guest
// list included, which is when a removal of key needs a cutoff there (D-444).
func (s *Store) signedIn(room, key string) (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM (SELECT 1 FROM events WHERE room_id = ? AND signer = ? LIMIT 1)`, room, key).Scan(&n)
	return n > 0, err
}

// lastOf is the highest of key's sequences this store holds in room.
func (s *Store) lastOf(room, key string) (int64, error) {
	var n int64
	err := s.db.QueryRow(`SELECT COALESCE(MAX(peer_sequence), 0) FROM events WHERE room_id = ? AND signer = ?`, room, key).Scan(&n)
	return n, err
}

// refreshCutoffs caches the cutoffs room's store holds, which every judgement of an event reads
// through Membership.UserState, and is run whenever a cutoff is stored and when the store opens.
// The cache is never authoritative and is rebuilt from the room's events. Called with d.mu held
// when a cutoff has just been written, since it reads what the write left.
func (d *Daemon) refreshCutoffs(store *Store, roomID string) error {
	cs, err := store.roomCutoffs(roomID)
	if err != nil {
		return err
	}
	return d.members.CacheCutoffs(roomID, cs)
}

// cutoffStored caches room's cutoffs after one was stored and computes the room's guest list again,
// since a change to the list signed past its machine's cutoff counts for nobody (D-220, a removal is
// a notice, and each room's cutoff is an event the user's machines post). Called with d.mu held.
func (d *Daemon) cutoffStored(store *Store, roomID string) error {
	if err := d.refreshCutoffs(store, roomID); err != nil {
		return err
	}
	if !d.members.EventListed(roomID) {
		return nil
	}
	_, err := d.refreshGuestList(store, roomID)
	return err
}

// hasCutoff reports whether room holds a cutoff following from the notice whose hash is notice that
// counts, which is one at the cutoff the notice names in the room, when it names one, whose poster is
// one of the user's machines, counts at the cutoff's own sequence and is not a retired key with no
// cutoff of its own in the room.
func (s *UserState) hasCutoff(room string, notice [32]byte) bool {
	n := s.Removals[notice]
	for _, c := range s.Cutoffs {
		if c.Room != room || c.Notice != notice || !n.takesCutoff(room, c.Last) {
			continue
		}
		if _, ok := s.Machines[c.Poster]; ok && s.keyStanding(c.Poster, room, c.PosterSeq) == keyCounts &&
			!s.unboundedRetired(c.Poster, room, map[string]bool{}) {
			return true
		}
	}
	return false
}

// postCutoffs posts each cutoff this machine owes, and is run on the identity loop's every pass,
// which takes in each removal notice and each room this machine gains, and once a removal made on
// this machine's page is kept (D-444, each machine of the user that finds no cutoff following from
// a removal notice in a room whose structure it holds posts one). A cloud session posts none, since
// it holds no room's structure, and neither does a machine that is removed, whose cutoff would count
// only within its own. It returns how many it posted.
func (d *Daemon) postCutoffs() int {
	id := d.id
	if !id.HasUser() || id.Chain.Task != nil || d.cloud != nil {
		return 0
	}
	d.cutoffMu.Lock()
	defer d.cutoffMu.Unlock()
	st := d.members.UserState(id.User, nil)
	if !st.Current(id.PeerID) {
		return 0
	}
	var notices []Removal
	for _, r := range st.Removals {
		notices = append(notices, r)
	}
	if len(notices) == 0 {
		return 0
	}
	sort.Slice(notices, func(i, j int) bool {
		a, b := notices[i].Hash(), notices[j].Hash()
		return bytes.Compare(a[:], b[:]) < 0
	})
	rooms, err := d.heldRooms()
	if err != nil {
		return 0
	}
	posted := 0
	for _, room := range rooms {
		if g := d.guestList(room.RoomID); g != nil && !g.Admitted[id.User] {
			continue
		}
		store, err := d.storeFor(room.RoomID)
		if err != nil {
			continue
		}
		for _, n := range notices {
			h := n.Hash()
			last, post := d.cutoffOwed(store, room.RoomID, st, n, h)
			if !post {
				continue
			}
			if err := d.postCutoff(store, room, h, n.Machine, last); err != nil {
				log.Printf("identity: could not post the cutoff of %s in %s: %v", PeerName(n.Machine), room.RoomName, err)
				continue
			}
			posted++
			// The next notice is judged with this cutoff among those the room holds.
			st = d.members.UserState(id.User, nil)
		}
	}
	return posted
}

// cutoffOwed decides what this machine posts in room for notice n, whose hash is h: the cutoff to
// post, and whether to post it. A room holding a cutoff following from n that counts is owed none.
// A room the notice names a cutoff for is owed that cutoff, which any of the user's machines that
// holds the room's structure posts, since a receiver takes no other there (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post). Otherwise the cutoff is none of the key's turns when the notice says someone other than the
// user could still use the machine, and the last of its turns this machine holds, whole or as an
// outline, when not.
func (d *Daemon) cutoffOwed(store *Store, room string, st *UserState, n Removal, h [32]byte) (last int64, post bool) {
	if n.Retires() {
		return d.retirementCutoffOwed(store, room, st, n, h)
	}
	if st.hasCutoff(room, h) {
		return 0, false
	}
	if named, ok := n.NamedCutoff(room); ok {
		return named, true
	}
	signed, err := store.signedIn(room, n.Machine)
	if err == nil && signed && !n.OthersCanUse {
		last, err = store.lastOf(room, n.Machine)
	}
	if err != nil || !signed {
		return 0, false
	}
	return last, true
}

// retirementCutoffOwed decides what this machine posts in room for the retirement n, whose hash is
// h: the last of the old key's events this machine holds in the room, 0 when it holds none, once it
// has exchanged the room with a peer since it held the retirement, and nothing when it has posted
// one already (D-367, a machine restored from a copy taken while it ran is given a new key, and its
// old key is retired). Every machine posts its own, and the highest that counts applies, so that a
// machine restored from a copy, which holds fewer of the old key's events than its colleagues,
// marks none of the turns another machine of the user's holds. A room where the old key signed
// nothing gets a cutoff at none of its events, so that an event the old key signs there later never
// counts.
func (d *Daemon) retirementCutoffOwed(store *Store, room string, st *UserState, n Removal, h [32]byte) (int64, bool) {
	for _, c := range st.Cutoffs {
		if c.Room == room && c.Notice == h && c.Poster == d.id.PeerID {
			return 0, false
		}
	}
	if !d.exchangedSince(room, h) {
		return 0, false
	}
	// The cutoff is the last of the old key's sequences up to which this machine holds every one,
	// not the highest it holds, so that one event whoever else holds the old key signs at a
	// sequence far above the key's own cannot raise the bound over every sequence below it.
	held, err := store.StructureState(room)
	if err != nil {
		return 0, false
	}
	return held[n.Machine], true
}

// noteRemovalsKept computes each room's cutoffs and guest list again when the removal notices this
// machine holds, of any user, have changed since the last pass, since a change to the guest list
// signed past its machine's cutoff counts for nobody only once the notice that cutoff follows
// from is held (D-220, a removal is a notice, and each room's cutoff is an event the user's
// machines post), and a notice often arrives after the room's events that name it (D-221, an
// event whose removal notices the receiver lacks is withheld from the assistant until fetched).
func (d *Daemon) noteRemovalsKept() {
	var n int
	if err := d.members.db.QueryRow(`SELECT COUNT(*) FROM identity_records WHERE kind = ?`, RecordRemoval).Scan(&n); err != nil {
		return
	}
	d.exchangedMu.Lock()
	same := d.removalsSeenCount == n
	d.removalsSeenCount = n
	d.exchangedMu.Unlock()
	if same {
		return
	}
	rooms, err := d.heldRooms()
	if err != nil {
		return
	}
	for _, room := range rooms {
		store, err := d.storeFor(room.RoomID)
		if err != nil {
			continue
		}
		d.mu.Lock()
		if err := d.cutoffStored(store, room.RoomID); err != nil {
			log.Printf("identity: could not compute the guest list of %s again: %v", room.RoomName, err)
		}
		d.mu.Unlock()
	}
}

// heldRetirements is the hashes of the retirements of this machine's user that this machine holds.
func (d *Daemon) heldRetirements() map[[32]byte]bool {
	out := map[[32]byte]bool{}
	if !d.id.HasUser() {
		return out
	}
	for h, r := range d.members.UserState(d.id.User, nil).Removals {
		if r.Retires() {
			out[h] = true
		}
	}
	return out
}

// noteExchanged records that a pull of room finished with a peer's answer, begun while this
// machine held the retirements given.
func (d *Daemon) noteExchanged(room string, retirements map[[32]byte]bool) {
	if len(retirements) == 0 {
		return
	}
	d.exchangedMu.Lock()
	defer d.exchangedMu.Unlock()
	if d.exchanged == nil {
		d.exchanged = map[string]map[[32]byte]bool{}
	}
	if d.exchanged[room] == nil {
		d.exchanged[room] = map[[32]byte]bool{}
	}
	for h := range retirements {
		d.exchanged[room][h] = true
	}
}

// exchangedSince reports whether a pull of room has finished with a peer's answer since this
// machine held the retirement whose hash is h.
func (d *Daemon) exchangedSince(room string, h [32]byte) bool {
	d.exchangedMu.Lock()
	defer d.exchangedMu.Unlock()
	return d.exchanged[room][h]
}

// holdsStructure reports whether machine, another machine of this machine's user, holds room's
// structure: whether it counts for the user, which a cloud session never does, and, for an enclave,
// whether the enclave admits it by its custody record (D-442, every non-cloud machine of a user
// holds the structure of the user's ordinary rooms, and an enclave's reaches only the machines it
// admits; D-374, an enclave is a room type fixed at creation, which admits only machines on
// computers their users control or hosted by operators it allows). It holds an ordinary room's
// structure whether or not a session there joined the room.
func (d *Daemon) holdsStructure(machine, room string) bool {
	user := d.id.User
	c, ok := d.members.countingMachines(user)[machine]
	if !ok {
		return false
	}
	if !d.members.IsEnclave(room) {
		return true
	}
	link := d.members.withStoredHosting(user, ChainLink{User: user, Kind: KindMachine, Machine: machine, Custody: &c})
	return admitsToEnclave(link, d.members.EnclaveCustodians(room)) == nil
}

// postCutoff writes a cutoff as the room's next event from this machine and caches the room's
// cutoffs, so that the next judgement of the removed key's events reads it, and owes it to the
// room's colleagues when no machine of the user's keeps the room's turns (oweCutoff).
func (d *Daemon) postCutoff(store *Store, room Room, notice [32]byte, machine string, last int64) error {
	raw, err := json.Marshal(cutoffContent{Format: cutoffFormat, Notice: hex.EncodeToString(notice[:]), Machine: machine, Last: last})
	if err != nil {
		return err
	}
	d.mu.Lock()
	ev, err := d.appendLocal(store, room, "", EventMachineCutoff, string(raw), nil)
	if err == nil {
		err = d.cutoffStored(store, room.RoomID)
	}
	d.mu.Unlock()
	if err != nil {
		return err
	}
	log.Printf("identity: posted the cutoff of %s in %s, after its turn %d", PeerName(machine), room.RoomName, last)
	// Colleagues never poll a machine that holds only a room's structure, so in a room none of the
	// user's machines keeps the turns of, the cutoff is sent to them (D-444).
	d.oweCutoff(room, ev, machine)
	d.notify()
	return nil
}

// cutoffText is what the room view shows for a cutoff, which is a change to the room and not a
// turn.
func (d *Daemon) cutoffText(e Event) string {
	c, ok := cutoffEventFrom(e)
	if !ok {
		return "a cutoff this build cannot read"
	}
	name := PeerName(c.Machine)
	if ms, ok := d.members.UserState(c.User, nil).Machines[c.Machine]; ok && ms.Custody.Name != "" {
		name = ms.Custody.Name
	}
	if c.Last == 0 {
		return fmt.Sprintf("marked every turn of the removed machine %s", name)
	}
	return fmt.Sprintf("marked the turns of the removed machine %s after its turn %d", name, c.Last)
}

// structureText is what the room view shows for an event of the room's structure, with name the name
// the room shows each user by (Daemon.namerIn).
func (d *Daemon) structureText(e Event, name func(string) string) string {
	if e.EventType == EventMachineCutoff {
		return d.cutoffText(e)
	}
	return guestChangeText(e, name)
}

// namerIn is the name each user of the room roomID is shown by on its page, as roomNamer gives it, with
// the reader as "you" in a change to the guest list, as the change's author is when it is the reader, and
// never the name derived from their own key, which the reader was never introduced to (D-094, the name
// you chose leads in the view).
func (d *Daemon) namerIn(roomID string, users []string) func(string) string {
	self := d.id.Peer()
	name := d.members.roomNamer(d.trustIn(roomID), users)
	return func(u string) string {
		if u == self {
			return "you"
		}
		return name(u)
	}
}

// --- the cutoffs a removal notice names ---
//
// A removal page sets a cutoff in each room whose structure its machine holds where the removed key
// signed an event, and the notice the user's passkey signs names each of them, so that a receiver
// takes in such a room only the cutoff the user approved, whichever of the user's machines posts it,
// and a copied machine key cannot mark the turns of a removed machine, or put out the guests it let
// in, past where the user put them out (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post). Each cutoff is sealed under the room's identifier,
// which only those who hold the room know, so that a colleague, who holds every notice of a user
// they know, learns the cutoffs of the rooms they are in and of no other, and the list is padded so
// that its length says little of how many rooms the machine wrote in.

// SealedCutoff is one cutoff a removal notice names: the room, as a tag only someone who knows its
// identifier can compute, and the last of the removed key's sequences that counts there, hidden from
// anyone who does not. Both are base64url of fixed lengths.
type SealedCutoff struct {
	Room string `json:"room"`
	Last string `json:"last"`
}

// sealedCutoffPad is the multiple a notice's sealed cutoffs are padded to, with entries that name no
// room.
const sealedCutoffPad = 8

// maxSealedCutoffs bounds how many sealed cutoffs a notice names, padding included.
const maxSealedCutoffs = 4096

// cutoffSeal is the tag that names room in a removal of user's machine, and the bytes its cutoff is
// hidden under, each a hash of the room's identifier behind a purpose tag of its own.
func cutoffSeal(user, machine, room string) (tag [32]byte, pad [8]byte) {
	h := func(purpose string) [32]byte {
		var b idBytes
		b.str(protocolNamespace + purpose)
		b.str(user)
		b.str(machine)
		b.str(room)
		return sha256.Sum256(b)
	}
	tag = h("/removal-cutoff-room/v1")
	p := h("/removal-cutoff-last/v1")
	copy(pad[:], p[:8])
	return tag, pad
}

// sealCutoffs is cutoffs, the last of machine's sequences that counts in each room, sealed for a
// removal notice of user's, sorted by tag and padded to a multiple of sealedCutoffPad.
func sealCutoffs(user, machine string, cutoffs map[string]int64) ([]SealedCutoff, error) {
	if len(cutoffs) == 0 {
		return nil, nil
	}
	type entry struct{ tag, last []byte }
	var out []entry
	for room, last := range cutoffs {
		if last < 0 {
			return nil, fmt.Errorf("a cutoff below 0 in %s", room)
		}
		tag, pad := cutoffSeal(user, machine, room)
		var v [8]byte
		binary.BigEndian.PutUint64(v[:], uint64(last))
		for i := range v {
			v[i] ^= pad[i]
		}
		out = append(out, entry{tag[:], v[:]})
	}
	for len(out)%sealedCutoffPad != 0 {
		e := entry{make([]byte, 32), make([]byte, 8)}
		if _, err := rand.Read(e.tag); err != nil {
			return nil, err
		}
		if _, err := rand.Read(e.last); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	if len(out) > maxSealedCutoffs {
		return nil, errors.New("the removed machine wrote in more rooms than one notice can name")
	}
	sort.Slice(out, func(i, j int) bool { return bytes.Compare(out[i].tag, out[j].tag) < 0 })
	sealed := make([]SealedCutoff, len(out))
	for i, e := range out {
		sealed[i] = SealedCutoff{Room: b64Strict.EncodeToString(e.tag), Last: b64Strict.EncodeToString(e.last)}
	}
	return sealed, nil
}

// checkSealedCutoffs refuses sealed cutoffs that do not read, that name a room twice or are out of
// order, so that a notice has one encoding and one meaning.
func checkSealedCutoffs(cs []SealedCutoff) error {
	if len(cs) > maxSealedCutoffs {
		return errors.New("a removal notice names more cutoffs than any notice can")
	}
	var prev []byte
	for _, c := range cs {
		tag, err := b64Strict.DecodeString(c.Room)
		if err != nil || len(tag) != 32 {
			return errors.New("a removal notice names a cutoff whose room does not read")
		}
		last, err := b64Strict.DecodeString(c.Last)
		if err != nil || len(last) != 8 {
			return errors.New("a removal notice names a cutoff that does not read")
		}
		if prev != nil && bytes.Compare(prev, tag) >= 0 {
			return errors.New("a removal notice names its cutoffs out of order, or a room twice")
		}
		prev = tag
	}
	return nil
}

// NamedCutoff is the cutoff r names in room, and whether it names one there. A notice that names
// one in a room is followed there only by a cutoff at that sequence.
func (r Removal) NamedCutoff(room string) (int64, bool) {
	if len(r.Cutoffs) == 0 {
		return 0, false
	}
	tag, pad := cutoffSeal(r.User, r.Machine, room)
	want := b64Strict.EncodeToString(tag[:])
	for _, c := range r.Cutoffs {
		if c.Room != want {
			continue
		}
		v, err := b64Strict.DecodeString(c.Last)
		if err != nil || len(v) != 8 {
			return 0, false
		}
		for i := range v {
			v[i] ^= pad[i]
		}
		last := int64(binary.BigEndian.Uint64(v))
		if last < 0 {
			return 0, false
		}
		return last, true
	}
	return 0, false
}

// takesCutoff reports whether a cutoff at last in room may follow from r: any cutoff where r names
// none, and only the one r names where it names one.
func (r Removal) takesCutoff(room string, last int64) bool {
	named, ok := r.NamedCutoff(room)
	return !ok || named == last
}
