package main

import (
	"encoding/json"
	"net/http"
	"time"
)

// A session that leaves its room writes an event into the room saying so, which every colleague's
// page shows as a line of the room and every colleague's session is told of once, so that a colleague
// and their assistant tell a colleague who left from one whose session is quiet (D-521, a session
// leaving its room is recorded in the room for every colleague). The event changes nobody's place on
// the guest list: the user who left is still let in, and a session of theirs may join again.

// sessionLeftText is the line a room's page shows, under the name of the user whose session left.
const sessionLeftText = "a session left the room"

// sessionLeftRequest names the session of this machine that left its room.
type sessionLeftRequest struct {
	Session string `json:"session"`
}

// handleSessionLeft writes that a session of this machine left its room, once the membership records
// it as left. A session that is not recorded as having left writes nothing, so that no request makes
// the room say a session left that is still in it.
func (d *Daemon) handleSessionLeft(w http.ResponseWriter, r *http.Request) {
	var req sessionLeftRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil || req.Session == "" {
		http.Error(w, "the request names no session", http.StatusBadRequest)
		return
	}
	room, left, bound := d.members.SessionBinding(req.Session)
	if !bound || !left || room.RoomID == "" {
		http.Error(w, "that session has not left a room", http.StatusConflict)
		return
	}
	store, err := d.storeFor(room.RoomID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	d.mu.Lock()
	_, err = d.appendLocal(store, room, req.Session, EventSessionLeft, "", nil)
	d.mu.Unlock()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	d.notify()
	writeJSON(w, map[string]bool{"written": true})
}

// lastLeftTimes is, for each user with an event in room saying a session of theirs left it, when the
// latest of them says it was written.
func (s *Store) lastLeftTimes(room string) map[string]time.Time {
	out := map[string]time.Time{}
	rows, err := s.db.Query(`SELECT peer_id, timestamp FROM events WHERE room_id = ? AND event_type = ?`, room, EventSessionLeft)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var u, ts string
		if rows.Scan(&u, &ts) != nil {
			continue
		}
		t, err := time.Parse(time.RFC3339Nano, ts)
		if err == nil && t.After(out[u]) {
			out[u] = t
		}
	}
	return out
}

// SessionLeftEvents is every event in room saying a session left it, in the room's order.
func (s *Store) SessionLeftEvents(room string) ([]Event, error) {
	rows, err := s.db.Query(`SELECT `+selectCols+` FROM events WHERE room_id = ? AND event_type = ?
		`+orderBy, room, EventSessionLeft)
	if err != nil {
		return nil, err
	}
	return scanEvents(rows)
}

// GuestEventsOfKind is every change of kind to a room's guest list, whoever signed it, in the room's
// order.
func (s *Store) GuestEventsOfKind(room, kind string) ([]Event, error) {
	rows, err := s.db.Query(`SELECT `+selectCols+` FROM events
		WHERE room_id = ? AND event_type = ? AND content IS NOT NULL
		`+orderBy, room, kind)
	if err != nil {
		return nil, err
	}
	return scanEvents(rows)
}

// withPresence sets, on each colleague's line of a room's reachability, what the line says of their
// sessions in the room (presenceOf), from the turns and the departures the room holds.
func (d *Daemon) withPresence(roomID string, ps []uiPeer) []uiPeer {
	store, err := d.storeFor(roomID)
	if err != nil {
		return ps
	}
	turns, left := store.lastTurnTimes(roomID), store.lastLeftTimes(roomID)
	now := time.Now()
	for i := range ps {
		ps[i].Presence = presenceOf(ps[i], turns[ps[i].PeerID], left[ps[i].PeerID], now)
	}
	return ps
}

// presenceOf is what a colleague's line says of their sessions in the room, worked out once for the
// room's page and the room status alike: that a session of theirs is in it, that their last session
// in it left, with when, that none of theirs has joined it, or that none is in it, each only from
// what every reachable machine of theirs reported of its sessions in the room within the time in
// which it counts as reachable. A report that lapsed says nothing, since a lapse is not a departure
// (D-133, presence is not membership), and a colleague no machine of theirs reaches is described by
// the reachability line alone.
func presenceOf(p uiPeer, lastTurn, lastLeft, now time.Time) string {
	if p.Own || p.PeerID == "" || !p.Online || !p.sessionsKnown {
		return ""
	}
	switch {
	case p.Sessions > 0:
		return "a session of theirs is in the room"
	case !lastLeft.IsZero() && !lastLeft.Before(lastTurn):
		return "their session left the room at " + turnTime(lastLeft, now)
	case lastTurn.IsZero():
		return "their machine has the room, and no session of theirs is in it yet"
	}
	return "no session of theirs is in the room on the machines this one reaches"
}
