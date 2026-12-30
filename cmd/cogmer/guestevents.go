package main

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"sort"
)

// --- a room's guest list as events in the room ---
//
// A room keeps its guest list as invitation and revocation events among its other
// events, signed for its user by a guest's machine, synchronized and relayed like any
// turn, and never given to an assistant (D-235, a room's one guest list, changed by any
// guest through events in the room, decides whose events count). ResolveGuests computes the list from them,
// and membership.db caches it, so that every check on a hot path reads a table.
//
// A room with no valid founding self-invitation among its events yet, as one joined here
// whose events have not arrived, keeps room_guests as its list until they do.

// guestFormat is the version of the content a guest event carries. Every guest event names it,
// and a format this build does not know is not a guest event to it, so that a later format is added
// beside this one and never edits it. Under guestFormatFounding only a room's founding counts; every
// change under guestFormatApproved other than a founding carries its author's passkey's approval
// (D-496, a change to who may read a room or whom the user trusts counts only with its author's
// passkey on it).
const (
	guestFormatFounding = 1
	guestFormatApproved = 2
)

// guestContent is a guest event's content, as JSON (design section 3.3).
type guestContent struct {
	Format int `json:"format"`
	// User is the invited or revoked user.
	User string `json:"user"`
	// Lifts, on an invitation, names every revocation of User it lifts, each by its Ref, so that
	// inviting someone back works (D-235).
	Lifts []string `json:"lifts,omitempty"`
	// Nonce, on the founding self-invitation only, is the random value the room's
	// identifier hashes with its creator, in base64url (D-240).
	Nonce string `json:"nonce,omitempty"`
	// Enclave, on the founding self-invitation only, makes the room an enclave, whose
	// identifier is hashed under the enclave's tag (D-374).
	Enclave bool `json:"enclave,omitempty"`
	// Custodians, on an enclave's founding only, are the domains whose operators may hold its
	// machines, sorted and each named once (D-374).
	Custodians []string `json:"custodians,omitempty"`
	// Cutoffs, on a revocation, maps each of User's machine keys to the last of that
	// machine's sequences that counts (D-236, a revocation names the last turn of each
	// of the revoked user's machines that counts).
	Cutoffs map[string]int64 `json:"cutoffs,omitempty"`
	// Proof, on every change but a founding, is its author's passkey's approval of it (D-496).
	Proof *memberProof `json:"proof,omitempty"`
}

// vouchFormat is the version of the content a vouch carries, which is a format of its own beside
// guestFormat, since a vouch names a name and no other guest event does. A vouch in a format this
// build does not know is not a vouch to it, and only a vouch that carries the proof that its author
// verified the user it vouches for counts (D-496).
const vouchFormat = 2

// maxVouchName is the longest name a vouch carries, in bytes. A name is shown cut to
// maxShownName; the bound keeps a vouch from carrying a large text nobody is shown.
const maxVouchName = 256

// vouchContent is a vouch's content, as JSON: the user vouched for, the name the vouching user gave
// them (D-470, a room accepts the people its verified members verified), and the vouching user's
// passkey's confirmation of the link the user vouched for sent them, which is the record that the
// vouching user verified them.
type vouchContent struct {
	Format   int          `json:"format"`
	User     string       `json:"user"`
	Name     string       `json:"name,omitempty"`
	Verified *LinkConfirm `json:"verified,omitempty"`
	// Forgotten, in place of Verified, withdraws the author's vouches for User that rest on a
	// verification the author's passkey-approved forgetting of User undid, so that a copy of an old
	// vouch posted in a room joined since counts for nobody once the author's machines see it.
	Forgotten *vouchForgetting `json:"forgotten,omitempty"`
}

// vouchForgetting is the forgetting a withdrawal carries: the verifications it undid and the
// passkey's approval of it, as the user's lists hold it (D-496).
type vouchForgetting struct {
	Forgets []string     `json:"forgets"`
	Proof   *memberProof `json:"proof"`
}

// isGuestEventType reports whether an event type is a change to a room's guest
// list, or a word about who is on it, which is never a turn of the room.
func isGuestEventType(t string) bool {
	return t == GuestInvite || t == GuestRevoke || t == GuestAck || t == GuestVouch
}

// vouchEventFrom reads a vouch, which guestEventFrom gives as a GuestEvent of the kind
// GuestVouch.
func vouchEventFrom(ev Event) (GuestEvent, bool) {
	var c vouchContent
	dec := json.NewDecoder(bytes.NewReader([]byte(ev.Content)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil || dec.More() || c.Format != vouchFormat || len(c.Name) > maxVouchName {
		return GuestEvent{}, false
	}
	if err := CheckUserID(c.User); err != nil || c.User == ev.PeerID {
		return GuestEvent{}, false
	}
	ref, ok := liftRef(ev)
	if !ok {
		return GuestEvent{}, false
	}
	g := GuestEvent{
		EventID: ev.ID(), At: ev.Timestamp, Ref: ref, Author: ev.PeerID, Machine: ev.signerKey(), Sequence: ev.PeerSequence,
		Kind: GuestVouch, Subject: c.User, Name: c.Name,
	}
	if f := c.Forgotten; f != nil {
		if c.Verified != nil || c.Name != "" || f.Proof == nil || len(f.Forgets) == 0 {
			return GuestEvent{}, false
		}
		if f.Proof.check(memberChange{Kind: changeForget, User: ev.PeerID, Subject: c.User, Forgets: f.Forgets}) != nil {
			return GuestEvent{}, false
		}
		g.Withdraws = append([]string{}, f.Forgets...)
		g.WithdrawsThrough = forgetValue{Proof: f.Proof}.through()
		return g, true
	}
	// A vouch carries no link, which would show the room what the link named (D-497).
	if c.Verified == nil || c.Verified.Link != "" || verifyVerification(ev.PeerID, c.User, c.Verified) != nil {
		return GuestEvent{}, false
	}
	g.Verification, g.VerifiedAt = verificationRef(c.Verified), c.Verified.At
	return g, true
}

// guestEventFrom reads a stored or received event as a change to its room's guest
// list. It reports false for any other event, for one not signed for a user, since only
// a machine that speaks for a user writes one, for content that does not decode
// as its kind, and for a change other than a founding that does not carry its author's passkey's
// approval of exactly that change in that room (D-496). It checks no machine's signature: the caller
// stores only events that verified.
func guestEventFrom(ev Event) (GuestEvent, bool) {
	if !isGuestEventType(ev.EventType) || !ev.forUser() {
		return GuestEvent{}, false
	}
	if ev.EventType == GuestVouch {
		return vouchEventFrom(ev)
	}
	var c guestContent
	dec := json.NewDecoder(bytes.NewReader([]byte(ev.Content)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil || dec.More() || (c.Format != guestFormatFounding && c.Format != guestFormatApproved) {
		return GuestEvent{}, false
	}
	if err := CheckUserID(c.User); err != nil {
		return GuestEvent{}, false
	}
	ref, ok := liftRef(ev)
	if !ok {
		return GuestEvent{}, false
	}
	// A founding admits only its founder, whom the room's identifier names, so it needs no approval;
	// every other change counts only with one.
	founding := ev.EventType == GuestInvite && c.User == ev.PeerID && c.Nonce != ""
	switch {
	case founding:
		if c.Proof != nil {
			return GuestEvent{}, false
		}
	case c.Format != guestFormatApproved || c.Proof == nil:
		return GuestEvent{}, false
	default:
		change := memberChange{Kind: ev.EventType, User: ev.PeerID, Room: ev.RoomID, Subject: c.User, Lifts: c.Lifts, Cutoffs: c.Cutoffs}
		if c.Proof.check(change) != nil {
			return GuestEvent{}, false
		}
		change.Nonce = c.Proof.Nonce
		ref = change.ref()
	}
	g := GuestEvent{
		EventID: ev.ID(), At: ev.Timestamp, Ref: ref, Author: ev.PeerID, Machine: ev.signerKey(), Sequence: ev.PeerSequence,
		Kind: ev.EventType, Subject: c.User,
	}
	switch ev.EventType {
	case GuestInvite:
		if len(c.Cutoffs) > 0 {
			return GuestEvent{}, false
		}
		if c.Nonce != "" {
			nonce, err := base64.RawURLEncoding.DecodeString(c.Nonce)
			if err != nil || len(nonce) == 0 {
				return GuestEvent{}, false
			}
			g.Nonce = nonce
		}
		if c.Enclave && c.Nonce == "" || len(c.Custodians) > 0 && !c.Enclave {
			return GuestEvent{}, false
		}
		if checkCustodianList(c.Custodians) != nil {
			return GuestEvent{}, false
		}
		g.Enclave, g.Custodians = c.Enclave, c.Custodians
		g.Lifts = c.Lifts
	case GuestAck:
		if len(c.Lifts) > 0 || c.Nonce != "" || c.Enclave || len(c.Custodians) > 0 || len(c.Cutoffs) > 0 {
			return GuestEvent{}, false
		}
	case GuestRevoke:
		if len(c.Lifts) > 0 || c.Nonce != "" || c.Enclave || len(c.Custodians) > 0 {
			return GuestEvent{}, false
		}
		for _, seq := range c.Cutoffs {
			if seq < 0 {
				return GuestEvent{}, false
			}
		}
		g.Cutoffs = c.Cutoffs
	}
	return g, true
}

// liftRef is how an invitation names a revocation it lifts: the SHA-256, in hex, of the revocation's
// signature as bytes, which only the revocation's signer can make and nobody can know before it is
// made. An event's identifier will not do, since every guest can work out the identifier of a
// revocation not yet made from its room, its signer and its sequence (D-463, an event's identifier
// is worked out from its room, its signer and its sequence), and an invitation naming it in advance
// would lift a revocation its author never saw, which D-235 (a room's one guest list) leaves
// standing. The signature is decoded first, so that two spellings of it are one revocation. A change
// its author's passkey approved is named by the hash of the change instead (memberChange.ref), which
// nobody can know before the user's machine makes it either.
func liftRef(ev Event) (string, bool) {
	sig, err := base64.RawURLEncoding.DecodeString(ev.Signature)
	if err != nil || len(sig) == 0 {
		return "", false
	}
	sum := sha256.Sum256(sig)
	return hex.EncodeToString(sum[:]), true
}

// GuestEvents is every change to a room's guest list this store holds, read as
// guest events. An event of a guest type that does not read as one is left out, as
// ResolveGuests would discard it, and so is one whose machine and sequence a
// different event also arrived with, which counts for nobody (D-235, a room's one guest list, changed by any guest through events in the room, decides whose events count).
func (s *Store) GuestEvents(room string) ([]GuestEvent, error) {
	rows, err := s.db.Query(`SELECT `+selectCols+` FROM events WHERE room_id = ? AND event_type IN (?, ?, ?, ?)
		AND NOT EXISTS (SELECT 1 FROM event_conflicts c
		  WHERE c.signer = events.signer AND c.peer_sequence = events.peer_sequence) `+orderBy,
		room, GuestInvite, GuestRevoke, GuestAck, GuestVouch)
	if err != nil {
		return nil, err
	}
	evs, err := scanEvents(rows)
	if err != nil {
		return nil, err
	}
	var out []GuestEvent
	for _, e := range evs {
		if g, ok := guestEventFrom(e); ok {
			out = append(out, g)
		}
	}
	return out, nil
}

// conflictedThatCount is each self-invitation that founds room, and each withdrawal of a vouch,
// whose machine and sequence a different event also arrived with. GuestEvents leaves such an event
// out, as it does every change in a sequence conflict, but these count whatever shares their
// sequence: the founding, so that whoever holds the founding machine's key cannot empty the room's
// list by signing another event there (D-490, a room's founding counts whatever the cutoff of the
// machine that signed it), and a withdrawal, which carries the forgetting its author's passkey
// approved and only takes vouches away, so that whoever holds a copy of the withdrawing machine's key
// cannot keep a forgotten colleague accepted by signing another event at the withdrawal's sequence
// (D-470, a room accepts the people its verified members verified) (D-496, a change to who may read a
// room or whom the user trusts counts only with its author's passkey on it).
func (s *Store) conflictedThatCount(room string) ([]GuestEvent, error) {
	rows, err := s.db.Query(`SELECT `+selectCols+` FROM events WHERE room_id = ? AND event_type IN (?, ?)
		AND EXISTS (SELECT 1 FROM event_conflicts c
		  WHERE c.signer = events.signer AND c.peer_sequence = events.peer_sequence) `+orderBy,
		room, GuestInvite, GuestVouch)
	if err != nil {
		return nil, err
	}
	evs, err := scanEvents(rows)
	if err != nil {
		return nil, err
	}
	var out []GuestEvent
	for _, e := range evs {
		g, ok := guestEventFrom(e)
		if !ok {
			continue
		}
		if len(g.Withdraws) > 0 || (g.Kind == GuestInvite && g.Author == g.Subject && founds(g.Author, g.Nonce, g.Enclave, g.Custodians, room)) {
			out = append(out, g)
		}
	}
	return out, nil
}

// lastSequences is, for each machine that signed an event of user in the room, the
// highest of its sequences this store holds, which a revocation names as its cutoff
// (D-236, a revocation names the last turn that counts, as the revoking machine saw
// it).
func (s *Store) lastSequences(room, user string) (map[string]int64, error) {
	rows, err := s.db.Query(`SELECT COALESCE(signer, peer_id), MAX(peer_sequence) FROM events
		WHERE room_id = ? AND peer_id = ? GROUP BY COALESCE(signer, peer_id)`, room, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int64{}
	for rows.Next() {
		var machine string
		var seq int64
		if err := rows.Scan(&machine, &seq); err != nil {
			return nil, err
		}
		out[machine] = seq
	}
	return out, rows.Err()
}

// countingGuestEvents is every change to a room's guest list the store holds that its machine's
// standing lets count: a change a removed machine signed past its cutoff in the room counts for
// nobody, as its turns do not, so that whoever holds a removed machine's key, or a retired one,
// can neither let anybody in nor put anybody out (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post) (D-367, a machine restored from a copy taken while it ran is given a new key, and its old key is retired). A room's founding counts whatever the
// cutoff, since it hashes to the room's identifier, which fixed the founding before any machine
// was removed, and a room whose founding stopped counting would admit nobody (D-490, a room's
// founding counts whatever the cutoff of the machine that signed it).
func (d *Daemon) countingGuestEvents(store *Store, roomID string) ([]GuestEvent, error) {
	evs, err := store.GuestEvents(roomID)
	if err != nil {
		return nil, err
	}
	foundings, err := store.conflictedThatCount(roomID)
	if err != nil {
		return nil, err
	}
	evs = append(evs, foundings...)
	states := map[string]*UserState{}
	out := make([]GuestEvent, 0, len(evs))
	for _, e := range evs {
		if e.Kind == GuestInvite && e.Author == e.Subject {
			out = append(out, e)
			continue
		}
		st, ok := states[e.Author]
		if !ok {
			st = d.members.UserState(e.Author, nil)
			states[e.Author] = st
		}
		if st.PastCutoff(e.Machine, roomID, e.Sequence) {
			continue
		}
		out = append(out, e)
	}
	return out, nil
}

// resolveRoomGuests computes a room's list from the guest events its store holds.
func (d *Daemon) resolveRoomGuests(store *Store, roomID string) (*GuestList, []GuestEvent, error) {
	evs, err := d.countingGuestEvents(store, roomID)
	if err != nil {
		return nil, nil, err
	}
	return ResolveGuests(roomID, evs), evs, nil
}

// refreshGuestList computes a room's list from the guest events its store holds and
// caches it, and is run whenever a guest event is stored. A room whose events found
// nothing computes an empty list, and caching it leaves the room without one, so it
// keeps room_guests. Called with d.mu held when a guest event has just been written,
// since it reads what the write left.
func (d *Daemon) refreshGuestList(store *Store, roomID string) (*GuestList, error) {
	before, _ := d.members.CachedGuestList(roomID)
	oldVouches := d.members.cachedVouches(roomID)
	g, evs, err := d.resolveRoomGuests(store, roomID)
	if err != nil {
		return nil, err
	}
	if err := d.members.CacheGuestList(g); err != nil {
		return nil, err
	}
	// A revocation can break a chain of vouches, and the turns written before it stay (D-470, a room
	// accepts the people its verified members verified).
	d.checkChains(store, g, roomID, oldVouches, true)
	d.notePending(store, before, g)
	d.settleResumption(g, evs)
	return g, nil
}

// guestList is the cached list of a room whose events found it, or nil for a room
// whose list is room_guests. It is what every hot path reads.
func (d *Daemon) guestList(roomID string) *GuestList {
	g, err := d.members.CachedGuestList(roomID)
	if err != nil {
		log.Printf("guests: could not read the cached list of %s: %v", roomID, err)
		return nil
	}
	return g
}

// appendGuestEvent writes a change to a room's guest list as the room's next event
// from this machine and caches the list it leaves. Called with d.mu held, as every
// write to a room's database is.
func (d *Daemon) appendGuestEvent(store *Store, room Room, kind string, c guestContent) (*Event, *GuestList, error) {
	c.Format = guestFormatApproved
	raw, err := json.Marshal(c)
	if err != nil {
		return nil, nil, err
	}
	ev, err := d.appendLocal(store, room, "", kind, string(raw), nil)
	if err != nil {
		return nil, nil, err
	}
	g, err := d.refreshGuestList(store, room.RoomID)
	if err != nil {
		return ev, nil, err
	}
	return ev, g, nil
}

// FoundRoom creates a room on a machine that speaks for a user. The room's
// identifier is the hash of the user and a fresh random value, and its first event
// is the user's invitation of themselves carrying that value, so the creator is on
// the list by the rule every guest is, and nobody who learns the identifier can
// admit themselves (D-240, a room's identifier is the hash of its creator and a
// random value).
func (d *Daemon) FoundRoom(showOnly, enclave bool, custodians ...string) (Room, error) {
	return d.foundRoom(showOnly, enclave, nil, custodians)
}

// foundRoom is FoundRoom with the founding nonce given, which only a task does, with the nonce
// its user's passkey's record names, so that the room is the one the record approves it for
// (D-386, a cloud task is certified by one passkey assertion that also
// approves it for its first room). A nil nonce is made at random.
func (d *Daemon) foundRoom(showOnly, enclave bool, nonce []byte, custodians []string) (Room, error) {
	if !d.id.HasUser() {
		return Room{}, errors.New("this machine has no user yet, so it founds no room")
	}
	if nonce == nil {
		nonce = make([]byte, 16)
		if _, err := rand.Read(nonce); err != nil {
			return Room{}, err
		}
	}
	if len(custodians) > 0 && !enclave {
		return Room{}, errors.New("only an enclave names the domains whose operators may hold its machines")
	}
	if enclave {
		var err error
		if custodians, err = d.checkCustodianChoice(custodians); err != nil {
			return Room{}, err
		}
		if why := d.enclaveRefusal(custodians); why != "" {
			return Room{}, errors.New(why)
		}
	}
	roomID := RoomIDFor(d.id.User, nonce)
	if enclave {
		roomID = RoomIDForEnclave(d.id.User, nonce, custodians)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	room, err := d.members.recordNewRoom(roomID, showOnly)
	if err != nil {
		return Room{}, err
	}
	fail := func(err error) (Room, error) {
		_ = d.members.dropRoomRecord(roomID)
		return Room{}, err
	}
	store, err := d.storeFor(roomID)
	if err != nil {
		return fail(err)
	}
	_, g, err := d.appendGuestEvent(store, room, GuestInvite, guestContent{
		User: d.id.User, Nonce: base64.RawURLEncoding.EncodeToString(nonce), Enclave: enclave, Custodians: custodians,
	})
	if err != nil {
		return fail(fmt.Errorf("founding the room: %w", err))
	}
	if !g.Admitted[d.id.User] {
		return fail(errors.New("the founding invitation did not put its creator on the room's list"))
	}
	if err := d.members.RecordRoomMachine(roomID, d.id.PeerID, d.id.User); err != nil {
		return Room{}, err
	}
	// The room is the user's, so it goes on the room list the user's machines share,
	// with this machine as one that joined it (D-228).
	// An enclave goes on it with its founding, as an offered enclave does (D-371, a hosted user's
	// cloud session in an enclave syncs with the machines the enclave admits), so that the user's
	// other machines know it for one before any of them joins it, and their pages do not read it
	// (D-375, a user's page reads each ordinary room of theirs from a machine of theirs that holds
	// it, and an enclave only where the page's machine holds it).
	onList := withMachine(d.id.PeerID)
	if enclave {
		founding := &EnclaveFounding{Founder: d.id.User, Nonce: nonce, Custodians: custodians}
		onList = func(v *roomEntry) { withMachine(d.id.PeerID)(v); v.Enclave = founding }
	}
	if err := d.members.RecordRoomOnList(d.id, roomID, room.RoomName, onList); err != nil {
		log.Printf("guests: %s was not written to your room list: %v", room.RoomName, err)
	}
	return room, nil
}

// eventListedRoom is a room whose list is kept as events, with its store, for a
// change to the list. Called with d.mu held.
func (d *Daemon) eventListedRoom(roomID string) (Room, *Store, error) {
	if !d.id.HasUser() {
		return Room{}, nil, errors.New("this machine has no user yet, so it cannot change a guest list")
	}
	room, ok := d.members.RoomByID(roomID)
	if !ok {
		return Room{}, nil, errNoSuchRoom
	}
	if !d.members.EventListed(roomID) {
		return Room{}, nil, fmt.Errorf("%s keeps its guest list in room_guests, not as events", room.RoomName)
	}
	store, err := d.storeFor(roomID)
	return room, store, err
}

// prepareChange is the change to a room's guest list that the user's passkey is asked to approve:
// an invitation of user that lifts every counted revocation of user this machine holds, so that
// inviting back somebody who was revoked works (D-235); a revocation whose cutoff for each machine of
// user's is the highest of that machine's sequences this machine holds in the room, so that every
// guest keeps the same history of what they wrote before it (D-236, a revocation names the last turn
// of each of the revoked user's machines that counts); or an acknowledgement of a newcomer to an
// enclave (D-377). The change carries a fresh random value, which the approval names with the rest.
// A user who is not on the list cannot invite, since their invitation would count for nothing past
// their cutoff, and a user cannot invite themselves, since a self-invitation counts only at founding
// (D-240).
func (d *Daemon) prepareChange(kind, roomID, user string) (memberChange, error) {
	if err := CheckUserID(user); err != nil {
		return memberChange{}, fmt.Errorf("refusing to change the list for an identifier that names no key: %w", err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	room, store, err := d.eventListedRoom(roomID)
	if err != nil {
		return memberChange{}, err
	}
	c := memberChange{Kind: kind, User: d.id.User, Room: roomID, Subject: user, Nonce: newChangeNonce()}
	switch kind {
	case GuestInvite:
		if user == d.id.User {
			return memberChange{}, errors.New("you cannot invite yourself; another guest can invite you back")
		}
		g, _, err := d.resolveRoomGuests(store, roomID)
		if err != nil {
			return memberChange{}, err
		}
		if !g.Admitted[d.id.User] {
			return memberChange{}, fmt.Errorf("you are not on the guest list of %s, so an invitation of yours would not count", room.RoomName)
		}
		for _, ch := range g.Changes {
			if ch.Kind == GuestRevoke && ch.Subject == user {
				c.Lifts = append(c.Lifts, ch.Ref)
			}
		}
		sort.Strings(c.Lifts)
	case GuestRevoke:
		if c.Cutoffs, err = store.lastSequences(roomID, user); err != nil {
			return memberChange{}, err
		}
		if len(c.Cutoffs) == 0 {
			c.Cutoffs = nil
		}
	case GuestAck:
		if !d.members.IsEnclave(roomID) {
			return memberChange{}, fmt.Errorf("%s is not an enclave, so nobody's turns are held from a newcomer", room.RoomName)
		}
		g := d.guestList(roomID)
		if g == nil || !g.Admitted[user] {
			return memberChange{}, fmt.Errorf("%s is not on the guest list of %s", PeerName(user), room.RoomName)
		}
	default:
		return memberChange{}, fmt.Errorf("%q is not a change the passkey approves", kind)
	}
	return c, nil
}

// appendApproved writes a change to a room's guest list, with its author's passkey's approval, as
// the room's next event from this machine, and caches the list it leaves. The approval is checked
// here as every receiver checks it, so that this machine writes nothing that counts for nobody.
func (d *Daemon) appendApproved(c memberChange, p memberProof) (*Event, error) {
	if c.User != d.id.User {
		return nil, errors.New("the change is another user's")
	}
	p = p.bare()
	if err := p.check(c); err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	room, store, err := d.eventListedRoom(c.Room)
	if err != nil {
		return nil, err
	}
	ev, _, err := d.appendGuestEvent(store, room, c.Kind, guestContent{User: c.Subject, Lifts: c.Lifts, Cutoffs: c.Cutoffs, Proof: &p})
	if err != nil {
		return nil, err
	}
	if c.Kind == GuestAck {
		return ev, d.members.setPending(c.Room, c.Subject, false)
	}
	return ev, nil
}

// guestChangeText is what the room view shows for a change to the guest list, which
// is a membership change and not a turn.
func guestChangeText(e Event, shownAs func(string) string) string {
	g, ok := guestEventFrom(e)
	if !ok {
		return "a change to the guest list this build cannot read"
	}
	who := shownAs(g.Subject)
	switch {
	case g.Kind == GuestInvite && g.Subject == g.Author && len(g.Nonce) > 0 && g.Enclave:
		return "founded the enclave"
	case g.Kind == GuestInvite && g.Subject == g.Author && len(g.Nonce) > 0:
		return "founded the room"
	case g.Kind == GuestInvite:
		// An invitation on the guest list is the admission, which the view calls letting the guest
		// in, as the steps of the identity page do (D-235, a room's one guest list decides whose events
		// count).
		return "let " + who + " in"
	case g.Kind == GuestAck:
		return "acknowledged " + who
	case g.Kind == GuestVouch:
		return "vouched for " + who
	default:
		return "revoked " + who
	}
}

// --- the local route a command uses to change a guest list ---

type guestChangeRequest struct {
	// Op is "found" or "custodians". Inviting, revoking and acknowledging a newcomer to an
	// enclave are refused here, since each completes only with the user's passkey (D-496).
	Op       string `json:"op"`
	RoomID   string `json:"roomId,omitempty"`
	User     string `json:"user,omitempty"`
	ShowOnly bool   `json:"showOnly,omitempty"`
	// Enclave, on "found", founds an enclave (D-374).
	Enclave bool `json:"enclave,omitempty"`
	// Custodians, on an enclave's "found", are the domains whose operators may hold its
	// machines, each one this machine holds a root certificate of (D-374).
	Custodians []string `json:"custodians,omitempty"`
	// Founds, on "found" in a task, is the nonce its user's passkey's record names, in base64url.
	Founds string `json:"founds,omitempty"`
}

type guestChangeResponse struct {
	Room  *Room  `json:"room,omitempty"`
	Error string `json:"error,omitempty"`
	// Custodians, for "custodians", are the domains this machine can offer as an enclave's
	// custodians (D-374).
	Custodians []string `json:"custodians,omitempty"`
}

// handleGuestChange lets a command change a guest list kept as events. The command
// runs in a process of its own, and the daemon writes the event, since every write
// to a room's database is made under the daemon's lock.
func (d *Daemon) handleGuestChange(w http.ResponseWriter, r *http.Request) {
	var req guestChangeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	d.guestChange(w, req)
}

// handleLocalGuestChange is handleGuestChange for a request on this machine's loopback address,
// which any program running as the user can make as a command or a page does.
func (d *Daemon) handleLocalGuestChange(w http.ResponseWriter, r *http.Request) {
	var req guestChangeRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	d.guestChange(w, req)
}

// guestChange makes the change req asks for and answers it.
func (d *Daemon) guestChange(w http.ResponseWriter, req guestChangeRequest) {
	var err error
	var out guestChangeResponse
	switch req.Op {
	case "found":
		var room Room
		var nonce []byte
		if req.Founds != "" {
			// Only the nonce the task's own record names is taken.
			id := d.id
			if !id.HasUser() || id.Chain.Task == nil || id.Chain.Task.Founds != req.Founds || req.Enclave {
				err = errors.New("a room is founded with a given nonce only by a session whose record names it")
				break
			}
			nonce, _ = base64.RawURLEncoding.DecodeString(req.Founds)
		}
		if room, err = d.foundRoom(req.ShowOnly, req.Enclave, nonce, req.Custodians); err == nil {
			out.Room = &room
		}
	case "custodians":
		out.Custodians = d.custodianCandidates()
	case "invite", "revoke", "ack":
		// Each completes only with the user's passkey, through an act it approves on the user's page
		// (D-478; D-496, a change to who may read a room or whom the user trusts counts only with its
		// author's passkey on it).
		err = errors.New("a colleague is let in to a room, removed from it or acknowledged only with your passkey, on your page")
	default:
		err = fmt.Errorf("%q is not a change to a guest list", req.Op)
	}
	if err != nil {
		out.Error = err.Error()
	} else {
		d.notify()
	}
	writeJSON(w, out)
}

// quarantinedApproved is every change to room's guest list by user that carries its author's
// passkey's approval and that counts for nobody because another event shares its machine's
// sequence (D-235, a room's one guest list, changed by any guest through events in the room, decides whose events count): the copy this store holds and the one set aside, whichever of the two is approved.
func (s *Store) quarantinedApproved(room, user string) ([]Event, error) {
	rows, err := s.db.Query(`SELECT `+selectCols+` FROM events WHERE room_id = ? AND peer_id = ? AND event_type IN (?, ?, ?)
		AND EXISTS (SELECT 1 FROM event_conflicts c WHERE c.signer = events.signer AND c.peer_sequence = events.peer_sequence) `+orderBy,
		room, user, GuestInvite, GuestRevoke, GuestAck)
	if err != nil {
		return nil, err
	}
	held, err := scanEvents(rows)
	if err != nil {
		return nil, err
	}
	crows, err := s.db.Query(`SELECT incoming FROM event_conflicts WHERE room_id = ? AND peer_id = ?`, room, user)
	if err != nil {
		return nil, err
	}
	defer crows.Close()
	for crows.Next() {
		var raw string
		if crows.Scan(&raw) != nil {
			continue
		}
		var e Event
		if json.Unmarshal([]byte(raw), &e) == nil && e.RoomID == room && e.PeerID == user {
			held = append(held, e)
		}
	}
	var out []Event
	for _, e := range held {
		if g, ok := guestEventFrom(e); ok && g.Kind != GuestVouch && !(g.Kind == GuestInvite && g.Subject == g.Author && len(g.Nonce) > 0) {
			out = append(out, e)
		}
	}
	return out, crows.Err()
}

// repostQuarantined posts again, as this machine's next event, each change this machine's user's
// passkey approved that another event sharing its machine's sequence made count for nobody, unless
// a copy of it counts already. A copied machine key can sign a second event at the sequence of a
// change its machine wrote and so void that change, and the approval is the user's whichever machine
// carries it, so another machine of the user carries it again under a sequence of its own, where it
// is the same change and lifts and is lifted as the first would (D-496, a change to who may read a
// room or whom the user trusts counts only with its author's passkey on it). It returns how many it
// posted. Called with d.mu held.
func (d *Daemon) repostQuarantined(store *Store, room Room) int {
	me := d.id.User
	stuck, err := store.quarantinedApproved(room.RoomID, me)
	if err != nil || len(stuck) == 0 {
		return 0
	}
	counted, err := store.GuestEvents(room.RoomID)
	if err != nil {
		return 0
	}
	have := map[string]bool{}
	for _, g := range counted {
		have[g.Kind+" "+g.Ref] = true
	}
	posted := 0
	for _, e := range stuck {
		g, _ := guestEventFrom(e)
		if have[g.Kind+" "+g.Ref] {
			continue
		}
		var c guestContent
		if json.Unmarshal([]byte(e.Content), &c) != nil {
			continue
		}
		if _, _, err := d.appendGuestEvent(store, room, e.EventType, c); err != nil {
			log.Printf("guests: could not post again a change set aside in %s: %v", room.RoomName, err)
			continue
		}
		have[g.Kind+" "+g.Ref] = true
		posted++
	}
	return posted
}
