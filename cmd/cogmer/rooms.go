package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"time"
)

// roomSummary is one room as the rooms pane lists it (D-289, every page of the view lists every
// room in a pane beside the room it shows). Everything in it is read from the
// snapshot the room's own page streams, so the list and the room never disagree.
type roomSummary struct {
	Name     string `json:"name"`
	ShowOnly bool   `json:"showOnly,omitempty"`
	// Sessions is how many sessions on this machine are in the room now, and Paused how many of those
	// are paused (D-462, pausing makes a session's turns private while the session goes on receiving
	// its room).
	Sessions int `json:"sessions"`
	Paused   int `json:"paused,omitempty"`
	// LastAt is when the room's newest turn was written, in RFC 3339, empty in a room
	// with no turn. LastBy names who wrote it as the room page names them, and LastMine
	// says it was this user's.
	LastAt   string `json:"lastAt,omitempty"`
	LastBy   string `json:"lastBy,omitempty"`
	LastMine bool   `json:"lastMine,omitempty"`
	// Theirs counts the colleagues' turns in the room that count, which the page compares
	// with the count it saw when the reader last looked, to say how many are new.
	Theirs int `json:"theirs"`
	// Waiting counts the turns no session on this machine has been given (D-204).
	Waiting int `json:"waiting"`
	// Colleagues is how many colleagues the room shows, and Reachable how many of them
	// this machine can reach now.
	Colleagues int `json:"colleagues"`
	Reachable  int `json:"reachable"`
	// NotJoined is how many colleagues were let in to the room while no machine of theirs has joined it
	// and no turn of theirs is in it, which Colleagues leaves out.
	NotJoined int `json:"notJoined,omitempty"`
	// Removed says the room's list expels this user (D-241).
	Removed bool `json:"removed,omitempty"`
	// Machines is the user's machines that keep the room's turns, this one marked: those the user's
	// room list names as having joined it, and the user's default machine for an ordinary room
	// (roomKeepers), so that the pane says where each room is held (D-375, a user's page reads each
	// ordinary room of theirs from a machine of theirs that holds it).
	Machines []roomMachine `json:"machines,omitempty"`
	// Elsewhere says this machine does not hold the room, which another of the user's machines
	// does, and RoomID is then its identifier, by which the page asks to read it there. Enclave
	// says such a room is an enclave, which the page does not read from here.
	Elsewhere bool   `json:"elsewhere,omitempty"`
	RoomID    string `json:"roomId,omitempty"`
	Enclave   bool   `json:"enclave,omitempty"`
	// Cloud says such a room was joined only from the user's cloud sessions, and no other machine of
	// the user's keeps its turns, not even a default, so the page cannot read it (D-450, the machine
	// that answers a cloud task's fetch of the user's lists writes the task's rooms onto them).
	Cloud bool `json:"cloud,omitempty"`
	// Structure says this machine holds the room only for its structure, and the pane links to its
	// page of the room's structure (D-442, every non-cloud machine of a user holds the structure of
	// the user's ordinary rooms).
	Structure bool `json:"structure,omitempty"`
	// Joining says the user accepted an invitation to the room by link on this machine and the
	// inviting user has not let them in yet, and Offered that the inviting user let them in and this
	// machine does not hold the room, so that a session joins it by name; From names that colleague as
	// the user knows them (D-464, accepting an invitation by link is a pending join). Neither has a
	// page of its own.
	Joining bool   `json:"joining,omitempty"`
	Offered bool   `json:"offered,omitempty"`
	From    string `json:"from,omitempty"`
	// Reply is, for a room the user is joining, the reply link to send the colleague, which the pane
	// offers to copy again, since a colleague who lost it would otherwise recover it only by opening
	// the invitation again. It is no secret (D-404, an invitation link and its reply verify two
	// colleagues over a channel they trust, with no call).
	Reply string `json:"reply,omitempty"`
	// LetIn is, for a room this machine holds, the colleague who let the user in to it while the user
	// has not brought Claude in yet, as the room's page names them (letInBy).
	LetIn string `json:"letIn,omitempty"`
	// Host is, for a room a colleague let the user in to that no session of the user's has joined, where
	// that colleague's machine runs, in the one line a user is shown before taking part in the room
	// (D-506, a colleague is shown where a newcomer's machine runs before admitting them), from what the
	// user's machines keep of the colleague.
	Host string `json:"host,omitempty"`
}

// roomMachine is one of the user's machines that joined a room: the name its user gave it, its key
// as a relay address writes it, which a page dials, and whether it is this machine.
type roomMachine struct {
	Name string `json:"name"`
	Key  string `json:"key"`
	Here bool   `json:"here,omitempty"`
}

// roomSummaries lists every room on this machine, and every other room on the user's room list
// that another of the user's machines or a cloud session of the user's joined, the most recently active first and rooms with no
// turn last, by name among equals. A cloud session's daemon lists only the rooms it holds, since
// its page is the session's own (D-382).
func (d *Daemon) roomSummaries() ([]roomSummary, error) {
	rooms, err := d.members.Rooms()
	if err != nil {
		return nil, err
	}
	var listed map[string]roomEntry
	if d.id.HasUser() && !d.cloudPageOnly() {
		listed = d.members.lists(d.id.User).rooms
	}
	machines := d.ownMachineNames()
	out := make([]roomSummary, 0, len(rooms)+len(listed))
	held := map[string]bool{}
	for _, r := range rooms {
		st, err := d.snapshot(r)
		if err != nil {
			return nil, err
		}
		s := summarize(r, st)
		s.Machines = d.roomMachines(d.roomKeepers(r.RoomID, listed[r.RoomID]), machines)
		held[r.RoomID] = true
		out = append(out, s)
	}
	for id, v := range listed {
		if held[id] || (len(v.Machines) == 0 && !v.Cloud) {
			continue
		}
		_, structure := d.members.StructureRoomByID(id)
		keepers := d.roomKeepers(id, v)
		out = append(out, roomSummary{Name: firstNonEmpty(v.Name, id), RoomID: id, Elsewhere: true,
			Enclave: v.Enclave != nil, Machines: d.roomMachines(keepers, machines), Cloud: v.Cloud && !d.keptElsewhere(keepers),
			Structure: structure})
		held[id] = true
	}
	// A cloud session's page is the session's own, and lists only the rooms it holds (D-382).
	if d.id.HasUser() && !d.cloudPageOnly() && !d.isTask() {
		out = append(out, d.pendingRooms(held, time.Now())...)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].LastAt != out[j].LastAt {
			return out[i].LastAt > out[j].LastAt
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// roomKeepers is the keys of the user's machines that keep the turns of the room roomID, whose entry
// on the user's room list is v: those the entry names as having joined it, and, for an ordinary
// room, the user's default machine, which keeps the turns of every ordinary room the user is in
// (D-443, the user's first machine is their default machine, which joins every ordinary room and
// keeps its turns until the user designates another). A cloud session's daemon names no default,
// since it lists only the rooms it holds (D-382).
func (d *Daemon) roomKeepers(roomID string, v roomEntry) []string {
	keys := slices.Clone(v.Machines)
	if !d.id.HasUser() || d.cloudPageOnly() || v.Enclave != nil || d.members.IsEnclave(roomID) {
		return keys
	}
	if def := d.members.defaultMachine(d.id.User); def != "" && !slices.Contains(keys, def) {
		keys = append(keys, def)
	}
	return keys
}

// keptElsewhere reports whether keys names a machine other than this one.
func (d *Daemon) keptElsewhere(keys []string) bool {
	return slices.ContainsFunc(keys, func(k string) bool { return k != d.id.PeerID })
}

// ownMachineNames is the name of each current machine of the user, by key.
func (d *Daemon) ownMachineNames() map[string]string {
	out := map[string]string{}
	if !d.id.HasUser() {
		return out
	}
	for k, c := range d.members.countingMachines(d.id.User) {
		out[k] = c.Name
	}
	return out
}

// roomMachines is the machines of keys as the pane names them, this machine first. A machine the
// user's records do not name is left out, since the page could not say which it is.
func (d *Daemon) roomMachines(keys []string, names map[string]string) []roomMachine {
	var out []roomMachine
	for _, k := range keys {
		name, ok := names[k]
		pub, err := PublicFromPeerID(k)
		if !ok || err != nil {
			continue
		}
		m := roomMachine{Name: name, Key: relayKey(pub), Here: k == d.id.PeerID}
		if m.Here {
			out = append([]roomMachine{m}, out...)
		} else {
			out = append(out, m)
		}
	}
	return out
}

func summarize(r Room, st uiState) roomSummary {
	s := roomSummary{Name: r.RoomName, ShowOnly: r.ShowOnly, Sessions: st.SessionsInRoom, Paused: st.PausedSessions, Removed: st.Removed != nil, LetIn: st.LetIn, Host: st.LetInHost}
	var last time.Time
	for _, e := range st.Events {
		// Only a turn counts: a change to the guest list and a session leaving the room are lines of
		// the room that nobody's assistant is given (D-521).
		if !isTurnType(e.EventType) || e.Marked != "" {
			continue
		}
		if !e.Mine {
			s.Theirs++
		}
		if e.NotInSession {
			s.Waiting++
		}
		t, err := time.ParseInLocation("2006-01-02 15:04:05", e.At, time.Local)
		if err != nil || !t.After(last) {
			continue
		}
		last = t
		s.LastAt = t.Format(time.RFC3339)
		s.LastMine = e.Mine
		s.LastBy = shownAuthor(e)
	}
	// Each colleague counts once, whether a line of the room's machines stands for them or they are
	// a guest the user accepts, verified or vouched for (D-470, a room accepts the people its
	// verified members verified), whose turns may reach this machine through another's.
	colleagues, reachable := map[string]bool{}, map[string]bool{}
	// A colleague the user reached only through a guest whose link broke is unreachable whatever their
	// machine answers, since new turns no longer pass between them, as the room's list says (D-483, a
	// guest whose chain a revocation broke is told why by the machines that refuse them).
	broken := brokenUsers(st.ChainsBroken)
	for _, p := range st.Peers {
		if p.Own {
			continue
		}
		if p.PeerID == "" {
			s.Colleagues++
			if p.Online {
				s.Reachable++
			}
			continue
		}
		colleagues[p.PeerID] = true
		if (p.Online || p.Through) && !broken[p.PeerID] {
			reachable[p.PeerID] = true
		}
	}
	for _, g := range st.Guests {
		if !g.Self && g.State == "guest" && (g.Verified || g.Vouched != "") {
			colleagues[g.PeerID] = true
		}
	}
	// A colleague let in whose machine has not joined the room and who has written nothing in it is
	// counted apart, as let in with no session yet, since nothing of theirs is there to reach, and
	// counting them as unreachable reads as a fault until a session of theirs joins.
	for _, g := range st.Guests {
		if colleagues[g.PeerID] && !g.Joined && !g.TookPart {
			delete(colleagues, g.PeerID)
			delete(reachable, g.PeerID)
			s.NotJoined++
		}
	}
	s.Colleagues += len(colleagues)
	s.Reachable += len(reachable)
	return s
}

// shownAuthor names a turn's writer as the room page does: the label this user gave, then
// the name the writer gave themselves, then the name derived from the key (D-094).
func shownAuthor(e uiEvent) string {
	switch {
	case e.Mine:
		return "you"
	case e.Label != "":
		return e.Label
	case e.Display != "":
		return e.Display
	}
	return e.PeerName
}

// handleRooms answers with the list of rooms. It is a read of what each room's stream
// sends, so it is not guarded (D-087).
func (d *Daemon) handleRooms(w http.ResponseWriter, r *http.Request) {
	list, err := d.roomSummaries()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if pageRunsNoSessions(r) {
		for i := range list {
			list[i].Waiting = 0
		}
	}
	writeJSON(w, list)
}

// handleRoomsStream pushes the list of rooms whenever any room changes, as /stream does
// for one room.
func (d *Daemon) handleRoomsStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	ch := d.subscribe()
	defer d.unsubscribe(ch)
	send := func() bool {
		list, err := d.roomSummaries()
		if err != nil {
			return false
		}
		buf, err := json.Marshal(list)
		if err != nil {
			return false
		}
		fmt.Fprintf(w, "data: %s\n\n", buf)
		flusher.Flush()
		return true
	}
	if !send() {
		return
	}
	// Reachability changes without a room changing, so the list is also sent on the
	// heartbeat, which keeps intermediaries from closing an idle stream as well.
	beat := time.NewTicker(20 * time.Second)
	defer beat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ch:
			if !send() {
				return
			}
		case <-beat.C:
			if !send() {
				return
			}
		}
	}
}
