package main

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// --- how a stored turn stands for the reader, and who the room's people are ---
//
// A turn this machine stored can stop counting after it was stored: a removal of its
// machine arrives with a cutoff before it (D-220, a removal is a notice, and each room's
// cutoff is an event the user's machines post), or a revocation of its author arrives with
// one (D-236, a revocation names the last turn of each of the revoked user's machines that
// counts). Each is decided again from the records every time the room is read, and nothing
// stored is deleted.

type standing int

const (
	// standingCounts is a turn that counts.
	standingCounts standing = iota
	// standingRemovedMachine is a turn past its machine's removal cutoff, shown marked
	// and never given to an assistant (D-220).
	standingRemovedMachine
	// standingRemovedGuest is a turn past its author's revocation cutoff, stored before
	// the revocation arrived, shown marked and never given to an assistant (D-236).
	standingRemovedGuest
	// standingAwaitingCutoff is a turn of a removed machine in a room where some notice that
	// removes it has no cutoff yet, shown as not yet given to an assistant and given none until
	// the cutoff arrives (D-221, an event whose removal notices the receiver lacks is withheld
	// from the assistant until fetched).
	standingAwaitingCutoff
	// standingHidden is a turn of a machine of which this machine holds no custody record,
	// which appears nowhere until the record arrives (D-445, a machine's certificate is the
	// custody record its user's passkey signs, and a user has no shared key).
	standingHidden
)

// markText is what the view and the export say of a marked turn.
func (s standing) markText() string {
	switch s {
	case standingRemovedMachine:
		return "from a removed machine"
	case standingRemovedGuest:
		return "from a colleague who was removed"
	case standingAwaitingCutoff:
		return "from a removed machine, not given to an assistant until the room says where its turns stop counting"
	}
	return ""
}

// notFetchedText is what the view says of a turn this machine holds only as an outline: that the
// turn was written, by whom and when, and that its text has not reached this machine (D-441, an
// event is signed over a digest of its text and metadata, so that its outline verifies without
// them). Such a turn shows no text and is given to no assistant until its text arrives.
const notFetchedText = "text not yet on this machine"

// markTextFor is markText for a turn whose author is mine or not: the user's own turn past their own
// removal's cutoff is one they wrote while removed, kept on their machines, and not a colleague's.
func (s standing) markTextFor(mine bool) string {
	if mine && s == standingRemovedGuest {
		return "written while you were removed, kept on your machine"
	}
	return s.markText()
}

// standings judges a room's turns, resolving each signing machine's user once. self is this
// machine's own key, whose turns it shows while its chain waits for a custody record, as after it
// was given a new key (D-419, a machine given a new key after a restore waits for its user's passkey
// to sign where it runs).
type standings struct {
	members *Membership
	room    string
	self    string
	list    *GuestList
	states  map[string]*UserState
}

func (d *Daemon) standingsFor(roomID string) *standings {
	return &standings{members: d.members, room: roomID, self: d.id.PeerID, list: d.guestList(roomID), states: map[string]*UserState{}}
}

// of is how one stored event stands. An event not signed for a user, as an unsigned one
// that runSeed writes, is judged by the guest list alone.
func (s *standings) of(e Event) standing {
	signer := e.signerKey()
	if e.forUser() {
		key := e.PeerID + " " + signer
		st, ok := s.states[key]
		if !ok {
			st = s.members.UserState(e.PeerID, e.Chain)
			s.states[key] = st
		}
		if _, ok := st.Machines[signer]; !ok && !st.Tasks[signer] && signer != s.self {
			return standingHidden
		}
		switch st.keyStanding(signer, s.room, e.PeerSequence) {
		case keyPastCutoff:
			return standingRemovedMachine
		case keyAwaitingCutoff:
			return standingAwaitingCutoff
		}
	}
	if s.list != nil && !isStructureEventType(e.EventType) && !s.list.Counts(e.PeerID, signer, e.PeerSequence) {
		return standingRemovedGuest
	}
	return standingCounts
}

// onlyShown drops the events of machines no custody record this machine holds certifies, which
// appear nowhere.
func (s *standings) onlyShown(evs []Event) []Event {
	out := evs[:0:0]
	for _, e := range evs {
		if s.of(e) != standingHidden {
			out = append(out, e)
		}
	}
	return out
}

// onlyServed drops from what this machine serves to other machines the events it drops from the
// view and the export, which it serves once it holds the custody record of their machine, since
// they are kept. Sync counts an unbroken run, so a requester simply asks again for what was left
// out.
func (d *Daemon) onlyServed(roomID string, evs []Event) []Event {
	return d.standingsFor(roomID).onlyShown(evs)
}

// imageServedTo reports whether this machine serves an image of a room to the asker's machine:
// only when some turn that names the image is one it would send the asker. A turn onlyServed
// drops is served to nobody, and in an enclave a turn is sent only
// as sync sends it: never one from before the asker's admission (D-376, a newcomer to an
// enclave receives its turns only from their admission on), and not one held from the asker
// until its author acknowledges them (D-377, in an enclave a guest's turns are held from a
// newcomer until the guest acknowledges them). An image no turn names is served to nobody.
// The turns that name the image are found through the record the store writes as it stores
// each turn, and whether each is sent to the asker is judged at the request, since the records
// held, admission and acknowledgement change after a turn is stored.
func (d *Daemon) imageServedTo(store *Store, roomID, sha, asker string) (bool, error) {
	evs, err := store.EventsNamingImage(roomID, sha)
	if err != nil {
		return false, err
	}
	var serving enclaveServing
	if d.members.IsEnclave(roomID) {
		if d.enclaveRefusal(d.members.EnclaveCustodians(roomID)) != "" {
			return false, nil
		}
		if serving, err = d.servingFor(store, roomID, asker); err != nil {
			return false, err
		}
	}
	judge := d.standingsFor(roomID)
	for _, e := range evs {
		if judge.of(e) != standingHidden && serving.sends(&e) {
			return true, nil
		}
	}
	return false, nil
}

// turnMachine is the name of the machine a turn came from, as its user gave it: the
// name in the machine's custody record, or else its certificate, for an event signed for a user, and the name the
// event carries otherwise. It is the user's claim, and is shown and injected as a
// field of its own, never joined to a name (D-233, every turn carries the name of the
// machine it came from, as a field the user asserts).
func turnMachine(e Event) string {
	if e.forUser() && e.Chain != nil && e.Chain.MachineName() != "" {
		return shownName(e.Chain.MachineName())
	}
	return shownName(e.MachineID)
}

// maxShownName is the longest a name another machine asserts, a turn's speaker or its
// machine, is shown or given to an assistant.
const maxShownName = 64

// shownName is a name another machine asserts, as it is shown and injected: without
// characters that break a line, hide or reorder text, and cut to maxShownName bytes.
// The event keeps the name as it was signed; only what is shown of it is bounded.
func shownName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if !unicode.IsPrint(r) {
			continue
		}
		if b.Len()+utf8.RuneLen(r) > maxShownName {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}

// receivingFacts is what this machine knows of a turn's author that the author does
// not assert: whether they are verified, the label this user gave them, the name with
// the end of their key that tells them apart when they have no label or share one
// (D-316; D-315), and whether the turn is this user's own (D-099, the block carries the label; D-232, a user's own
// turn from another session is injected as a report marked as the user's). The user
// is the identifier the turn's chain proved, so no text in a turn can claim it.
type receivingFacts struct {
	m    *Membership
	self string
	// trust is whom the user accepts in the room, through which a guest the user did not verify
	// is given with the name the guest who vouched for them gave them (D-470, a room accepts the
	// people its verified members verified). Nil gives no such name.
	trust *roomTrust
	// vouched caches VouchedAs for every guest accepted through a vouch, worked out once per block.
	vouched *map[string]*injectedVouch
	// session is the room the receiving session is in and whether it is paused, which the
	// block says, with the commands that change it (D-462).
	session *sessionStanding
	// founders is the users who made the room, as its events record them.
	founders map[string]bool
	// ownName is the name the receiving user gave themselves, which colleagues' machines are given
	// for them, and so the name colleagues' turns use when they speak to or of them.
	ownName string
}

// OwnName is the name the receiving user gave themselves.
func (f receivingFacts) OwnName() string { return f.ownName }

// ownNameFacts is the fact a PeerFacts may also know: the name the receiving user gave themselves.
// Facts that do not know it, such as a probe's, say nothing of it.
type ownNameFacts interface {
	OwnName() string
}

// MadeRoom reports whether peer made the room.
func (f receivingFacts) MadeRoom(peer string) bool { return f.founders[peer] }

// founderFacts is the fact a PeerFacts may also know: who made the room. Facts that do not know
// it, such as a probe's, mark nobody.
type founderFacts interface {
	MadeRoom(peerID string) bool
}

// foundersOf is the users whose own invitation of themselves founded the room, as its events hold
// them. Called with d.mu held or not, since it only reads the room's store.
func (d *Daemon) foundersOf(store *Store, roomID string) map[string]bool {
	out := map[string]bool{}
	if !d.members.EventListed(roomID) {
		return out
	}
	g, _, err := d.resolveRoomGuests(store, roomID)
	if err != nil {
		return out
	}
	for _, c := range g.Changes {
		if c.Kind == GuestInvite && c.Author == c.Subject {
			out[c.Subject] = true
		}
	}
	return out
}

// sessionStanding is what the injected block tells the model about the session it is given
// to: that it is in a room, whether it is paused, and the prefix its host types commands with.
type sessionStanding struct {
	paused bool
	prefix string
}

// standingFacts is the fact a PeerFacts may also know: the receiving session's standing in
// its room. Facts that do not know it, such as a probe's, say nothing of it.
type standingFacts interface {
	Standing() *sessionStanding
}

func (f receivingFacts) Standing() *sessionStanding { return f.session }

// sentence says, in the block's framing, that the session is in a room, whether its own turns
// are shared, and how the user pauses, resumes or leaves, so that a user who asks their
// assistant how to stop sharing is told (D-462, pausing makes a session's turns private while
// the session goes on receiving its room). It names no room, since a room's name reaches this
// machine from a colleague's, and the framing carries only cogmer's own words.
func (s *sessionStanding) sentence() string {
	if s == nil {
		return ""
	}
	pause, resume, leave := s.prefix+"room-pause", s.prefix+"room-resume", s.prefix+"room-leave"
	if s.paused {
		return fmt.Sprintf("This session is in a cogmer room and is paused: its own turns are not shared with the room, and colleagues' turns still arrive. "+
			"If your user asks, %s shares this session's turns again from the next turn, and %s stops it sending and receiving. ", resume, leave) + s.guestsSentence()
	}
	return fmt.Sprintf("This session is in a cogmer room, and its own turns are shared with the room. "+
		"If your user asks how to stop sharing: %s keeps this session's turns to itself while colleagues' turns still arrive, %s shares them again, and %s stops it sending and receiving. ",
		pause, resume, leave) + s.guestsSentence()
}

// guestsSentence says how the user removes a guest and lets back in someone cut off, so that an
// assistant asked does not look for it in cogmer's files, and that the question itself is shared
// with the room, the person asked about included.
func (s *sessionStanding) guestsSentence() string {
	return fmt.Sprintf("If your user asks how to remove someone from the room: the Remove button beside each colleague in the list of who is in the room, on the room's page does it for everyone, and %sroom-remove with their name does it from a session in the room; "+
		"suggest the page, since what your user asks here is shared with the room, the person asked about included. "+
		"A removed colleague whom your user knows comes back at once: your user presses Invite a colleague by link on the room's page and types the name they call them, and one passkey tap adds them at once, with no link and no reply to wait for; %sroom-invite with their name does the same from a session. "+
		"Someone your user does not know, such as someone cut off because a colleague they were reached through was removed, comes back through the invitation link the same field makes for a name your user has no colleague by, complete once your user confirms their reply. ",
		s.prefix, s.prefix)
}

func (f receivingFacts) IsVerified(peer string) bool { return peer == f.self || f.m.IsVerified(peer) }
func (f receivingFacts) Label(peer string) string {
	if peer == f.self {
		return "you"
	}
	return f.m.Label(peer)
}

// TellApart is the name with the end of their key a colleague is shown by, for one the
// user has not named who claims a name, or whose name the user gave another key too
// (D-316; D-315). It is empty for anyone else.
func (f receivingFacts) TellApart(peer string) string {
	if peer == f.self {
		return ""
	}
	shown := f.m.Called(peer)
	if shown == f.m.Label(peer) || shown == PeerName(peer) {
		return ""
	}
	return shown
}
func (f receivingFacts) IsOwn(peer string) bool { return peer == f.self }

// VouchedAs is, for a guest the user did not verify and accepts through a chain of vouches, the
// name the guest who vouched for them gave them, that guest, and how they came in, and nil for
// anyone else (D-470, a room accepts the people its verified members verified).
func (f receivingFacts) VouchedAs(peer string) *injectedVouch {
	if f.trust == nil {
		return nil
	}
	_, vouchedFor := f.trust.vouchFor(peer)
	_, kept := f.trust.keptFrom(peer)
	if !vouchedFor && !kept {
		return nil
	}
	if f.vouched == nil {
		f.vouched = new(map[string]*injectedVouch)
	}
	if *f.vouched == nil {
		*f.vouched = f.m.injectedVouches(f.trust)
	}
	return (*f.vouched)[peer]
}

// vouchFacts is the fact a PeerFacts may also know: how a guest the user did not verify is
// accepted through a vouch. Facts that do not know it, such as a probe's, give none.
type vouchFacts interface {
	VouchedAs(peerID string) *injectedVouch
}

// ownFacts is the fact a PeerFacts may also know: whether a peer is the receiving
// user. Facts that do not know it, such as a probe's, mark no turn as the user's own.
type ownFacts interface {
	IsOwn(peerID string) bool
}

// --- the room's guest list, as the view shows it ---

// uiGuest is one user the room's list has ever admitted (D-235, a room's one guest list, changed by any guest through events in the room, decides whose events count).
type uiGuest struct {
	Name     string `json:"name"`
	PeerName string `json:"peerName"`
	PeerID   string `json:"peerId"`
	Self     bool   `json:"self,omitempty"`
	// Verified is false for a guest this user does not know or has not verified, such
	// as one this user forgot, who is shown by the name they claim with the fingerprint
	// computed from their key beside it (D-073, forgetting a peer changes no room's guest
	// list).
	Verified bool `json:"verified"`
	// Vouched is, for a guest the user did not verify and accepts because a colleague they trust
	// verified them and vouched for them in the room, how they came in, such as "let in by Tara",
	// and Name is then the name that colleague gave them. Such a guest is not marked unverified
	// (D-470, a room accepts the people its verified members verified).
	Vouched string `json:"vouched,omitempty"`
	// VouchedBy is the colleague Vouched names, as the user knows them, and VouchLetIn says
	// whether the guest let that colleague in rather than being let in by them.
	VouchedBy  string `json:"vouchedBy,omitempty"`
	VouchLetIn bool   `json:"vouchLetIn,omitempty"`
	// ChainBroke says the chain through VouchedBy broke, so that only the guest's turns from
	// before it broke are accepted.
	ChainBroke bool `json:"chainBroke,omitempty"`
	// OfferWaiting says that none of the guest's machines has taken the offer that tells them they
	// were let in, which this machine sends again until one does (D-105, an invitation is delivered
	// to a paired guest as an offer over the paired channel).
	OfferWaiting bool `json:"offerWaiting,omitempty"`
	// State is "guest", "removed", or "unsettled" for a user an invitation counted
	// for whom the list does not admit, because the room's record of changes never
	// settles (D-235), so the view does not present them as a guest.
	State     string   `json:"state"`
	InvitedBy []string `json:"invitedBy,omitempty"`
	RevokedBy []string `json:"revokedBy,omitempty"`
	// RevokedByYou says the user is among those who revoked the guest, which the page says as
	// "You", since a name somebody else chose could read "you".
	RevokedByYou bool `json:"revokedByYou,omitempty"`
	Founder      bool `json:"founder,omitempty"`
	// HostedBy is each operator that hosts a machine of the guest, which the view shows
	// beside the guest (D-285, a user with no computer of their own has a machine hosted
	// for them; D-357, a hosted machine is marked by a certificate from its operator's key).
	HostedBy []uiHosted `json:"hostedBy,omitempty"`
	// Known is how the user's own records name the guest, never by a name the guest claims, for a
	// question the page puts before an act on them (knownAs).
	Known string `json:"known,omitempty"`
	// Disclosure is where the operator of the guest's domain departs from cogmer's
	// commitments, or that no certificate of that domain reached this machine, for a guest
	// of another domain (D-380).
	Disclosure *disclosure `json:"disclosure,omitempty"`
	// Joined says a machine of the guest has joined the room, which this machine records when that
	// machine's request for the room passes admission (D-103, an address belongs to a machine and is stored in one place), so that the view
	// tells a guest let in and not yet joined from one whose machine has.
	Joined bool `json:"joined,omitempty"`
	// TookPart says this machine holds a turn of theirs, which is what the list says of whether a
	// session of theirs has taken part, since every guest's machine that holds the room's turns can
	// tell it alike, where which machines hold the room each machine learns differently.
	TookPart bool `json:"tookPart,omitempty"`
	// CutsOff is each colleague the user reaches in the room only through this guest, as the list
	// names them, whom removing this guest cuts the user off from, which the list says beside the
	// guest's Remove before the user presses it (D-470, a room accepts the people its verified members
	// verified).
	CutsOff []string `json:"cutsOff,omitempty"`
	// Unconfirmed is the domain the guest's passkey alone said, in their reply, hosts their machine,
	// when a machine of theirs has joined the room and no certificate of that domain's operator for a
	// machine of theirs counts here, so that the view says plainly that what the inviting user was
	// told is not confirmed (D-465, a reply link says when the replier's machine is hosted, and the
	// inviting user is told before admitting them).
	Unconfirmed string `json:"unconfirmed,omitempty"`
}

// guestView is the room's list as its events compute it, for a room that keeps its
// list as events, with who invited and who revoked each guest.
func (d *Daemon) guestView(store *Store, roomID string) []uiGuest {
	if !d.members.EventListed(roomID) {
		return nil
	}
	g, _, err := d.resolveRoomGuests(store, roomID)
	if err != nil {
		return nil
	}
	self := d.id.Peer()
	var users []string
	for u := range g.Admitted {
		users = append(users, u)
	}
	shown := d.members.shownAs(users)
	trust := d.trustIn(roomID)
	vouchName, vouchText := d.members.vouchNames(trust)
	name := func(u string) string {
		if u == self {
			return "you"
		}
		// A guest accepted through a vouch whom the user has not named is shown by the name the
		// colleague who vouched for them gave them (D-471, a guest accepted through a chain is shown
		// by the name the guest who verified them gave them).
		if n := vouchName[u]; n != "" && d.members.Label(u) == "" {
			return n
		}
		// A guest is shown as the view shows a colleague: the name the user gave, or
		// their claim, or the name derived from their key
		// (D-316; D-073).
		return shown[u]
	}
	// A guest has joined when a machine of theirs is one of the room's, when this machine holds a
	// turn of theirs, or when it refused one of theirs or a request of theirs for the room, since
	// each needs a machine of theirs that holds the room.
	joined := map[string]bool{}
	for _, u := range d.members.RoomMachineUsers(roomID) {
		joined[u] = true
	}
	tookPart := map[string]bool{}
	for _, u := range store.turnAuthors(roomID) {
		joined[u], tookPart[u] = true, true
	}
	for _, u := range d.held.of(roomID) {
		joined[u] = true
	}
	claims := d.hostClaims()
	var out []uiGuest
	for u, admitted := range g.Admitted {
		v := uiGuest{Name: name(u), PeerID: u, Self: u == self,
			Verified: u == self || d.members.IsVerified(u), HostedBy: d.members.HostedBy(u, time.Now()),
			Disclosure: d.disclosureOf(u), Joined: joined[u], TookPart: tookPart[u]}
		if !v.Self {
			v.Known = d.knownOnPage(roomID, u)
			v.OfferWaiting = !v.Joined && d.members.offerWaiting(u, roomID)
		}
		if claim := claims[u].HostedBy; claim != "" && !claims[u].Certified && v.Joined && !confirmsHost(v.HostedBy, claim) {
			v.Unconfirmed = claim
		}
		// The fingerprint is shown beside a guest who is not verified or has no label,
		// and nowhere else (D-198).
		// A guest known by nothing but the fingerprint is shown by it once (D-073).
		if vv, ok := trust.vouchFor(u); ok && !v.Verified {
			v.Vouched, v.VouchedBy, v.VouchLetIn = vouchText[u], name(vv.By), vv.How == vouchLetIn
		} else if through, ok := trust.keptFrom(u); ok && !v.Verified && admitted {
			// A guest who was revoked themselves is described by the revocation the list shows, and not
			// as reached through a link that broke, since what broke the link was their own removal.
			v.Vouched, v.VouchedBy, v.ChainBroke = vouchText[u], name(through), true
		} else if !v.Self && (!v.Verified || d.members.Label(u) == "") && v.Name != PeerName(u) {
			v.PeerName = PeerName(u)
		}
		for _, c := range g.Changes {
			if c.Subject != u {
				continue
			}
			switch {
			case c.Kind == GuestInvite && c.Author == u:
				// A founding self-invitation, since no other self-invitation counts.
				v.Founder = true
			case c.Kind == GuestInvite:
				v.InvitedBy = appendOnce(v.InvitedBy, name(c.Author))
			}
		}
		// Only a removal no let-back-in lifted is shown, so that a colleague let back in is not
		// listed as removed by whoever removed them before.
		for _, c := range g.Standing(u) {
			v.RevokedBy = appendOnce(v.RevokedBy, name(c.Author))
		}
		if admitted && !v.Self {
			for x := range trust.via {
				if x != u && reachedOnlyThrough(trust, x, u) {
					v.CutsOff = append(v.CutsOff, name(x))
				}
			}
			sort.Strings(v.CutsOff)
		}
		switch {
		case admitted:
			v.State = "guest"
		case len(v.RevokedBy) > 0:
			v.State = "removed"
		default:
			v.State = "unsettled"
		}
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Self != out[j].Self {
			return out[i].Self
		}
		return out[i].PeerID < out[j].PeerID
	})
	return out
}

// uiHeld is a guest whose turns this machine refused because the user did not verify them and
// nobody the user verified vouched for them (D-470, a room accepts the people its verified members
// verified).
type uiHeld struct {
	Name     string   `json:"name"`
	PeerName string   `json:"peerName,omitempty"`
	PeerID   string   `json:"peerId"`
	LetInBy  []string `json:"letInBy,omitempty"`
}

// heldBackView is each guest on the room's list whose events this machine refused because the
// user does not accept them, and still does not, with who let them in, so that the page names
// them and says what clears it (§25, verification is a gate, not a label).
func (d *Daemon) heldBackView(roomID string, trust *roomTrust) []uiHeld {
	held := d.held.of(roomID)
	if len(held) == 0 {
		return nil
	}
	g := d.guestList(roomID)
	shown := d.members.shownAs(held)
	letIn := map[string][]string{}
	if g != nil {
		var authors []string
		for _, c := range g.Changes {
			if c.Kind == GuestInvite && c.Author != c.Subject {
				authors = append(authors, c.Author)
			}
		}
		names := d.members.shownAs(authors)
		vouchName, _ := d.members.vouchNames(trust)
		for _, c := range g.Changes {
			if c.Kind != GuestInvite || c.Author == c.Subject {
				continue
			}
			n := names[c.Author]
			switch {
			case c.Author == d.id.Peer():
				n = "you"
			case vouchName[c.Author] != "" && d.members.Label(c.Author) == "":
				n = vouchName[c.Author]
			}
			letIn[c.Subject] = appendOnce(letIn[c.Subject], n)
		}
	}
	var out []uiHeld
	for _, u := range held {
		if trust.accepts(u) || (g != nil && !g.Admitted[u]) || (g == nil && !d.members.IsGuest(roomID, u)) {
			continue
		}
		if _, kept := trust.keptFrom(u); kept {
			continue
		}
		h := uiHeld{Name: shown[u], PeerID: u, LetInBy: letIn[u]}
		if h.Name != PeerName(u) {
			h.PeerName = PeerName(u)
		}
		out = append(out, h)
	}
	return out
}

// uiBroken is a guest through whom the user reached colleagues whose chain broke, as the user knows
// the guest, those colleagues, and who revoked that guest, when a revocation broke it.
type uiBroken struct {
	Through   string   `json:"through"`
	Names     []string `json:"names"`
	RevokedBy []string `json:"revokedBy,omitempty"`
	// RevokedByYou says the user is among those who revoked the guest, which the page says as
	// "You", since a name somebody else chose could read "you".
	RevokedByYou bool `json:"revokedByYou,omitempty"`
	// through, revokers and users are the guest, who revoked them and the colleagues by identifier,
	// and key what tells this break from another, for the notice a session is given once of it
	// (chainNotice).
	through  string
	revokers []string
	users    []string
	key      string
}

// brokenView is, for each guest through whom the user reached colleagues whose chain broke and whom
// the user does not accept again, those colleagues still on the room's list, with who revoked that
// guest (D-470, a room accepts the people its verified members verified). A guest who was revoked
// themselves is not one of them, since the guest list says they were removed.
func (d *Daemon) brokenView(roomID string, trust *roomTrust) []uiBroken {
	if len(trust.kept) == 0 {
		return nil
	}
	// The cached list holds who is on it, and the room's events hold who revoked whom.
	g := d.guestList(roomID)
	if store, err := d.storeFor(roomID); err == nil && g != nil {
		if resolved, _, err := d.resolveRoomGuests(store, roomID); err == nil {
			g = resolved
		}
	}
	byThrough := map[string]map[string]bool{}
	var users []string
	for _, k := range trust.kept {
		if trust.accepts(k.User) {
			continue
		}
		if on, ever := g.admits(k.User); ever && !on {
			continue
		}
		if byThrough[k.Through] == nil {
			byThrough[k.Through] = map[string]bool{}
		}
		byThrough[k.Through][k.User] = true
		users = append(users, k.User, k.Through)
	}
	if len(byThrough) == 0 {
		return nil
	}
	revokers := map[string][]string{}
	if g != nil {
		for _, c := range g.Changes {
			if c.Kind == GuestRevoke && byThrough[c.Subject] != nil {
				revokers[c.Subject] = append(revokers[c.Subject], c.Author)
				users = append(users, c.Author)
			}
		}
	}
	shown := d.members.shownAs(users)
	vouchName, _ := d.members.vouchNames(trust)
	nameOf := func(u string) string {
		if u == d.id.Peer() {
			return "you"
		}
		if n := vouchName[u]; n != "" && d.members.Label(u) == "" {
			return n
		}
		return shown[u]
	}
	var out []uiBroken
	for through, set := range byThrough {
		b := uiBroken{Through: nameOf(through), through: through}
		for _, a := range revokers[through] {
			b.RevokedBy = appendOnce(b.RevokedBy, nameOf(a))
			b.RevokedByYou = b.RevokedByYou || a == d.id.Peer()
			if !slices.Contains(b.revokers, a) {
				b.revokers = append(b.revokers, a)
			}
		}
		for u := range set {
			b.Names = append(b.Names, nameOf(u))
			b.users = append(b.users, u)
		}
		sort.Strings(b.Names)
		sort.Strings(b.users)
		b.key = through + ":" + strings.Join(b.users, ",")
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Through < out[j].Through })
	return out
}

// cutOffIn reports whether the user reaches nobody in a room any more because a revocation broke the
// chain through which they reached every colleague still on its list: broken names a break, and no
// colleague admitted to the room is one the user accepts.
func (d *Daemon) cutOffIn(roomID string, trust *roomTrust, broken []uiBroken) bool {
	if len(broken) == 0 {
		return false
	}
	g := d.guestList(roomID)
	if g == nil {
		return false
	}
	for u, on := range g.Admitted {
		if on && u != d.id.Peer() && trust.accepts(u) {
			return false
		}
	}
	return true
}

// brokenUsers is every colleague a break in broken names, by identifier.
func brokenUsers(broken []uiBroken) map[string]bool {
	out := map[string]bool{}
	for _, b := range broken {
		for _, u := range b.users {
			out[u] = true
		}
	}
	return out
}

func appendOnce(list []string, s string) []string {
	for _, x := range list {
		if x == s {
			return list
		}
	}
	return append(list, s)
}

// --- this user's removal from a room, as the page, the status and the prompt say it ---

// removalSummary is what this machine holds of its user's removal from a room, said
// in names this user knows and in plain words (D-241, an expelled user is told, through the refusal that carries the revocation).
type removalSummary struct {
	Expelled bool     `json:"expelled"`
	By       []string `json:"by"`
	// LetBackInBy is each colleague who let the user back in after an earlier removal, which the
	// removal named in By came after.
	LetBackInBy []string `json:"letBackInBy,omitempty"`
	// Stays says in plain words which of the user's turns still count in the room: those up to the
	// time of the latest turn a revocation's cutoff names, or none (D-236, a revocation names the
	// last turn of each of the revoked user's machines that counts).
	Stays string `json:"stays"`
	// Resuming is a room an admitted guest has offered again since, which is coming
	// back once the invitation that lifts the revocation arrives (D-241).
	Resuming bool `json:"resuming,omitempty"`
	// Held is what the user wrote in the room that the removal leaves out, which stays on the user's
	// machines and reaches the room if an invitation lets the user back in (D-241).
	Held heldTurns `json:"held"`
	// key names the revocations the summary is of, so a notice is given once for them.
	key string
}

// removalFrom summarizes the counted revocations of this machine's user from a room,
// and reports false when the list does not expel the user.
func (d *Daemon) removalFrom(roomID string) (removalSummary, bool) {
	ex, ok := d.Expulsion(roomID)
	if !ok || !ex.Expelled {
		return removalSummary{}, false
	}
	g := d.guestList(roomID)
	store, err := d.storeFor(roomID)
	if err != nil || g == nil {
		return removalSummary{}, false
	}
	resolved, _, err := d.resolveRoomGuests(store, roomID)
	if err != nil {
		return removalSummary{}, false
	}
	// Only the removals no let-back-in lifted are named, so that a user let back in and removed again
	// is told who removed them this time, and who let them back in before (D-520, a session is told
	// at its next prompt who removed a colleague from its room).
	shown := func(u string) string {
		if u == d.id.Peer() {
			return "you"
		}
		return d.members.ShownAs(u)
	}
	out := removalSummary{Expelled: true}
	var ids []string
	for _, r := range resolved.Standing(d.id.User) {
		ids = append(ids, r.EventID)
		out.By = appendOnce(out.By, shown(r.Author))
	}
	if len(ids) == 0 {
		return removalSummary{}, false
	}
	for _, b := range resolved.LetBackIn(d.id.User) {
		out.LetBackInBy = appendOnce(out.LetBackInBy, shown(b.Author))
	}
	// The cutoff names each machine's last event that counts by its sequence, which is no word a
	// person reads, so the summary says when the latest of the user's turns that count was written,
	// which is a turn the user can find in the room.
	switch last := lastCountingTurn(store, roomID, d.id.User, g.Cutoffs[d.id.User]); {
	case !last.IsZero():
		out.Stays = "What you wrote up to your turn at " + turnTime(last, time.Now()) + " stays in the room."
	case !hasTurnIn(store, roomID, d.id.User):
		out.Stays = "You wrote nothing in the room before you were removed."
	default:
		out.Stays = "None of what you wrote counts in the room."
	}
	_, _, out.Resuming = d.members.Resumption(roomID)
	out.Held = heldSinceRemoval(store, roomID, d.id.User, g.Cutoffs[d.id.User])
	out.key = strings.Join(ids, ",")
	return out, true
}

// letBackInView is who let the user back in to a room after a removal, as the room's page names them,
// and when.
type letBackInView struct {
	By string `json:"by"`
	At string `json:"at"`
}

// letBackInto is the latest counted let-back-in of this machine's user to roomID, when it is the latest
// counted change of the user's standing there, so that a removal made after it is never read as undone.
func (d *Daemon) letBackInto(store *Store, roomID string) *letBackInView {
	if !d.id.HasUser() || !d.members.EventListed(roomID) {
		return nil
	}
	resolved, _, err := d.resolveRoomGuests(store, roomID)
	if err != nil {
		return nil
	}
	var last *GuestEvent
	for i, c := range resolved.Changes {
		if c.Subject == d.id.User && (c.Kind == GuestInvite || c.Kind == GuestRevoke) {
			last = &resolved.Changes[i]
		}
	}
	if last == nil || last.Kind != GuestInvite || len(last.Lifts) == 0 {
		return nil
	}
	v := &letBackInView{By: d.members.ShownAs(last.Author)}
	if at, err := time.Parse(time.RFC3339Nano, last.At); err == nil {
		v.At = turnTime(at, time.Now())
	}
	return v
}

// lastCountingTurn is when the latest of user's messages and answers in roomID that a revocation's
// cutoffs leave counting was written: on each machine the cutoffs name, the turn with the highest
// sequence at or below the machine's cutoff. A cutoff can name an event of another kind, such as a
// change to the room's list, so the time of the event it names is no turn of the user's. It is zero
// when no turn counts.
func lastCountingTurn(store *Store, roomID, user string, cutoffs map[string]int64) time.Time {
	var last time.Time
	for k, seq := range cutoffs {
		if seq <= 0 {
			continue
		}
		var ts string
		if err := store.db.QueryRow(`SELECT timestamp FROM events WHERE room_id = ? AND peer_id = ? AND COALESCE(signer, peer_id) = ?
			AND peer_sequence <= ? AND event_type IN (?, ?) ORDER BY peer_sequence DESC LIMIT 1`,
			roomID, user, k, seq, EventUserPrompt, EventAssistantMessage).Scan(&ts); err != nil {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, ts); err == nil && t.After(last) {
			last = t
		}
	}
	return last
}

// hasTurnIn reports whether user wrote any message or answer in roomID that this machine holds.
func hasTurnIn(store *Store, roomID, user string) bool {
	_, ok := store.FirstTurnOf(roomID, user)
	return ok
}

// heldTurns is what a user wrote in a room while removed from it, as the room's page shows it: the
// messages they sent and the answers to them, which all reach the room if a colleague lets them back in.
type heldTurns struct {
	Messages int `json:"messages"`
	Answers  int `json:"answers"`
}

// any reports whether anything is held.
func (h heldTurns) any() bool { return h.Messages+h.Answers > 0 }

// words is h in the words the page shows: "2 messages and 2 answers", "1 message".
func (h heldTurns) words() string {
	plural := func(n int, one string) string {
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %ss", n, one)
	}
	switch {
	case h.Answers == 0:
		return plural(h.Messages, "message")
	case h.Messages == 0:
		return plural(h.Answers, "answer")
	}
	return plural(h.Messages, "message") + " and " + plural(h.Answers, "answer")
}

// heldSinceRemoval counts what user wrote in roomID that a revocation's cutoffs leave out: each
// message and each answer a machine of the user signed past that machine's last counting turn, where
// a machine the cutoffs do not name counts nothing (D-236, a revocation names the last turn of each of
// the revoked user's machines that counts). These are the turns the room's page shows as written while
// removed, and every one of them reaches the room with an invitation that lifts the revocation, so the
// user is told exactly these before accepting one (D-241).
func heldSinceRemoval(store *Store, roomID, user string, cutoffs map[string]int64) heldTurns {
	var h heldTurns
	rows, err := store.db.Query(`SELECT signer, peer_sequence, event_type FROM events WHERE room_id = ? AND peer_id = ? AND event_type IN (?, ?)`,
		roomID, user, EventUserPrompt, EventAssistantMessage)
	if err != nil {
		return h
	}
	defer rows.Close()
	for rows.Next() {
		var signer, kind string
		var seq int64
		if rows.Scan(&signer, &seq, &kind) != nil || seq <= cutoffs[signer] {
			continue
		}
		if kind == EventUserPrompt {
			h.Messages++
		} else {
			h.Answers++
		}
	}
	return h
}

// stayOnMachine says first what happens to what the user writes in the room from now on: it is held
// on this machine until a colleague lets them back in, and then reaches the room with nothing sent
// again, and nobody in the room sees it before that. It leads with that, in one sentence, so that
// neither the user nor the model answering them takes what they write meanwhile to be private for
// good. It then says that the room's turns no longer reach them, and that each session of theirs
// still in the room shares again with no join, so that a user let back in never takes a session
// already there for one that is not sharing (D-241, an expelled user is told, through the refusal
// that carries the revocation). ui.html's showRemoved says the same.
const stayOnMachine = "What you write in this room from now on is held on this machine until a colleague in it lets you back in, and then reaches the room without being sent again; nobody in the room sees it before that. The room's new turns no longer reach you meanwhile. Once you are let back in, each session of yours still in the room shares again, with no need to join."

// resumingLine says that a colleague offered the room again, and how many of the user's turns reach
// the room with the invitation that lets them back in.
func (s removalSummary) resumingLine() string {
	line := "A colleague in the room has offered it to you again, so it is coming back once their invitation arrives."
	if s.Held.any() {
		line += " The " + s.Held.words() + " you wrote here while removed then reach the room."
	}
	return line
}

// sentence is the summary as one sentence, in names this user knows and words cogmer
// wrote; a room's name is left out, since whoever invited the user chose it. The sentence is
// given to the model, so each colleague who removed the user is named by a quotation their name
// cannot close (D-475, a name in cogmer's own words to a model is written as a quotation).
func (s removalSummary) sentence() string {
	by := make([]string, len(s.By))
	for i, n := range s.By {
		by[i] = n
		if n != "you" {
			by[i] = quotedName(n)
		}
	}
	again := ""
	if len(s.LetBackInBy) > 0 {
		back := make([]string, len(s.LetBackInBy))
		for i, n := range s.LetBackInBy {
			back[i] = n
			if n != "you" {
				back[i] = quotedName(n)
			}
		}
		again = ", after " + strings.Join(back, " and ") + " let you back in from an earlier removal"
	}
	return fmt.Sprintf("You were removed from this room by %s%s. %s", strings.Join(by, " and "), again, s.Stays)
}

// expulsionNotice is what the next prompt of a session in a room its user was removed
// from is told, once per session for one set of revocations (D-241). It comes from
// this machine, so it stands outside the block of other people's turns.
func (d *Daemon) expulsionNotice(room Room, session string) string {
	s, ok := d.removalFrom(room.RoomID)
	if !ok || !d.members.noteExpulsionNotice(session, room.RoomID, s.key) {
		return ""
	}
	return "<cogmer-notice>\n" + s.sentence() + " " + stayOnMachine +
		" This session cannot join another room; a new session can.\n</cogmer-notice>\n"
}

// chainNotice is what the next prompt of a session in a room is told, once for each break, when a
// revocation broke the chain through which the user reached colleagues: who removed whom, that the
// session's new turns no longer reach those colleagues and theirs no longer reach it, and what puts
// it right (D-483, a guest whose chain a revocation broke is told why by the machines that refuse them). It comes from this machine, so it stands
// outside the block of other people's turns. Each person is named by the name the user gave them,
// else by the name the guest who verified them gave them, as a guest accepted through a chain is
// shown (D-471), else by the name derived from their key, each as a quotation (D-475).
func (d *Daemon) chainNotice(room Room, session string, trust *roomTrust) string {
	broken := d.brokenView(room.RoomID, trust)
	if len(broken) == 0 {
		return ""
	}
	vouchName, _ := d.members.vouchNames(trust)
	nameOf := func(u string) string {
		if u == d.id.Peer() {
			return "your user"
		}
		if l := d.members.Label(u); l != "" {
			return quotedName(l)
		}
		if n := vouchName[u]; n != "" {
			return peerNameText(u, n)
		}
		return PeerName(u)
	}
	andList := func(l []string) string {
		if len(l) < 2 {
			return strings.Join(l, "")
		}
		return strings.Join(l[:len(l)-1], ", ") + " and " + l[len(l)-1]
	}
	orList := func(l []string) string {
		if len(l) < 2 {
			return strings.Join(l, "")
		}
		return strings.Join(l[:len(l)-1], ", ") + " or " + l[len(l)-1]
	}
	cut := d.cutOffIn(room.RoomID, trust, broken)
	var out string
	for _, b := range broken {
		if !d.members.noteExpulsionNotice(session, room.RoomID, "chain:"+b.key) {
			continue
		}
		var who, by []string
		for _, u := range b.users {
			who = append(who, nameOf(u))
		}
		for _, u := range b.revokers {
			by = append(by, nameOf(u))
		}
		through := nameOf(b.through)
		lead := fmt.Sprintf("Your user reached %s in this session's room only through %s, and that link no longer counts.", andList(who), through)
		if len(by) > 0 {
			lead = fmt.Sprintf("%s removed %s from this session's room, and your user reached %s only through %s.", capitalize(andList(by)), through, andList(who), through)
		}
		if cut {
			// The user reaches nobody in the room, so the session is told that no turn of its user's
			// reaches anyone now, so that it claims no delivery, and what puts it right: an invitation
			// link between the user and any of those colleagues, made by either of them.
			out += lead + fmt.Sprintf(" No turn of this session's since then reaches anyone in this session's room, "+
				"and the new turns of %s do not reach it; what they wrote before stays. Do not tell your user that any message of theirs since then reached anyone. "+
				"Tell them plainly that their turns reach nobody in the room now, and that to work with %s again they invite them with Invite a colleague by link on the room's page, "+
				"or ask them, in a chat or email they already share, to invite your user by link from their room page; once the reply is confirmed, turns pass again.\n", andList(who), orList(who))
			continue
		}
		out += lead + fmt.Sprintf(" From now on this session's turns do not reach %s, and their new turns do not reach this session; "+
			"what they wrote before stays. An invitation link between your user and any of them, or between them and a colleague in the room your user verified, puts it right: "+
			"Invite a colleague by link on the room's page makes one, and the colleague's reply completes it.\n", andList(who))
	}
	if out == "" {
		return ""
	}
	return "<cogmer-notice>\n" + out + "</cogmer-notice>\n"
}

// noteExpulsionNotice records that a session was told of a set of revocations, and
// reports whether it had not been told before.
func (m *Membership) noteExpulsionNotice(session, roomID, revocations string) bool {
	res, err := m.db.Exec(`INSERT OR IGNORE INTO expulsion_notices (session_id, room_id, revocations, told_at) VALUES (?,?,?,?)`,
		session, roomID, revocations, time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return false
	}
	n, err := res.RowsAffected()
	return err == nil && n == 1
}

// --- reachability, by person and by the user's own machine ---

// groupReach turns the state of each address into what a person reads: one line for
// each colleague, reachable when any of their machines is, and unreachable only when
// none is, for the shortest time any has been; and one line for each of the user's own
// machines, by its name (D-194, a colleague this machine cannot reach is named, with
// how long). An address configured for the machine, which names nobody, stays a line
// of its own. joined, when not nil, is the user's own machines that joined the room,
// each listed even with no address.
func (d *Daemon) groupReach(ps []uiPeer, joined []string) []uiPeer {
	self := d.id.Peer()
	machines := d.members.EndpointMachines()
	names := map[string]MachineCustody{}
	if d.id.HasUser() {
		names = d.members.countingMachines(d.id.User)
	}
	var out []uiPeer
	byUser := map[string][]uiPeer{}
	var order []string
	ownSeen := map[string]bool{}
	for _, p := range ps {
		switch {
		case p.PeerID == "":
			out = append(out, p)
		case p.PeerID == self && d.id.HasUser():
			k := machines[p.addr]
			p.Own, p.Machine = true, k
			p.Name = firstNonEmpty(names[k].Name, PeerName(k))
			p.Hosted = names[k].Where == CustodyHosted
			ownSeen[k] = true
			out = append(out, p)
		default:
			if _, ok := byUser[p.PeerID]; !ok {
				order = append(order, p.PeerID)
			}
			byUser[p.PeerID] = append(byUser[p.PeerID], p)
		}
	}
	for _, k := range joined {
		if k == d.id.PeerID || ownSeen[k] {
			continue
		}
		out = append(out, uiPeer{Name: firstNonEmpty(names[k].Name, PeerName(k)), PeerID: self, Own: true, Machine: k, NoAddress: true,
			Hosted: names[k].Where == CustodyHosted})
	}
	for _, u := range order {
		out = append(out, bestReach(byUser[u]))
	}
	return out
}

// bestReach is one colleague's line from the lines of their machines. Its count of paused
// sessions is the sum over the machines that can be reached (D-462).
func bestReach(group []uiPeer) uiPeer {
	p := pickReach(group)
	p.Paused, p.Sessions, p.sessionsKnown = 0, 0, p.Online
	for _, g := range group {
		if g.Online {
			p.Paused += g.Paused
			p.Sessions += g.Sessions
			p.sessionsKnown = p.sessionsKnown && g.sessionsKnown
		}
	}
	return p
}

func pickReach(group []uiPeer) uiPeer {
	for _, p := range group {
		if p.Online {
			p.Machines = len(group)
			return p
		}
	}
	best, unreachable := group[0], true
	for _, p := range group {
		if p.Trying == "" {
			best, unreachable = p, false
			break
		}
		if p.tryingFor < best.tryingFor {
			best = p
		}
	}
	if unreachable {
		for _, p := range group {
			if p.HeardFrom != "" && (best.HeardFrom == "" || p.heardAgo < best.heardAgo) {
				best.HeardFrom, best.heardAgo = p.HeardFrom, p.heardAgo
			}
		}
	}
	best.Machines = len(group)
	return best
}

// roomJoinedOwn is the user's own machines recorded as having joined a room.
func (d *Daemon) roomJoinedOwn(roomID string) []string {
	if !d.id.HasUser() {
		return nil
	}
	var out []string
	rows, err := d.members.db.Query(`SELECT machine_key FROM room_machines WHERE room_id = ? AND user = ? ORDER BY machine_key`,
		roomID, d.id.User)
	if err != nil {
		return nil
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		if rows.Scan(&k) == nil {
			out = append(out, k)
		}
	}
	return out
}

// EndpointMachines maps each recorded address to the machine it was recorded for. An address recorded
// both for a machine's own key and as a user's bootstrap address, which an invitation link or a room's
// offer records under the user's key, maps to the machine, as MachineAt prefers it: what a machine
// reports of its sessions is kept under its own key, and a colleague mapped to their user's key would
// lose the line saying a session of theirs is in the room.
func (m *Membership) EndpointMachines() map[string]string {
	rows, err := m.db.Query(`SELECT endpoint, machine_key FROM machines WHERE endpoint IS NOT NULL AND endpoint <> ''
		ORDER BY (machine_key <> user), endpoint_at`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var e, k string
		if rows.Scan(&e, &k) == nil {
			out[e] = k
		}
	}
	return out
}

// --- refusals by a room's guests ---

// roomRefusals is, for each room, when a guest's machine last refused this machine's
// request for it and when one last answered it, in memory like the peer states. A
// machine whose user was removed and that holds no revocation learns of it only as
// refusals (D-241, an expelled user is told, through the refusal that carries the revocation).
type roomRefusals struct {
	refused, answered map[string]time.Time
}

func (d *Daemon) noteRoomRefused(roomID string) {
	d.peerMu.Lock()
	defer d.peerMu.Unlock()
	if d.refusals.refused == nil {
		d.refusals.refused = map[string]time.Time{}
	}
	d.refusals.refused[roomID] = time.Now()
}

func (d *Daemon) noteRoomAnswered(roomID string) {
	d.peerMu.Lock()
	defer d.peerMu.Unlock()
	if d.refusals.answered == nil {
		d.refusals.answered = map[string]time.Time{}
	}
	d.refusals.answered[roomID] = time.Now()
}

// roomAnsweredAt is when a peer last answered a pull of the room, or the zero time.
func (d *Daemon) roomAnsweredAt(roomID string) time.Time {
	d.peerMu.Lock()
	defer d.peerMu.Unlock()
	return d.refusals.answered[roomID]
}

// roomRefusing reports whether the last word from a room's guests was a refusal, and this machine
// holds no revocation that explains it. A guest cut off because a revocation broke the chain through
// which colleagues reached them is told what broke it, and never the guess that a refusal usually
// means they were removed (D-483, a guest whose chain a revocation broke is told why by the machines
// that refuse them).
func (d *Daemon) roomRefusing(roomID string) bool {
	d.peerMu.Lock()
	r, ok := d.refusals.refused[roomID]
	refused := ok && r.After(d.refusals.answered[roomID])
	d.peerMu.Unlock()
	return refused && len(d.brokenView(roomID, d.trustIn(roomID))) == 0
}

// confirmsHost says whether one of the operators that host a guest's machines, by a certificate that
// counts here, is the operator of domain.
func confirmsHost(hosts []uiHosted, domain string) bool {
	for _, h := range hosts {
		if h.Operator == domain && h.Refused == "" {
			return true
		}
	}
	return false
}
