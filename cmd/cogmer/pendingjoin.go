package main

import (
	"fmt"
	"log"
	"sort"
	"time"
)

// --- accepting an invitation by link is a pending join (D-464) ---
//
// A user who accepts a colleague's invitation by link has said they want to be in the room, so the
// room is on their pages from that moment, as joining and waiting for the colleague to let them in.
// When the colleague confirms the reply, the colleague's machine offers the room (D-105, an
// invitation is delivered to a paired guest as an offer), and the user's default machine, when it
// is the machine that accepted, joins the room and keeps its turns with no session there, as it
// keeps every other ordinary room of the user's (D-443, the user's first machine is their default
// machine, which joins every ordinary room and keeps its turns). No session joins by any of this
// alone (D-016, a session is in one room at most, and never joins a second): the user brings Claude in
// from a session of their choosing, which may be one where they asked before being let in (D-466, a
// session whose user sent the join with an invitation before being let in joins the room once let in).

// acceptedInvitation is the invitation this machine's user accepted by link on this machine to
// roomID from host, the user whose machine offers it, when one is kept. The offer's sender is the
// user its chain proved, and the invitation names the inviter's key that the user confirmed with
// their passkey, so a match is the colleague the user accepted offering the room the user accepted.
func (d *Daemon) acceptedInvitation(roomID, host string, now time.Time) (linkAwaiting, bool) {
	d.links.mu.Lock()
	defer d.links.mu.Unlock()
	for _, a := range d.linkAwaitingLocked(now) {
		if a.Room == roomID && a.Inviter == host {
			return a, true
		}
	}
	return linkAwaiting{}, false
}

// markAdmitted records, on each invitation this machine's user accepted to roomID from host, that the
// inviting user's machine has offered the room, so that the invitation's page, opened again, says the
// user is let in rather than waiting.
func (d *Daemon) markAdmitted(roomID, host string, now time.Time) {
	d.links.mu.Lock()
	defer d.links.mu.Unlock()
	all := d.linkAwaitingLocked(now)
	changed := false
	for k, a := range all {
		if a.Room == roomID && a.Inviter == host && a.Admitted.IsZero() {
			a.Admitted = now.UTC()
			all[k] = a
			changed = true
		}
	}
	if changed {
		if err := d.writeLinkFile(linkAwaitingFile, all); err != nil {
			log.Printf("link: that %s let you in was not kept: %v", PeerName(host), err)
		}
	}
}

// keepAcceptedOffer has this machine join the room o offers and keep its turns with no session here,
// when this machine is its user's default and its user accepted the invitation to that room from o's
// sender by link on this machine. An enclave is left as an offer, since the default joins no enclave
// for being the default (D-374, an enclave is a room type fixed at creation). A room this machine
// holds already, for its turns or its structure, is left as it is: keepAsDefault keeps a room held
// for its structure. It reports whether it joined the room.
func (d *Daemon) keepAcceptedOffer(o Offer, now time.Time) bool {
	id := d.id
	if !id.HasUser() || id.Chain == nil || id.Chain.IsTask() || d.isTask() || inCloudContainer() || o.Enclave != nil ||
		d.members.IsEnclave(o.RoomID) || d.members.defaultMachine(id.User) != id.PeerID {
		return false
	}
	if _, ok := d.acceptedInvitation(o.RoomID, o.Host, now); !ok {
		return false
	}
	if _, held := d.members.RoomByID(o.RoomID); held {
		return false
	}
	if _, held := d.members.StructureRoomByID(o.RoomID); held {
		return false
	}
	if err := d.members.keepOffered(id, o); err != nil {
		log.Printf("offer: %s was not kept on this machine: %v", o.RoomName, err)
		return false
	}
	// The room goes on the user's room list with this machine as one that joined it, as a session's
	// join puts it there, so that the user's other machines hold its structure and a later default
	// keeps it as it keeps every ordinary room of the user's (D-442, every non-cloud machine of a user
	// holds the structure of the user's ordinary rooms; D-443, the user's first machine is their
	// default machine until the user designates another).
	if err := d.members.RecordRoomOnList(id, o.RoomID, o.RoomName, withMachine(id.PeerID)); err != nil {
		log.Printf("offer: %s was kept here, but your other machines were not told: %v", o.RoomName, err)
	}
	log.Printf("OFFER %s from %s — this machine is your default, so it joins the room and keeps its turns; no session joins until you bring one in",
		o.RoomName, PeerName(o.Host))
	return true
}

// keepAcceptedOffers is keepAcceptedOffer for every offer this machine holds, such as one that
// reached it through the user's lists from another machine of the user's that the colleague's
// machine told, or one held while another machine was the default.
func (d *Daemon) keepAcceptedOffers() {
	now := time.Now()
	kept := false
	for _, o := range d.members.Offers() {
		if d.keepAcceptedOffer(o, now) {
			kept = true
		}
	}
	if kept {
		d.notify()
	}
}

// keepOffered records the room o offers as one this machine keeps as the user's default with no
// session here, as joining from the offer records it, except that no session is bound and no choice
// of show-only is made, which the first session here to join the room makes (D-200, each machine
// joins a room show-only or not, and its choice never changes). The offering colleague is recorded
// as a guest at the address the offer gave, and as the room's first machine to ask, under their
// identifier until their machine's own request names it, as a join from an invitation records them,
// and the user is recorded as a guest, so that the user's other machines and cloud sessions that ask
// this one for the room are admitted. The offer itself is kept, so that a session here or on another
// machine of the user's joins the room by name.
func (m *Membership) keepOffered(id *Identity, o Offer) error {
	if !isRoomID(o.RoomID) {
		return fmt.Errorf("the room's identifier %.64q is not one a room can have", o.RoomID)
	}
	if _, err := m.db.Exec(`
		INSERT INTO rooms (room_id, room_name, state, created_at) VALUES (?,?,'kept',?)
		ON CONFLICT(room_id) DO NOTHING`,
		o.RoomID, o.RoomName, time.Now().UTC().Format(time.RFC3339)); err != nil {
		return err
	}
	if err := m.SetPeerEndpoint(o.Host, o.Endpoint); err != nil {
		return err
	}
	if err := m.Invite(o.RoomID, o.Host); err != nil {
		return err
	}
	if err := m.RecordRoomMachine(o.RoomID, o.Host, o.Host); err != nil {
		return err
	}
	return m.Invite(o.RoomID, id.User)
}

// pendingRooms is the rooms the rooms pane lists that no machine of the user's holds yet: each
// invitation the user accepted by link on this machine whose room the inviting user has not yet
// offered, as joining, and each room offered to the user that this machine does not hold, as let
// in. held is the identifiers of the rooms the pane lists already.
func (d *Daemon) pendingRooms(held map[string]bool, now time.Time) []roomSummary {
	var out []roomSummary
	offered := map[string]bool{}
	for _, o := range d.members.Offers() {
		offered[o.RoomID] = true
		if held[o.RoomID] {
			continue
		}
		held[o.RoomID] = true
		out = append(out, roomSummary{Name: o.RoomName, RoomID: o.RoomID, Offered: true,
			From: d.members.ShownAs(o.Host), Enclave: o.Enclave != nil, Host: d.inviterHostLine(o.RoomID, o.Host, now)})
	}
	d.links.mu.Lock()
	awaits := d.linkAwaitingLocked(now)
	d.links.mu.Unlock()
	keys := make([]string, 0, len(awaits))
	for k := range awaits {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		a := awaits[k]
		if held[a.Room] || offered[a.Room] || !a.Admitted.IsZero() {
			continue
		}
		held[a.Room] = true
		out = append(out, roomSummary{Name: a.RoomName, RoomID: a.Room, Joining: true, From: d.members.calledOrKey(a.Inviter), Reply: a.Reply})
	}
	return out
}

// pendingJoinNamed is the invitation the user accepted by link on this machine to a room named name
// that the inviting user has not let them in to yet, when there is one, as the room list shows it
// joining (D-464, accepting an invitation by link is a pending join).
func pendingJoinNamed(m *Membership, name string, now time.Time) (linkWaiting, bool) {
	for _, w := range pendingJoins(m, linkAwaitingIn(homeDir(), now)) {
		if w.RoomName == name {
			return w, true
		}
	}
	return linkWaiting{}, false
}

// pendingJoinText is what the join command says for a room the user is joining and has not been let
// in to yet: that they wait for the inviting user, and that the same command joins once that user
// opens the reply, with the reply to send again.
func pendingJoinText(w linkWaiting) string {
	from := nameOrColleague(w.From)
	s := fmt.Sprintf("You are waiting for %s to let you in to %s, so this session has not joined it yet.\n", from, w.RoomName) +
		fmt.Sprintf("%s lets you in by opening the reply you were given when you accepted the invitation. Once they have, send /cogmer:room-join %s again and this session joins.\n", capitalize(from), w.RoomName)
	if w.Reply != "" {
		s += fmt.Sprintf("If you have not sent the reply yet, send it to %s the way the invitation reached you:\n\n  %s\n", from, w.Reply)
	}
	return s
}
