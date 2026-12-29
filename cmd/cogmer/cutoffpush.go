package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"time"
)

// --- a cutoff pushed to the colleagues of a room no machine of the user's keeps ---
//
// A cutoff reaches a room's colleagues through the user's machines that hold the room's turns,
// which ask the machines that hold its structure for the room's cutoffs and which the colleagues
// poll. Colleagues never poll a machine that holds only a room's structure, so a machine that
// posts a cutoff in a room none of the user's machines keeps the turns of, such as an enclave
// whose turns only the removed machine held, sends that cutoff to each of the room's colleagues
// until one machine of theirs acknowledges it, as a removal notice is sent, for no more than the
// week of attempts a removal gets (D-444, each machine of the user that finds no cutoff following
// from a removal notice in a room whose structure it holds posts one; D-225, a machine sends each
// removal to every colleague it knows until each acknowledges; D-268, a record is owed to no
// removed machine and for no more than a week of failed attempts). Without it every colleague
// would hold the removed machine's turns there back from the assistant for good (D-221, an event
// whose removal notices the receiver lacks is withheld from the assistant until fetched).

// pushKindCutoff is the kind of a row of identity_push that owes a colleague a cutoff, whose hash
// is the cutoff's event identifier and whose room_id is its room.
const pushKindCutoff = "cutoff"

// cutoffPushScope stands in the signed room field of a pushed cutoff, as identityPushScope does
// for a pushed notice, so that a signature made for this route cannot be presented at another, nor
// one made for a room's sync here (D-044, sync requests are signed). It names no room, since a
// room's identifier is a hash.
const cutoffPushScope = protocolNamespace + "/cutoff-push"

// turnHolders is the machines of this machine's user that hold room's turns, other than removed:
// those the user's room list names as having joined the room, the user's default machine for an
// ordinary room (D-443, the user's first machine is their default machine, which joins every
// ordinary room and keeps its turns until the user designates another), those of the user's
// recorded here as having joined it, and this machine when it holds the room's turns. Only a
// machine that counts for the user is one, which a cloud session never is, and in an enclave only
// a machine the enclave admits (holdsStructure; D-442, every non-cloud machine of a user holds the
// structure of the user's ordinary rooms, and a room's turns are held where a session joined it and
// on the default machine).
func (d *Daemon) turnHolders(room Room, removed string) []string {
	user := d.id.User
	var candidates []string
	if !room.heldForStructure() {
		candidates = append(candidates, d.id.PeerID)
	}
	if v, ok := d.members.roomEntryOf(user, room.RoomID); ok {
		candidates = append(candidates, v.Machines...)
	}
	if def := d.members.defaultMachine(user); def != "" && !d.members.IsEnclave(room.RoomID) {
		candidates = append(candidates, def)
	}
	candidates = append(candidates, d.members.roomMachinesOf(room.RoomID, user)...)
	seen := map[string]bool{}
	var out []string
	for _, k := range candidates {
		if k == removed || seen[k] {
			continue
		}
		seen[k] = true
		if d.holdsStructure(k, room.RoomID) {
			out = append(out, k)
		}
	}
	return out
}

// oweCutoff records that each colleague the room's guest list admits is owed the cutoff ev when no
// machine of the user's other than the removed one holds the room's turns, and reports how many it
// owes. The rows are written before anything is sent, so a restart resends what was not
// acknowledged.
func (d *Daemon) oweCutoff(room Room, ev *Event, removed string) int {
	if len(d.turnHolders(room, removed)) > 0 {
		return 0
	}
	g := d.guestList(room.RoomID)
	if g == nil {
		return 0
	}
	owed := 0
	for user, admitted := range g.Admitted {
		if !admitted || user == d.id.User {
			continue
		}
		if _, err := d.members.db.Exec(`INSERT OR IGNORE INTO identity_push (hash, kind, target, target_kind, room_id)
			VALUES (?,?,?,?,?)`, ev.ID(), pushKindCutoff, user, pushToUser, room.RoomID); err != nil {
			log.Printf("identity: could not record that %s is owed the cutoff in %s: %v", PeerName(user), room.RoomName, err)
			continue
		}
		owed++
	}
	if owed == 0 {
		return 0
	}
	if err := d.members.stampQueued(time.Now()); err != nil {
		log.Printf("identity: could not record when the cutoff in %s was first owed: %v", room.RoomName, err)
	}
	log.Printf("identity: no machine of the user's keeps %s, so its cutoff is sent to %d colleague(s)", room.RoomName, owed)
	d.owedChanged()
	return owed
}

// cutoffPushTargets is where a colleague is sent a cutoff: their machines recorded here as having
// joined the room, and when none has an address, every machine of theirs this machine knows an
// address for, any one of which acknowledging counts.
func (d *Daemon) cutoffPushTargets(p owedPush) []string {
	seen := map[string]bool{}
	var out []string
	for _, k := range d.members.roomMachinesOf(p.RoomID, p.Target) {
		if e, _ := d.members.MachineEndpoint(k); e != "" && !seen[e] {
			seen[e] = true
			out = append(out, e)
		}
	}
	if len(out) > 0 {
		return out
	}
	return d.pushTargets(p)
}

// roomMachinesOf lists the machines of user recorded as having joined a room, by key.
func (m *Membership) roomMachinesOf(roomID, user string) []string {
	rows, err := m.db.Query(`SELECT machine_key FROM room_machines WHERE room_id = ? AND user = ? ORDER BY machine_key`, roomID, user)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		if rows.Scan(&k) == nil {
			out = append(out, k)
		}
	}
	return out
}

// eventByID is the event of room this store holds under id.
func (s *Store) eventByID(room, id string) (Event, bool) {
	rows, err := s.db.Query(`SELECT `+selectCols+` FROM events WHERE room_id = ? AND event_id = ?`, room, id)
	if err != nil {
		return Event{}, false
	}
	evs, err := scanEvents(rows)
	if err != nil || len(evs) != 1 {
		return Event{}, false
	}
	return evs[0], true
}

type roomCutoffRequest struct {
	Protocol int       `json:"protocol"`
	Event    wireEvent `json:"event"`
	// Credentials, as a sync request carries them, with cutoffPushScope as the room.
	RoomID    string `json:"roomId"`
	PeerID    string `json:"peerId"`
	Timestamp string `json:"timestamp"`
	Nonce     string `json:"nonce"`
	Signature string `json:"signature"`
	Endpoint  string `json:"endpoint,omitempty"`
	Signer    string `json:"signer,omitempty"`
	Chain     *Chain `json:"chain,omitempty"`
}

type roomCutoffResponse struct {
	Protocol int `json:"protocol"`
	// Ack is the cutoff's event identifier, which this machine now holds. The sender counts the
	// cutoff delivered only on it (the pattern "treat something as delivered only once the
	// receiver has said it has it").
	Ack string `json:"ack"`
}

// pushCutoff sends a cutoff owed to a colleague to each of their machines in turn until one
// acknowledges it, waking a hosted machine first, since a pushed cutoff must reach it (D-350, a
// sender wakes a hosted machine before a request that must reach it, and never before a poll). A
// colleague this machine's user does not accept in the room is sent nothing, as a poll of theirs is
// answered with nothing (D-054, verification gates synchronization and injection, not just a
// marker), and the attempt counts as failed, so that a colleague accepted within the week of attempts
// is sent the cutoff then. A colleague accepted through the room's records is sent it as a colleague
// the user verified is (D-470, a room accepts the people its verified members verified).
func (d *Daemon) pushCutoff(p owedPush) bool {
	if !d.trustIn(p.RoomID).accepts(p.Target) {
		return false
	}
	store, err := d.storeFor(p.RoomID)
	if err != nil {
		return false
	}
	ev, ok := store.eventByID(p.RoomID, p.Hash)
	if !ok || ev.EventType != EventMachineCutoff {
		return false
	}
	for _, addr := range d.cutoffPushTargets(p) {
		req := roomCutoffRequest{Protocol: wireVersion, Event: toWire(ev)}
		var out roomCutoffResponse
		err := d.postSigned(addr, "/room/cutoff", cutoffPushScope, true, &req, func(c requestCreds) {
			req.RoomID, req.PeerID, req.Timestamp, req.Nonce, req.Signature = cutoffPushScope, c.PeerID, c.Timestamp, c.Nonce, c.Signature
			req.Endpoint, req.Signer, req.Chain = c.Endpoint, c.Signer, c.Chain
		}, &out)
		if err == nil && out.Ack == p.Hash {
			return true
		}
	}
	return false
}

// handleRoomCutoff takes a cutoff a guest's machine pushed, for a room this machine holds, whether
// a session here joined it, it keeps the room as the user's default, or it holds the room only for
// its structure, and acknowledges it by its event identifier once it holds it. It takes the cutoff
// as a poll takes a change to the room's structure (takeStructureEvent), so a cutoff that would
// not be stored from a poll is not stored from a push. The asker must be a verified guest of the
// room, and an enclave's must be a machine the enclave admits (verifyRequest).
func (d *Daemon) handleRoomCutoff(w http.ResponseWriter, r *http.Request) {
	var req roomCutoffRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !speaks(req.Protocol) {
		http.Error(w, "unsupported protocol", http.StatusBadRequest)
		return
	}
	ev := fromWire(req.Event)
	cred := syncRequest{PeerID: req.PeerID, RoomID: req.RoomID, Timestamp: req.Timestamp, Nonce: req.Nonce,
		Signature: req.Signature, Endpoint: req.Endpoint, Signer: req.Signer, Chain: req.Chain}
	if err := d.verifyCutoffPush(cred, ev.RoomID, r); err != nil {
		log.Printf("identity: refused a pushed cutoff: %v", err)
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	room, ok := d.members.RoomByID(ev.RoomID)
	if !ok {
		room, ok = d.members.StructureRoomByID(ev.RoomID)
	}
	if !ok || d.expelledFrom(ev.RoomID) {
		http.Error(w, "a room this machine does not hold", http.StatusNotFound)
		return
	}
	if ev.EventType != EventMachineCutoff || ev.Outline {
		http.Error(w, "only a cutoff is pushed", http.StatusBadRequest)
		return
	}
	if err := ev.Verify(); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	store, err := d.storeFor(room.RoomID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	d.mu.Lock()
	res, refused, err := d.takeStructureEvent(store, &ev)
	if err == nil && refused == nil && res == InsertStored {
		err = d.refreshCutoffs(store, room.RoomID)
	}
	d.mu.Unlock()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if refused != nil {
		// A machine not yet certified here, or one past its own cutoff, may count once this
		// machine holds more of its user's records, so the sender tries again later.
		http.Error(w, refused.Error(), http.StatusConflict)
		return
	}
	if res == InsertStored {
		log.Printf("identity: a cutoff of %s pushed by %s", room.RoomName, PeerName(req.PeerID))
		d.roomStored(room.RoomID, false)
		d.notify()
	}
	writeJSON(w, roomCutoffResponse{Protocol: wireVersion, Ack: ev.ID()})
}

// verifyCutoffPush establishes who signed a pushed cutoff, and that they are a guest of room whom
// this machine's user verified, and, in an enclave, that the enclave admits the machine.
func (d *Daemon) verifyCutoffPush(cred syncRequest, room string, r *http.Request) error {
	if cred.RoomID != cutoffPushScope {
		return errors.New("the request is not signed for this route")
	}
	if room == "" {
		return errors.New("the cutoff names no room")
	}
	if err := connectedAs(r, cred.requestMachine()); err != nil {
		return err
	}
	if err := d.verifyRequest(cred, room); err != nil {
		return fmt.Errorf("%s may not push a cutoff of the room: %w", PeerName(cred.requestMachine()), err)
	}
	return nil
}
