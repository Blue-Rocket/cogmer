package main

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"math/rand"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// The page is embedded rather than served from disk: a teammate installs one file
// (D-001), and a UI that can go missing is a UI that fails differently on each
// machine.
//
//go:embed ui.html
var uiPageSrc []byte

// actCardSrc lays out the card of an act waiting for the user, on the room's page and the identity
// page (D-482, a request the user's message did not make is put to the user as a question whose safe
// answer is the easier one).
//
//go:embed actcard.js
var actCardSrc []byte

// actCardMarker is where a page takes the card's script, inside a script of its own.
var actCardMarker = []byte("/*cogmer:actcard*/")

var uiPage = bytes.Replace(uiPageSrc, actCardMarker, actCardSrc, 1)

// uiEvent is an event as a person reads it. Attribution anchors on the derived
// peer name, never on the self-asserted display name (D-021) -- two peers claimed
// the same display name during the first two-peer run.
type uiEvent struct {
	EventID string `json:"eventId"`
	// signer is the key that signed the event, the machine or the cloud task that wrote it,
	// which alone may add images to the turn (D-214).
	signer   string
	PeerID   string `json:"peerId"`
	PeerName string `json:"peerName"`
	Display  string `json:"userDisplayName"`
	// Label is what THIS person calls the peer, with the end of their key when the user
	// gave that name to another key too (D-315), or, for a colleague the user has not
	// named, their claim (D-316). It is "you" for a change to the
	// room the user made and for a turn of the user's own that carries no name, and empty for
	// the user's other turns and for a colleague known only by the name derived from their key
	// (D-094).
	Label string `json:"label"`
	// Verified is a fact, not a constant. The view marked every remote turn
	// unverified because it had no way to ask -- a comment written before D-054,
	// which now refuses an unverified peer's events outright. So the marker sat on
	// every turn that could exist, and a warning that is always on is not a
	// warning. Seeing one now means a filter failed, which is worth shouting about.
	Verified bool `json:"verified"`
	// Vouched is, for a colleague the user did not verify and accepts because a colleague they
	// trust verified them and vouched for them in the room, how they came in, such as "let in by
	// Tara", and Label is then the name that colleague gave them. Such a turn carries no unverified
	// marker (D-470, a room accepts the people its verified members verified).
	Vouched   string `json:"vouched,omitempty"`
	EventType string `json:"eventType"`
	Content   string `json:"content"`
	// HTML is Content rendered as Markdown by the daemon that shows the room, never by the
	// page, so that what a colleague's text can do in the reader's browser is decided
	// where a test reads it (D-211). It is made for the view's stream only: it is not
	// stored, not sent to a peer, and not in what is injected into a session.
	HTML  string `json:"html"`
	Clock string `json:"clock"`
	// An older turn's count of tool calls and tool names are never read, so they reach
	// neither the page nor the export (D-431).
	Mine bool `json:"mine"`
	// At is the local date and time the turn was written, which Clock leaves out.
	At string `json:"at"`
	// NotInSession is true for a colleague's turn that no session on this machine
	// has been confirmed to hold, so the page can say that a turn it shows is one
	// the model has not been given. It is never set in a show-only room, which
	// gives nothing to a session (D-200).
	NotInSession bool `json:"notInSession,omitempty"`
	// Images are the pasted images the turn's event names, as the event names them. Whether
	// this machine holds each one is not said here; the view's stream says it in HTML.
	Images []imageRef `json:"images,omitempty"`
	// Machine is the name of the machine the turn came from, as its user gave it, shown
	// as a field of its own and never joined to a name (D-233).
	Machine string `json:"machine,omitempty"`
	// Marked says the turn does not count, "from a removed machine" past its removal's
	// cutoff (D-220) or "from a removed guest" past a revocation's (D-236). Such a turn
	// is shown and never given to an assistant.
	Marked string `json:"marked,omitempty"`
	// NotFetched says the turn is held here only as an outline, whose text has not reached this
	// machine, and is empty for a turn whose text is here. Such a turn has no Content, is never
	// waiting for a session, and is left out of the export.
	NotFetched string `json:"notFetched,omitempty"`
	// Order is where the turn sorts in its room, which the static page uses to put the pages it asks for
	// together (D-308). It is set only for that page.
	Order string `json:"o,omitempty"`
	key   string
}

type uiPeer struct {
	// Name is the person when the address belongs to a known peer, and the address
	// otherwise, because a colleague is a name and an address is not.
	Name   string `json:"name"`
	PeerID string `json:"peerId,omitempty"`
	Online bool   `json:"online"`
	Since  string `json:"since"`
	// Trying is how long this daemon has failed to reach the address since it last
	// could, or since it started trying, and Error is the last reason. Empty while
	// the peer answers.
	Trying string `json:"trying,omitempty"`
	Error  string `json:"error,omitempty"`
	// HeardFrom is how long ago this peer last made an authenticated request of this
	// daemon, empty if it has not since the daemon started. A peer this machine cannot
	// reach, and that reached it a minute ago, has a daemon that is running.
	HeardFrom string `json:"heardFrom,omitempty"`
	// LastTurn is when this peer last wrote a turn in this room, empty if it has
	// not. An online peer whose turns stop arriving shows here, where the dot alone
	// says it is reachable.
	LastTurn string `json:"lastTurn,omitempty"`
	// Own is one of this user's own machines, named by Name, the name the user gave it,
	// and keyed by Machine; NoAddress is one this machine has no address for (D-194).
	Own       bool   `json:"own,omitempty"`
	Machine   string `json:"machine,omitempty"`
	NoAddress bool   `json:"noAddress,omitempty"`
	// Hosted is one of this user's own machines that its custody record says an operator hosts,
	// which the page calls the user's hosted machine, since its name is a word and no machine's
	// name by itself.
	Hosted bool `json:"hosted,omitempty"`
	// Machines is how many of a colleague's machines the line stands for.
	Machines int `json:"machines,omitempty"`
	// Paused is how many of the line's machines' sessions in the room are paused, and Sessions how
	// many are in the room, as reachable machines last reported them (D-462).
	Paused   int `json:"paused,omitempty"`
	Sessions int `json:"sessions,omitempty"`
	// Through says this machine cannot reach the colleague's machines and holds a turn of theirs
	// written since it began failing, which reached it through another machine (reachedThrough).
	Through bool `json:"through,omitempty"`
	// Presence is what the line says of the colleague's sessions in the room, which the room's page and
	// the room status both show as it is, so that the two never disagree (presenceOf). It is empty when
	// nothing current tells.
	Presence string `json:"presence,omitempty"`

	// sessionsKnown says every reachable machine of the line reported its sessions in the room within
	// the time in which a machine that answered counts as reachable, so that Sessions is a count and
	// not a lapse of the reports.
	sessionsKnown bool
	addr          string
	tryingFor     time.Duration
	heardAgo      time.Duration
}

type uiState struct {
	Room       string    `json:"room"`
	RoomName   string    `json:"roomName"`
	SelfPeerID string    `json:"selfPeerId"`
	Events     []uiEvent `json:"events"`
	Peers      []uiPeer  `json:"peers"`
	// SessionsInRoom is how many sessions on this machine are in the room. A turn nobody has been
	// given waits for the next prompt of one of them, and with none there is nothing to wait for.
	SessionsInRoom int `json:"sessionsInRoom"`
	// PausedSessions is how many of those sessions are paused, sending none of their turns to
	// the room (D-462, pausing makes a session's turns private while the session goes on
	// receiving its room), which the page shows beside the user.
	PausedSessions int `json:"pausedSessions,omitempty"`
	// OwnSessions is each of those sessions, with whether it is paused and the latest turn it shared,
	// which the page that the session's machine serves, or that reaches it directly, gives a button
	// that pauses or resumes it (D-462).
	OwnSessions []uiSession `json:"ownSessions,omitempty"`
	// RunsNoSessions says the page is a hosted machine's, whose machine runs no sessions, so the page
	// offers to bring Claude into the room from Claude Code on the web or Cowork, where a computer's
	// page gives the command to send in a session there (D-464, accepting an invitation by link is a
	// pending join), each with the command filled in (D-406, a next step a cogmer page asks of the user
	// opens Claude with the command filled in).
	RunsNoSessions bool `json:"runsNoSessions,omitempty"`
	// LetIn is the colleague who let the user in to the room, while the user has not brought Claude in
	// yet (letInBy), so that the page says the colleague let them in, with the next step.
	LetIn string `json:"letIn,omitempty"`
	// LetInHost is where the machine of the colleague LetIn names runs, in the one line a user is shown
	// before taking part in a room a colleague let them in to (D-506, a colleague is shown where a
	// newcomer's machine runs before admitting them).
	LetInHost string `json:"letInHost,omitempty"`
	// Guests is the room's list as its events compute it, with who invited and who
	// revoked each guest (D-235), for a room that keeps its list as events.
	Guests []uiGuest `json:"guests,omitempty"`
	// HeldBack is each guest whose turns this machine refused because the user did not verify
	// them and nobody the user verified vouched for them, which the page names with what clears
	// it (§25, verification is a gate, not a label; D-470, a room accepts the people its verified
	// members verified).
	HeldBack []uiHeld `json:"heldBack,omitempty"`
	// ChainsBroken is, for each guest whose link to colleagues the user reached through them no
	// longer counts, those colleagues, of whom only turns from before then reach the user (D-470, a
	// room accepts the people its verified members verified).
	ChainsBroken []uiBroken `json:"chainsBroken,omitempty"`
	// CutOff says that every colleague still in the room is among those ChainsBroken names, so that
	// the user's new turns reach nobody there, which the page puts first with what gets them back in
	// (D-483, a guest whose chain a revocation broke is told why by the machines that refuse them).
	CutOff bool `json:"cutOff,omitempty"`
	// Enclave says the room is an enclave (D-374), and Newcomers is each guest admitted to it
	// whom this machine's user has not acknowledged, from whom the user's turns are held (D-377).
	Enclave   bool         `json:"enclave,omitempty"`
	Newcomers []uiNewcomer `json:"newcomers,omitempty"`
	// EnclaveNote says why this machine holds none of the enclave; on a machine of the user's that
	// holds it, which removed machines it waits for a cutoff for (D-444, each machine of the user
	// that finds no cutoff following from a removal notice in a room whose structure it holds posts
	// one); and in a cloud session, that none of the user's machines keeps the enclave, or that a
	// hosted machine of the user's the enclave does not allow keeps no copy (D-374, an enclave is a
	// room type fixed at creation; D-371, a hosted user's cloud session in an enclave syncs with the
	// machines the enclave admits).
	EnclaveNote string `json:"enclaveNote,omitempty"`
	// Custodians are the domains whose operators may hold the enclave's machines (D-374).
	Custodians []string `json:"custodians,omitempty"`
	// Removed is this user's removal from the room, when the room's list expels them
	// (D-241).
	Removed *removalSummary `json:"removed,omitempty"`
	// LetBackIn says who let this user back in to the room after a removal, and when, while no later
	// removal stands, so that a user let back in from a colleague's page reads who did it, as one let
	// back in by an invitation link is told on the link's page (D-241).
	LetBackIn *letBackInView `json:"letBackIn,omitempty"`
	// Lists is, in a cloud session, which of the user's machines its lists came from
	// and how old they are (D-245, a cloud session shows the header's age in the view).
	Lists *listsView `json:"lists,omitempty"`
	// Names is what the view asks or tells the user about the names of colleagues:
	// a name the user gave more than one key (D-315), and a colleague the user has not
	// named, to be named (D-316).
	Names *namesView `json:"names,omitempty"`
	// Etag is a hash of the rest of the state without Lists, which only a poll of the static page asks for
	// (D-307), so that a page can say what it already holds.
	Etag string `json:"etag,omitempty"`
	// The rest are for the static page, which is sent a page of a room's turns and not all of them
	// (D-308): Paged says so, Total counts every turn of the room, NotGiven counts every turn no session
	// holds, HasEarlier says turns come before the first sent, and Earlier marks the answer to a request
	// for the turns before one the page holds.
	Paged      bool `json:"paged,omitempty"`
	Total      int  `json:"total,omitempty"`
	NotGiven   int  `json:"notGiven,omitempty"`
	HasEarlier bool `json:"hasEarlier,omitempty"`
	Earlier    bool `json:"earlier,omitempty"`
	// Hidden is the turns of the room that appear nowhere, since no custody record held here
	// certifies their machine, and Marks is the turns that do not count, each with why (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post) (D-236, a revocation names the last turn of each of the revoked user's machines that counts), which a
	// page that holds turns the newest page does not carry is told, so that those turns follow a
	// revocation or a removal (D-308, the static page is sent a page of a room's turns and asks for the earlier ones).
	Hidden []string          `json:"hidden,omitempty"`
	Marks  map[string]string `json:"marks,omitempty"`
	hidden []string
	// Kept is what the page says above the oldest turn this machine holds, when earlier turns
	// are not here: that this machine deleted them under its retention and which colleagues'
	// machines hold them, or that they have not reached it (D-364).
	Kept *keptView `json:"kept,omitempty"`
	// Structure is the page of a room this machine holds only for its structure, sent in place of
	// the room's turns, of which it carries none (D-442, every non-cloud machine of a user holds the
	// structure of the user's ordinary rooms).
	Structure *structureView `json:"structure,omitempty"`
}

// subscribe registers a channel woken whenever the room changes.
func (d *Daemon) subscribe() chan struct{} {
	ch := make(chan struct{}, 1)
	d.subsMu.Lock()
	if d.subs == nil {
		d.subs = map[chan struct{}]bool{}
	}
	d.subs[ch] = true
	d.subsMu.Unlock()
	return ch
}

func (d *Daemon) unsubscribe(ch chan struct{}) {
	d.subsMu.Lock()
	delete(d.subs, ch)
	d.subsMu.Unlock()
}

// notify wakes every reader. Non-blocking: a reader that has not drained its
// previous wake-up does not need a second one, because it re-reads the whole room.
func (d *Daemon) notify() {
	d.subsMu.Lock()
	defer d.subsMu.Unlock()
	for ch := range d.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// snapshot renders one named room.
//
// The room is a parameter rather than something looked up, because the view used
// to follow the machine-level pointer and so showed whichever room was created
// last — right by luck with one room, silently wrong with two. A window whose
// contents can change identity underneath a reader is worse than one that shows
// nothing (D-077).
func (d *Daemon) snapshot(cur Room) (uiState, error) {
	if cur.RoomID == "" {
		// No room. Showing an empty feed would imply a quiet room rather than no
		// room, which are different things to a person looking at it.
		return uiState{SelfPeerID: d.id.Peer(), Names: d.namesView()}, nil
	}
	store, err := d.storeFor(cur.RoomID)
	if err != nil {
		return uiState{}, err
	}
	d.mu.Lock()
	evs, err := store.ListRoom(cur.RoomID)
	var delivered map[string]bool
	if err == nil && !cur.ShowOnly {
		delivered, err = store.DeliveredEventIDs()
	}
	d.mu.Unlock()
	if err != nil {
		return uiState{}, err
	}
	now := time.Now()
	lastTurn := map[string]string{}
	self := d.id.Peer()
	st := uiState{Room: cur.RoomID, RoomName: cur.RoomName, SelfPeerID: self, Peers: d.roomPeerStatus(cur.RoomID),
		SessionsInRoom: len(d.members.SessionIDsInRoom(cur.RoomID)), PausedSessions: d.members.PausedInRoom(cur.RoomID)}
	trust := d.trustIn(cur.RoomID)
	vouchName, vouchText := d.members.vouchNames(trust)
	changeName := d.namerIn(cur.RoomID, nil)
	st.Guests = d.guestView(store, cur.RoomID)
	st.HeldBack = d.heldBackView(cur.RoomID, trust)
	st.ChainsBroken = d.brokenView(cur.RoomID, trust)
	st.CutOff = d.cutOffIn(cur.RoomID, trust, st.ChainsBroken)
	if d.members.IsEnclave(cur.RoomID) {
		st.Enclave, st.Newcomers = true, d.newcomers(cur.RoomID)
		st.EnclaveNote = d.enclaveViewNote(cur.RoomID)
		st.Custodians = d.members.EnclaveCustodians(cur.RoomID)
	}
	st.Kept = d.keptFor(store, cur.RoomID)
	st.Lists = d.cloudListsView()
	st.Names = d.namesView()
	if s, ok := d.removalFrom(cur.RoomID); ok {
		st.Removed = &s
	} else {
		st.LetBackIn = d.letBackInto(store, cur.RoomID)
	}
	labels, shown := d.members.Labels(), d.members.ShownNames()
	// A key this machine does not know, such as a colleague the user forgot, is shown on their turns
	// by the name the guest list and the room's changes show them by, their claim with the end of
	// their key, so that one colleague has one name on the page (D-316, a colleague the user has not
	// named is shown by their claim).
	var unknown []string
	for _, e := range evs {
		if _, ok := shown[e.PeerID]; !ok && e.PeerID != self {
			shown[e.PeerID] = ""
			unknown = append(unknown, e.PeerID)
		}
	}
	for p, n := range d.members.shownAs(unknown) {
		shown[p] = n
	}
	judge := d.standingsFor(cur.RoomID)
	latest := map[string]sharedTurn{}
	var imageEvents []Event
	for _, e := range evs {
		// The turns of a machine no custody record held here certifies appear nowhere, and are
		// kept, so that the record's arrival brings them back.
		standing := judge.of(e)
		if standing == standingHidden {
			st.hidden = append(st.hidden, e.ID())
			continue
		}
		// An event of a type a later release added is no line of the stream, since this build
		// cannot say what it means (D-513, an event of a type a machine does not know is kept and
		// passed on, and never shown or given to an assistant).
		if !isKnownEventType(e.EventType) {
			continue
		}
		// A vouch changes nobody's place on the list, and the guest list says what vouches
		// mean for each guest, so a vouch is no line of the room's stream (D-470, a room accepts
		// the people its verified members verified).
		if e.EventType == GuestVouch {
			continue
		}
		// Images that a host showed after their prompt belong to that prompt's turn, and are no
		// turn of their own (D-214).
		if e.EventType == EventUserImage {
			imageEvents = append(imageEvents, e)
			continue
		}
		ts, at := e.Timestamp, e.Timestamp
		if t, err := time.Parse(time.RFC3339Nano, e.Timestamp); err == nil {
			ts = t.Local().Format("15:04:05")
			at = t.Local().Format("2006-01-02 15:04:05")
			// A change to the guest list is no turn, so the header's "last turn" beside a colleague
			// names the colleague's last turn and agrees with the rooms pane, which counts none.
			if isTurnType(e.EventType) {
				lastTurn[e.PeerID] = turnTime(t, now)
			}
		}
		ue := uiEvent{
			EventID: e.ID(), PeerID: e.PeerID, signer: e.signerKey(),
			Display: shownName(e.UserDisplayName), Label: shownLabel(shown, e.PeerID),
			Verified:  e.PeerID == self || d.members.IsVerified(e.PeerID),
			EventType: e.EventType, Content: e.Content, Clock: ts,
			// §6 and D-139 require the identifier be shown for any peer whose identity
			// is unverified. That is every remote peer today. It is not required
			// for your own turns, where it identifies nothing you did not know. A turn
			// is this user's by the user's identifier, whichever of their machines wrote
			// it (D-198, the view shows the derived name only on turns of a colleague not verified or not named).
			Mine: e.PeerID == self, At: at,
			Machine: turnMachine(e), Marked: standing.markTextFor(e.PeerID == self),
		}
		// The fingerprint computed from the key is shown beside a colleague who is not
		// verified or has no label, and nowhere else in the view: beside a verified
		// colleague's label it is a second name for somebody the user already knows, and
		// without it a colleague with no label is shown only by the name they claim
		// (D-198, D-094). A colleague shown by their claim has
		// no label, and the end of a key proves nothing (D-316).
		// A colleague accepted through a vouch is shown by the name the colleague who vouched for
		// them gave them, with how they came in, and with no fingerprint, unless the user named them
		// (D-471, a guest accepted through a chain is shown by the name the guest who verified them
		// gave them).
		if text, ok := vouchText[e.PeerID]; ok && !ue.Verified && !ue.Mine {
			ue.Vouched = text
			if labels[e.PeerID] == "" && vouchName[e.PeerID] != "" {
				ue.Label = vouchName[e.PeerID]
			}
		} else if !ue.Mine && (!ue.Verified || labels[e.PeerID] == "") {
			ue.PeerName = PeerName(e.PeerID)
		}
		// A turn written on this machine is held by the session that wrote it. Any other,
		// a colleague's or this user's own from another machine, is marked until a session
		// here holds it, since it is injected as a colleague's is (D-204; D-232). A marked
		// turn is never given, so it is not waiting for a session.
		fromHere := ue.Mine && e.signerKey() == d.id.PeerID
		if fromHere && isTurnType(e.EventType) && !e.Outline {
			t := latest[e.OriginSessionID]
			t.turn = ue.EventID
			if e.EventType == EventUserPrompt {
				t.prompt = e.Content
			}
			latest[e.OriginSessionID] = t
		}
		ue.NotInSession = !fromHere && !cur.ShowOnly && !delivered[ue.EventID] && ue.Marked == ""
		// A change to the guest list is shown as the membership change it is, and a cutoff as
		// the turns it marks, and neither is ever given to an assistant, so neither is waiting
		// for one (D-235; D-220, a removal is a notice, and each room's cutoff is an event the
		// user's machines post).
		// A change the user made is shown as made by "you", as the guest list names the user, and
		// never by the name the event carries, which is the user's name when the event was written,
		// or none while the name was not chosen (D-097, a pairing string carries a chosen name and never a guessed one).
		if isStructureEventType(e.EventType) {
			ue.Content = d.structureText(e, changeName)
			ue.NotInSession = false
			if ue.Mine {
				ue.Label = "you"
			}
		}
		// A session leaving the room is shown as a line of the room, as a change to the guest list is,
		// and is never given to an assistant among colleagues' turns (D-521, a session leaving its room
		// is recorded in the room for every colleague).
		if e.EventType == EventSessionLeft {
			ue.Content, ue.NotInSession = sessionLeftText, false
			if ue.Mine {
				ue.Label = "you"
			}
		}
		// A turn of the user's own that carries no name is shown as theirs by "you". A colleague's
		// with no label and no name is shown by the name derived from their key, which the page and
		// the export put in its place (D-094, the name you chose leads in the view; D-316, a
		// colleague the user has not named is shown by their claim).
		if ue.Mine && ue.Label == "" && ue.Display == "" {
			ue.Label = "you"
		}
		// A turn held only as an outline is shown as written and not yet fetched, with no text,
		// and is not waiting for a session, since none can be given it before its text arrives
		// (D-441, an event is signed over a digest of its text and metadata, so that its outline
		// verifies without them).
		if e.Outline && e.EventType != EventSessionLeft {
			ue.Content, ue.NotFetched, ue.NotInSession = "", notFetchedText, false
		}
		ue.key = orderKey(e)
		ue.Images = imageRefs(e.Metadata)
		st.Events = append(st.Events, ue)
	}
	mergeImageEvents(&st, imageEvents)
	for i := range st.Peers {
		st.Peers[i].LastTurn = lastTurn[st.Peers[i].PeerID]
	}
	var inviter string
	st.LetIn, inviter = d.letInBy(cur.RoomID, st)
	if inviter != "" {
		st.LetInHost = d.inviterHostLine(cur.RoomID, inviter, now)
	}
	// A user removed from the room shares nothing with it, so the page offers no session of theirs a
	// way to pause or resume sharing.
	if st.Removed == nil {
		st.OwnSessions = d.ownSessions(cur.RoomID, latest)
	}
	return st, nil
}

// letInBy is the colleague who let this machine's user in to the room roomID, as the user knows them and
// by their key, while the user has not brought Claude in yet, and "" for both otherwise: the user accepted the colleague's
// invitation to the room by link on this machine, and no session of the user's is in the room here or
// on another machine of theirs that answers, and none has written a turn there (D-464, accepting an
// invitation by link is a pending join). The pages then say that the colleague let the user in, with
// the next step, rather than show the room as one with no turns.
func (d *Daemon) letInBy(roomID string, st uiState) (string, string) {
	// A user removed from the room is told so, and not that they were let in.
	if !d.id.HasUser() || d.isTask() || st.SessionsInRoom > 0 || st.Removed != nil {
		return "", ""
	}
	for _, e := range st.Events {
		if e.Mine && !isStructureEventType(e.EventType) {
			return "", ""
		}
	}
	for _, p := range st.Peers {
		if p.Own && p.Sessions > 0 {
			return "", ""
		}
	}
	d.links.mu.Lock()
	awaits := d.linkAwaitingLocked(time.Now())
	d.links.mu.Unlock()
	for _, a := range awaits {
		if a.Room == roomID {
			return d.members.calledOrKey(a.Inviter), a.Inviter
		}
	}
	return "", ""
}

// mergeImageEvents puts the images of each image event into the turn it points at. Only the
// machine or cloud task that signed a turn can add images to it (D-214, an image a host shows
// after the prompt is sent in a second event): an image event from anyone else, another
// machine of the same user included, is not shown, since only the turn's signer read the
// session's transcript, and anything else would put a picture under words it did not see.
func mergeImageEvents(st *uiState, evs []Event) {
	at := map[string]int{}
	for i, e := range st.Events {
		at[e.EventID] = i
	}
	for _, ie := range evs {
		i, ok := at[imageEventTarget(ie.Metadata)]
		if !ok || st.Events[i].PeerID != ie.PeerID || st.Events[i].signer != ie.signerKey() {
			continue
		}
		for _, ref := range imageRefs(ie.Metadata) {
			if len(st.Events[i].Images) >= maxImagesPerTurn {
				break
			}
			st.Events[i].Images = append(st.Events[i].Images, ref)
		}
	}
}

// viewSnapshot is the room as the view's stream sends it: the snapshot with each turn's
// Markdown rendered, and its pasted images shown as far as this machine holds them. The export
// and every other reader of a snapshot take the text as written (D-211).
func (d *Daemon) viewSnapshot(cur Room) (uiState, error) {
	st, err := d.snapshot(cur)
	if err != nil {
		return st, err
	}
	d.renderTurns(cur, st.Events)
	return st, nil
}

// renderTurns writes into each turn its Markdown and the pictures this machine holds.
func (d *Daemon) renderTurns(cur Room, evs []uiEvent) {
	var held map[string]imageRow
	if cur.RoomID != "" {
		if store, serr := d.storeFor(cur.RoomID); serr == nil {
			held, _ = store.ImageRows()
		}
	}
	for i := range evs {
		e := &evs[i]
		e.HTML = d.rendered.get(e.EventID, e.Content, d.domain()) + imagesHTML(cur.RoomName, e.Images, held)
	}
}

// orderKey is where an event sorts in its room, in the order the store lists a room by: the time,
// the peer, the signer and the sequence. Each part has a fixed form, so the keys compare as strings
// in that order, and the static page puts the pages it asks for together by them (D-308).
func orderKey(e Event) string {
	return fmt.Sprintf("%s|%s|%s|%020d", e.Timestamp, e.PeerID, e.signerKey(), e.PeerSequence)
}

// imagesHTML is the part of a turn that shows its pasted images. The daemon writes each
// element, from an address it builds out of a validated hash, so no address a colleague typed
// becomes an image (D-212, D-213). An image whose bytes are not here is said to be coming, and
// one that was not sent says why.
func imagesHTML(room string, refs []imageRef, held map[string]imageRow) string {
	if len(refs) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(`<div class="images">`)
	for _, r := range refs {
		switch {
		case r.Note == imageTooLarge:
			fmt.Fprintf(&b, `<p class="imagenote">image %d is %.1f MB, which is more than cogmer sends</p>`, r.N, float64(r.Size)/(1<<20))
		case r.Note == imageTooManyPixels:
			fmt.Fprintf(&b, `<p class="imagenote">image %d has more pixels than cogmer sends</p>`, r.N)
		case r.Note == imageMissing:
			fmt.Fprintf(&b, `<p class="imagenote">image %d could not be read on its sender's machine</p>`, r.N)
		case r.Note == imageUnsupported:
			fmt.Fprintf(&b, `<p class="imagenote">image %d is not a kind of image cogmer sends</p>`, r.N)
		case r.Note != "" || !validSHA(r.SHA256):
			fmt.Fprintf(&b, `<p class="imagenote">image %d was not sent</p>`, r.N)
		case held[r.SHA256].State == imageHave:
			fmt.Fprintf(&b, `<img class="pasted" src="/image/%s/%s" alt="pasted image %d">`,
				template.HTMLEscapeString(url.PathEscape(room)), r.SHA256, r.N)
		default:
			fmt.Fprintf(&b, `<p class="imagenote">image %d is on its way</p>`, r.N)
		}
	}
	b.WriteString(`</div>`)
	return b.String()
}

// handleImage serves one pasted image of a room to the view. It is a read, like the stream,
// and answers for an image the room names and this machine holds.
func (d *Daemon) handleImage(w http.ResponseWriter, r *http.Request) {
	name, sha, ok := strings.Cut(strings.TrimPrefix(r.URL.Path, "/image/"), "/")
	if !ok {
		http.NotFound(w, r)
		return
	}
	room, ok := d.roomFromPath("/room/" + name)
	if !ok {
		http.NotFound(w, r)
		return
	}
	store, err := d.storeFor(room.RoomID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	// An image the room does not name has no row, and so is not held.
	row, _, err := store.ImageRow(sha)
	if err != nil || row.State != imageHave || !imageTypes[row.Type] {
		http.NotFound(w, r)
		return
	}
	path, err := store.imagePath(sha)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	f, err := os.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Type", row.Type)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	// A page that opens the image itself runs nothing and loads nothing.
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	http.ServeContent(w, r, "", time.Time{}, f)
}

// turnTime is a turn's time for a reader: the clock for today, and the date with it
// for any other day. It is absolute, since a relative age would be wrong by the time
// the page next redrew.
func turnTime(t, now time.Time) string {
	t, now = t.Local(), now.Local()
	if t.Year() == now.Year() && t.YearDay() == now.YearDay() {
		return t.Format("15:04")
	}
	return t.Format("Jan 2 15:04")
}

// roomFromPath resolves /room/<name> to a room, and "/" to nothing.
//
// A room's own URL is what makes the address handed over at `create` a stable
// link: two rooms are two tabs, each showing what it says it shows.
func (d *Daemon) roomFromPath(path string) (Room, bool) {
	name := strings.TrimPrefix(path, "/room/")
	if name == path || name == "" {
		return Room{}, false
	}
	r, err := d.members.FindRoom(name)
	if err != nil {
		return Room{}, false
	}
	return r, true
}

// roomPagePolicy lets the room page run its own script and style, read this daemon's stream and
// load the brand's fonts the daemon serves at /font/, and nothing else. Its images are the daemon's
// alone, so an address a colleague put in a turn cannot be fetched even if the renderer let one
// through (D-212; D-430, pages load the brand's typefaces from their own origin).
const roomPagePolicy = "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; " +
	"connect-src 'self'; img-src 'self'; font-src 'self'; base-uri 'none'; form-action 'none'; " + framedByNone

// roomElsewherePolicy is roomPagePolicy for the page of a room another machine of the user's
// holds (D-375): it also runs the view's scripts the daemon serves, which reach that machine through
// the daemon, and shows a pasted image from the bytes the page fetched from that machine.
const roomElsewherePolicy = "default-src 'none'; script-src 'self' 'unsafe-inline'; style-src 'unsafe-inline'; " +
	"connect-src 'self'; img-src 'self' blob:; font-src 'self'; base-uri 'none'; form-action 'none'; " + framedByNone

// framedByNone tells the browser that no page may show this one in a frame, so a site the user
// visits cannot lay its own content over one of the daemon's buttons and have the user press it.
const framedByNone = "frame-ancestors 'none'"

// refuseFraming sends framedByNone alone as the policy of a daemon page that needs no other, so
// what the page itself loads is unchanged.
func refuseFraming(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", framedByNone)
}

// elsewherePage is the room page with the scripts that read the room from another machine of the
// user's at the place the view marks for them.
var elsewherePage = bytes.Replace(uiPage, []byte("<!-- cogmer:view-hooks -->"),
	[]byte("<script src=\"/script/poll.js\"></script>\n<script src=\"/script/elsewhere-page.js\"></script>"), 1)

// pendingPage is the room page for a room the user was let in to, or is joining, that this machine does
// not hold: the rooms pane, and beside it what the room's entry in the list says.
var pendingPage = bytes.Replace(uiPage, []byte("<!-- cogmer:view-hooks -->"),
	[]byte("<script>window.cogmerPending=true</script>"), 1)

// pendingRoomNamed reports whether name is a room this machine's pages list as one the user was let in
// to, or is joining, and that this machine does not hold.
func (d *Daemon) pendingRoomNamed(name string) bool {
	if !d.id.HasUser() || d.cloudPageOnly() || d.isTask() {
		return false
	}
	for _, r := range d.pendingRooms(map[string]bool{}, time.Now()) {
		if r.Name == name {
			return true
		}
	}
	return false
}

// readsElsewhere reports whether name is an ordinary room on the user's room list that this
// machine does not hold and another machine of the user's keeps the turns of, having joined it or
// as the user's default (roomKeepers), which the page reads there.
func (d *Daemon) readsElsewhere(name string) bool {
	if !d.id.HasUser() || d.cloudPageOnly() {
		return false
	}
	id, v, ok := d.members.RoomOnList(d.id.User, name)
	return ok && v.Enclave == nil && !d.members.IsEnclave(id) && d.keptElsewhere(d.roomKeepers(id, v))
}

func (d *Daemon) handleUI(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/":
		// The front page is the room page with no room picked, which shows the rooms
		// pane alone, whatever rooms exist (D-289).
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", roomPagePolicy)
		w.Header().Set("Referrer-Policy", "no-referrer")
		_, _ = w.Write(uiPage)
		return
	case strings.HasPrefix(r.URL.Path, "/room/"):
		if _, ok := d.roomFromPath(r.URL.Path); !ok {
			if d.readsElsewhere(strings.TrimPrefix(r.URL.Path, "/room/")) {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.Header().Set("Content-Security-Policy", roomElsewherePolicy)
				w.Header().Set("Referrer-Policy", "no-referrer")
				_, _ = w.Write(elsewherePage)
				return
			}
			// A room the user was let in to, or is joining, that this machine does not hold has a page that
			// says so, with where the colleague's machine runs and how a session joins (D-506; D-464,
			// accepting an invitation by link is a pending join).
			if d.pendingRoomNamed(strings.TrimPrefix(r.URL.Path, "/room/")) {
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				w.Header().Set("Content-Security-Policy", roomPagePolicy)
				w.Header().Set("Referrer-Policy", "no-referrer")
				_, _ = w.Write(pendingPage)
				return
			}
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", roomPagePolicy)
		w.Header().Set("Referrer-Policy", "no-referrer")
		_, _ = w.Write(uiPage)
		return
	case strings.HasPrefix(r.URL.Path, "/structure/"):
		// The page of a room this machine holds only for its structure is the room page, whose
		// stream sends the structure in place of the turns (D-442, every non-cloud machine of a user
		// holds the structure of the user's ordinary rooms).
		if _, ok := d.structureRoomFromPath(r.URL.Path); !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", roomPagePolicy)
		w.Header().Set("Referrer-Policy", "no-referrer")
		_, _ = w.Write(uiPage)
		return
	}
	http.NotFound(w, r)
}

// handleStream pushes the room over server-sent events.
//
// This is the one path where pushing earns its cost (§16): a person notices a
// delay a machine does not. It sends whole snapshots rather than deltas, because
// events are ordered by timestamp and a late arrival can sort before something
// already displayed -- an incremental stream would have to describe insertions,
// and a room is bounded by the pairing that created it.
func (d *Daemon) handleStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	// The room comes from the request, so two tabs stream two rooms and neither
	// changes identity when somebody creates a third.
	snap := d.viewSnapshot
	room, ok := d.roomFromPath("/room/" + r.URL.Query().Get("room"))
	if ok {
		// Somebody opening the room is about to read it, so its addresses are polled at
		// once (D-305, an address is polled less often while its rooms are quiet).
		d.roomOpened(room.RoomID)
	} else if room, ok = d.structureRoomFromPath("/structure/" + r.URL.Query().Get("room")); ok {
		// A room held only for its structure is sent as its structure, and opening it polls no
		// address sooner, since nobody waits on it (D-442, every non-cloud machine of a user holds
		// the structure of the user's ordinary rooms).
		snap = d.structureSnapshot
	} else {
		http.Error(w, "no such room", http.StatusNotFound)
		return
	}

	ch := d.subscribe()
	defer d.unsubscribe(ch)

	send := func() bool {
		st, err := snap(room)
		if err != nil {
			return false
		}
		buf, err := json.Marshal(st)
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

	// A heartbeat keeps intermediaries from closing an idle stream, and lets the
	// browser notice a dead daemon rather than showing a frozen room as live.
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
			fmt.Fprint(w, ": beat\n\n")
			flusher.Flush()
		}
	}
}

// streamed is one message of /streams: what Key names, a room's state for "room:" and its name, or the
// rooms pane's list for "rooms", and that state.
type streamed struct {
	Key  string `json:"key"`
	Data any    `json:"data"`
}

// handleStreams pushes, over one stream of server-sent events, each room its query names with room=,
// as /stream does, and the rooms pane's list when it has rooms=1, as /rooms/stream does, each message
// saying which it is. The daemon's own pages, in every tab of one browser, share it through one tab,
// since a browser opens only a few connections to one address, and a stream for each tab, however few
// of them were shown, would leave a request of the tab in front waiting behind them.
func (d *Daemon) handleStreams(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	type source struct {
		key  string
		room Room
		snap func(Room) (uiState, error)
	}
	var sources []source
	for _, name := range r.URL.Query()["room"] {
		if room, ok := d.roomFromPath("/room/" + name); ok {
			// Somebody opening the room is about to read it, so its addresses are polled at once
			// (D-305, an address is polled less often while its rooms are quiet).
			d.roomOpened(room.RoomID)
			sources = append(sources, source{"room:" + name, room, d.viewSnapshot})
		} else if room, ok := d.structureRoomFromPath("/structure/" + name); ok {
			sources = append(sources, source{"room:" + name, room, d.structureSnapshot})
		}
	}
	rooms := r.URL.Query().Get("rooms") == "1"
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	ch := d.subscribe()
	defer d.unsubscribe(ch)
	write := func(key string, data any) {
		if buf, err := json.Marshal(streamed{Key: key, Data: data}); err == nil {
			fmt.Fprintf(w, "data: %s\n\n", buf)
		}
	}
	sendRooms := func() {
		if !rooms {
			return
		}
		if list, err := d.roomSummaries(); err == nil {
			write("rooms", list)
		}
	}
	send := func() {
		for _, s := range sources {
			if st, err := s.snap(s.room); err == nil {
				write(s.key, st)
			}
		}
		sendRooms()
		flusher.Flush()
	}
	send()
	// A heartbeat keeps intermediaries from closing an idle stream, and carries the rooms pane's list,
	// whose reachability changes without a room changing, as /rooms/stream does.
	beat := time.NewTicker(20 * time.Second)
	defer beat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ch:
			send()
		case <-beat.C:
			sendRooms()
			fmt.Fprint(w, ": beat\n\n")
			flusher.Flush()
		}
	}
}

// handleExport serves the room as a Markdown file the reader keeps. It is a read of
// what /stream already sends, so it is not guarded (D-087), and it is a download so
// that nothing in it is rendered by the browser.
func (d *Daemon) handleExport(w http.ResponseWriter, r *http.Request) {
	room, ok := d.roomFromPath("/room/" + r.URL.Query().Get("room"))
	if !ok {
		http.Error(w, "no such room", http.StatusNotFound)
		return
	}
	// An enclave is never exported, since a file leaves every rule of the enclave behind
	// (D-374, an enclave is a room type fixed at creation, which admits only machines on
	// computers their users control or hosted by operators it allows).
	if d.members.IsEnclave(room.RoomID) {
		http.Error(w, "an enclave is not exported", http.StatusForbidden)
		return
	}
	st, err := d.snapshot(room)
	if err != nil {
		http.Error(w, "could not read the room", http.StatusInternalServerError)
		return
	}
	now := time.Now()
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s-%s.md"`,
		exportFileStem(room.RoomName), now.Format("2006-01-02")))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write([]byte(exportMarkdown(st, now)))
}

// exportFileStem keeps a room name to characters a file name and a header can hold.
func exportFileStem(name string) string {
	var b strings.Builder
	for _, c := range name {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '-', c == '_', c == '.':
			b.WriteRune(c)
		default:
			b.WriteByte('-')
		}
	}
	if b.Len() == 0 {
		return "room"
	}
	return b.String()
}

// exportMarkdown writes a room as a document. Each turn is a heading naming who wrote
// it and when, so the file reads without the page. A turn from a peer that is not
// verified says so, as the page does.
func exportMarkdown(st uiState, at time.Time) string {
	var b strings.Builder
	title := st.RoomName
	if title == "" {
		title = st.Room
	}
	// A turn marked as from a removed machine or a removed guest is in the file, marked,
	// and left out of the count, since it does not count in the room (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post). A turn
	// whose text has not reached this machine is left out of the file, and the file says how
	// many were, so that a part of a room is never taken for the whole.
	counted, notFetched := 0, 0
	for _, e := range st.Events {
		switch {
		case e.NotFetched != "":
			notFetched++
		case e.Marked == "":
			counted++
		}
	}
	fmt.Fprintf(&b, "# %s\n\nExported %s from cogmer. %d turns.\n", title, at.Local().Format("2006-01-02 15:04"), counted)
	// A machine that does not hold the room's earliest turns says so, as the page does, so
	// that a part of a room is never taken for the whole (D-218, D-364).
	if t := keptText(st); t != "" {
		fmt.Fprintf(&b, "\n%s\n", t)
	}
	if notFetched > 0 {
		fmt.Fprintf(&b, "\n%s\n", notFetchedExportText(notFetched))
	}
	for _, e := range st.Events {
		if e.NotFetched != "" {
			continue
		}
		who, derived := firstNonEmpty(e.Label, e.Display), false
		if who == "" {
			// A turn with no name, from a colleague the user has not named and who claims no
			// name, is shown by the name derived from their key, and only once (D-094).
			who, derived = e.PeerName, true
		}
		if e.EventType == "ASSISTANT_MESSAGE" {
			who = "Assistant, " + who
		}
		fmt.Fprintf(&b, "\n## %s, %s", who, e.At)
		switch {
		case e.Mine:
		case derived && !e.Verified:
			b.WriteString(" (unverified)")
		case derived:
		default:
			fmt.Fprintf(&b, " (%s", e.PeerName)
			if !e.Verified {
				b.WriteString(", unverified")
			}
			b.WriteString(")")
		}
		// The machine's name is its user's claim, on a line of its own (D-233).
		if e.Machine != "" {
			fmt.Fprintf(&b, "\n\nmachine, as its user named it: %s", e.Machine)
		}
		if e.Marked != "" {
			fmt.Fprintf(&b, "\n\n*[%s; it does not count]*", e.Marked)
		}
		fmt.Fprintf(&b, "\n\n%s\n", strings.TrimRight(e.Content, "\n"))
		for _, im := range e.Images {
			switch {
			case im.Note != "":
				fmt.Fprintf(&b, "\n*[image %d was not sent: %s]*\n", im.N, im.Note)
			default:
				fmt.Fprintf(&b, "\n*[image %d, %s, %.0f KB]*\n", im.N, im.Type, float64(im.Size)/1024)
			}
		}
	}
	return b.String()
}

// notFetchedExportText is what an export says of the turns it leaves out because their text has
// not reached this machine.
func notFetchedExportText(n int) string {
	if n == 1 {
		return "1 turn of this room is left out, since its text has not reached this machine."
	}
	return fmt.Sprintf("%d turns of this room are left out, since their text has not reached this machine.", n)
}

// Peer health.
//
// A peer that cannot be reached is reported when it STOPS being reachable and when
// it starts again, not once per poll. A line for each failed poll repeats the same
// line every few seconds, which fills a log during a partition. A message repeated that often is not a signal; it buries
// the one line that matters, which is the transition.

// peerState is what is known about one address.
type peerState struct {
	lastSeen  time.Time
	downSince time.Time
	lastErr   string
	reported  time.Time // when the current outage was last mentioned
	rebuilt   time.Time // when the connection held to this peer was last discarded
}

const (
	// rebuildAfter is how long a peer must have failed before the connection held to it is
	// discarded, and rebuildEvery the least time between two such discards. A connection is
	// built once and kept, so one that got into a state it cannot leave would fail for as long
	// as the daemon ran, which one user's did for 22 hours.
	rebuildAfter = 3 * time.Minute
	rebuildEvery = 5 * time.Minute
)

// unreachableAfter is how long failures must last before a colleague is called
// unreachable. A daemon takes seconds to connect to its relay, so the failures of its
// first polls say nothing about the colleague, and a duration of four seconds is not
// an outage anybody can act on.
const unreachableAfter = 30 * time.Second

// downRepeat is how often a continuing outage is mentioned again. Long enough that
// it is not noise, short enough that somebody reading a log an hour later learns
// the peer is still gone rather than only that it once went.
const downRepeat = 10 * time.Minute

// reachUnknown is what a peer's "since" says when this daemon has no record of having
// reached it. The record lives in memory and is empty after a restart, so the absence
// says only that the answer is not known yet, which is not the same as the colleague
// never having been reached: the room may hold a long exchange with them. A reader is
// told that it is being checked, and nothing about how the daemon came to know less.
const reachUnknown = "checking"

// peerStatus reports reachability for the UI. A peer that has never answered is
// shown as offline rather than omitted: a teammate who cannot be reached is a
// fact worth seeing, not an absence.
//
// It reports every address this daemon would try, not only those named in the
// environment, because peers learned by pairing or by joining a room are most of
// them.
func (d *Daemon) peerStatus() []uiPeer {
	return d.groupReach(d.statusOf(d.syncTargets()), nil)
}

// roomPeerStatus is peerStatus for one room: the guests of that room, and the addresses
// configured for this machine, which this daemon syncs every room with. A room's page
// says nothing of a colleague who is a guest of another room only.
func (d *Daemon) roomPeerStatus(roomID string) []uiPeer {
	return d.withPresence(roomID, d.reachedThrough(roomID, d.groupReach(d.withPausedSessions(roomID, d.statusOf(d.roomTargets(roomID))), d.roomJoinedOwn(roomID))))
}

// reachedThrough names each colleague in ps as the room's guest list names them, by the name the
// guest who verified them gave them when the user accepts them through a chain and has not named
// them (D-471, a guest accepted through a chain is shown by the name the guest who verified them
// gave them), and marks as reached through other machines a colleague whose machines this one
// cannot reach and of whom it holds a turn written since it began failing, since such turns came
// through somebody else's machine and the colleague is not cut off (D-194, a colleague this machine
// cannot reach is named, with how long).
func (d *Daemon) reachedThrough(roomID string, ps []uiPeer) []uiPeer {
	if !d.id.HasUser() {
		return ps
	}
	trust := d.trustIn(roomID)
	vouchName, _ := d.members.vouchNames(trust)
	var last map[string]time.Time
	if store, err := d.storeFor(roomID); err == nil {
		last = store.lastTurnTimes(roomID)
	}
	now := time.Now()
	for i := range ps {
		p := &ps[i]
		if p.Own || p.PeerID == "" {
			continue
		}
		if n := vouchName[p.PeerID]; n != "" && d.members.Label(p.PeerID) == "" {
			p.Name = n
		}
		// A turn's time is its writer's word, so one dated ahead of now says nothing of when it came.
		if at := last[p.PeerID]; !p.Online && p.tryingFor > 0 && trust.accepts(p.PeerID) && at.After(now.Add(-p.tryingFor)) && !at.After(now.Add(time.Minute)) {
			p.Through = true
		}
	}
	return ps
}

func (d *Daemon) statusOf(targets []string) []uiPeer {
	// A colleague is named as the view names them elsewhere, and the names are read
	// before the lock, since a claim is read from the rooms on this machine (D-194, a
	// colleague this machine cannot reach is named, with how long).
	owners := d.members.EndpointOwners()
	var ids []string
	for _, addr := range targets {
		if id, ok := owners[addr]; ok {
			ids = append(ids, id)
		}
	}
	names := d.members.shownAs(ids)
	d.peerMu.Lock()
	defer d.peerMu.Unlock()
	var out []uiPeer
	for _, addr := range targets {
		p := uiPeer{Name: shortEndpoint(addr), Since: reachUnknown, addr: addr}
		if id, ok := owners[addr]; ok {
			p.PeerID = id
			p.Name = names[id]
			if at, ok := d.heard[id]; ok {
				p.heardAgo = time.Since(at)
				p.HeardFrom = roughDuration(p.heardAgo)
			}
		}
		if st, ok := d.peerSeen[addr]; ok {
			if !st.lastSeen.IsZero() {
				// A peer that answered its last poll and was polled within the longest
				// wait between polls of a quiet room is online however long ago that
				// was, since a quiet room is polled less often (D-305, an address is
				// polled less often while its rooms are quiet).
				age := time.Since(st.lastSeen)
				answering := st.downSince.IsZero() && age < dormantPollCap+15*time.Second
				if age < 15*time.Second || answering {
					p.Online = true
				} else if age < time.Minute {
					p.Since = "just now"
				} else {
					p.Since = fmt.Sprintf("%dm ago", int(age.Minutes()))
				}
			}
			// A peer that answered in the last 15 seconds is still online, so one
			// failed poll does not read as an outage. A failure only just begun is no
			// outage either: a daemon that has just started has not yet connected to
			// its relay, and its first attempts fail whatever state the colleague is in.
			// Until the failures have lasted unreachableAfter, the peer is being checked.
			if !p.Online && !st.downSince.IsZero() && time.Since(st.downSince) >= unreachableAfter {
				p.tryingFor = time.Since(st.downSince)
				p.Trying = roughDuration(p.tryingFor)
				p.Error = st.lastErr
			}
		}
		out = append(out, p)
	}
	return out
}

// roughDuration says how long in the units a person reads: seconds under a minute,
// then minutes, then hours.
func roughDuration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	default:
		return fmt.Sprintf("%dh%dm", int(d.Hours()), int(d.Minutes())%60)
	}
}

// markPeerHeardFrom records that a peer has just made a request that proved it holds
// its key. Only an authenticated request counts, since an unauthenticated one names
// nobody.
func (d *Daemon) markPeerHeardFrom(peerID string) {
	d.peerMu.Lock()
	defer d.peerMu.Unlock()
	if d.heard == nil {
		d.heard = map[string]time.Time{}
	}
	d.heard[peerID] = time.Now()
}

// handleSelf answers whether this daemon can be reached through its relay, for the
// commands that tell a person whether the address they hand out works. A check opens
// a connection through the relay, so a pass is kept for 20 seconds. A failure is not
// kept, because the next ask is usually after something was fixed.
func (d *Daemon) handleSelf(w http.ResponseWriter, r *http.Request) {
	if d.selfCheck == nil {
		writeJSON(w, SelfCheck{})
		return
	}
	writeJSON(w, d.currentSelfCheck(r.Context()))
}

// currentSelfCheck is whether a connection from outside reaches this daemon through the relay,
// checked again when the last check failed or is older than 20 seconds. Only a daemon with a
// relay registration has a check to run.
func (d *Daemon) currentSelfCheck(ctx context.Context) SelfCheck {
	d.selfMu.Lock()
	defer d.selfMu.Unlock()
	if !d.selfLast.Reached || time.Since(d.selfAt) > 20*time.Second {
		ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		d.selfLast, d.selfAt = d.selfCheck(ctx), time.Now()
		d.noteSelfResult(d.selfLast)
	}
	out := d.selfLast
	out.FailingFor = d.failingFor()
	return out
}

// handlePeers answers with the state of every peer this daemon tries, for the
// commands that tell a person whom they can reach. A read like the view's, so it
// needs no header, and the daemon sends no CORS headers (D-087).
//
// Asked with ?room=<identifier>, it answers for that room: its colleagues, one line
// each, and the user's own machines that joined it, one line each (D-194), and whether
// the room's guests are refusing this machine (D-241).
func (d *Daemon) handlePeers(w http.ResponseWriter, r *http.Request) {
	if roomID := r.URL.Query().Get("room"); roomID != "" {
		if _, ok := d.members.RoomByID(roomID); ok {
			writeJSON(w, map[string]any{"peers": d.roomPeerStatus(roomID), "self": d.selfStatus(),
				"refusing": d.roomRefusing(roomID)})
			return
		}
	}
	writeJSON(w, map[string]any{"peers": d.peerStatus(), "self": d.selfStatus()})
}

func (d *Daemon) peerStateLocked(addr string) *peerState {
	if d.peerSeen == nil {
		d.peerSeen = map[string]*peerState{}
	}
	st, ok := d.peerSeen[addr]
	if !ok {
		st = &peerState{}
		d.peerSeen[addr] = st
	}
	return st
}

// markPeerSeen records a successful exchange, and says so only if the peer had
// been reported missing -- coming back is worth a line; still being here is not.
func (d *Daemon) markPeerSeen(addr string) {
	d.peerMu.Lock()
	st := d.peerStateLocked(addr)
	wasDown := !st.downSince.IsZero()
	outage := time.Since(st.downSince).Round(time.Second)
	st.lastSeen = time.Now()
	st.downSince = time.Time{}
	st.lastErr = ""
	st.reported = time.Time{}
	d.peerMu.Unlock()

	if wasDown {
		log.Printf("peer %s is reachable again after %s", shortEndpoint(addr), outage)
	}
}

// markPeerUnreachable reports an outage on its transition, then at a slow repeat.
// It returns whether anything was said, so callers need no logging of their own.
func (d *Daemon) markPeerUnreachable(addr string, err error) {
	d.peerMu.Lock()
	st := d.peerStateLocked(addr)
	first := st.downSince.IsZero()
	if first {
		st.downSince = time.Now()
	}
	since := st.downSince
	due := first || time.Since(st.reported) >= downRepeat
	if due {
		st.reported = time.Now()
	}
	rebuild := !first && time.Since(since) >= rebuildAfter && time.Since(st.rebuilt) >= rebuildEvery
	if rebuild {
		st.rebuilt = time.Now()
	}
	st.lastErr = err.Error()
	d.peerMu.Unlock()

	if rebuild {
		d.discardConnection(addr, time.Since(since))
	}
	if !due {
		return
	}
	if first {
		log.Printf("peer %s is unreachable: %v", shortEndpoint(addr), err)
		return
	}
	log.Printf("peer %s still unreachable after %s: %v", shortEndpoint(addr), time.Since(since).Round(time.Second), err)
}

// discardConnection throws away the connection held to a peer that has not answered for a
// while, so that the next poll builds a new one.
func (d *Daemon) discardConnection(addr string, failing time.Duration) {
	// The client kept for the address goes, so that the next poll makes a new connection
	// (D-303).
	d.dropSyncClient(addr)
	log.Printf("peer %s: discarded the connection held to it after %s of failures, and the next poll builds a new one", shortEndpoint(addr), failing.Round(time.Second))
}

var _ = sync.Mutex{}

// Reachability of this daemon through its own relay.
//
// A daemon that stopped being reachable through its relay looked the same as a healthy one
// for as long as nobody tried to reach it, which in one case was sixteen minutes
// and could have been weeks. So the daemon asks itself on a timer, says so when the
// answer changes, and keeps the answer where the commands can show it (D-197). It
// only reports. Restarting the relay connection is a person's call, with /cogmer:self-restart.

// selfWatch is what the watcher knows, and how often it asks. The intervals are
// fields so a test need not wait for the real ones.
type selfWatch struct {
	mu         sync.Mutex
	failSince  time.Time
	failErr    string
	reported   time.Time
	lastRelay  string
	detached   time.Time // when the cheap check first found no relay
	every      time.Duration
	cheapEvery time.Duration
	confirm    time.Duration
}

const (
	selfWatchEvery   = 12 * time.Minute
	selfWatchCheap   = time.Minute
	selfWatchConfirm = 30 * time.Second
)

// RunSelfWatch asks, for as long as the daemon runs, whether it can be reached. A
// cheap read of the attached relay runs every minute, and a connection through the
// relay every twelve, with a random offset so machines do not ask in step. A failure
// is asked again half a minute later before it counts, since a laptop that has just
// woken fails once and is fine.
func (d *Daemon) RunSelfWatch(stop <-chan struct{}) {
	if d.selfCheck == nil {
		return
	}
	w := &d.watch
	w.mu.Lock()
	if w.every == 0 {
		w.every, w.cheapEvery, w.confirm = selfWatchEvery, selfWatchCheap, selfWatchConfirm
	}
	every, cheap, confirm := w.every, w.cheapEvery, w.confirm
	w.mu.Unlock()

	// Soon after start, but not at once: the server needs a few seconds to attach.
	next := time.Now().Add(jitter(every / 12))
	tick := time.NewTicker(cheap)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
		}
		d.watchRelay()
		if time.Now().Before(next) {
			continue
		}
		next = time.Now().Add(every + jitter(every/5))
		d.watchDial(stop, confirm)
	}
}

// jitter is a random duration up to max.
func jitter(max time.Duration) time.Duration {
	if max <= 0 {
		return 0
	}
	return time.Duration(rand.Int63n(int64(max)))
}

// watchRelay reads the attached relay and says when there has been none for
// several checks running, which is a state a person cannot see from anywhere.
func (d *Daemon) watchRelay() {
	if d.relayNow == nil {
		return
	}
	relay := d.relayNow()
	w := &d.watch
	w.mu.Lock()
	defer w.mu.Unlock()
	if relay != "" {
		if !w.detached.IsZero() {
			log.Printf("relay: attached to the relay again (%s) after %s", relay, roughDuration(time.Since(w.detached)))
		}
		w.detached, w.lastRelay = time.Time{}, relay
		return
	}
	if w.detached.IsZero() {
		w.detached = time.Now()
		return
	}
	// Said once the absence has lasted three checks, and then at the slow repeat.
	if time.Since(w.detached) >= 3*w.cheapEvery && time.Since(w.reported) >= downRepeat {
		w.reported = time.Now()
		log.Printf("relay: this daemon has not been attached to a relay for %s, so colleagues cannot reach it. %s restarts it.", roughDuration(time.Since(w.detached)), inEachHost("self-restart"))
	}
}

// watchDial runs the full check, and again after a pause when it fails, and records
// the outcome.
func (d *Daemon) watchDial(stop <-chan struct{}, confirm time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	sc := d.selfCheck(ctx)
	cancel()
	if !sc.Reached {
		select {
		case <-stop:
			return
		case <-time.After(confirm):
		}
		ctx, cancel = context.WithTimeout(context.Background(), 15*time.Second)
		sc = d.selfCheck(ctx)
		cancel()
	}
	d.noteSelfResult(sc)
}

// noteSelfResult records an answer, from the watcher or from a command, and says
// so on the transitions: when the daemon stops being reachable, then at a slow
// repeat, and when it is reachable again.
func (d *Daemon) noteSelfResult(sc SelfCheck) {
	w := &d.watch
	w.mu.Lock()
	defer w.mu.Unlock()
	if sc.Reached {
		if !w.failSince.IsZero() {
			log.Printf("relay: reachable again after %s", roughDuration(time.Since(w.failSince)))
		}
		w.failSince, w.failErr, w.reported = time.Time{}, "", time.Time{}
		return
	}
	first := w.failSince.IsZero()
	if first {
		w.failSince = time.Now()
	}
	w.failErr = sc.Error
	if first || time.Since(w.reported) >= downRepeat {
		w.reported = time.Now()
		log.Printf("relay: this daemon cannot be reached through its relay (%s), so colleagues cannot reach it. It has failed this check for %s. %s restarts it.",
			shortReason(sc.Error), roughDuration(time.Since(w.failSince)), inEachHost("self-restart"))
	}
}

// failingFor is how long the daemon has been failing the reachability check, empty
// while it passes.
func (d *Daemon) failingFor() string {
	d.watch.mu.Lock()
	defer d.watch.mu.Unlock()
	if d.watch.failSince.IsZero() {
		return ""
	}
	return roughDuration(time.Since(d.watch.failSince))
}

// uiSelf is what the commands show about this daemon's own reachability. It is
// absent when there is no relay connection, since there is then nothing to be unreachable.
type uiSelf struct {
	Failing    bool   `json:"failing"`
	FailingFor string `json:"failingFor,omitempty"`
	Error      string `json:"error,omitempty"`
	Detached   string `json:"detached,omitempty"`
}

// selfStatus is the watcher's last word, read without opening a connection.
func (d *Daemon) selfStatus() *uiSelf {
	if d.selfCheck == nil {
		return nil
	}
	w := &d.watch
	w.mu.Lock()
	defer w.mu.Unlock()
	s := &uiSelf{}
	if !w.failSince.IsZero() {
		s.Failing, s.FailingFor, s.Error = true, roughDuration(time.Since(w.failSince)), w.failErr
	}
	if !w.detached.IsZero() && time.Since(w.detached) >= 3*w.cheapEvery {
		s.Failing, s.Detached = true, roughDuration(time.Since(w.detached))
	}
	return s
}

// shownLabel is the name the view leads a turn with: the name the user gave, that name
// or the colleague's claim (D-315; D-316), and nothing for a
// colleague shown only by the name derived from their key, which the turn's own claim
// then leads in place of.
func shownLabel(shown map[string]string, peer string) string {
	if name := shown[peer]; name != PeerName(peer) {
		return name
	}
	return ""
}
