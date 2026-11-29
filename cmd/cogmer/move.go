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
	"strings"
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

// movingDir is the subdirectory of the state directory that holds the new identity until
// the move finishes, and movedPrefix starts the name of the archived old one.
const (
	movingDir   = "moving"
	movedPrefix = "phrase-identity-"
)

// moveMarkText is what the view and self-status tell a user whose identity came from a
// phrase.
const moveMarkText = "Your identity was made from a recovery phrase, which cogmer no longer uses to certify keys. " +
	"Move to a passkey on this machine's page (/cogmer:self-machines): it makes your passkey identity and invites it into your rooms, " +
	"and then each colleague pairs with you again and verifies the new identity."

// isPhraseUser reports whether id speaks for a user made from a recovery phrase.
func isPhraseUser(id *Identity) bool { return id.HasUser() && !IsP256ID(id.User) }

// movedFrom is the identity the new one moved from, which the new identity takes as a
// verified colleague: both were on this machine, so no key was substituted between
// them, and the old identity's turns in the rooms are shown and given to the assistant
// as a verified colleague's.
type movedFrom struct {
	User        string `json:"user"`
	DisplayName string `json:"displayName"`
}

// movedRoom is a room the new identity is invited into, for it to join after the move.
type movedRoom struct {
	RoomID   string `json:"roomId"`
	RoomName string `json:"roomName"`
	ShowOnly bool   `json:"showOnly,omitempty"`
}

// moveState is how a move stands, for the page.
type moveState struct {
	Advice    string `json:"advice,omitempty"`
	Started   bool   `json:"started,omitempty"`
	NewUser   string `json:"newUser,omitempty"`
	Rooms     int    `json:"rooms"`
	Delivered int    `json:"delivered"`
	Ready     bool   `json:"ready,omitempty"`
}

// moveView is the move's state for a user whose identity came from a phrase, or nil.
func (d *Daemon) moveView() *moveState {
	// A cloud session takes its identity from a value its user's machine made, and moves
	// with that machine.
	if !isPhraseUser(d.id) || d.isCloudSession() {
		return nil
	}
	st := &moveState{Advice: moveMarkText}
	raw, err := os.ReadFile(filepath.Join(d.homeDirectory(), movingDir, "identity.json"))
	if err != nil {
		return st
	}
	var next Identity
	if json.Unmarshal(raw, &next) != nil {
		return st
	}
	st.Started, st.NewUser = true, next.User
	_ = d.members.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(delivered), 0) FROM move_invitations`).Scan(&st.Rooms, &st.Delivered)
	st.Ready = st.Delivered == st.Rooms
	return st
}

// prepareMove writes the new identity into the moving directory and has the old
// identity invite it into every room the old one is a guest of, recording each
// invitation so that its delivery can be told.
func (d *Daemon) prepareMove(user, credential, display string, chain Chain, machine, shared ed25519.PrivateKey) error {
	dir := filepath.Join(d.homeDirectory(), movingDir)
	if err := ensureDir(dir); err != nil {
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
	raw, _ = json.Marshal(movedFrom{User: d.id.User, DisplayName: d.id.UserDisplayName})
	if err := os.WriteFile(filepath.Join(dir, "moved-from.json"), raw, 0o600); err != nil {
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
	log.Printf("move: made passkey identity %.24s in %s and invited it into %d room(s)", user, movingDir, len(moved))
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
	home := d.homeDirectory()
	archive := movedPrefix + time.Now().UTC().Format("20060102T150405Z")
	if err := os.Mkdir(filepath.Join(home, archive), 0o700); err != nil {
		return "", err
	}
	// The databases are closed before the directory is read, since closing one removes
	// its write-ahead files.
	d.closeStores()
	_ = d.members.Close()
	entries, err := os.ReadDir(home)
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		name := e.Name()
		if name == movingDir || name == archive || strings.HasPrefix(name, movedPrefix) || name == dataVersionFile {
			continue
		}
		if err := os.Rename(filepath.Join(home, name), filepath.Join(home, archive, name)); err != nil {
			return "", fmt.Errorf("archiving %s: %w", name, err)
		}
	}
	moving, err := os.ReadDir(filepath.Join(home, movingDir))
	if err != nil {
		return "", err
	}
	for _, e := range moving {
		if err := os.Rename(filepath.Join(home, movingDir, e.Name()), filepath.Join(home, e.Name())); err != nil {
			return "", fmt.Errorf("putting the new identity in place: %w", err)
		}
	}
	_ = os.Remove(filepath.Join(home, movingDir))
	readOnly(filepath.Join(home, archive))
	log.Printf("move: archived the identity made from a phrase in %s; this machine is now your passkey identity", archive)
	return archive, nil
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
			name := sanitizeName(f.DisplayName + " (before the passkey)")
			if err := d.members.Allow(f.User, name); err != nil {
				log.Printf("move: the identity moved from was not recorded: %v", err)
			} else if err := d.members.MarkVerified(f.User); err != nil {
				log.Printf("move: the identity moved from was not verified: %v", err)
			}
		}
		_ = os.Remove(fromPath)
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
	var req createRequest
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
	display := firstNonEmpty(sanitizeName(req.DisplayName), d.id.UserDisplayName)
	machine := firstNonEmpty(sanitizeName(req.MachineName), d.id.MachineID)
	d.flows.mu.Lock()
	d.flows.passkeyCreate = &pendingPasskeyCreate{created: time.Now(), display: display, machine: machine, move: true}
	d.flows.mu.Unlock()
	writeJSON(w, passkeyPage{Status: "create", Create: display})
}

// handleMoveFinish finishes the move and ends the daemon, which the next command or hook
// starts again as the new identity.
func (d *Daemon) handleMoveFinish(w http.ResponseWriter, r *http.Request) {
	_, _ = io.Copy(io.Discard, http.MaxBytesReader(w, r.Body, maxRequestBody))
	archive, err := d.finishMove()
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
