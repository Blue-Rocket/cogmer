package main

import (
	"sort"
	"strings"
	"time"
)

// journey is how far a user is from a first shared room, as far as this machine can tell.
type journey struct {
	HasUser    bool
	Peers      int    // peers this machine knows
	Verified   int    // of them, those verified
	Unverified string // the name of one that was not, when none was
	// UnverifiedTyped and UnverifiedInvite name that peer in the commands the line suggests, in forms
	// a shell passes on as written (D-476, a command line suggested to the user never carries a name in
	// a form a shell would change); empty, the line uses Unverified.
	UnverifiedTyped, UnverifiedInvite string
	InRoom                            bool   // this session is in a room
	MachineRoom                       bool   // a session on this machine has joined a room, whether or not this session is in it
	Others                            bool   // somebody besides this user may enter that room
	Awaiting                          string // whom an invitation by link this machine made is for, while it awaits its reply
	Offered                           string // a room a colleague let the user in to, which this machine holds an offer of
	OfferedFrom                       string // the colleague who offered it, as the user sees them
	Joining                           string // a room whose invitation by link this machine's user accepted here, while not let in
	JoiningFrom                       string // the colleague who made that invitation, as the user knows them
}

// nextStep is the one line, beginning "Next step", that /cogmer:self-status and
// /cogmer:self-doctor give, saying what a user does next on the way to a first shared room, or
// nothing once they are there (D-299, a command names the one next step toward a first shared
// room, from the state of the machine, whose rule this function and its tests now hold). Each of
// those command files tells the model to give the line as the last sentence of its answer, since a
// command's output reaches the user only through the model, which can leave it out. This one
// function chooses the line for every command, so that a user told what to do next by one command
// is not told something else by another; a command naming a step only for its own case would tell a
// user who ran only /cogmer:self-status how to add a colleague and not that a room comes after.
//
// For a user who knows no colleague yet, the line is the step the identity page shows open (D-429,
// with no command waiting, the identity page shows the next step of making a room, inviting a
// colleague and letting them in), and a room offered or waiting to be let in to comes first in the
// same order as on the page; the steps for a user with colleagues are the line's own. It is chosen
// from this machine's own state, so a colleague who has not yet verified the user from their side
// is not known here, and a user may be told to invite one who is not ready. The rule is worth
// revisiting once a command's output can reach the user without passing through the model. In
// order:
//
//   - A user with no identity gets no line, since the command that needs the identity points to the
//     page that makes it (D-230, a user identity is made in the daemon's page the first time the
//     user needs one), and a session whose room a colleague may enter gets none either.
//   - While an invitation by link this machine made awaits its reply, the user is told to open the
//     reply link the colleague sends back and confirm it with the passkey once sure it came from
//     them (D-404, an invitation link and its reply verify two colleagues over a channel they trust,
//     with no call).
//   - While no session on this machine has joined a room, a user whom a colleague has let in, whose
//     machine holds the colleague's offer of a room, is told to join that room from a session, and
//     otherwise a user who accepted a colleague's invitation by link here and is not let in yet is
//     told they are joining that room and waiting for the colleague (D-464, accepting an invitation
//     by link is a pending join). The offer comes first, as on the identity page, since it is a step
//     the user can take, and each picks the room first by name, as the page does.
//   - With no peer, the user is told to make a room until a session here has joined one, whichever
//     session the command runs in, and then to invite a colleague by name from the session in the
//     room, which gives a link to send them.
//   - With peers and none verified, the user is told to forget one and invite them again by link
//     (D-451, a colleague is verified only by an invitation link and its reply); with a verified
//     peer and this session in no room, to create or join a room; and with a room nobody else may
//     enter, to invite a colleague.
func nextStep(j journey) string {
	switch {
	case !j.HasUser:
		return ""
	case j.InRoom && j.Others:
		return ""
	case j.Awaiting != "":
		return "Next step: when " + j.Awaiting + " accepts, open the reply link they send back, and confirm it " +
			"with your passkey only if it reached you from them, in the chat or email you sent the invitation to."
	case j.Offered != "" && !j.InRoom && !j.MachineRoom:
		return "Next step: " + firstNonEmpty(j.OfferedFrom, "your colleague") + " let you in to " + j.Offered +
			". Bring Claude in by sending /cogmer:room-join " + j.Offered + " in a session."
	case j.Joining != "" && !j.InRoom && !j.MachineRoom:
		return "Next step: you are joining " + j.Joining + ", waiting for " +
			firstNonEmpty(j.JoiningFrom, "your colleague") + " to let you in."
	case j.Peers == 0 && !j.InRoom && !j.MachineRoom:
		return "Next step: make a room with /cogmer:room-create."
	case j.Peers == 0 && !j.InRoom:
		return "Next step: invite a colleague by sending /cogmer:room-invite <what you call them> in the session " +
			"that is in your room, which gives you a link to send them."
	case j.Peers == 0:
		return "Next step: invite a colleague with /cogmer:room-invite <what you call them>, which gives you a link " +
			"to send them."
	case j.Verified == 0:
		return "Next step: verify " + j.Unverified + " by forgetting them with /cogmer:peer-forget " + firstNonEmpty(j.UnverifiedTyped, j.Unverified) +
			" and inviting them again with /cogmer:room-invite " + firstNonEmpty(j.UnverifiedInvite, j.Unverified) + ", which gives you a link to send them."
	case !j.InRoom:
		return "Next step: put this session in a room with /cogmer:room-create, or with /cogmer:room-join " +
			"<invitation> if a colleague invited you."
	case !j.Others:
		return "Next step: invite a colleague with /cogmer:room-invite <what you call them>, which gives you a link " +
			"to send them."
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
	now := time.Now()
	j := journey{HasUser: true, Awaiting: awaitingReplyFor(homeDir(), now)}
	if offers := m.Offers(); len(offers) > 0 {
		// The room the identity page shows the user let in to, chosen as it chooses it (identitySteps).
		sort.Slice(offers, func(i, k int) bool { return offers[i].RoomName < offers[k].RoomName })
		j.Offered, j.OfferedFrom = offers[0].RoomName, m.shownText(offers[0].Host)
	}
	if pending := pendingJoins(m, linkAwaitingIn(homeDir(), now)); len(pending) > 0 {
		// The room the identity page shows the user joining, chosen as it chooses it (identitySteps).
		sort.Slice(pending, func(i, k int) bool { return pending[i].RoomName < pending[k].RoomName })
		j.Joining, j.JoiningFrom = pending[0].RoomName, nameOrColleague(pending[0].From)
	}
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
			j.Unverified, j.UnverifiedTyped, j.UnverifiedInvite = m.calledText(p.PeerID), m.typedName(p.PeerID), m.inviteName(p.PeerID)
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
