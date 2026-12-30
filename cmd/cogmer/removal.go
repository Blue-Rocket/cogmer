package main

import (
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"
)

// --- removing a machine from the identity page ---
//
// Removing a machine happens in the daemon's page, where a person sees it and the model does
// not (D-231, a user's machines are managed from one command that opens the view). It is a notice
// the user's passkey signs on the signing page, a machine's removal of itself included (D-220, a
// removal is a notice, and each room's cutoff is an event the user's machines post), and certifies
// nothing anew (D-445, a machine's certificate is the custody record its user's passkey signs, and
// a user has no shared key). Every route here is guarded (D-087, the local API requires a header
// that a web page cannot send).

// The page's three answers to whether someone other than the user could still use the machine
// (D-220): yes or the user does not know, no because it was wiped or destroyed, and no because
// it is in the user's hands, which also has it asked to erase its key when it next answers
// (D-252, a removed machine the user holds is asked to erase its key when it next answers).
const (
	removeOthersCanUse = "others"
	removeWiped        = "wiped"
	removeHeld         = "held"
)

type removeRequest struct {
	Machine string `json:"machine"`
	// Answer is one of the three answers above. The machine the user is using is in their
	// hands, so a removal of it takes none.
	Answer string `json:"answer,omitempty"`
	// Cutoffs maps a room to the last of the machine's turns there that counts, as the user
	// left or changed the page's proposal. A room left out takes the proposal. The notice names
	// every room's cutoff, chosen or proposed, so that receivers take no other (D-220, a removal
	// is a notice, and each room's cutoff is an event the user's machines post).
	Cutoffs map[string]int64 `json:"cutoffs,omitempty"`
	// NextDefault is the machine the user chose to become their default when the machine being
	// removed is the default, which the notice names for the passkey to sign with the rest of it
	// (D-443, the user's first machine is their default machine until the user designates another).
	NextDefault string `json:"nextDefault,omitempty"`
}

// nextDefaultChoice is one of the user's machines the removal page lists as the next default.
type nextDefaultChoice struct {
	Machine string `json:"machine"`
	Name    string `json:"name"`
	Hosted  bool   `json:"hosted,omitempty"`
	// Declined is true for a hosted machine the user declined as the default when it was added,
	// which the page lists and never proposes (D-439, a user with an identity gets a hosted machine
	// through the account service, whose add page offers it as the default).
	Declined bool `json:"declined,omitempty"`
}

// removalRoom is one room's cutoff as the removal page proposes it: the last of the machine's
// turns this machine holds there, and the proposal, which is that turn when nobody other than the
// user could still use the machine and 0 when someone could (D-220).
type removalRoom struct {
	Room     string `json:"room"`
	RoomName string `json:"roomName"`
	Last     int64  `json:"last"`
	Proposed int64  `json:"proposed"`
	// Turns is the newest of the machine's turns this machine holds in the room, so that a
	// person who remembers when a machine was lost can find the last turn they trust by its time
	// and its words, since the cutoff is a sequence number.
	Turns []heldTurn `json:"turns,omitempty"`
}

type removeProposeResponse struct {
	Name string `json:"name,omitempty"`
	// Rooms is empty for a page that offers no choice of cutoffs: one removing the machine
	// serving it, and a cloud session's (D-444).
	Rooms []removalRoom `json:"rooms"`
	// AsksNextDefault is true when the machine being removed is the user's default, so that the
	// page first asks which of NextDefaults becomes the default, proposing NextDefault. When none of
	// the user's other machines could be the default, Error says to add one first (D-443, the user's
	// first machine is their default machine until the user designates another).
	AsksNextDefault bool                `json:"asksNextDefault,omitempty"`
	NextDefaults    []nextDefaultChoice `json:"nextDefaults,omitempty"`
	NextDefault     string              `json:"nextDefault,omitempty"`
	Error           string              `json:"error,omitempty"`
}

// asksNextDefault reports whether this machine's removal page asks for the next default before a
// removal of machine: when machine is the user's settled default, on every removal page, a cloud
// session's included, since a removal of the default names the next default in its notice (D-443,
// the user's first machine is their default machine until the user designates another).
func (d *Daemon) asksNextDefault(machine string) bool {
	id := d.id
	return id.HasUser() && d.members.defaultMachine(id.User) == machine
}

// nextDefaultChoices is each of the user's machines that counts other than machine, the one being
// removed, as the removal page lists them for the next default, and the one it proposes: a hosted
// machine when the user has one, and otherwise the computer whose newest turn this machine holds
// was written last, never a machine the user declined as the default (D-443, the user's first
// machine is their default machine until the user designates another). A cloud session is none of
// the user's machines and is never listed (D-230). The proposal is "" when no machine qualifies, as
// when no computer's turn is held here, and the user then picks one.
func (d *Daemon) nextDefaultChoices(machine string) ([]nextDefaultChoice, string) {
	user := d.id.User
	declined := d.members.lists(user).declined
	var out []nextDefaultChoice
	for k, c := range d.members.countingMachines(user) {
		if k == machine {
			continue
		}
		hosted := c.Where == CustodyHosted || (k == d.id.PeerID && d.id.Chain != nil && d.id.Chain.Hosting != nil)
		out = append(out, nextDefaultChoice{Machine: k, Name: c.Name, Hosted: hosted, Declined: declined[k]})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name+out[i].Machine < out[j].Name+out[j].Machine })
	last := d.lastTurns()
	proposed, at := "", time.Time{}
	for _, hosted := range []bool{true, false} {
		for _, c := range out {
			if c.Declined || c.Hosted != hosted {
				continue
			}
			t, wrote := last[c.Machine]
			switch {
			case hosted && proposed == "":
				proposed, at = c.Machine, t
			case wrote && t.After(at):
				proposed, at = c.Machine, t
			}
		}
		if proposed != "" {
			break
		}
	}
	return out, proposed
}

// lastTurns is, for each machine whose turn this machine holds in a room whose structure it holds,
// when it stated it wrote the newest of them, a prompt or an answer, whole or as an outline.
func (d *Daemon) lastTurns() map[string]time.Time {
	out := map[string]time.Time{}
	rooms, err := d.heldRooms()
	if err != nil {
		return out
	}
	for _, r := range rooms {
		store, err := d.storeFor(r.RoomID)
		if err != nil {
			continue
		}
		for k, t := range store.lastTurnsIn(r.RoomID) {
			if t.After(out[k]) {
				out[k] = t
			}
		}
	}
	return out
}

// lastTurnsIn is, for each signer of a turn in room, when it stated it wrote the turn with its
// highest sequence there.
func (s *Store) lastTurnsIn(room string) map[string]time.Time {
	out := map[string]time.Time{}
	rows, err := s.db.Query(`SELECT e.signer, e.timestamp FROM events e
		WHERE e.room_id = ? AND e.event_type IN (?, ?) AND e.peer_sequence = (SELECT MAX(peer_sequence) FROM events
			WHERE room_id = e.room_id AND signer = e.signer AND event_type IN (?, ?))`,
		room, EventUserPrompt, EventAssistantMessage, EventUserPrompt, EventAssistantMessage)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var signer, at string
		if rows.Scan(&signer, &at) != nil {
			return out
		}
		if t, err := time.Parse(time.RFC3339Nano, at); err == nil {
			out[signer] = t
		}
	}
	return out
}

// errNoNextDefault refuses a removal of the default while none of the user's other machines that
// counts could take its place, so that the user always has a default. The user, on 2026-12-15: "no,
// they should add a new machine" (D-443, the user's first machine is their default machine until
// the user designates another).
var errNoNextDefault = errors.New("This is your default machine, and you have no other machine to make your default. Add a machine first, then remove this one.")

// chosenNextDefault checks the next default the user chose against the page's choices: a removal
// of the default names one of them, and is refused when there are none (D-443).
func (d *Daemon) chosenNextDefault(machine, chosen string) (string, error) {
	if !d.asksNextDefault(machine) {
		return "", nil
	}
	choices, _ := d.nextDefaultChoices(machine)
	if len(choices) == 0 {
		return "", errNoNextDefault
	}
	for _, c := range choices {
		if c.Machine == chosen {
			return chosen, nil
		}
	}
	if chosen == "" {
		return "", errors.New("choose which of your machines becomes your default")
	}
	return "", errors.New("that machine cannot become your default")
}

// offersCutoffs reports whether this machine's removal page offers a choice of cutoffs for a
// removal of machine: not when machine is this one, whose page takes the proposals, and not on a
// cloud session, which holds no room's structure (D-444).
func (d *Daemon) offersCutoffs(machine string) bool {
	return machine != d.id.PeerID && d.setsCutoffs()
}

// setsCutoffs reports whether this machine's removal page sets the cutoffs its notice names: only
// on a machine that holds rooms' structure, which a cloud session never does (D-442, every non-cloud
// machine of a user holds the structure of the user's ordinary rooms).
func (d *Daemon) setsCutoffs() bool {
	return d.cloud == nil && d.id.Chain != nil && d.id.Chain.Task == nil
}

// proposeRemoval is what the page shows of the cutoffs a removal of machine sets, when the page
// offers a choice of them.
func (d *Daemon) proposeRemoval(machine string, othersCanUse bool) []removalRoom {
	if !d.offersCutoffs(machine) {
		return nil
	}
	return d.cutoffRooms(machine, othersCanUse)
}

// cutoffRooms is, for each room whose structure this machine holds where machine signed an event,
// the last of its turns held there, whole or as an outline, the proposal for its cutoff and its
// newest turns, which the notice of a removal made on this machine's page names (D-444, each machine
// of the user that finds no cutoff following from a removal notice in a room whose structure it
// holds posts one). A room held only for its structure is among them.
func (d *Daemon) cutoffRooms(machine string, othersCanUse bool) []removalRoom {
	if !d.setsCutoffs() {
		return nil
	}
	rooms, err := d.heldRooms()
	if err != nil {
		return nil
	}
	var out []removalRoom
	for _, r := range rooms {
		store, err := d.storeFor(r.RoomID)
		if err != nil {
			continue
		}
		signed, err := store.signedIn(r.RoomID, machine)
		if err != nil || !signed {
			continue
		}
		last, err := store.lastOf(r.RoomID, machine)
		if err != nil {
			continue
		}
		rr := removalRoom{Room: r.RoomID, RoomName: r.RoomName, Last: last, Turns: store.recentTurnsBy(r.RoomID, machine, 30)}
		if !othersCanUse {
			rr.Proposed = last
		}
		out = append(out, rr)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RoomName+out[i].Room < out[j].RoomName+out[j].Room })
	return out
}

// handleRemovePropose answers the page with each room's proposal once the user has said whether
// someone other than them could still use the machine.
func (d *Daemon) handleRemovePropose(w http.ResponseWriter, r *http.Request) {
	var req removeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	c, err := d.removableMachine(req.Machine)
	if err != nil {
		writeJSON(w, removeProposeResponse{Error: err.Error()})
		return
	}
	res := removeProposeResponse{Name: c.Name, Rooms: d.proposeRemoval(req.Machine, req.Answer == removeOthersCanUse)}
	if d.asksNextDefault(req.Machine) {
		res.AsksNextDefault = true
		res.NextDefaults, res.NextDefault = d.nextDefaultChoices(req.Machine)
		if len(res.NextDefaults) == 0 {
			writeJSON(w, removeProposeResponse{Error: errNoNextDefault.Error()})
			return
		}
	}
	writeJSON(w, res)
}

// chosenCutoffs checks the cutoffs the user sent against the proposals, and returns every room's
// cutoff. A cutoff may be anything from 0 to the last of the machine's turns this machine holds
// there, since a point past every turn held would let turns nobody here has seen count (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post).
func chosenCutoffs(rooms []removalRoom, sent map[string]int64) (map[string]int64, error) {
	out := map[string]int64{}
	for _, r := range rooms {
		seq, ok := sent[r.Room]
		if !ok {
			seq = r.Proposed
		}
		if seq < 0 {
			return nil, fmt.Errorf("the last turn that counts in %s is below 0", r.RoomName)
		}
		if seq > r.Last {
			return nil, fmt.Errorf("the last turn that counts in %s is past the last of the machine's turns this machine holds there, turn %d", r.RoomName, r.Last)
		}
		out[r.Room] = seq
	}
	return out, nil
}

// removableMachine is the custody record of one of the user's machines that is not removed
// already, which is what the page offers to remove.
func (d *Daemon) removableMachine(machine string) (MachineCustody, error) {
	if !d.id.HasUser() {
		return MachineCustody{}, errors.New("this machine speaks for no user")
	}
	c, ok := d.members.countingMachines(d.id.User)[machine]
	if !ok {
		return MachineCustody{}, errors.New("that is not one of your machines, or it is removed already")
	}
	return c, nil
}

// handleRemove sends the user to the signing page with the notice that removes one of their
// machines, and keeps it once the passkey signs it, when the identity loop sends it to every
// colleague and to the user's other machines until each acknowledges (D-225, a machine sends
// each removal to every colleague it knows until each acknowledges).
func (d *Daemon) handleRemove(w http.ResponseWriter, r *http.Request) {
	var req removeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	page, err := d.removeMachine(req)
	if err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	writeJSON(w, page)
}

// removeMachine makes the notice the page asked for and has it wait for the passkey. The
// notice says whether someone other than the user could still use the machine, as the user
// answered, and a machine removing itself says that nobody could, since it is the machine the
// user is using (D-220). A notice removing the default names the next default the user chose, which
// every machine that takes the notice settles the default on (D-443).
func (d *Daemon) removeMachine(req removeRequest) (passkeyPage, error) {
	id := d.id
	if !IsP256ID(id.User) {
		return passkeyPage{}, errors.New("only your passkey removes a machine, and this machine's user has none")
	}
	if _, err := d.removableMachine(req.Machine); err != nil {
		return passkeyPage{}, err
	}
	self := req.Machine == id.PeerID
	switch {
	case self:
		req.Answer = ""
	case req.Answer != removeOthersCanUse && req.Answer != removeWiped && req.Answer != removeHeld:
		return passkeyPage{}, errors.New("say whether someone other than you could still use the machine")
	}
	next, err := d.chosenNextDefault(req.Machine, req.NextDefault)
	if err != nil {
		return passkeyPage{}, err
	}
	othersCanUse := req.Answer == removeOthersCanUse
	// The notice names a cutoff in each room whose structure this machine holds where the machine
	// signed an event: the one the user chose, on a page that offers the choice, and the proposal
	// otherwise (D-220).
	rooms := d.cutoffRooms(req.Machine, othersCanUse)
	sent := req.Cutoffs
	if !d.offersCutoffs(req.Machine) {
		sent = nil
	}
	chosen, err := chosenCutoffs(rooms, sent)
	if err != nil {
		return passkeyPage{}, err
	}
	// The next default settles one above every designation this machine has seen, as one the user
	// makes on the machines page does (D-443).
	var counter uint64
	if next != "" {
		counter = min(d.members.listCounter(id.User, entryDefault)+1, maxListCounter-1)
	}
	notice, err := NewNamedRemoval(id.User, req.Machine, othersCanUse, chosen, next, counter)
	if err != nil {
		return passkeyPage{}, err
	}
	act := &passkeyAct{created: time.Now(), queue: []any{notice}, finish: func(signed []any) (any, error) {
		return d.keepRemoval(signed[0].(Removal), req.Answer == removeHeld)
	}}
	return d.awaitPasskey(act, id.Passkey)
}

// keepRemoval keeps a notice the passkey signed and posts the cutoffs this machine owes for it, the
// ones it names among them (D-444, each machine of the user that finds no cutoff following from a
// removal notice in a room whose structure it holds posts one). The notice is owed
// to the domain's copy of chains (D-402, every machine's custody record is filed with the domain's
// copy of chains). A machine the user said is in their hands is owed the request to erase its key
// (D-252), which a cloud session hands to the user's default machine to make (handOffErasure), and
// a machine that removed itself erases its own key once the notice is filed and delivered
// (eraseOnceDelivered). A notice naming a next default settles the default here at once, and
// reaches the user's other machines with the notice (D-443).
func (d *Daemon) keepRemoval(notice Removal, held bool) (identityResult, error) {
	raw, err := json.Marshal(notice)
	if err != nil {
		return identityResult{}, err
	}
	h := notice.Hash()
	// The changes the removed machine made to the user's lists are signed again here before the
	// notice is kept, so that an exchange of lists that carries the notice carries them too (D-458,
	// a removed machine's changes to the user's lists are signed again by the user's other machines).
	if err := d.members.applyRemoval(d.id, notice); err != nil {
		return identityResult{}, err
	}
	if _, _, err := d.members.PutIdentityRecord(RecordRemoval, notice.User, raw); err != nil {
		return identityResult{}, err
	}
	if err := d.oweFiling(h); err != nil {
		return identityResult{}, err
	}
	if notice.Machine == d.id.PeerID {
		if err := d.markRemovedItself(hex.EncodeToString(h[:])); err != nil {
			return identityResult{}, err
		}
	}
	if held && notice.Machine != d.id.PeerID {
		if err := d.members.oweErasure(notice.Machine, hex.EncodeToString(h[:])); err != nil {
			return identityResult{}, err
		}
	}
	log.Printf("identity: removed machine %s, notice %.16s", PeerName(notice.Machine), hex.EncodeToString(h[:]))
	if notice.NextDefault != "" {
		d.settleDefault()
	}
	d.postCutoffs()
	d.notify()
	d.inBackground(func() { d.pushIdentityRecords(time.Now()) })
	return identityResult{Status: "removed"}, nil
}

// markRemovedItself records in identity.json the notice with which this machine removed itself.
func (d *Daemon) markRemovedItself(notice string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	next := *d.id
	next.RemovedItself = notice
	if err := saveIdentityIn(d.homeDirectory(), &next); err != nil {
		return err
	}
	d.id = &next
	return nil
}

// heldTurn is one turn of a machine as this machine holds it, shown to a person who is choosing
// the last of the machine's turns that counts: its sequence, which is the number a cutoff names,
// when its author stated it was written, and the start of its text, or that its text has not
// reached this machine.
type heldTurn struct {
	Sequence int64  `json:"sequence"`
	At       string `json:"at"`
	Kind     string `json:"kind"`
	Text     string `json:"text"`
	// Outline says this machine holds only the turn's outline, so the page shows the turn by its
	// time and says its text is not yet here (D-441, an event is signed over a digest of its text
	// and metadata, so that its outline verifies without them).
	Outline bool `json:"outline,omitempty"`
}

// recentTurnsBy is the newest n turns of signer this store holds in room, a prompt or an answer,
// newest first, each with the first 100 characters of its text on one line, or, for a row that
// holds only the turn's outline, with no text and marked as an outline, so that a machine that
// holds a room only for its structure still lists the turns a cutoff can name (D-442, every
// non-cloud machine of a user holds the structure of the user's ordinary rooms).
func (s *Store) recentTurnsBy(room, signer string, n int) []heldTurn {
	rows, err := s.db.Query(`SELECT peer_sequence, timestamp, event_type, content FROM events
		WHERE room_id = ? AND signer = ? AND event_type IN (?, ?) ORDER BY peer_sequence DESC LIMIT ?`,
		room, signer, EventUserPrompt, EventAssistantMessage, n)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []heldTurn
	for rows.Next() {
		var t heldTurn
		var text sql.NullString
		if err := rows.Scan(&t.Sequence, &t.At, &t.Kind, &text); err != nil {
			return out
		}
		t.Text, t.Outline = oneLine(text.String, 100), !text.Valid
		out = append(out, t)
	}
	return out
}

// oneLine is the start of text on one line: whitespace runs become single spaces and the result
// is at most limit characters, ending in an ellipsis when it was cut.
func oneLine(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > limit {
		return string(r[:limit]) + "…"
	}
	return text
}
