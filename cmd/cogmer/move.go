package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// Moving an identity made from a recovery phrase to a passkey, once, on one machine (D-331,
// an identity made from a recovery phrase moves to a new passkey identity, which its
// rooms invite). The machine makes the passkey identity with a machine key and a state
// directory of its own, since a machine key never changes user, has the old identity
// invite the new one into every room the old one is in, and keeps running as the old
// identity until a guest of each room holds its invitation. When the user finishes the
// move, the old state directory is archived read-only and the new one takes its place.
//
// This file is for the installs that hold an identity made from a phrase, and is removed
// once none is in use. Reading and verifying Ed25519 records stays for good.

// movingSuffix names the directory beside the state directory that holds the new one,
// complete, until the move finishes, and movedSuffix starts the name of the archived old
// one beside it. Both are beside it, not in it, so that finishing is two renames of whole
// directories (D-256, the databases are copied before the state directory is migrated, and
// a program that cannot migrate it stops).
const (
	movingSuffix = ".moving"
	movedSuffix  = ".phrase-identity-"
	// entryMoved is the entry of the user's copied lists that names the passkey identity
	// the user moved to, so that the user's other machines are added to it rather than
	// moved again. A build that does not know it ignores it, as it does any entry in a
	// form it does not know.
	entryMoved = "moved"
)

// movingPath is the directory the new identity is staged in, beside home.
func movingPath(home string) string { return home + movingSuffix }

// moveRename renames one whole directory; a test replaces it to fail at a step.
var moveRename = os.Rename

// resumeMove finishes a move that stopped between its two renames, which leaves no state
// directory and a complete new one beside it, by putting the new one in place. Anything
// that reads the state directory calls it first, so that nothing makes a fresh one in the
// meantime.
func resumeMove(home string) {
	if _, err := os.Stat(home); !os.IsNotExist(err) {
		return
	}
	if _, err := os.Stat(movingPath(home)); err != nil {
		return
	}
	if err := moveRename(movingPath(home), home); err != nil {
		log.Printf("move: the new identity beside %s could not be put in place: %v", home, err)
	}
}

// moveMarkText is what the view and self-status tell a user whose identity came from a
// phrase.
// movedMarkText is what they are told on another of their machines once they moved.
const movedMarkText = "You moved to a passkey identity on another machine. To add this machine to it, start this machine afresh on its page (/cogmer:self-machines), " +
	"which archives the identity here, and then add it from a machine of your passkey identity."

const moveMarkText = "Your identity was made from a recovery phrase, which cogmer no longer uses to certify keys. " +
	"Move to a passkey on this machine's page (/cogmer:self-machines): it makes your passkey identity and invites it into your rooms, " +
	"and then each colleague pairs with you again and verifies the new identity."

// isPhraseUser reports whether id speaks for a user made from a recovery phrase.
func isPhraseUser(id *Identity) bool { return id != nil && id.HasUser() && !IsP256ID(id.User) }

// phraseOnlyMove reports whether id may take part in nothing but its move: an identity made
// from a recovery phrase (D-372, an identity made from a recovery phrase only upgrades and
// moves to a passkey identity). A variable, so that a test of what rooms, removals and
// pairing do can use a user made from a phrase, which is quicker to make in a test than a
// passkey's, and the test of the rule itself uses this one.
var phraseOnlyMove = isPhraseUser

// phraseOnlyMovesText is what a user whose identity came from a recovery phrase is told
// when they ask for anything but the move: such an identity only moves to a passkey, and
// takes part in nothing else (D-372, an identity made from a recovery phrase runs only in the move release, which moves it to a passkey identity).
const phraseOnlyMovesText = "Your identity was made from a recovery phrase, which can now only move to a passkey identity, so nothing was done. " +
	"Move to a passkey on this machine's page (/cogmer:self-machines): it makes your passkey identity and invites it into your rooms, " +
	"and then each colleague pairs with you again and verifies the new identity.\n"

// phraseOnlyMoves is the gate a command that would take part in a room or pair with
// another phrase identity passes first. It prints phraseOnlyMovesText and reports true for
// an identity made from a recovery phrase, and the command then exits 0 as every command
// that cannot proceed does.
func phraseOnlyMoves(id *Identity) bool {
	if !phraseOnlyMove(id) {
		return false
	}
	fmt.Print(phraseOnlyMovesText)
	return true
}

// phrasePairingRefusal says why this machine does not pair with peer, and is empty when it
// may: an identity made from a recovery phrase pairs only with a passkey identity, which is
// a move's new identity that has to be verified to receive a room's history (D-372).
func phrasePairingRefusal(self *Identity, peer string) string {
	if phraseOnlyMove(self) && !IsP256ID(peer) {
		return phraseOnlyMovesText
	}
	return ""
}

// guestChangeRefusal says why a change to a guest list asked of this machine is refused,
// and is empty when it is not. An identity made from a recovery phrase founds no room and
// changes no guest list, its move's invitations being written by the move itself, and no
// machine invites an identity made from a phrase, which takes part in nothing but its move
// (D-372, an identity made from a recovery phrase runs only in the move release, which moves it to a passkey identity).
func (d *Daemon) guestChangeRefusal(op, user string) string {
	if phraseOnlyMove(d.id) {
		return phraseOnlyMovesText
	}
	if op == "invite" && user != "" && !IsP256ID(user) && CheckUserID(user) == nil {
		return "That colleague's identity was made from a recovery phrase, which takes part in no room until they move to a passkey identity, so nothing was changed.\n"
	}
	return ""
}

// movedFrom is the identity the new one moved from, which the new identity takes as a
// verified colleague: both were on this machine, so no key was substituted between
// them, and the old identity's turns in the rooms are shown and given to the assistant
// as a verified colleague's. Name is the label the user gave the earlier identity on the
// move's page, with the user present (D-313, a colleague has a name only when the user
// gives one).
type movedFrom struct {
	User string `json:"user"`
	Name string `json:"name"`
}

// movedRoom is a room the new identity is invited into, for it to join after the move.
type movedRoom struct {
	RoomID   string `json:"roomId"`
	RoomName string `json:"roomName"`
	ShowOnly bool   `json:"showOnly,omitempty"`
}

// moveState is how a move stands, for the page.
type moveState struct {
	Advice string `json:"advice,omitempty"`
	// MovedTo is the passkey identity the user moved to on another machine, which this
	// machine is to be added to after starting afresh.
	MovedTo string `json:"movedTo,omitempty"`
	// FormerName is the label offered for the identity made from the phrase.
	FormerName string `json:"formerName,omitempty"`
	Started    bool   `json:"started,omitempty"`
	NewUser    string `json:"newUser,omitempty"`
	Rooms      int    `json:"rooms"`
	Delivered  int    `json:"delivered"`
	Ready      bool   `json:"ready,omitempty"`
}

// moveView is the move's state for a user whose identity came from a phrase, or nil.
func (d *Daemon) moveView() *moveState {
	// A cloud session takes its identity from a value its user's machine made, and moves
	// with that machine.
	if !isPhraseUser(d.id) || d.isCloudSession() {
		return nil
	}
	st := &moveState{Advice: moveMarkText, FormerName: sanitizeName(d.id.UserDisplayName + " (before the passkey)")}
	raw, err := os.ReadFile(filepath.Join(movingPath(d.homeDirectory()), "identity.json"))
	if err != nil {
		if to := d.movedTo(); to != "" {
			st.Advice, st.MovedTo = movedMarkText, to
		}
		return st
	}
	var next Identity
	if json.Unmarshal(raw, &next) != nil {
		return st
	}
	if to := d.movedTo(); to != "" && to != next.User {
		// Another machine of the user moved at the same time and the user's lists settled
		// on its identity, so this machine's passkey identity is withdrawn and the machine
		// starts afresh like the user's other machines (D-331).
		d.withdrawMove(next.User)
		st.Advice, st.MovedTo = movedMarkText, to
		return st
	}
	st.Started, st.NewUser = true, next.User
	_ = d.members.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(delivered), 0) FROM move_invitations`).Scan(&st.Rooms, &st.Delivered)
	st.Ready = st.Delivered == st.Rooms
	return st
}

// withdrawMove revokes newUser, the passkey identity of a move that lost to another of the
// user's, from every room this machine invited it into, and drops the staged directory,
// so that no room holds an identity the user does not keep.
func (d *Daemon) withdrawMove(newUser string) {
	rows, err := d.members.db.Query(`SELECT room_id FROM move_invitations`)
	if err != nil {
		return
	}
	var rooms []string
	for rows.Next() {
		var r string
		if rows.Scan(&r) == nil {
			rooms = append(rooms, r)
		}
	}
	rows.Close()
	for _, r := range rooms {
		if err := d.RevokeUser(r, newUser); err != nil {
			log.Printf("move: the passkey identity of a move that lost was not revoked from %.12s: %v", r, err)
			continue
		}
		_, _ = d.members.db.Exec(`DELETE FROM move_invitations WHERE room_id = ?`, r)
	}
	if err := os.RemoveAll(movingPath(d.homeDirectory())); err != nil {
		log.Printf("move: the staged identity of a move that lost was not removed: %v", err)
	}
	log.Printf("move: the user moved to another passkey identity on another machine, so this machine's was withdrawn")
}

// movedTo is the passkey identity the user's lists say the user moved to, or "".
func (d *Daemon) movedTo() string { return movedToIn(d.members, d.id.User) }

// movedToIn is movedTo for user, from m.
func movedToIn(m *Membership, user string) string {
	c, ok := m.UserLists(user)[entryMoved]
	if !ok {
		return ""
	}
	var to string
	if json.Unmarshal([]byte(c.Value), &to) != nil || CheckUserID(to) != nil {
		return ""
	}
	return to
}

// stageDir makes the directory beside home that a finish puts in place, holding the
// data version, so that the new state directory is complete before anything is renamed.
func stageDir(home string) (string, error) {
	dir := movingPath(home)
	if err := ensureDir(dir); err != nil {
		return "", err
	}
	if raw, err := os.ReadFile(filepath.Join(home, dataVersionFile)); err == nil {
		if err := os.WriteFile(filepath.Join(dir, dataVersionFile), raw, 0o600); err != nil {
			return "", err
		}
	}
	return dir, nil
}

// prepareMove stages the new identity beside the state directory and has the old
// identity invite it into every room the old one is a guest of, recording each
// invitation so that its delivery can be told, and says on the user's lists that the
// user moved, so that the user's other machines are added to the new identity.
func (d *Daemon) prepareMove(user, credential, display, former string, chain Chain, machine, shared ed25519.PrivateKey) error {
	dir, err := stageDir(d.homeDirectory())
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "identity.key"),
		[]byte(base64.RawStdEncoding.EncodeToString(machine)+"\n"), 0o600); err != nil {
		return err
	}
	if err := saveSharedKeyIn(dir, shared, chain.Shared.Version); err != nil {
		return err
	}
	next := &Identity{PeerID: PeerIDFromPublic(machine.Public().(ed25519.PublicKey)), UserID: d.id.UserID,
		UserDisplayName: display, NameChosen: true, MachineID: chain.Machine.Name, User: user, Chain: &chain, Passkey: credential}
	if err := saveIdentityIn(dir, next); err != nil {
		return err
	}
	rooms, err := d.members.Rooms()
	if err != nil {
		return err
	}
	var moved []movedRoom
	for _, r := range rooms {
		if !d.members.EventListed(r.RoomID) || !d.members.IsGuest(r.RoomID, d.id.User) {
			continue
		}
		ev, err := d.inviteUserEvent(r.RoomID, user)
		if err != nil {
			return fmt.Errorf("inviting your passkey identity into %s: %w", r.RoomName, err)
		}
		// A room with no other guest has nobody to hold the invitation, so nothing is
		// waited for there; its turns are kept only in the archive.
		// A list that cannot be read is waited on, as a room with another guest is.
		delivered := 1
		guests, err := d.members.Guests(r.RoomID)
		if err != nil {
			delivered = 0
		}
		for _, g := range guests {
			if g != d.id.User && g != user {
				delivered = 0
			}
		}
		if _, err := d.members.db.Exec(`INSERT OR REPLACE INTO move_invitations (room_id, sequence, delivered) VALUES (?,?,?)`,
			r.RoomID, ev.PeerSequence, delivered); err != nil {
			return err
		}
		moved = append(moved, movedRoom{RoomID: r.RoomID, RoomName: r.RoomName, ShowOnly: r.ShowOnly})
	}
	raw, _ := json.Marshal(moved)
	if err := os.WriteFile(filepath.Join(dir, "rooms.json"), raw, 0o600); err != nil {
		return err
	}
	raw, _ = json.Marshal(movedFrom{User: d.id.User, Name: former})
	if err := os.WriteFile(filepath.Join(dir, "moved-from.json"), raw, 0o600); err != nil {
		return err
	}
	// The machine keys this machine knows the users of, its own among them, go with the new
	// identity, so that the turns they signed before their users existed count there for those
	// users once the new identity has verified them.
	raw, _ = json.Marshal(d.aliases())
	if err := os.WriteFile(filepath.Join(dir, "moved-links.json"), raw, 0o600); err != nil {
		return err
	}
	// The new identity's own records go with it, as becomeUser keeps them.
	var recs []selfRecord
	for _, rec := range []struct {
		kind string
		v    any
	}{{RecordShared, chain.Shared}, {RecordMachine, chain.Machine}} {
		b, _ := json.Marshal(rec.v)
		recs = append(recs, selfRecord{Kind: rec.kind, Body: b})
	}
	raw, _ = json.Marshal(recs)
	if err := os.WriteFile(filepath.Join(dir, "records.json"), raw, 0o600); err != nil {
		return err
	}
	if err := d.members.writeListChange(d.id, entryMoved, user); err != nil {
		return err
	}
	log.Printf("move: made passkey identity %.24s beside the state directory and invited it into %d room(s)", user, len(moved))
	d.notify()
	return nil
}

// noteMoveDelivered records that a guest of another user holds this machine's
// invitation of the new identity into room, by what its pull says it holds.
func (d *Daemon) noteMoveDelivered(roomID, requester string, have map[string]int64) {
	if !isPhraseUser(d.id) || requester == d.id.User {
		return
	}
	res, err := d.members.db.Exec(`UPDATE move_invitations SET delivered = 1 WHERE room_id = ? AND delivered = 0 AND sequence <= ?`,
		roomID, have[d.id.PeerID])
	if err != nil {
		return
	}
	if n, _ := res.RowsAffected(); n > 0 {
		log.Printf("move: a guest of %.12s holds the invitation of your passkey identity", roomID)
		d.notify()
	}
}

// finishMove archives the old state directory, read-only, and puts the new identity in
// its place, once a guest of every room holds the new identity's invitation. The daemon
// then ends, and the next command or hook starts it as the new identity.
func (d *Daemon) finishMove() (string, error) {
	st := d.moveView()
	if st == nil || !st.Started {
		return "", errors.New("no move to a passkey is under way on this machine")
	}
	if !st.Ready {
		return "", fmt.Errorf("a guest holds the invitation of your passkey identity in %d of %d rooms; wait for the rest, so that no room is left without you", st.Delivered, st.Rooms)
	}
	return d.swapStateDir()
}

// swapStateDir puts the staged directory in place of the state directory with two
// renames of whole directories: the state directory to its archive beside it, then the
// staged one to the state directory. A failure at the first leaves the old directory in
// place, and one at the second leaves no state directory and the new one complete beside
// it, which resumeMove puts in place, so that a failure at any point leaves one directory
// complete and never a mix (D-256). The databases are closed first, so that nothing is
// written to the old directory after it is archived.
func (d *Daemon) swapStateDir() (string, error) {
	home := d.homeDirectory()
	archive := home + movedSuffix + time.Now().UTC().Format("20060102T150405Z")
	d.closeStores()
	_ = d.members.Close()
	if err := moveRename(home, archive); err != nil {
		return "", fmt.Errorf("archiving the state directory: %w", err)
	}
	if err := moveRename(movingPath(home), home); err != nil {
		return "", fmt.Errorf("putting the new state directory in place, which the next start finishes: %w", err)
	}
	readOnly(archive)
	log.Printf("move: archived the identity made from a phrase in %s", archive)
	return archive, nil
}

// startAfresh archives this machine's state directory, once the user moved to a passkey
// on another machine, and puts an empty one in its place, so that the machine is added to
// the passkey identity as a new machine with a new key (D-398, a machine is added with the
// user's passkey alone; D-141, a machine's key is created once and never leaves
// the machine).
func (d *Daemon) startAfresh() (string, error) {
	st := d.moveView()
	if st == nil || st.MovedTo == "" {
		return "", errors.New("your lists do not say you moved to a passkey identity")
	}
	if _, err := stageDir(d.homeDirectory()); err != nil {
		return "", err
	}
	return d.swapStateDir()
}

// readOnly takes write permission from every file under dir, so that the archived
// identity is kept as it was. Its directories stay writable, so that the user can
// delete the archive once they no longer want it.
func readOnly(dir string) {
	_ = filepath.WalkDir(dir, func(p string, e os.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return nil
		}
		info, err := e.Info()
		if err != nil {
			return nil
		}
		_ = os.Chmod(p, info.Mode().Perm()&^0o222)
		return nil
	})
}

// importMoved takes in the records and rooms a move left for the new identity, once, at
// the daemon's start: the new identity's own certificates, and each room it was invited
// into, which it syncs from the room's guests once they have verified it.
func (d *Daemon) importMoved() {
	home := d.homeDirectory()
	recPath, roomsPath := filepath.Join(home, "records.json"), filepath.Join(home, "rooms.json")
	if raw, err := os.ReadFile(recPath); err == nil && d.id.HasUser() {
		var recs []selfRecord
		if json.Unmarshal(raw, &recs) == nil {
			for _, r := range recs {
				if _, _, err := d.members.PutIdentityRecord(r.Kind, d.id.User, r.Body); err != nil {
					log.Printf("move: a record of the new identity was not kept: %v", err)
				}
			}
			d.members.markKeyNotice(d.id.User, d.id.Chain.Shared.Hash(), "made")
		}
		_ = os.Remove(recPath)
	}
	fromPath := filepath.Join(home, "moved-from.json")
	if raw, err := os.ReadFile(fromPath); err == nil {
		var f movedFrom
		if json.Unmarshal(raw, &f) == nil && CheckUserID(f.User) == nil {
			if err := d.members.Allow(f.User, sanitizeName(f.Name)); err != nil {
				log.Printf("move: the identity moved from was not recorded: %v", err)
			} else if err := d.members.MarkVerified(f.User); err != nil {
				log.Printf("move: the identity moved from was not verified: %v", err)
			}
		}
		_ = os.Remove(fromPath)
	}
	linksPath := filepath.Join(home, "moved-links.json")
	if raw, err := os.ReadFile(linksPath); err == nil {
		var links map[string]string
		if json.Unmarshal(raw, &links) == nil {
			for key, user := range links {
				if CheckUserID(user) != nil || key == d.id.PeerID {
					continue
				}
				if err := d.members.adoptLink(key, user); err != nil {
					log.Printf("move: the user of machine %s was not recorded: %v", PeerName(key), err)
				}
			}
		}
		_ = os.Remove(linksPath)
	}
	if raw, err := os.ReadFile(roomsPath); err == nil {
		var rooms []movedRoom
		if json.Unmarshal(raw, &rooms) == nil {
			for _, r := range rooms {
				if err := d.members.RecordRoom(r.RoomID, r.RoomName, r.ShowOnly); err != nil {
					log.Printf("move: room %s was not recorded: %v", r.RoomName, err)
				}
			}
		}
		_ = os.Remove(roomsPath)
	}
}

// handleMoveStart starts the move: the page sends the user to the signing page to make
// the passkey, as making any user does, and the passkey identity is written into the
// moving directory in place of this machine's.
func (d *Daemon) handleMoveStart(w http.ResponseWriter, r *http.Request) {
	var req struct {
		createRequest
		// FormerName is what the user calls the turns of the identity made from the phrase.
		FormerName string `json:"formerName"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxRequestBody)).Decode(&req); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	if !isPhraseUser(d.id) {
		writeJSON(w, passkeyPage{Error: "This machine's identity is not one made from a recovery phrase."})
		return
	}
	if st := d.moveView(); st != nil && st.Started {
		writeJSON(w, passkeyPage{Error: "A move to a passkey is under way on this machine already."})
		return
	}
	if d.movedTo() != "" {
		writeJSON(w, passkeyPage{Error: "You moved to a passkey identity on another machine. Start this machine afresh, and add it to that identity."})
		return
	}
	former := sanitizeName(req.FormerName)
	if former == "" {
		writeJSON(w, passkeyPage{Error: "Say what to call the turns of the identity made from your phrase."})
		return
	}
	display := firstNonEmpty(sanitizeName(req.DisplayName), d.id.UserDisplayName)
	machine := firstNonEmpty(sanitizeName(req.MachineName), d.id.MachineID)
	if _, err := d.certifiedDomain(r.Context()); err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	page, err := d.startPasskeyCreate(&pendingPasskeyCreate{display: display, machine: machine, move: true, former: former, where: d.custodyAnswer()})
	if err != nil {
		writeJSON(w, passkeyPage{Error: err.Error()})
		return
	}
	writeJSON(w, page)
}

// handleMoveFinish finishes the move, or starts afresh a machine whose user moved on
// another, and ends the daemon, which the next command or hook starts again in the new
// state directory.
func (d *Daemon) handleMoveFinish(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, http.MaxBytesReader(w, r.Body, maxRequestBody))
	finish := d.finishMove
	if r.URL.Path == "/identity/move/afresh" {
		finish = d.startAfresh
	}
	archive, err := finish()
	if err != nil {
		writeJSON(w, identityResult{Error: err.Error()})
		return
	}
	writeJSON(w, identityResult{Status: "moved", User: archive})
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	if d.afterMove != nil {
		d.afterMove()
		return
	}
	if inTestBinary() {
		return
	}
	go func() {
		time.Sleep(time.Second)
		os.Exit(0)
	}()
}

// refusePhraseColleague refuses a colleague's user whose identity was made from a recovery
// phrase, for a pairing by link and for an offer of a room: such an identity founds and offers
// no room and makes no link, since it takes part in nothing but its move (D-372, an identity
// made from a recovery phrase runs only in the move release, which moves it to a passkey
// identity). A verification by the two words is not refused, so that a moved identity verifies
// a colleague who has not moved yet and receives their rooms' history from them.
func refusePhraseColleague(user string) error {
	if IsP256ID(user) {
		return nil
	}
	return errors.New("that colleague's identity was made from a recovery phrase, which takes part in no room until they move to a passkey identity")
}
