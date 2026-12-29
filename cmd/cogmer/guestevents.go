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

// guestFormat is the version of the content a guest event carries. Every guest
// event names it, and a format this build does not know is not a guest event to it,
// so that a later format is added beside this one and never edits it.
const guestFormat = 1

// guestContent is a guest event's content, as JSON (design section 3.3).
type guestContent struct {
	Format int `json:"format"`
	// User is the invited or revoked user.
	User string `json:"user"`
	// Lifts, on an invitation, names every revocation of User it lifts, each by the hash of
	// its signature (liftRef), so that inviting someone back works (D-235).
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
}

// vouchFormat is the version of the content a vouch carries, which is a format of its own beside
// guestFormat, since a vouch names a name and no other guest event does. A vouch in a format this
// build does not know is not a vouch to it.
const vouchFormat = 1

// maxVouchName is the longest name a vouch carries, in bytes. A name is shown cut to
// maxShownName; the bound keeps a vouch from carrying a large text nobody is shown.
const maxVouchName = 256

// vouchContent is a vouch's content, as JSON: the user vouched for, and the name the vouching
// user gave them (D-470, a room accepts the people its verified members verified).
type vouchContent struct {
	Format int    `json:"format"`
	User   string `json:"user"`
	Name   string `json:"name,omitempty"`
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
	return GuestEvent{
		EventID: ev.ID(), At: ev.Timestamp, Ref: ref, Author: ev.PeerID, Machine: ev.signerKey(), Sequence: ev.PeerSequence,
		Kind: GuestVouch, Subject: c.User, Name: c.Name,
	}, true
}

// guestEventFrom reads a stored or received event as a change to its room's guest
// list. It reports false for any other event, for one not signed for a user, since only
// a machine that speaks for a user writes one, and for content that does not decode
// as its kind. It checks no signature: the caller stores only events that verified.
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
	if err := dec.Decode(&c); err != nil || dec.More() || c.Format != guestFormat {
		return GuestEvent{}, false
	}
	if err := CheckUserID(c.User); err != nil {
		return GuestEvent{}, false
	}
	ref, ok := liftRef(ev)
	if !ok {
		return GuestEvent{}, false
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
// standing. The signature is decoded first, so that two spellings of it are one revocation.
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
// different event also arrived with, which counts for nobody (D-235, a change to the
// list that shares its machine's sequence with a different event counts for nobody).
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

// resolveRoomGuests computes a room's list from the guest events its store holds.
func (d *Daemon) resolveRoomGuests(store *Store, roomID string) (*GuestList, []GuestEvent, error) {
	evs, err := store.GuestEvents(roomID)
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
	c.Format = guestFormat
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

// InviteUser adds user to a room's list with an invitation that lifts every counted
// revocation of user this machine holds, so that inviting back somebody who was
// revoked works (D-235). A user who is not on the list cannot invite, since their
// invitation would count for nothing past their cutoff, and a user cannot invite
// themselves, since a self-invitation counts only at founding (D-240).
func (d *Daemon) InviteUser(roomID, user string) error {
	_, err := d.inviteUserEvent(roomID, user)
	return err
}

// inviteUserEvent is InviteUser, giving the invitation's event.
func (d *Daemon) inviteUserEvent(roomID, user string) (*Event, error) {
	if err := CheckUserID(user); err != nil {
		return nil, fmt.Errorf("refusing to invite an identifier that names no key: %w", err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	room, store, err := d.eventListedRoom(roomID)
	if err != nil {
		return nil, err
	}
	if user == d.id.User {
		return nil, errors.New("you cannot invite yourself; another guest can invite you back")
	}
	g, _, err := d.resolveRoomGuests(store, roomID)
	if err != nil {
		return nil, err
	}
	if !g.Admitted[d.id.User] {
		return nil, fmt.Errorf("you are not on the guest list of %s, so an invitation of yours would not count", room.RoomName)
	}
	var lifts []string
	for _, c := range g.Changes {
		if c.Kind == GuestRevoke && c.Subject == user {
			lifts = append(lifts, c.Ref)
		}
	}
	sort.Strings(lifts)
	ev, _, err := d.appendGuestEvent(store, room, GuestInvite, guestContent{User: user, Lifts: lifts})
	return ev, err
}

// RevokeUser expels user from a room with a revocation whose cutoff for each machine
// of theirs is the highest of that machine's sequences this machine holds in the
// room, so that every guest keeps the same history of what they wrote before it
// (D-236, a revocation names the last turn of each of the revoked user's machines
// that counts).
func (d *Daemon) RevokeUser(roomID, user string) error {
	if err := CheckUserID(user); err != nil {
		return fmt.Errorf("refusing to revoke an identifier that names no key: %w", err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	room, store, err := d.eventListedRoom(roomID)
	if err != nil {
		return err
	}
	cutoffs, err := store.lastSequences(roomID, user)
	if err != nil {
		return err
	}
	_, _, err = d.appendGuestEvent(store, room, GuestRevoke, guestContent{User: user, Cutoffs: cutoffs})
	return err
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
	// Op is "found", "invite", "revoke" or "ack", which acknowledges a newcomer to an
	// enclave (D-377).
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
	var err error
	var out guestChangeResponse
	// No machine invites a colleague who is not a passkey user (D-372, a state directory from a
	// release before passkey identities is never run by the general release).
	if req.Op == "invite" && req.User != "" {
		if err := refuseColleagueWithoutPasskey(req.User); err != nil {
			out.Error = "That colleague is not a passkey user, and only a passkey user takes part in a room, so nothing was changed."
			writeJSON(w, out)
			return
		}
	}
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
	case "invite":
		err = d.InviteUser(req.RoomID, req.User)
	case "revoke":
		err = d.RevokeUser(req.RoomID, req.User)
	case "custodians":
		out.Custodians = d.custodianCandidates()
	case "ack":
		var room Room
		if room, err = d.members.FindRoom(req.RoomID); err == nil {
			err = d.AckNewcomer(room.RoomID, req.User)
		}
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
