package main

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"slices"
	"sort"
	"strings"
	"time"
)

// Anti-entropy synchronization (§10): a peer asks each other peer for the events it
// lacks, and receives them.
//
// Polling is the decided default (D-031). Peer
// propagation is half a second; arrival into a colleague's session waits for their
// next prompt, which is minutes during a long turn. Push would improve the fast
// half of a path whose slow half is the turn. Pull also makes reconnection free —
// an absent peer recovers by asking, so nobody tracks what it missed.

type syncRequest struct {
	Protocol int `json:"protocol"`
	// RoomID, never the room name. A name is for people and collides by design
	// (D-017): two rooms on one daemon may share one, and a wire field that
	// resolves ambiguously resolves to whichever row came back first. The guest
	// receives the roomId on admission, so it always has this to send.
	RoomID string           `json:"roomId"`
	Have   map[string]int64 `json:"have"`
	// Credentials proving the caller holds the key its identifier names.
	PeerID    string `json:"peerId"`
	Timestamp string `json:"timestamp"`
	Nonce     string `json:"nonce"`
	Signature string `json:"signature"`
	// Endpoint is where the caller listens. Synchronization is a pull, so a peer
	// that never says where it is can be read from and never read.
	Endpoint string `json:"endpoint,omitempty"`
	// Signer and Chain are present under the v5 scheme, from a machine that speaks
	// for the user PeerID names: the machine's key, which signed, and the chain from
	// it to the user, which is not signed and proves itself (D-044, sync requests are signed; D-219, a user is a master key that certifies each of their machines).
	Signer string `json:"signer,omitempty"`
	Chain  *Chain `json:"chain,omitempty"`
	// Window is the bytes of the room's newest turns the asker keeps, under its operator's
	// retention, and 0 when it keeps everything (D-364, a daemon keeps of each room only the
	// newest history its operator's configuration file allows). The answer leaves out the
	// turns outside it and says where they end for each signer.
	Window int64 `json:"window,omitempty"`
	// Skip is, for each signer whose turns the answering machine deleted past what the asker
	// holds from the start, the run the asker holds after them, so that the answer starts
	// past it while Have still says what the asker holds from the start.
	Skip map[string]int64 `json:"skip,omitempty"`
	// Outlines asks for the room's turns as outlines and its structure whole, from a machine
	// of the answering machine's own user that holds the room's structure apart from its
	// turns (D-442, every non-cloud machine of a user holds the structure of the user's
	// ordinary rooms).
	Outlines bool `json:"outlines,omitempty"`
}

type syncResponse struct {
	Protocol int         `json:"protocol"`
	RoomID   string      `json:"roomId"`
	Events   []wireEvent `json:"events"`
	// More says that the page left out events the asker lacks, which it asks for again
	// from what it then holds (D-366).
	More bool `json:"more,omitempty"`
	// Dropped is, for each signer, the sequence through which the answering machine deleted
	// its turns under its own retention, which the asker does not count as held (D-364).
	Dropped map[string]int64 `json:"dropped,omitempty"`
	// Outside is, for each signer, the sequence through which its turns fall outside the
	// window the asker keeps, which the asker records as deleted and never asks for again.
	Outside map[string]int64 `json:"outside,omitempty"`
	// Before is, for each signer, the sequence through which its turns in an enclave were
	// written before the asker's user was admitted, which the asker records as deleted and
	// never asks for again (D-376, a newcomer to an enclave receives its turns only from their
	// admission on).
	Before map[string]int64 `json:"before,omitempty"`
	// HoldsNoTurns says that the answering machine holds the room only for its structure, so that
	// a colleague's machine stops asking it for the room's turns (D-442, every non-cloud machine of
	// a user holds the structure of the user's ordinary rooms; D-103, an address belongs to a machine
	// and is stored in one place).
	HoldsNoTurns bool `json:"holdsNoTurns,omitempty"`
	// Sessions is how many of the answering machine's own sessions are in the room, and how many
	// of those are paused, as they are at the moment of the answer, and is absent when none is in
	// the room. Only the machine a session runs on reports it. The asker holds it in memory as it
	// holds whether the machine answers, and an older daemon ignores it (D-462, pausing makes a
	// session's turns private while the session goes on receiving its room), as presence is held
	// (D-133, presence is not membership).
	Sessions *sessionsReport `json:"sessions,omitempty"`
}

// handleSync answers with what the caller is missing. It is a pull: a peer asks,
// rather than being told, so a peer that was absent recovers by asking again
// rather than by anyone having to remember what it missed.
func (d *Daemon) handleSync(w http.ResponseWriter, r *http.Request) {
	var req syncRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	// A request names the room it wants. A daemon serving several cannot infer one,
	// and inferring one was how a single-room daemon avoided asking. It is looked
	// up by id alone: FindRoom also accepts a name, and accepting one here would
	// let a caller address a room by an identifier that is not unique.
	if !speaks(req.Protocol) {
		// A machine of an earlier version is answered with this machine's version and no
		// events, which it reports as a peer to upgrade the older side for, since every
		// earlier version reads an answer's version and none reads the sentence of a refusal
		// (D-366, a sync answer carries a bounded page of events).
		if req.Protocol < minWireVersion {
			writeJSON(w, syncResponse{Protocol: wireVersion, RoomID: req.RoomID, Events: []wireEvent{}})
			return
		}
		http.Error(w, fmt.Sprintf("this daemon reads protocol v%d to v%d, not v%d",
			minWireVersion, wireVersion, req.Protocol), http.StatusBadRequest)
		return
	}
	room, ok := d.members.RoomByID(req.RoomID)
	if !ok {
		room, ok = d.members.StructureRoomByID(req.RoomID)
	}
	if !ok {
		// Do not distinguish "no such room" from "not a guest": both answers are
		// the same to anyone entitled to neither, and one of them is a disclosure.
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	structure := room.heldForStructure()
	// A machine whose user was expelled from the room serves it to nobody, since the
	// room's other guests hold its history (D-241, an expelled user is told, through the refusal that carries the revocation).
	if d.expelledFrom(room.RoomID) {
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	if err := connectedAs(r, req.requestMachine()); err != nil {
		log.Printf("sync: refused a request for %s — %v", room.RoomName, err)
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	if err := d.verifyRequest(req, room.RoomID); err != nil {
		log.Printf("sync: refused a request for %s — %v", room.RoomName, err)
		var notGuest *notGuestError
		if errors.As(err, &notGuest) && !structure {
			d.refuseNonGuest(w, room, req.PeerID)
			return
		}
		var unaccepted *unacceptedError
		if errors.As(err, &unaccepted) && !structure {
			d.refuseUnaccepted(w, room, req.PeerID)
			return
		}
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	// A machine that holds a room only for its structure answers a colleague's poll with no
	// event, so that a colleague never takes a turn or an outline from it, and says that it holds
	// none of the room's turns, so that the colleague's machine stops asking it, as it asks an old
	// default that handed the room over (D-442; D-443, the user's first machine is their default
	// machine until the user designates another).
	if structure && req.PeerID != d.ownUser() {
		writeJSON(w, syncResponse{Protocol: wireVersion, RoomID: room.RoomID, Events: []wireEvent{}, HoldsNoTurns: true})
		return
	}
	// Outlines go only to a machine of this machine's own user that holds the room's structure
	// (D-442). In an enclave, verifyRequest has already refused a machine the enclave does not
	// admit (D-374).
	if req.Outlines {
		if err := d.outlineAskerRefusal(req); err != nil {
			log.Printf("sync: refused outlines of %s — %v", room.RoomName, err)
			http.Error(w, "unauthenticated", http.StatusUnauthorized)
			return
		}
	}
	// A guest that tells us where it listens becomes reachable, which is what
	// makes the exchange mutual rather than one peer reading another.
	//
	// Recorded against the peer, not the room. verifyRequest has just established
	// req.PeerID cryptographically and the signature covers the endpoint, so this
	// is an authenticated claim by the only party entitled to make it — and it is
	// the sole way a peer that moved teaches anybody where it went (D-103, an address belongs to a machine).
	//
	// The address is the machine's that signed, stored against that machine and
	// its user, since a user with several machines has several (D-103, an address belongs to a machine).
	if req.Endpoint != "" {
		if err := d.members.RecordMachineAddress(req.requestMachine(), req.PeerID, req.Endpoint); err != nil {
			log.Printf("sync: could not record where %s listens: %v", PeerName(req.requestMachine()), err)
		}
	}
	d.markPeerHeardFrom(req.PeerID)
	// A machine that polls this one has every nudge this machine owed it (D-306, a machine nudges the machines it shares a room with when it writes an event).
	d.nudges.notePolled(req.Endpoint)
	// A machine that asked for the room and was admitted has joined it, so it is a
	// sync target from now on, and a machine of a guest that never asked is not
	// (D-103, an address belongs to a machine and is stored in one place). A machine that asks for outlines holds the room's structure, and no session there
	// joined it, so it is recorded as a structure holder, which is asked only for the room's
	// structure and never nudged (D-442). A machine that asks a structure holder whole is one
	// of the user's machines that holds the room's turns, which the user's lists name.
	switch {
	case req.Outlines:
		if err := d.members.RecordStructureMachine(room.RoomID, req.requestMachine(), req.PeerID); err != nil {
			log.Printf("sync: could not record that %s holds the structure of %s: %v", PeerName(req.requestMachine()), room.RoomName, err)
		}
	case !structure:
		if err := d.members.RecordRoomMachine(room.RoomID, req.requestMachine(), req.PeerID); err != nil {
			log.Printf("sync: could not record that %s joined %s: %v", PeerName(req.requestMachine()), room.RoomName, err)
		}
	}
	// A machine of a colleague that asks for the room has the news an offer of it carries (D-105, an
	// invitation is delivered to a paired guest as an offer over the paired channel).
	if req.PeerID != d.id.Peer() {
		d.members.offerDelivered(req.PeerID, room.RoomID)
	}

	store, err := d.storeFor(room.RoomID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// What the poll says it holds is what a hosted machine judges, when it stops, whether
	// the machine lacks anything by (D-351, a hosted machine keeps a file that says whether
	// any machine lacks what it holds).
	//
	// A machine that lacks turns this machine deleted names the run it holds past them,
	// which is what it holds of what this machine can send (D-364, a daemon keeps of each
	// room only the newest history its operator's configuration file allows).
	from := map[string]int64{}
	held := map[string]int64{}
	for k, v := range req.Have {
		held[k] = v
	}
	for k, v := range req.Skip {
		if v > held[k] {
			held[k], from[k] = v, v
		}
	}
	d.notePolledHeld(store, room, req.requestMachine(), req.PeerID, held, req.Outlines)
	// A room this machine kept as the default is held here only for its structure once the new
	// default's poll says it holds every turn here (D-443, the user's first machine is their
	// default machine until the user designates another). This answer is then the structure's.
	if room.kept() && req.PeerID == d.ownUser() {
		if have, outlines, ok := d.defaultHeld(store, room.RoomID); ok {
			d.handOverIfHeld(store, room, req.requestMachine(), req.PeerID, have, outlines)
		}
		if r, ok := d.members.StructureRoomByID(room.RoomID); ok {
			room, structure = r, true
		}
	}
	dropped, err := store.Dropped(room.RoomID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// A machine that holds outlines holds none of the turns the page names it for.
	if !req.Outlines {
		d.noteDroppedHolder(store, room.RoomID, req.requestMachine(), req.PeerID, req.Have, dropped)
	}
	form := pageWhole
	switch {
	case req.Outlines:
		form = pageOutlines
	case structure:
		form = pageStructure
	}
	// An enclave is served only by a machine it admits, and each guest is sent its turns only
	// from their admission on, and a guest's turns past it only once the guest acknowledged
	// them (D-374; D-376; D-377).
	var serving enclaveServing
	var until map[string]int64
	var before map[string]int64
	if d.members.IsEnclave(room.RoomID) {
		if why := d.enclaveRefusal(d.members.EnclaveCustodians(room.RoomID)); why != "" {
			http.Error(w, "unauthenticated", http.StatusUnauthorized)
			return
		}
		s, err := d.servingFor(store, room.RoomID, req.PeerID)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		serving, until = s, s.until
		for k, c := range s.before {
			if c > req.Have[k] && c > from[k] {
				if before == nil {
					before = map[string]int64{}
				}
				before[k], from[k] = c, c
			}
		}
	}
	// Every answer is a page (D-366, a sync answer carries a bounded page of events). An asker
	// that takes events whole is never sent a row this machine holds only as an outline.
	evs, more, err := store.eventsPageAs(room.RoomID, req.Have, from, until, form)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// An asker that keeps a window of the room is sent none of the turns outside it, and is
	// told where they end for each signer, so that it records them as deleted. The window is
	// cut only when the page holds a turn, so that a poll with nothing to send costs nothing.
	var outside map[string]int64
	if req.Window > 0 && form == pageWhole && slices.ContainsFunc(evs, func(e Event) bool { return isRetainedType(e.EventType) }) {
		cuts, err := store.windowCuts(room.RoomID, req.Window)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		for k, c := range cuts {
			if c > req.Have[k] && c > from[k] {
				if outside == nil {
					outside = map[string]int64{}
				}
				outside[k], from[k] = c, c
			}
		}
		if outside != nil {
			if evs, more, err = store.eventsPageAs(room.RoomID, req.Have, from, until, form); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
		}
	}
	evs = d.onlyServed(room.RoomID, evs)
	evs = slices.DeleteFunc(evs, func(e Event) bool { return !serving.sends(&e) })
	out := make([]wireEvent, 0, len(evs))
	for _, e := range evs {
		out = append(out, toWire(e))
	}
	if len(dropped) == 0 {
		dropped = nil
	}
	writeJSON(w, syncResponse{Protocol: wireVersion, RoomID: room.RoomID, Events: out, More: more, Dropped: dropped, Outside: outside, Before: before,
		Sessions: d.sessionsHere(room.RoomID)})
}

func peerList() []string {
	raw := os.Getenv("COGMER_PEERS")
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	for _, p := range strings.Split(raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// syncBackoffCap is the longest a peer that does not answer is left between two polls
// while its rooms are not dormant (D-305, an address is polled less often while its rooms are quiet).
const syncBackoffCap = 15 * time.Second

// RunSync polls each address worth asking, every one in a loop of its own. A failed poll
// is not an error condition: peers are expected to be absent, and the next round recovers
// whatever was missed (§26).
//
// The loops are separate because a peer that does not answer holds its poll for as long as
// the request's timeout, and one loop for every peer made that wait the interval between
// polls of all of them: with one peer unreachable for a day, a colleague who was reachable
// received each turn half a minute after it was written. A peer that does not answer is
// also polled less often, up to syncBackoffCap, and at the usual interval again once it
// answers.
func (d *Daemon) RunSync(_ []string, every time.Duration) {
	d.markSyncStarted(time.Now())
	stops := map[string]chan struct{}{}
	for {
		want := map[string]bool{}
		for _, addr := range d.syncTargets() { // re-read: a room joined since last round has peers
			want[addr] = true
			if _, running := stops[addr]; !running {
				stop := make(chan struct{})
				stops[addr] = stop
				go d.syncPeer(addr, every, stop)
			}
		}
		for addr, stop := range stops {
			if !want[addr] {
				close(stop)
				delete(stops, addr)
			}
		}
		time.Sleep(every)
	}
}

// syncPeer polls one address until it is told to stop. An address that answers with
// nothing is polled less often, and at the usual interval again when it sends an event or
// a room it is asked about is written in or opened on this machine (D-305, an address is
// polled less often while its rooms are quiet).
func (d *Daemon) syncPeer(addr string, every time.Duration, stop <-chan struct{}) {
	pull := d.pull
	if pull == nil {
		pull = d.pullFrom
	}
	st := pollState{started: time.Now()}
	var polled time.Time
	var gen uint64      // the pacing changes seen before the last poll began, so one during it wakes the wait after it
	var lastSaid string // the decision the verbose log last gave, so that it gives each change once
	for {
		select {
		case <-stop:
			return
		default:
		}
		changed, now := d.paceWatch()
		if st.last == notPolled {
			gen = now
		}
		dec := decidePoll(st, d.pollFactsFor(addr, st.started), d.pacing(every))
		if vlog != nil {
			if said := dec.verbose(); said != lastSaid {
				lastSaid = said
				vlog.printf("sync decision for %s: %s", shortEndpoint(addr), said)
			}
		}
		if dec.setAside {
			select {
			case <-stop:
				return
			case <-changed:
			case <-time.After(time.Hour):
			}
			continue
		}
		if dec.wait > 0 {
			poll, woken := d.waitToPoll(addr, dec, gen, polled, stop)
			if !poll {
				return
			}
			if woken {
				st.woken()
				if rest := dec.least - time.Since(polled); rest > 0 {
					select {
					case <-stop:
						return
					case <-time.After(rest):
					}
				}
			}
		}
		// What is known may have changed during the wait, such as another machine of
		// this address's user nudging, so the decision is asked again before polling.
		if decidePoll(st, d.pollFactsFor(addr, st.started), d.pacing(every)).setAside {
			continue
		}
		_, gen = d.paceWatch()
		polled = time.Now()
		n, err := pull(addr)
		vlog.printf("sync poll of %s received=%d took=%s error=%s", shortEndpoint(addr), n, time.Since(polled).Round(time.Millisecond), verboseErr(err))
		st.polled(n, err)
		if err != nil {
			d.markPeerUnreachable(addr, err)
			d.pollFailed(addr)
		} else {
			d.pollAnswered(addr)
			if n > 0 {
				log.Printf("sync: received %d event(s) from %s", n, shortEndpoint(addr))
			}
		}
	}
}

// waitToPoll waits the decision's wait, or less when the decision lets a wake of addr or
// its rooms, or a nudge from addr, after polled end it, which it says as woken. It says
// false for poll when the loop is told to stop.
func (d *Daemon) waitToPoll(addr string, dec pollDecision, gen uint64, polled time.Time, stop <-chan struct{}) (poll, woken bool) {
	timer := time.NewTimer(dec.wait)
	defer timer.Stop()
	for {
		changed, now := d.paceWatch()
		if (dec.wakeable || dec.nudgeable) && now != gen {
			gen = now
			if dec.wakeable && d.addrWokenSince(addr, polled) || dec.nudgeable && d.addrNudgedSince(addr, polled) {
				return true, true
			}
		}
		select {
		case <-stop:
			return false, false
		case <-timer.C:
			return true, false
		case <-changed:
		}
	}
}

func (d *Daemon) pullFrom(addr string) (int, error) {
	// The client is kept from one poll to the next, with its connection, and its
	// timeout is generous because first contact with a peer on another network
	// includes building a tunnel: probing the network, choosing a relay and
	// handshaking (D-303, a machine keeps one connection to each address it polls).
	// A room records where its members listen, not which member listens where, so
	// there is no single key to expect here. Any known peer is accepted, and the
	// signed request inside binds identity exactly (D-044, sync requests are signed).
	client, err := d.syncClient(addr)
	if err != nil {
		return 0, err
	}
	rooms, err := d.heldRooms()
	if err != nil {
		return 0, err
	}
	// Every room is attempted, even after one fails. Returning on the first error
	// starves every room after it for as long as the failure lasts, and the
	// failures that last are exactly the ones worth surviving: a corrupt store, a
	// peer on another protocol version, a room whose host is down while others are
	// up. One bad room must not make a peer silent.
	total := 0
	var failed []string
	ask := d.roomsToAsk
	if d.askRooms != nil {
		ask = d.askRooms
	}
	for _, r := range ask(addr, rooms) {
		if d.expelledFrom(r.RoomID) {
			continue // D-241: an expelled user's machine asks nobody for the room
		}
		n, err := d.pullRoom(client, addr, r)
		if err != nil {
			failed = append(failed, fmt.Sprintf("%s: %v", r.RoomName, err))
			continue
		}
		total += n
	}
	if len(failed) > 0 {
		return total, errors.New(strings.Join(failed, "; "))
	}
	return total, nil
}

// syncTargets is every address worth asking: those configured for this machine,
// and the guests of each room, at the address recorded for each (D-103, an address belongs to a machine). A room
// carries its own peers because reachability is a property of a room's membership,
// not of the daemon.
//
// A peer that is known and is in no room is not here. Asking its address sends it a
// signed request naming a room it is not a guest of, which tells a stranger the room's
// identifier and this machine's address every second for as long as the record lasts,
// and a pairing that was never finished leaves a record. Verification and an
// invitation reach the peer by their own routes, which do not need it polled.
func (d *Daemon) syncTargets() []string {
	seen := map[string]bool{}
	var out []string
	add := func(a string) {
		if a != "" && !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	for _, a := range peerList() {
		add(a)
	}
	if rooms, err := d.heldRooms(); err == nil {
		for _, r := range rooms {
			// A room this machine's user was expelled from is dropped from the
			// targets (D-241, an expelled user is told, through the refusal that carries the revocation).
			if d.expelledFrom(r.RoomID) {
				continue
			}
			for _, a := range d.roomAddresses(r) {
				add(a)
			}
		}
	}
	return out
}

// heldRooms is every room this machine holds: those whose turns it holds, then those it holds
// only for their structure (D-442, every non-cloud machine of a user holds the
// structure of the user's ordinary rooms).
func (d *Daemon) heldRooms() ([]Room, error) {
	rooms, err := d.members.Rooms()
	if err != nil {
		return nil, err
	}
	structure, err := d.members.StructureRooms()
	if err != nil {
		return nil, err
	}
	return append(rooms, structure...), nil
}

// roomAddresses is every address a room is asked of: for a room whose turns this machine holds,
// the machines that joined it (D-103, an address belongs to a machine and is stored in one place) and the user's machines that hold its structure apart from its turns, and
// for a room held here only for its structure, the user's machines alone (structureAddresses).
func (d *Daemon) roomAddresses(r Room) []string {
	var out []string
	if !r.heldForStructure() {
		out = d.members.RoomPeers(r.RoomID, d.id.PeerID)
	}
	return append(out, d.structureAddresses(r)...)
}

// structureAddresses is the addresses of the machines of this machine's own user that a room
// is asked of for its structure (D-442, every non-cloud machine of a user holds the structure
// of the user's ordinary rooms): the machines that asked this one for its outlines, and, for a
// room held here only for its structure, the machines the user's room list names as having
// joined it and, for an ordinary room, the user's default machine, which hold its turns (D-443,
// the user's first machine is their default machine until the user designates another). The
// default is asked even of a room the list names no machine for, such as one only the user's
// cloud sessions joined. A machine that holds a room's structure asks only the user's own
// machines, and never a colleague's. A removed machine is not asked.
func (d *Daemon) structureAddresses(r Room) []string {
	if d.id == nil || !d.id.HasUser() {
		return nil
	}
	me := d.id.User
	machines := d.members.StructureMachines(r.RoomID, me)
	if r.heldForStructure() {
		if v, ok := d.members.roomEntryOf(me, r.RoomID); ok {
			machines = append(machines, v.Machines...)
		}
		if def := d.members.defaultMachine(me); def != "" && !d.members.IsEnclave(r.RoomID) {
			machines = append(machines, def)
		}
	}
	if len(machines) == 0 {
		return nil
	}
	st := d.members.UserState(me, nil)
	seen := map[string]bool{}
	var out []string
	for _, k := range machines {
		if k == d.id.PeerID || seen[k] || st.Machines[k].Removed {
			continue
		}
		seen[k] = true
		if e, _ := d.members.MachineEndpoint(k); e != "" {
			out = append(out, e)
		}
	}
	return out
}

// askedOnlyForStructure says whether addr is asked about no room for its turns: it is
// configured for no room, and is no sync target of a room whose turns this machine holds, so that
// every poll of it is for a room's structure, which this machine or the machine there holds
// apart from its turns. Such an address is polled at the quiet rate whatever its rooms do,
// since nobody waits on a room's structure (D-442).
func (d *Daemon) askedOnlyForStructure(addr string) bool {
	if slices.Contains(peerList(), addr) {
		return false
	}
	rooms, err := d.members.Rooms()
	if err != nil {
		return false
	}
	for _, r := range rooms {
		if !d.expelledFrom(r.RoomID) && slices.Contains(d.members.RoomPeers(r.RoomID, d.id.PeerID), addr) {
			return false
		}
	}
	return true
}

// roomTargets is the addresses this daemon tries for one room: those configured for the
// machine, which name no peer and are asked about every room, and the addresses of the
// room's guests.
func (d *Daemon) roomTargets(roomID string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(a string) {
		if a != "" && !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	if d.expelledFrom(roomID) {
		return nil
	}
	for _, a := range peerList() {
		add(a)
	}
	for _, a := range d.members.RoomPeers(roomID, d.id.PeerID) {
		add(a)
	}
	return out
}

// roomsToAsk is the rooms to pull from an address: those it is a guest's address in,
// and every room for an address configured for this machine, which names no peer. A room
// is never pulled from an address that is not one of its guests', so a guest of one
// room is not told about another.
//
// A room held here only for its structure is asked only of the user's own machines, and an
// address configured for this machine is asked about none of them.
func (d *Daemon) roomsToAsk(addr string, rooms []Room) []Room {
	if slices.Contains(peerList(), addr) {
		return slices.DeleteFunc(slices.Clone(rooms), Room.heldForStructure)
	}
	var out []Room
	for _, r := range rooms {
		if d.expelledFrom(r.RoomID) {
			continue
		}
		if slices.Contains(d.roomAddresses(r), addr) {
			out = append(out, r)
		}
	}
	return out
}

// syncPagesPerPoll is the most pages one poll of a room asks for, after which the next
// poll continues from what this machine then holds.
const syncPagesPerPoll = 1000

// pullRoom asks a peer for what this machine lacks of a room, a page at a time, until the
// peer says nothing more is waiting or a page leaves this machine holding what it held
// before (D-366, a sync answer carries a bounded page of events and the asker asks again
// from what it then holds).
func (d *Daemon) pullRoom(client *http.Client, addr string, room Room) (int, error) {
	// A machine an enclave does not admit asks for none of it (D-374).
	if d.members.IsEnclave(room.RoomID) && d.enclaveRefusal(d.members.EnclaveCustodians(room.RoomID)) != "" {
		return 0, nil
	}
	total := 0
	var last map[string]int64
	retirements := d.heldRetirements()
	answered := d.roomAnsweredAt(room.RoomID)
	for i := 0; i < syncPagesPerPoll; i++ {
		n, have, more, err := d.pullRoomPage(client, addr, room)
		total += n
		if err != nil || !more || (last != nil && sameHave(have, last)) {
			if err == nil && d.roomAnsweredAt(room.RoomID).After(answered) {
				d.noteExchanged(room.RoomID, retirements)
			}
			return total, err
		}
		last = have
	}
	return total, nil
}

// pullRoomPage asks a peer once, and says what this machine held when it asked and
// whether the peer left events out.
func (d *Daemon) pullRoomPage(client *http.Client, addr string, room Room) (int, map[string]int64, bool, error) {
	// addr is carried for reporting and for marking the peer seen. Where the
	// request actually goes was decided when the client was built.
	store, err := d.storeFor(room.RoomID)
	if err != nil {
		return 0, nil, false, err
	}
	d.mu.Lock()
	d.reviewRefusals(store, room.RoomID)
	// A room held here only for its structure counts the outlines it holds, and a room a
	// session here joined asks for the turns of those outlines whole (D-442).
	state := store.SyncState
	if room.heldForStructure() {
		state = store.StructureState
	}
	have, err := state(room.RoomID)
	d.mu.Unlock()
	if err != nil {
		return 0, nil, false, err
	}
	stored, more, err := d.pullRoomFrom(client, addr, room, store, have)
	return stored, have, more, err
}

// pullRoomFrom sends one request, from have, and stores what the answer carries.
func (d *Daemon) pullRoomFrom(client *http.Client, addr string, room Room, store *Store, have map[string]int64) (int, bool, error) {
	cred, err := signRequestAs(d.id, room.RoomID, AdvertisedEndpoint())
	if err != nil {
		return 0, false, err
	}
	skip, err := d.skipFor(store, addr, room.RoomID, have)
	if err != nil {
		return 0, false, err
	}
	// A room held here only for its structure is asked for as outlines, and keeps no window,
	// since a retention counts and deletes only turns whose text is held (D-442; D-364, a
	// daemon keeps of each room only the newest history its operator's configuration file
	// allows).
	structure := room.heldForStructure()
	window := d.retentionBytes()
	if structure {
		window = 0
	}
	body, _ := json.Marshal(syncRequest{
		Protocol: wireVersion, RoomID: room.RoomID, Have: have,
		PeerID: cred.PeerID, Timestamp: cred.Timestamp, Nonce: cred.Nonce, Signature: cred.Signature,
		Endpoint: cred.Endpoint, Signer: cred.Signer, Chain: cred.Chain,
		Window: window, Skip: skip, Outlines: structure,
	})
	resp, err := client.Post(peerURL("/sync"), "application/json", bytes.NewReader(body))
	if err != nil {
		return 0, false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusForbidden {
		// The room's guests revoked this machine's user, or revoked a guest through whom the
		// refusing machine's user reached this machine's user, and the refusal carries the room's
		// guest-list events, that revocation among them (D-241, an expelled user is told, through
		// the refusal that carries the revocation; D-483, a guest whose chain a revocation broke is told why by the machines that refuse them).
		var refusal revocationRefusal
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&refusal); err != nil || refusal.RoomID != room.RoomID {
			return 0, false, nil
		}
		d.mu.Lock()
		defer d.mu.Unlock()
		d.keepGuestEvents(store, room, addr, refusal.GuestEvents)
		return 0, false, nil
	}
	if resp.StatusCode == http.StatusUnauthorized {
		// Not a guest there, or no such room. Both are ordinary when a peer hosts
		// rooms we are not in, so this is not an error worth repeating every second.
		// It is remembered for the room, whose status says the guests are refusing
		// this machine when that is the last word from them (D-241).
		d.noteRoomRefused(room.RoomID)
		return 0, false, nil
	}
	if resp.StatusCode == http.StatusBadRequest {
		// An older build refuses a protocol newer than it reads with a sentence that
		// says so, and the person who can act on it is told which side to upgrade
		// (D-065, the daemon reads a range of wire versions).
		why, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		if strings.Contains(string(why), "reads protocol") {
			return 0, false, fmt.Errorf("peer %s — upgrade the older side", quotedName(strings.TrimSpace(string(why))))
		}
		// The peer wrote the body, and the error is printed into what a model reads, so it is written
		// as a quotation the body cannot close, as a name is (D-475, a name in cogmer's own words to a
		// model is written as a quotation).
		return 0, false, fmt.Errorf("peer refused the request: %s", quotedName(strings.TrimSpace(string(why))))
	}

	// An answer past the backstop is refused rather than read into memory, since a
	// daemon with a limit on its memory would be stopped while reading it at every poll
	// (D-366). A page is far smaller, so only a peer that does not page reaches it.
	var out syncResponse
	limited := &io.LimitedReader{R: resp.Body, N: syncAnswerLimit + 1}
	if err := json.NewDecoder(limited).Decode(&out); err != nil {
		if limited.N <= 0 {
			return 0, false, fmt.Errorf("peer answered with more than %d bytes, which this machine does not read", syncAnswerLimit)
		}
		return 0, false, err
	}
	// A peer speaking a protocol we cannot read is a condition to report, not to
	// guess at. Silently accepting unknown-shaped events is how a field means two
	// things. But an OLDER version we still understand is read, so that upgrading
	// is not a flag day for everyone at once (D-065).
	if !speaks(out.Protocol) {
		return 0, false, fmt.Errorf("peer speaks protocol v%d; this daemon reads v%d to v%d — upgrade the older side",
			out.Protocol, minWireVersion, wireVersion)
	}

	d.markPeerSeen(addr)
	d.noteRoomAnswered(room.RoomID)
	d.noteSessions(room.RoomID, answeringMachine(resp), out.Sessions)
	d.notePeerDropped(addr, room.RoomID, out.Dropped)
	// A colleague's machine that holds the room only for its structure is no sync target for its
	// turns, and is asked again only once its own request for the room's turns records it (D-103).
	if out.HoldsNoTurns {
		if err := d.members.ForgetColleagueRoomMachineAt(room.RoomID, addr, d.ownUser()); err != nil {
			log.Printf("sync: could not stop asking %s for %s: %v", addr, room.RoomName, err)
		}
		return 0, false, nil
	}

	d.mu.Lock()
	defer d.mu.Unlock()
	// The turns outside the window this machine keeps are recorded as deleted, and a turn
	// at or below what this machine deleted is never stored again (D-364).
	if len(out.Outside) > 0 && window > 0 {
		if _, err := store.RecordDropped(room.RoomID, out.Outside); err != nil {
			return 0, false, err
		}
	}
	// The turns of an enclave written before this machine's user was admitted are never
	// sent, and are recorded as deleted so that no machine is asked for them again (D-376).
	if len(out.Before) > 0 && d.members.IsEnclave(room.RoomID) {
		if _, err := store.RecordDropped(room.RoomID, out.Before); err != nil {
			return 0, false, err
		}
	}
	ownDropped, err := store.Dropped(room.RoomID)
	if err != nil {
		return 0, false, err
	}
	stored, rejected, unverified, notCounting, notGuest := 0, 0, 0, 0, 0
	ownStored := 0 // events this machine's own user wrote on another of their machines
	late, oldest := 0, time.Duration(0)
	noteAge := func(ev *Event) {
		at, err := time.Parse(time.RFC3339Nano, ev.Timestamp)
		if age := time.Since(at); err == nil && age > d.lateAfterOr() {
			late++
			oldest = max(oldest, age)
		}
	}
	// The room's structure, changes to the guest list and cutoffs, is taken first and
	// the list and the cutoffs computed again from it before any other event is judged,
	// so that a turn arriving with the invitation that admits its author, or with the
	// cutoff that lets it count, is judged by them in the same poll (D-235, a room's one guest list, changed by any guest through events in the room, decides whose events count) (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post).
	events := make([]Event, 0, len(out.Events))
	for i := range out.Events {
		events = append(events, fromWire(out.Events[i]))
	}
	// Of the structure, cutoffs come first, so that a change to the guest list past one is judged
	// with it.
	rank := func(t string) int {
		switch {
		case t == EventMachineCutoff:
			return 0
		case isStructureEventType(t):
			return 1
		}
		return 2
	}
	sort.SliceStable(events, func(i, j int) bool {
		return rank(events[i].EventType) < rank(events[j].EventType)
	})
	guestStored, cutoffStored, listRead := false, false, false
	var list *GuestList
	var trust *roomTrust
	heldAuthors := map[string]bool{}
	readList := func() {
		if listRead {
			return
		}
		listRead = true
		// The cutoffs are cached first, since a change to the guest list signed past its
		// machine's cutoff counts for nobody (D-220).
		if cutoffStored {
			if err := d.refreshCutoffs(store, room.RoomID); err != nil {
				log.Printf("sync: could not cache the cutoffs of %s: %v", room.RoomName, err)
			}
		}
		if guestStored || (cutoffStored && d.members.EventListed(room.RoomID)) {
			if _, err := d.refreshGuestList(store, room.RoomID); err != nil {
				log.Printf("sync: could not compute the guest list of %s: %v", room.RoomName, err)
			}
			// An invitation that lifts a revocation lets the events refused past its
			// cutoff count, so they are asked for at the next poll of any machine
			// (D-236).
			d.reviewRefusals(store, room.RoomID)
		}
		list = d.guestList(room.RoomID)
		trust = d.trustIn(room.RoomID)
	}
	defer readList()
	for i := range events {
		ev := events[i]
		if isRetainedType(ev.EventType) && ev.PeerSequence <= ownDropped[ev.signerKey()] {
			continue
		}
		structureChange := isStructureEventType(ev.EventType)
		if !structureChange {
			readList()
		}

		// §13 says events keep their origin through a relay, and until now that
		// was a rule with nothing enforcing it: an event arriving from one peer
		// claiming to originate with another was indistinguishable from one the
		// sender composed. The signature is made by the originating peer over the
		// event's own fields, so a relayer can carry it and cannot author it.
		//
		// Rejected rather than quarantined: a bad signature is not ambiguous the
		// way a sequence conflict is. There is no benign reading of it.
		if err := ev.Verify(); err != nil {
			log.Printf("sync: REJECTED event %.12s from %s — %v", ev.ID(), addr, err)
			rejected++
			continue
		}
		// An outline is for a room this machine holds only for its structure (D-442, every
		// non-cloud machine of a user holds the structure of the user's ordinary rooms). In a
		// room whose turns it holds, an outline in an answer is refused: stored, it would stand
		// in the room as a turn with no text. In a room held for its structure, a turn whole is
		// refused, since such a room holds no turn's text.
		if ev.Outline && !structure {
			log.Printf("sync: REJECTED event %.12s from %s — it is an outline, and this machine takes the room's events whole", ev.ID(), addr)
			rejected++
			continue
		}
		// An event of a type this build does not know is kept as its outline instead, since a later
		// release may count its type as structure and send it whole, and refused it would be asked
		// for again at every poll (D-513, an event of a type a machine does not know is kept and
		// passed on, and never shown or given to an assistant).
		if structure && !ev.Outline && !isKnownEventType(ev.EventType) {
			dg, err := ev.digest()
			if err != nil {
				rejected++
				continue
			}
			ev.Content, ev.Metadata, ev.Digest, ev.Outline = "", nil, hex.EncodeToString(dg[:]), true
		}
		if structure && !ev.Outline && !isStructureEventType(ev.EventType) {
			log.Printf("sync: REJECTED event %.12s from %s — it is a turn whole, and this machine holds only the room's structure", ev.ID(), addr)
			rejected++
			continue
		}
		// The room is a signed field, so an event signed for another room is that
		// room's, and stored here it would take the slot of this room's event with
		// the same signer and sequence.
		if ev.RoomID != room.RoomID {
			log.Printf("sync: REJECTED event %.12s from %s — it is signed for another room", ev.ID(), addr)
			rejected++
			continue
		}

		// A change to the guest list or a cutoff holds no conversation, so it is stored
		// whenever it verifies and its machine counts for its user (takeStructureEvent).
		if structureChange {
			res, refused, err := d.takeStructureEvent(store, &ev)
			if err != nil {
				return stored, false, err
			}
			if errors.Is(refused, errNotCounting) {
				notCounting++
				continue
			} else if refused != nil {
				log.Printf("sync: REJECTED event %.12s from %s — %v", ev.ID(), addr, refused)
				rejected++
				continue
			}
			switch res {
			case InsertStored:
				stored++
				if ev.EventType == EventMachineCutoff {
					cutoffStored = true
					// The next structure event of the answer is judged with this cutoff among
					// those the room holds, so that a change past it is not taken first.
					if err := d.refreshCutoffs(store, room.RoomID); err != nil {
						log.Printf("sync: could not cache the cutoffs of %s: %v", room.RoomName, err)
					}
				} else {
					guestStored = true
				}
				noteAge(&ev)
				if ev.PeerID == d.ownUser() {
					ownStored++
				}
			case InsertConflict:
				log.Printf("sync: CONFLICT from %s — %s sequence %d is already held by a different event; run `cogmer conflicts`",
					addr, PeerName(ev.signerKey()), ev.PeerSequence)
			}
			continue
		}

		// A valid signature proves the event came from the key it names. It does
		// not prove that key belongs to the person whose name is on it, and an
		// unverified origin is exactly the case where those differ. Refused at the
		// ORIGIN rather than at the sender, so a relayed event (§13) is judged by
		// who wrote it rather than by who carried it.
		//
		// Not stored, not quarantined, and not counted as seen: sync is a pull
		// against a watermark, so refusing simply leaves the events on offer. When
		// the two people verify, the next poll brings the whole backlog.
		//
		// The gate is by user: an event a machine signed for its user names the
		// user as its peer, so a colleague verified once is verified for every
		// machine of theirs, and the user's own events from another of the user's
		// machines pass as the user's own (D-054, verification gates synchronization and
		// injection, not just a marker), since a user is a master key that certifies each of
		// their machines (D-219). A guest the user did not verify passes
		// when a chain of vouches in the room joins them to somebody the user did, and the
		// vouches are signed by their authors' machines, so the machine that carried the
		// event can neither make nor stand in for one (D-470, a room accepts the people its
		// verified members verified).
		if !trust.acceptsEvent(ev.PeerID, ev.signerKey(), ev.PeerSequence) {
			unverified++
			// Only a guest is named on the page as held back, so that a machine sending events
			// signed by keys it made up adds nobody to it.
			if list != nil && list.Admitted[ev.PeerID] || list == nil && d.members.IsGuest(room.RoomID, ev.PeerID) {
				heldAuthors[ev.PeerID] = true
			}
			continue
		}

		// An event signed for a user is checked against what this machine holds
		// for that user: a chain that does not verify is refused, and a removed machine's
		// events past its cutoff and the events of a machine no custody record held here
		// certifies are not stored (D-220, a removal is a notice, and each room's cutoff is an
		// event the user's machines post). Neither is quarantined, and both stay on offer.
		if ev.forUser() {
			if err := d.judgeEvent(&ev); errors.Is(err, errNotCounting) {
				notCounting++
				d.refuse(store, &ev)
				continue
			} else if err != nil {
				log.Printf("sync: REJECTED event %.12s from %s — %v", ev.ID(), addr, err)
				rejected++
				continue
			}
		}

		// In a room that keeps its guest list as events, an event counts only when
		// its author is on the list, or was revoked and wrote it within the cutoff of
		// the machine that signed it (D-235, a room's one guest list, changed by any guest through events in the room, decides whose events count) (D-236, a revocation names the last turn that counts). One that
		// does not is left on offer, as an unverified author's is, so that an
		// invitation lifting the revocation brings it by ordinary sync. A room whose
		// list is room_guests has no such check, as before.
		if list != nil && !list.Counts(ev.PeerID, ev.signerKey(), ev.PeerSequence) {
			notGuest++
			d.refuse(store, &ev)
			continue
		}

		// Nothing below rewrites the peer, the signer or the sequence; doing so would
		// invalidate the signature, which is how that rule is enforced, and with it the
		// identifier every machine works out from them.
		res, err := store.Insert(&ev)
		if err != nil {
			return stored, false, err
		}
		switch res {
		case InsertStored:
			stored++
			noteAge(&ev)
			if ev.PeerID == d.ownUser() {
				ownStored++
			}
			registerImages(store, &ev)
			d.learnRoomMachine(room.RoomID, &ev)
			// Stored and shown, and withheld from every assistant until the records it
			// names are fetched, which is off this path (D-221, an event whose identity
			// version the receiver lacks is withheld from the assistant until fetched).
			d.noteLacking(ev, addr)
		case InsertConflict:
			log.Printf("sync: CONFLICT from %s — %s sequence %d is already held by a different event; run `cogmer conflicts`",
				addr, PeerName(ev.signerKey()), ev.PeerSequence)
		}
	}
	if unverified > 0 {
		// Said once per poll and made actionable: this is not a fault, it is the
		// gate doing its job, and what clears it is the user verifying the colleague,
		// or a colleague the user verified vouching for them. Silence here would look
		// like an empty room, so the page names them too.
		for p := range heldAuthors {
			d.held.note(room.RoomID, p)
		}
		log.Printf("sync: %d event(s) held back — their origin peer is UNVERIFIED and nobody you verified vouched for them. "+
			"An invitation link and its reply verify them; "+
			"their turns arrive in full once they do.", unverified)
	}
	if rejected > 0 {
		log.Printf("sync: %d event(s) from %s failed verification and were not stored", rejected, addr)
	}
	if notCounting > 0 {
		log.Printf("sync: %d event(s) from %s were not stored — the machine that signed them is removed past its cutoff",
			notCounting, addr)
	}
	if notGuest > 0 {
		log.Printf("sync: %d event(s) from %s were not stored — their author is not on %s's guest list, or wrote them past a revocation's cutoff",
			notGuest, addr, room.RoomName)
	}
	readList()
	if stored > 0 {
		d.roomStored(room.RoomID, false)
		d.notify()
	}
	if late > 0 {
		// Said once a poll, so that a turn that waited on a machine, such as one whose
		// nudges did not arrive, shows in the log (D-306, a machine nudges the machines it shares a room with when it writes an event).
		log.Printf("sync: %d event(s) of %s from %s arrived late, the oldest written %s ago",
			late, room.RoomName, shortEndpoint(addr), oldest.Round(time.Second))
	}
	if ownStored > 0 && !structure {
		// A turn this machine's user wrote on another of their machines reaches the
		// room's colleagues through this one, so it nudges them as its writer did
		// (D-306, a machine nudges the machines it shares a room with when it writes an event).
		// A room held here only for its structure reaches no colleague through this machine,
		// and nudges nobody (D-442).
		go d.nudgeRoomExcept(room.RoomID, addr)
	}
	return stored, out.More, nil
}

// errNotStructure refuses an event of a structure type that does not read as its kind.
var errNotStructure = errors.New("a change to the room's structure that is not one signed for a user")

// takeStructureEvent stores a change to the guest list or a cutoff, an event that verified and is
// signed for the room it is stored in, whenever its content reads as its kind and its machine
// counts for its user, whoever its author is to this machine: every guest computes the list and
// the cutoffs from the same events, and ResolveGuests and the user's records decide which of them
// count (D-235, a room's one guest list, changed by any guest through events in the room, decides whose events count) (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post). Only a machine that speaks for a user writes one, so one under
// an older scheme, or whose content does not read as its kind, is refused. refused says why the
// event was not taken, errNotCounting for a machine past its cutoff or not yet certified here,
// whose sequence is then recorded as refused, and err is a failure of the store. The caller
// computes the room's list and cutoffs again from what was stored. Called with d.mu held.
func (d *Daemon) takeStructureEvent(store *Store, ev *Event) (res InsertResult, refused, err error) {
	if !validStructureEvent(*ev) {
		return 0, errNotStructure, nil
	}
	if err := d.judgeEvent(ev); errors.Is(err, errNotCounting) {
		d.refuse(store, ev)
		return 0, err, nil
	} else if err != nil {
		return 0, err, nil
	}
	res, err = store.Insert(ev)
	return res, nil, err
}

// refuse records that this machine refused an event whose machine is past a cutoff
// or not yet certified by a custody record held here, or whose author is past a revocation's cutoff, so that the sequence is
// not offered again on every poll (D-236, a revocation names the last turn that
// counts). Called with d.mu held.
func (d *Daemon) refuse(store *Store, ev *Event) {
	if err := store.RecordRefusal(ev); err != nil {
		log.Printf("sync: could not record that %.12s was refused: %v", ev.ID(), err)
	}
}

// learnRoomMachine makes the machine that signed ev, a turn this machine stored, one of the room's
// sync targets when it is a passkey user's machine this machine has not recorded in the room. Its
// address is the relay of its user's domain by its key, where every passkey user's machine
// registers (D-342, a machine is reached through its domain's relay or at a hosted machine's
// certified public name), unless one of its requests gave an address. Without this, a machine whose
// turns reached this one only through another machine, such as a colleague's hosted machine added
// after this machine last heard from the colleague, would exchange nothing with this one while the
// machine between them is off, since neither would ever send the other a request (D-103, an address
// belongs to a machine). A cloud task's key is not one: a task reaches its user's machines, and
// none polls it.
//
// A room held here only for its structure records nothing, since it is asked only of the
// user's own machines (D-442).
func (d *Daemon) learnRoomMachine(roomID string, ev *Event) {
	if _, ok := d.members.RoomByID(roomID); !ok {
		return
	}
	if err := d.members.recordTurnMachine(d.id.PeerID, roomID, ev.signerKey(), ev.PeerID); err != nil {
		log.Printf("sync: could not record %s in the room: %v", PeerName(ev.signerKey()), err)
	}
}

// recordTurnMachine is learnRoomMachine for a machine that signed an event of the user's held
// in roomID: when it is a passkey user's machine that the user's chain certifies, and is neither
// self nor recorded in the room, it is recorded as one of the room's machines, at the address
// its requests gave or else at its domain's relay by its key.
func (m *Membership) recordTurnMachine(self, roomID, machine, user string) error {
	if machine == user || machine == self || !IsP256ID(user) || m.IsRoomMachine(roomID, machine) {
		return nil
	}
	if _, ok := m.UserState(user, nil).Machines[machine]; !ok {
		return nil
	}
	_, domain, err := splitUserID(user)
	if err != nil {
		return nil
	}
	pub, err := PublicFromPeerID(machine)
	if err != nil {
		return nil
	}
	if e, _ := m.MachineEndpoint(machine); e == "" {
		if err := m.SetMachineEndpoint(machine, user, relayEndpoint(pub, domain)); err != nil {
			return fmt.Errorf("recording where it listens: %w", err)
		}
	}
	return m.RecordRoomMachine(roomID, machine, user)
}

// outlineAskerRefusal says why a request for a room's outlines is refused, and is nil when its
// machine may take them: a machine of this machine's own user that is not a cloud session and
// counts for its user, being certified by a custody record held here and not removed (D-442,
// every non-cloud machine of a user holds the structure of the user's ordinary rooms). A
// colleague's machine is never sent an outline, and takes the room's turns from the machines
// that hold them. Called after verifyRequest, which has checked the chain and, in an enclave,
// that the enclave admits the machine (D-374).
func (d *Daemon) outlineAskerRefusal(req syncRequest) error {
	if d.id == nil || !d.id.HasUser() || req.PeerID != d.id.User {
		return errors.New("outlines are only for a machine of this machine's own user")
	}
	if req.Chain == nil {
		return errors.New("the request carries no chain")
	}
	link, err := d.members.checkLiveChain(req.PeerID, req.Signer, *req.Chain, time.Now())
	if err != nil {
		return err
	}
	if link.Kind != KindMachine || link.Machine != link.Signer {
		return errors.New("a cloud session holds no room's structure")
	}
	if ms, ok := d.members.UserState(req.PeerID, nil).Machines[link.Machine]; !ok || ms.Removed {
		return errors.New("the machine does not count for its user")
	}
	return nil
}
