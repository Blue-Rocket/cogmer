package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"unicode"
)

// A cloud task takes part in a room other than the one its certificate names only with a record
// the user's passkey signed, naming the user, the task's key and the room (D-381, a passkey user's
// cloud session takes part in a room only with a record their passkey signs for that session and
// room). The task's daemon asks for it on the page its link opens, on the user's domain beside the
// signing page, which shows the request, has the passkey sign it and sends it back over the page's
// connection (D-382, a passkey user's cloud session's link opens a page on their domain that reads
// the room and signs the session's joining). The record travels in the task's chain, and every
// receiver keeps it, so that a copy of the task's key speaks in no room the user did not approve
// for that task.

// cloudJoinScheme is the join record's scheme, among the records a passkey signs, which carry
// their scheme inside what is signed (D-330, a record the passkey signs is a WebAuthn assertion
// over the hash of its fields, its scheme among them).
const cloudJoinScheme = 7

// maxJoinRoom bounds a room identifier a join record names.
const maxJoinRoom = 256

// CloudJoin is the user's word, signed by their passkey, that one cloud session's key takes
// part in one room for them.
type CloudJoin struct {
	Scheme    int        `json:"scheme"`
	User      string     `json:"user"`
	Session   string     `json:"session"`
	Room      string     `json:"room"`
	Assertion *Assertion `json:"assertion,omitempty"`
}

// NewCloudJoin is the join record of session in room, which carries no assertion: its Hash is
// the challenge the passkey signs.
func NewCloudJoin(user, session, room string) CloudJoin {
	return CloudJoin{Scheme: cloudJoinScheme, User: user, Session: session, Room: room}
}

func (j CloudJoin) signingBytes() ([]byte, error) {
	if j.Scheme != cloudJoinScheme {
		return nil, unknownScheme("cloud session's join record", j.Scheme)
	}
	var b idBytes
	b.str(protocolNamespace + "/cloud-join/v7")
	b.num(cloudJoinScheme)
	b.str(j.User)
	b.str(j.Session)
	b.str(j.Room)
	return b, nil
}

func (j CloudJoin) Hash() [32]byte { return recordHash(j.signingBytes()) }

// checkShape refuses a record whose user, session key or room is not one a record can name.
func (j CloudJoin) checkShape() error {
	if _, _, err := UserKey(j.User); err != nil {
		return fmt.Errorf("user: %w", err)
	}
	if _, err := PublicFromPeerID(j.Session); err != nil {
		return fmt.Errorf("session key: %w", err)
	}
	if j.Room == "" || len(j.Room) > maxJoinRoom || strings.IndexFunc(j.Room, unicode.IsControl) >= 0 {
		return fmt.Errorf("the room is empty, longer than %d bytes or holds a control character", maxJoinRoom)
	}
	return nil
}

// VerifyFor checks that the record is the passkey of user's word that session takes part in a
// room for them. The room is the caller's to compare.
func (j CloudJoin) VerifyFor(user, session string) error {
	if j.User != user {
		return errors.New("the join record is for another user")
	}
	if j.Session != session {
		return errors.New("the join record is for another session")
	}
	if err := j.checkShape(); err != nil {
		return err
	}
	if j.Assertion == nil {
		return errors.New("the join record carries no signature of the user's passkey")
	}
	if err := j.Assertion.VerifyBy(user, j.Hash()); err != nil {
		return fmt.Errorf("the user's passkey: %w", err)
	}
	return nil
}

// errNotJoined is an event or a request in a room from a passkey user's cloud session for which
// this machine holds no join record of that session and room. An event refused for it is not
// stored and stays on offer, as one whose machine does not count is, so that the session's turns
// before the user approved it arrive once the record does.
var errNotJoined = notJoinedError{}

type notJoinedError struct{}

func (notJoinedError) Error() string {
	return "its user's passkey has not signed that this cloud session takes part in the room"
}

// Is makes an event refused for want of a join record one that does not count, which sync leaves
// on offer.
func (notJoinedError) Is(target error) bool { return target == errNotCounting }

// checkJoined refuses an act in room from a passkey user's cloud session whose chain c, which has
// verified with every join record it carries, holds none for room, and of which this machine keeps
// none. Any other key, and an act that names no room, passes.
func (m *Membership) checkJoined(user string, link ChainLink, c *Chain, room string) error {
	if room == "" || !IsP256ID(user) || link.Kind != KindTask {
		return nil
	}
	inRoom := func(j CloudJoin) bool { return j.Room == room }
	if c.taskJoined(user, room) {
		return nil
	}
	if c != nil && slices.ContainsFunc(c.Joins, inRoom) {
		return nil
	}
	if m.heldJoin(user, link.Signer, room) {
		return nil
	}
	return errNotJoined
}

// heldJoin reports whether this machine keeps a join record of user's session in room that
// verifies.
func (m *Membership) heldJoin(user, session, room string) bool {
	rows, err := m.db.Query(`SELECT body FROM identity_records WHERE user = ? AND kind = ?`, user, RecordCloudJoin)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var body string
		var j CloudJoin
		if rows.Scan(&body) != nil || json.Unmarshal([]byte(body), &j) != nil {
			continue
		}
		if j.Session == session && j.Room == room && j.VerifyFor(user, session) == nil {
			return true
		}
	}
	return false
}

// needsJoin reports whether this daemon is a passkey user's cloud session whose chain carries no
// join record of its key and room.
func (d *Daemon) needsJoin(room string) bool {
	id := d.id
	if d.cloud == nil || !id.HasUser() || !IsP256ID(id.User) || !id.Chain.IsTask() {
		return false
	}
	if id.Chain.taskJoined(id.User, room) {
		return false
	}
	for _, j := range id.Chain.Joins {
		if j.Room == room {
			return false
		}
	}
	return true
}

// setOwnJoin puts a signed join record of this session into its chain and identity.json, once it
// verifies for this session's key and names a room this daemon holds.
func (d *Daemon) setOwnJoin(j CloudJoin) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	id := d.id
	if d.cloud == nil || !id.HasUser() || !id.Chain.IsTask() {
		return errors.New("only a cloud session takes a join record")
	}
	if err := j.VerifyFor(id.User, id.PeerID); err != nil {
		return err
	}
	if _, err := d.members.FindRoom(j.Room); err != nil {
		return errors.New("this session holds no such room")
	}
	next := *id
	chain := *next.Chain
	chain.Joins = nil
	for _, held := range id.Chain.Joins {
		if held.Room != j.Room {
			chain.Joins = append(chain.Joins, held)
		}
	}
	chain.Joins = append(chain.Joins, j)
	next.Chain = &chain
	if err := saveIdentityIn(d.homeDirectory(), &next); err != nil {
		return err
	}
	if err := d.members.StoreChain(chain); err != nil {
		return err
	}
	d.id = &next
	d.tls.reset()
	return nil
}

// joinAsk is what the session's page is told of a room it opens: the room, and the record for the
// passkey to sign while this session has none for it.
type joinAsk struct {
	Room     string     `json:"room"`
	RoomName string     `json:"roomName"`
	Joined   bool       `json:"joined"`
	Record   *CloudJoin `json:"record,omitempty"`
}

// handleJoinAsk answers the page with the join record this session asks the user to sign for the
// room the request names, or says that the session has one. A daemon that is no passkey user's
// cloud session asks for nothing.
func (d *Daemon) handleJoinAsk(w http.ResponseWriter, r *http.Request) {
	room, ok := d.roomFromPath("/room/" + r.URL.Query().Get("room"))
	if !ok {
		http.Error(w, "no such room", http.StatusNotFound)
		return
	}
	d.mu.Lock()
	id := d.id
	need := d.needsJoin(room.RoomID)
	d.mu.Unlock()
	ask := joinAsk{Room: room.RoomID, RoomName: room.RoomName, Joined: !need}
	if need {
		rec := NewCloudJoin(id.User, id.PeerID, room.RoomID)
		ask.Record = &rec
	}
	writeJSON(w, ask)
}

// handleJoinSigned takes the record the page's passkey signed, the one write the page's port
// takes, and keeps it only once it verifies for this session's key (D-382).
func (d *Daemon) handleJoinSigned(w http.ResponseWriter, r *http.Request) {
	var j CloudJoin
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&j); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if err := d.setOwnJoin(j); err != nil {
		http.Error(w, "the session did not take the record: "+err.Error(), http.StatusBadRequest)
		return
	}
	d.notify()
	writeJSON(w, map[string]bool{"joined": true})
}

// joinTold is the rooms each session has been told about, keyed by the session and the key that
// needs the record, so that a session whose key is renewed is told again.
type joinTold struct {
	mu   sync.Mutex
	told map[string]bool
}

// cloudJoinNotice tells a passkey user's cloud session once, at a prompt in room, that its
// colleagues' machines and the user's own take part with it there only once the user approves it
// with their passkey on the page its link opens, and gives the link, so that the assistant hands
// it to the user (D-381). The turn that holds the link enters the room with a placeholder in its
// place (D-384). It says nothing once the session holds the record. Called with d.mu held.
func (d *Daemon) cloudJoinNotice(session string, room Room) string {
	if !d.needsJoin(room.RoomID) || d.viewToken() == "" || d.viewKey == "" {
		return ""
	}
	key := session + "\x00" + d.id.PeerID + "\x00" + room.RoomID
	d.joinTold.mu.Lock()
	defer d.joinTold.mu.Unlock()
	if d.joinTold.told[key] {
		return ""
	}
	if d.joinTold.told == nil {
		d.joinTold.told = map[string]bool{}
	}
	d.joinTold.told[key] = true
	return "<cogmer-notice>\nThe user has not yet approved this cloud session for the room " + room.RoomName +
		", so neither their colleagues' machines nor their own take part with it there, and its turns are not shared." +
		" Give the user this link, where they approve it with their passkey: " +
		cloudPageURL(d.domain(), d.viewKey, d.viewToken(), room.RoomName) + "\n</cogmer-notice>\n"
}
