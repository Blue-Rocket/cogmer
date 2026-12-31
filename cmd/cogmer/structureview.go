package main

import (
	"sort"
	"strings"
	"time"
)

// structureView is the page of a room this machine holds only for its structure: the room's
// guests and whether each is verified, when each guest's machines last wrote and how many turns,
// every removal and revocation, and which of the user's machines keeps its turns, and no turn's
// text (D-442, every non-cloud machine of a user holds the structure of the user's ordinary rooms,
// so that any of the user's machines can show who is in a room and which machines hold its turns).
type structureView struct {
	Guests []structureGuest `json:"guests"`
	// Changes is every revocation of a guest and every cutoff of a removed machine the room holds,
	// oldest first (D-236, a revocation names the last turn of each of the revoked user's machines
	// that counts; D-220, a removal is a notice, and each room's cutoff is an event the user's
	// machines post).
	Changes []structureChange `json:"changes,omitempty"`
	// Keepers is the user's machines that keep the room's turns: those the user's room list names as
	// having joined the room (D-449, a machine whose last session leaves a room keeps its turns and
	// its place on the user's room list), and the user's default machine for an ordinary room, a
	// room only the user's cloud sessions joined among them (roomKeepers; D-443, the user's first
	// machine is their default machine, which joins every ordinary room and keeps its turns).
	Keepers []roomMachine `json:"keepers,omitempty"`
	// Readable says this machine's page reads the room's turns from one of the keepers, at the
	// room's own address, which it does for an ordinary room and never for an enclave (D-375, a
	// user's page reads each ordinary room of theirs from a machine of theirs that holds it, and an
	// enclave only where the page's machine holds it). Enclave says the room is one.
	Readable bool `json:"readable,omitempty"`
	Enclave  bool `json:"enclave,omitempty"`
	// Waits says, for an enclave, which removed machines of the user's it waits for a cutoff for,
	// which only the user's machines the enclave admits post (D-444, each machine of the user that
	// finds no cutoff following from a removal notice in a room whose structure it holds posts one).
	Waits string `json:"waits,omitempty"`
}

// structureGuest is one guest of the room, or one writer the guest list does not name, with how
// many of their turns the room holds and when the newest was written.
type structureGuest struct {
	Name     string `json:"name"`
	PeerName string `json:"peerName,omitempty"`
	PeerID   string `json:"peerId"`
	Self     bool   `json:"self,omitempty"`
	Verified bool   `json:"verified"`
	// Vouched is how a guest the user did not verify and accepts through a vouch came in, as the
	// room page's list gives it (D-470, a room accepts the people its verified members verified).
	Vouched string `json:"vouched,omitempty"`
	// State is the guest's state as the room page's list gives it, "guest", "removed" or
	// "unsettled", and empty for a writer the list does not name.
	State     string `json:"state,omitempty"`
	Turns     int    `json:"turns"`
	LastWrote string `json:"lastWrote,omitempty"`
}

// structureChange is one revocation or cutoff: when it was written, by whom, and what it did.
type structureChange struct {
	At   string `json:"at"`
	By   string `json:"by"`
	Text string `json:"text"`
}

// structureRoomFromPath resolves /structure/<name> to a room this machine holds only for its
// structure. A cloud session holds none (D-245, a cloud session takes its user's lists only from
// one of the user's machines).
func (d *Daemon) structureRoomFromPath(path string) (Room, bool) {
	name := strings.TrimPrefix(path, "/structure/")
	if name == path || name == "" || d.cloudPageOnly() {
		return Room{}, false
	}
	return d.members.FindStructureRoom(name)
}

// structureSnapshot is the page of a room this machine holds only for its structure, as the view's
// stream sends it. It carries no turn, so no turn's text reaches the page whatever the room's
// database holds; each turn is counted toward its writer. A turn of a machine no custody record held
// here certifies is counted nowhere, as the room page shows it nowhere.
func (d *Daemon) structureSnapshot(cur Room) (uiState, error) {
	store, err := d.storeFor(cur.RoomID)
	if err != nil {
		return uiState{}, err
	}
	d.mu.Lock()
	evs, err := store.ListRoom(cur.RoomID)
	d.mu.Unlock()
	if err != nil {
		return uiState{}, err
	}
	self := d.id.Peer()
	// One name for each user throughout the room's page (D-471; D-316).
	shownAs := d.namerIn(cur.RoomID, nil)
	now := time.Now()
	judge := d.standingsFor(cur.RoomID)
	turns, last := map[string]int{}, map[string]time.Time{}
	sv := &structureView{}
	for _, e := range evs {
		if judge.of(e) == standingHidden || e.EventType == EventUserImage || e.EventType == EventSessionLeft || !isKnownEventType(e.EventType) {
			continue
		}
		t, terr := time.Parse(time.RFC3339Nano, e.Timestamp)
		if isStructureEventType(e.EventType) {
			if e.EventType != GuestRevoke && e.EventType != EventMachineCutoff {
				continue
			}
			at := e.Timestamp
			if terr == nil {
				at = t.Local().Format("2006-01-02 15:04")
			}
			sv.Changes = append(sv.Changes, structureChange{At: at, By: shownAs(e.PeerID), Text: d.structureText(e, shownAs)})
			continue
		}
		turns[e.PeerID]++
		if terr == nil && t.After(last[e.PeerID]) {
			last[e.PeerID] = t
		}
	}
	listed := map[string]bool{}
	for _, g := range d.guestView(store, cur.RoomID) {
		listed[g.PeerID] = true
		sv.Guests = append(sv.Guests, structureGuest{Name: g.Name, PeerName: g.PeerName, PeerID: g.PeerID, Self: g.Self,
			Verified: g.Verified, Vouched: g.Vouched, State: g.State})
	}
	var unlisted []string
	for u := range turns {
		if !listed[u] {
			unlisted = append(unlisted, u)
		}
	}
	sort.Strings(unlisted)
	for _, u := range unlisted {
		g := structureGuest{Name: shownAs(u), PeerID: u, Self: u == self, Verified: u == self || d.members.IsVerified(u)}
		if !g.Self && g.Name != PeerName(u) {
			g.PeerName = PeerName(u)
		}
		sv.Guests = append(sv.Guests, g)
	}
	for i := range sv.Guests {
		g := &sv.Guests[i]
		g.Turns = turns[g.PeerID]
		if t, ok := last[g.PeerID]; ok {
			g.LastWrote = turnTime(t, now)
		}
	}
	sv.Enclave = d.members.IsEnclave(cur.RoomID)
	if d.id.HasUser() {
		if v, ok := d.members.lists(d.id.User).rooms[cur.RoomID]; ok {
			sv.Keepers = d.roomMachines(d.roomKeepers(cur.RoomID, v), d.ownMachineNames())
			sv.Enclave = sv.Enclave || v.Enclave != nil
		}
	}
	sv.Readable = len(sv.Keepers) > 0 && !sv.Enclave && d.readsElsewhere(cur.RoomName)
	if sv.Enclave {
		sv.Waits = d.cutoffWaitNote(cur.RoomID)
	}
	return uiState{Room: cur.RoomID, RoomName: cur.RoomName, SelfPeerID: self, Structure: sv}, nil
}
