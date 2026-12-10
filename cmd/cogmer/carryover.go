package main

import "sort"

// --- reading rooms and machine keys from before user identities ---
//
// A room made before user identities has no founding invitation, and its list is founded by the
// users whose machines wrote its turns, each machine key standing for the user it proved it
// belongs to (D-243, a room from before user identities takes one guest list, founded by the users
// whose machines wrote its turns; D-242, a machine key from before the user identity carries its
// verification, label and turns to the first user it proves it belongs to). Only a build before this release
// links a key to its user and carries such a room into user identities. This release reads the
// links its state directory holds, and computes such a room's list from them, so that every
// machine that holds the room computes the same founders.

// machineLinksSchema is the first user each machine key known here as a colleague has
// proved it belongs to, as a build before this release recorded it. The first user is final: a second
// user the key proved it belongs to is recorded as a conflict and carries nothing, since only
// a copied or stolen key is certified under two users.
const machineLinksSchema = `
CREATE TABLE IF NOT EXISTS machine_links (
  machine_key   TEXT PRIMARY KEY,
  user          TEXT NOT NULL,
  linked_at     TEXT NOT NULL,
  conflict_user TEXT,
  conflict_at   TEXT
);
CREATE INDEX IF NOT EXISTS idx_machine_links_user ON machine_links(user);`

// LinkedUser is the user a machine key known here as a colleague's has proved it
// belongs to, or false when it has proved none.
func (m *Membership) LinkedUser(key string) (string, bool) {
	var user string
	if err := m.db.QueryRow(`SELECT user FROM machine_links WHERE machine_key = ?`, key).Scan(&user); err != nil {
		return "", false
	}
	return user, true
}

// Links maps every machine key linked to a user here to that user.
func (m *Membership) Links() map[string]string {
	out := map[string]string{}
	rows, err := m.db.Query(`SELECT machine_key, user FROM machine_links`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var k, u string
		if rows.Scan(&k, &u) == nil {
			out[k] = u
		}
	}
	return out
}

// linkedKeys is every machine key linked to user here.
func (m *Membership) linkedKeys(user string) []string {
	rows, err := m.db.Query(`SELECT machine_key FROM machine_links WHERE user = ? ORDER BY machine_key`, user)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		if rows.Scan(&k) == nil {
			out = append(out, k)
		}
	}
	return out
}

// colleagueOf is the identifier a colleague's record is kept under: the user a
// linked machine key belongs to, and any other identifier as it is.
func (m *Membership) colleagueOf(peer string) string {
	if u, ok := m.LinkedUser(peer); ok {
		return u
	}
	return peer
}

// --- the daemon's side ---

// userOf is the user a key speaks for in a room from before user identities: this
// machine's own user for its own key, the user a colleague's key is linked to, and
// the key itself otherwise.
func (d *Daemon) userOf(key string) string {
	if d.id.HasUser() && key == d.id.PeerID {
		return d.id.User
	}
	return d.members.colleagueOf(key)
}

// aliases maps each key that stands for a user in this machine's rooms to the user:
// its own key, and each colleague's linked key.
func (d *Daemon) aliases() map[string]string {
	out := d.members.Links()
	if d.id.HasUser() {
		out[d.id.PeerID] = d.id.User
	}
	return out
}

// guestInputs is what a room's list is computed from: its guest events, each subject
// read as the user its key is linked to, and, for a room from before user identities
// on a machine that speaks for a user, its founders (D-243): the users whose machines
// signed its turns under the scheme from before user identities, each key read as its
// user once it has proved it belongs to one (D-242).
func (d *Daemon) guestInputs(store *Store, roomID string) ([]GuestEvent, []string, error) {
	evs, err := store.GuestEvents(roomID)
	if err != nil {
		return nil, nil, err
	}
	founded := false
	for i := range evs {
		e := &evs[i]
		if e.Kind == GuestInvite && e.Author == e.Subject && founds(e.Author, e.Nonce, e.Enclave, e.Custodians, roomID) {
			founded = true
		}
		e.Subject = d.userOf(e.Subject)
	}
	if founded || !d.id.HasUser() {
		return evs, nil, nil
	}
	keys, err := store.legacyAuthors(roomID)
	if err != nil {
		return nil, nil, err
	}
	seen := map[string]bool{}
	var founders []string
	for _, k := range keys {
		if u := d.userOf(k); !seen[u] {
			seen[u] = true
			founders = append(founders, u)
		}
	}
	sort.Strings(founders)
	return evs, founders, nil
}

// resolveRoomGuests computes a room's list from what its store holds, with the keys
// that stand for users, so that Counts reads an event a key signed before its user
// existed as the user's.
func (d *Daemon) resolveRoomGuests(store *Store, roomID string) (*GuestList, []GuestEvent, error) {
	evs, founders, err := d.guestInputs(store, roomID)
	if err != nil {
		return nil, nil, err
	}
	g := ResolveGuests(roomID, evs, founders...)
	g.Aliases = d.aliases()
	return g, evs, nil
}

// legacyAuthors is every key that signed an event of the room under a scheme from
// before user identities, which is the key of the machine that wrote it.
func (s *Store) legacyAuthors(roomID string) ([]string, error) {
	rows, err := s.db.Query(`SELECT DISTINCT peer_id FROM events
		WHERE room_id = ? AND COALESCE(sig_version, 0) <> 4 AND event_type NOT IN (?, ?, ?) ORDER BY peer_id`,
		roomID, GuestInvite, GuestRevoke, GuestAck)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// fromBeforeUsers reports whether a room has no founding self-invitation among its
// events, which is so of every room made before user identities.
func (d *Daemon) fromBeforeUsers(roomID string) bool {
	store, err := d.storeFor(roomID)
	if err != nil {
		return false
	}
	evs, err := store.GuestEvents(roomID)
	if err != nil {
		return false
	}
	for _, e := range evs {
		if e.Kind == GuestInvite && e.Author == e.Subject && founds(e.Author, e.Nonce, e.Enclave, e.Custodians, roomID) {
			return false
		}
	}
	return true
}
