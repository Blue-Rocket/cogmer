package main

import (
	"sort"
	"strings"
	"time"
)

// journey is how far a user is from a first shared room, as far as this machine can tell.
type journey struct {
	HasUser     bool
	Peers       int    // peers this machine knows
	Verified    int    // of them, those verified
	Unverified  string // the name of one that was not, when none was
	InRoom      bool   // this session is in a room
	MachineRoom bool   // this machine holds a room, whether or not this session is in it
	Others      bool   // somebody besides this user may enter that room
	Awaiting    string // whom an invitation by link this machine made is for, while it awaits its reply
}

// nextStep is the one line that says what a user does next on the way to a first shared room, or
// nothing once they are there. It is the same line from every command that shows it, so that a
// user told what to do next by one command is not told something else by another. A user with no
// identity is told by the command that needs one, which opens the page that makes it. A user who
// knows no colleague is told the step the identity page shows open: making a room until this
// machine holds one, whichever session it is asked from, then inviting a colleague, or letting
// them in once an invitation by link awaits its reply (D-429, with no command waiting, the
// identity page shows the next step of making a room, inviting a colleague and letting them in),
// since an invitation link and its reply verify a colleague (D-404, an invitation link and its
// reply verify two colleagues over a channel they trust).
func nextStep(j journey) string {
	switch {
	case !j.HasUser:
		return ""
	case j.InRoom && j.Others:
		return ""
	case j.Awaiting != "":
		return "Next step: when " + j.Awaiting + " accepts, open the reply link they send back, and confirm it " +
			"with your passkey only if it reached you from them, in the chat or email you sent the invitation to."
	case j.Peers == 0 && !j.InRoom && !j.MachineRoom:
		return "Next step: make a room with /cogmer:room-create."
	case j.Peers == 0 && !j.InRoom:
		return "Next step: invite a colleague by sending /cogmer:room-invite <what you call them> in the session " +
			"that is in your room, which gives you a link to send them."
	case j.Peers == 0:
		return "Next step: invite a colleague with /cogmer:room-invite <what you call them>, which gives you a link " +
			"to send them."
	case j.Verified == 0:
		return "Next step: verify " + j.Unverified + " by forgetting them with /cogmer:peer-forget " + j.Unverified +
			" and inviting them again with /cogmer:room-invite " + j.Unverified + ", which gives you a link to send them."
	case !j.InRoom:
		return "Next step: put this session in a room with /cogmer:room-create, or with /cogmer:room-join " +
			"<invitation> if a colleague invited you."
	case !j.Others:
		return "Next step: invite a colleague with /cogmer:room-invite <name>. They join with /cogmer:room-join."
	}
	return ""
}

// nextStepLine is nextStep for this machine and this session, in the host's way of naming a
// command, or "" when there is nothing to say or the state cannot be read. A cloud container
// has none: its session reaches its user's colleagues and rooms through the user's own
// machines, so the steps are taken on one of those and its own state says nothing of them.
func nextStepLine(m *Membership, id *Identity) string {
	if inCloudContainer() || id == nil || !id.HasUser() {
		return ""
	}
	j := journey{HasUser: true, Awaiting: awaitingReplyFor(homeDir(), time.Now())}
	known, err := m.KnownPeers()
	if err != nil {
		return ""
	}
	j.Peers = len(known)
	// A room the default keeps with no session here is not one the user made or joined here, so a
	// session on the default is told what it would be told on another machine (D-443, the user's
	// first machine is their default machine until the user designates another).
	if rooms, err := m.SessionRooms(); err == nil && len(rooms) > 0 {
		j.MachineRoom = true
	}
	for _, p := range known {
		if p.VerifiedAt != "" {
			j.Verified++
		} else if j.Unverified == "" {
			j.Unverified = m.calledOrKey(p.PeerID)
		}
	}
	if room, ok := m.RoomForSession(sessionID()); ok {
		j.InRoom = true
		guests, err := m.Guests(room.RoomID)
		if err != nil {
			return ""
		}
		// The list holds the founder, the user.
		for _, g := range guests {
			if g != id.User {
				j.Others = true
			}
		}
	}
	return strings.TrimSpace(commandText(nextStep(j)))
}

// awaitingReplyFor is whom an invitation by link that awaits its reply is for, among those the
// machine whose state directory is dir made, chosen by the invitation's identifier as the identity
// page chooses it (identitySteps), or "" when none awaits one.
func awaitingReplyFor(dir string, now time.Time) string {
	var waiting []linkInvitation
	for _, inv := range linkInvitationsIn(dir, now) {
		if inv.awaitsReply() {
			waiting = append(waiting, inv)
		}
	}
	if len(waiting) == 0 {
		return ""
	}
	sort.Slice(waiting, func(i, k int) bool { return waiting[i].ID < waiting[k].ID })
	return firstNonEmpty(waiting[0].Label, "your colleague")
}
