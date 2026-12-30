package main

import (
	"bytes"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// membership.db holds what must survive a room (§22): which peers this machine
// knows, which rooms it belongs to, and who may enter each.
//
// It sits beside identity.json rather than inside any room, and that placement is
// the point. A room's database can be lost while the peer survives; a value stored
// only inside the thing whose loss it guards against is no guard at all.
//
// Two scopes, because knowing someone and admitting them to a particular
// conversation are different decisions (§12). Collapsing them would make it
// impossible to know six colleagues and admit two to a room about customer data.

const membershipSchema = `
CREATE TABLE IF NOT EXISTS known_peers (
  peer_id     TEXT PRIMARY KEY,
  name        TEXT NOT NULL,
  added_at    TEXT NOT NULL,
  -- When the user confirmed that this key is the colleague's (D-163, only a person's
  -- confirmation of a link records a verification). NULL until they have. Without this the "unverified" marker §25 requires inside injected
  -- text is true of every peer forever, and a marker that can never change is one
  -- a reader learns to stop seeing.
  verified_at TEXT,
  -- Where this peer was last known to listen. A bootstrap hint in §12's sense,
  -- held at MACHINE scope because a colleague outlasts any room: without it there is
  -- nowhere to reach a peer outside a room both are in.
  endpoint TEXT,
  -- When this address was last advertised by the peer whose address it is. An
  -- address is a snapshot of where a machine was, so age is the only thing that
  -- distinguishes one worth trying from one worth trying last (§4).
  endpoint_at TEXT,
  -- Where this colleague came from, in words the user reads: an invitation link, the
  -- invitation to a room, the offer of a room, or which of the user's machines their record
  -- was copied from. Shown beside keys the user gave one name, so the user can tell which is which
  -- (D-315, a name the user gave more than one key is shown with the end of each key).
  origin TEXT,
  -- How the user verified this colleague: 'link' for an invitation and its reply sent over a
  -- channel the two trust, and NULL for a colleague verified with no record of how (D-404).
  verified_by TEXT,
  -- When the user dismissed, on this machine, the notice that they gave this key's
  -- name to another key as well. A change of name clears it (D-315).
  clash_noticed_at TEXT
);
-- Each colleague the view has asked the user to name, and the user answered or put it
-- off, so that the view asks once (D-316, a colleague the user has not named is shown
-- by their claim with the end of their key).
CREATE TABLE IF NOT EXISTS naming_asked (
  peer_id  TEXT PRIMARY KEY,
  asked_at TEXT NOT NULL
);
-- endpoint and endpoint_at above stay while code still reads and writes them.
-- Every reader moves to machines below, in the slice that makes a user rather than
-- a machine the peer, and then they are dropped, so that an address is stored in
-- one place (D-103, an address belongs to a machine and is stored in one place).

-- Every identity record of any user this machine knows: machines' custody records, removals,
-- a task's records, and changes to a user's copied lists (D-219, a user is a master key that certifies each of their machines; D-228, a
-- user's lists are copied between the user's machines). body is the record's JSON,
-- as it travels (D-238, identity records are signed over length-prefixed fields and
-- carried as JSON), and hash is the hex of the SHA-256 of its signing bytes, which
-- names it whoever holds it. Nothing here decides whether a record is valid: a
-- record that does not verify now may verify once another arrives, so every record
-- is kept and Resolve decides each time it runs.
CREATE TABLE IF NOT EXISTS identity_records (
  hash        TEXT PRIMARY KEY,
  user        TEXT NOT NULL,
  kind        TEXT NOT NULL,
  body        TEXT NOT NULL,
  received_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_identity_records_user ON identity_records(user);

-- Each machine of any user, keyed on its key, which never changes, with the user it
-- belongs to and its name as fields (D-103, an address belongs to a machine and is
-- stored in one place). A user with several machines has several addresses, which
-- known_peers, one row per user, cannot hold.
CREATE TABLE IF NOT EXISTS machines (
  machine_key TEXT PRIMARY KEY,
  user        TEXT NOT NULL,
  name        TEXT,
  endpoint    TEXT,
  endpoint_at TEXT
);
CREATE INDEX IF NOT EXISTS idx_machines_user ON machines(user);

-- A cache of each room's guest list, as ResolveGuests computes it from the room's
-- invitation and revocation events (D-235, a room's one guest list decides whose
-- events count). It is never authoritative: it is rebuilt from the room's events
-- whenever they change, and a cache lost or wrong is repaired by computing the list
-- again, since every machine holding the same events computes the same list.
CREATE TABLE IF NOT EXISTS room_guests_cache (
  room_id  TEXT NOT NULL,
  user     TEXT NOT NULL,
  admitted INTEGER NOT NULL,
  PRIMARY KEY (room_id, user)
);
-- The rooms whose founding made them enclaves, from the room's events or from an offer's
-- founding that hashes to the room, and kept once known, since the room's identifier fixes
-- its type (D-374, an enclave is a room type fixed at creation, which admits only machines on
-- computers their users control or hosted by operators it allows).
CREATE TABLE IF NOT EXISTS enclave_rooms (
  room_id    TEXT PRIMARY KEY,
  custodians TEXT NOT NULL DEFAULT ''
);
-- The newcomers to an enclave this machine's user has not acknowledged, each since the
-- machine saw them admitted while its user was a guest (D-377, in an enclave a guest's
-- turns are held from a newcomer until the guest acknowledges them).
CREATE TABLE IF NOT EXISTS enclave_pending (
  room_id TEXT NOT NULL,
  user    TEXT NOT NULL,
  PRIMARY KEY (room_id, user)
);
-- A cache of the vouches each room's events hold whose author and subject are on the list, one
-- row for each, with the machine and sequence that signed it, its place in the order the list
-- gives the vouches, the name it gives and whether a counted invitation of its author's let its
-- subject in (D-470, a room accepts the people its verified
-- members verified). Like the guest list's cache, it is rebuilt from the room's events whenever
-- they change.
CREATE TABLE IF NOT EXISTS room_vouches (
  room_id     TEXT NOT NULL,
  voucher     TEXT NOT NULL,
  subject     TEXT NOT NULL,
  name        TEXT NOT NULL DEFAULT '',
  let_in      INTEGER NOT NULL DEFAULT 0,
  machine_key TEXT NOT NULL,
  sequence    INTEGER NOT NULL,
  position    INTEGER NOT NULL,
  PRIMARY KEY (room_id, machine_key, sequence)
);
-- The turns this machine's user keeps accepting from a guest after the chain of vouches that
-- joined the guest to the user broke, because a guest in it was revoked or the machine that
-- vouched was removed: for each machine of the guest's, the first and last of its sequences that
-- count, the guest through whom the user reached them, the colleague the user verified at the start
-- of that chain, and the name the chain gave them (D-470, a room accepts the people its verified
-- members verified). Each sequence only rises.
CREATE TABLE IF NOT EXISTS chain_kept (
  room_id     TEXT NOT NULL,
  machine_key TEXT NOT NULL,
  user        TEXT NOT NULL,
  low         INTEGER NOT NULL,
  sequence    INTEGER NOT NULL,
  through     TEXT NOT NULL DEFAULT '',
  root        TEXT NOT NULL DEFAULT '',
  name        TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (room_id, user, machine_key)
);
CREATE TABLE IF NOT EXISTS room_guest_cutoffs (
  room_id     TEXT NOT NULL,
  user        TEXT NOT NULL,
  machine_key TEXT NOT NULL,
  sequence    INTEGER NOT NULL,
  PRIMARY KEY (room_id, user, machine_key)
);
-- A cache of the cutoffs each room's events hold, one row for each cutoff event, with the
-- user whose machine posted it and the removed key it names (D-220, a removal is a notice,
-- and each room's cutoff is an event the user's machines post). Like the guest list's cache,
-- it is never authoritative and is rebuilt from the room's events whenever they change.
CREATE TABLE IF NOT EXISTS machine_cutoffs (
  room_id         TEXT NOT NULL,
  user            TEXT NOT NULL,
  machine_key     TEXT NOT NULL,
  notice          TEXT NOT NULL,
  last            INTEGER NOT NULL,
  poster          TEXT NOT NULL,
  poster_sequence INTEGER NOT NULL,
  PRIMARY KEY (room_id, poster, poster_sequence)
);
CREATE INDEX IF NOT EXISTS machine_cutoffs_user ON machine_cutoffs (user);
-- The cutoffs the user chose room by room on this machine's removal page, by the hash of the
-- notice that says so, kept before the notice so that this machine posts them however long the
-- posting waits (D-444, a notice whose user chose cutoffs has them posted by the machine that
-- served the page).
CREATE TABLE IF NOT EXISTS chosen_cutoffs (
  notice  TEXT NOT NULL,
  room_id TEXT NOT NULL,
  last    INTEGER NOT NULL,
  PRIMARY KEY (notice, room_id)
);
-- The machines from which a session has joined each room, with the user each speaks
-- for: this machine when a session here creates or joins the room, a machine whose
-- sync request for the room passed admission, and the inviting machine when this
-- machine joins. A room's turns are asked of these machines and of no other machine of a
-- guest, since a machine that never joined holds none of its turns (D-103, a room's
-- sync targets are the machines from which a session has joined it). The user's own
-- machines that hold only the room's structure are in room_structure_machines.
CREATE TABLE IF NOT EXISTS room_machines (
  room_id     TEXT NOT NULL,
  machine_key TEXT NOT NULL,
  user        TEXT NOT NULL,
  PRIMARY KEY (room_id, machine_key)
);
-- The machines of this machine's own user that asked it for a room's outlines, and so hold
-- the room's structure apart from its turns (D-442, every non-cloud machine of a user holds the
-- structure of the user's ordinary rooms). They are kept apart from room_machines, whose every
-- reader takes a machine there for one that holds the room's turns: the sync targets, the
-- cutoffs and the page. A structure holder is asked only by the user's own machines, and only
-- for the room's structure.
CREATE TABLE IF NOT EXISTS room_structure_machines (
  room_id     TEXT NOT NULL,
  machine_key TEXT NOT NULL,
  user        TEXT NOT NULL,
  PRIMARY KEY (room_id, machine_key)
);
-- An invitation that has arrived and has not been accepted. Held apart from the
-- rooms table deliberately: a room recorded there would be synchronized and shown
-- before anybody agreed to join it, and an offer is a thing to accept rather than
-- a room you are in (D-105).
CREATE TABLE IF NOT EXISTS pending_offers (
  room_id      TEXT PRIMARY KEY,
  room_name    TEXT NOT NULL,
  host_peer_id TEXT NOT NULL,
  endpoint     TEXT NOT NULL,
  offered_at   TEXT NOT NULL
);
-- A room this machine's user was expelled from, which an admitted guest has since
-- offered again, so the machine syncs and serves it until the invitation that lifts
-- the revocation arrives (D-241, an invitation that lifts the revocation lets the
-- expelled user's turns reach the room by ordinary synchronization). revocations is
-- the JSON list of the revocations of this machine's user held when the offer came,
-- so that a revocation made after it ends the resumption.
-- Each session told it was removed from a room, with the revocations it was told of,
-- so the notice is given once per session for one removal (D-241, an expelled user is
-- told at the next prompt of each of their sessions in the room).
CREATE TABLE IF NOT EXISTS expulsion_notices (
  session_id  TEXT NOT NULL,
  room_id     TEXT NOT NULL,
  revocations TEXT NOT NULL,
  told_at     TEXT NOT NULL,
  PRIMARY KEY (session_id, room_id, revocations)
);
CREATE TABLE IF NOT EXISTS resumed_rooms (
  room_id     TEXT PRIMARY KEY,
  host        TEXT NOT NULL,
  revocations TEXT NOT NULL,
  resumed_at  TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS rooms (
  room_id         TEXT PRIMARY KEY,
  -- Not UNIQUE. Names collide by design (D-017) and this table holds rooms other
  -- peers named, so a uniqueness rule here is not a rule about the world -- it is
  -- this machine refusing to record something that has already happened.
  room_name       TEXT NOT NULL,
  -- 'joined' for a room a session here created or joined, whose turns this machine
  -- holds, 'structure' for a room on the user's lists that another of the user's
  -- machines joined and no session here has, of which this machine holds the
  -- structure and none of the turns (D-442), and 'kept' for an ordinary room no session
  -- here has joined, whose turns this machine holds as the user's default machine (D-443).
  state           TEXT NOT NULL,
  issued_sequence INTEGER NOT NULL DEFAULT 0,
  -- The key issued_sequence counts for. A key numbers its own events, so a cloud
  -- session's new key starts its count afresh (D-249, each key that signs in a room
  -- counts its own sequence from 1). Empty on a row from before the column, whose
  -- count is the machine's.
  issued_signer   TEXT NOT NULL DEFAULT '',
  created_at      TEXT NOT NULL,
  -- Whether this machine gives the room's conversation to its own agent sessions.
  -- Chosen when the room is created or joined here and fixed from then on (D-200).
  show_only       INTEGER NOT NULL DEFAULT 0
);
-- A room held only for its structure, or kept as the default with no session, has had no
-- session here, so its setting is made when a session first joins it, and fixed from then
-- on (D-200, each machine joins a room show-only or not, and its choice never changes). A
-- room a session joined never goes back to either. The trigger is made afresh at each
-- open, so that every store holds this form of it.
DROP TRIGGER IF EXISTS rooms_show_only_is_fixed;
CREATE TRIGGER rooms_show_only_is_fixed
BEFORE UPDATE OF show_only, state ON rooms
WHEN OLD.state NOT IN ('structure', 'kept') AND (OLD.show_only <> NEW.show_only OR NEW.state IN ('structure', 'kept'))
BEGIN
  SELECT RAISE(ABORT, 'a room''s show-only setting is fixed when the room is created or joined');
END;
CREATE TABLE IF NOT EXISTS room_guests (
  room_id TEXT NOT NULL,
  peer_id TEXT NOT NULL,
  PRIMARY KEY (room_id, peer_id)
);

-- Which room each agent session belongs to. A session holds membership in at most
-- one room at a time (§12a), which is expressible only because this is keyed on the
-- session rather than on the daemon.
-- A session's room is fixed at first sight and never changes. There is no
-- "injected yet?" column: a second mechanism for one rule is how one of them rots,
-- and this one was written and never read (D-166).
CREATE TABLE IF NOT EXISTS session_rooms (
  session_id TEXT PRIMARY KEY,
  room_id    TEXT NOT NULL,
  joined_at  TEXT NOT NULL,
  -- When this session left. The row is kept rather than deleted, because it
  -- answers two questions that must not share an answer: whether the session is
  -- in a room now, and which room it has ever been in. Delete it and leaving
  -- becomes a move to another room with two extra keystrokes, which is the one
  -- thing §12a forbids (D-071).
  left_at    TEXT,
  -- When this session was paused, and NULL while it sends its turns to the room. A
  -- paused session still receives its colleagues' turns (D-462, pausing makes a
  -- session's turns private while the session goes on receiving its room).
  paused_at  TEXT,
  -- The last prompt this session withheld while paused. Its answer is never sent, even when the session resumes before the
  -- answer is captured. Whether the session is paused is paused_at alone.
  withheld_prompt TEXT
);

-- Each message of a user's that completed an act on their own sharing or names, so that a
-- message completes at most one (D-479, an act that starts or widens the user's own sharing, or changes a name they give, completes only when their own message in its turn names it). A message is named by the host's record of it.
CREATE TABLE IF NOT EXISTS spent_messages (
  session_id TEXT NOT NULL,
  message_id TEXT NOT NULL,
  act        TEXT NOT NULL,
  spent_at   TEXT NOT NULL,
  PRIMARY KEY (session_id, message_id)
);`

type Membership struct{ db *sql.DB }

type KnownPeer struct {
	PeerID     string `json:"peerId"`
	Name       string `json:"name"`
	AddedAt    string `json:"addedAt"`
	VerifiedAt string `json:"verifiedAt,omitempty"`
	Endpoint   string `json:"endpoint,omitempty"`
	// Origin is where the colleague came from, in words (D-315).
	Origin string `json:"origin,omitempty"`
	// VerifiedBy is "link" for a colleague an invitation link and its reply verified (D-404).
	VerifiedBy string `json:"verifiedBy,omitempty"`
}

type Room struct {
	RoomID    string `json:"roomId"`
	RoomName  string `json:"roomName"`
	State     string `json:"state"`
	CreatedAt string `json:"createdAt"`
	// ShowOnly is true when none of the room's conversation is given to this machine's
	// agent sessions. It is the choice of the person on this machine, made when the
	// room was created or joined here, and it is named for the unusual case so that a
	// Room built without it injects, as every room did before the setting existed.
	ShowOnly bool `json:"showOnly,omitempty"`
}

const roomCols = `room_id, room_name, state, created_at, show_only`

type rowScanner interface{ Scan(...any) error }

func scanRoom(r rowScanner) (Room, error) {
	var room Room
	var showOnly int
	err := r.Scan(&room.RoomID, &room.RoomName, &room.State, &room.CreatedAt, &showOnly)
	room.ShowOnly = showOnly != 0
	return room, err
}

func OpenMembership() (*Membership, error) {
	if err := ensureStateDir(); err != nil {
		return nil, err
	}
	path := filepath.Join(homeDir(), "membership.db")
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"+sqliteCachePragma+sqliteWriteLock)
	if err != nil {
		return nil, err
	}
	// The schema drops and makes its trigger afresh, so two processes opening the store at once,
	// such as a command and the daemon it starts, could both drop it and then both make it. One
	// transaction, which the store begins IMMEDIATE (sqliteWriteLock), makes each open's schema a
	// single write the others wait for.
	if err := execInTx(db, membershipSchema); err != nil {
		return nil, fmt.Errorf("init membership: %w", err)
	}
	if err := migrateMembership(db); err != nil {
		return nil, fmt.Errorf("migrate membership: %w", err)
	}
	if _, err := db.Exec(propagationSchema); err != nil {
		return nil, fmt.Errorf("init propagation: %w", err)
	}
	if _, err := db.Exec(eraseSchema); err != nil {
		return nil, fmt.Errorf("init erasure requests: %w", err)
	}
	if _, err := db.Exec(carriedSchema); err != nil {
		return nil, fmt.Errorf("init applied removals: %w", err)
	}
	if err := addColumnIfMissing(db, "identity_push", "queued_at", "TEXT"); err != nil {
		return nil, fmt.Errorf("migrate propagation: %w", err)
	}
	if err := addColumnIfMissing(db, "identity_push", "room_id", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return nil, fmt.Errorf("migrate propagation: %w", err)
	}
	if err := addColumnIfMissing(db, "identity_scanned", "store_id", "TEXT NOT NULL DEFAULT ''"); err != nil {
		return nil, fmt.Errorf("migrate propagation: %w", err)
	}
	if _, err := db.Exec(cloudSchema); err != nil {
		return nil, fmt.Errorf("init lists versions: %w", err)
	}
	if _, err := db.Exec(operatorsSchema); err != nil {
		return nil, fmt.Errorf("init operator revocations: %w", err)
	}
	if _, err := db.Exec(domainCertsSchema); err != nil {
		return nil, fmt.Errorf("init domain certificates: %w", err)
	}
	if _, err := db.Exec(stampsSchema); err != nil {
		return nil, fmt.Errorf("init user stamps: %w", err)
	}
	m := &Membership{db: db}
	m.ensureMarkers()
	return m, nil
}

// migrateMembership brings an existing membership.db up to date. CREATE TABLE IF
// NOT EXISTS leaves an older table exactly as it was, so a rule relaxed in the
// schema above is still enforced on every database created before this ran.
//
// The rule in question is UNIQUE on rooms.room_name. It cannot be dropped in
// place -- SQLite has no DROP CONSTRAINT -- so the table is rebuilt.
func migrateMembership(db *sql.DB) error {
	rows, err := db.Query(`SELECT name, origin FROM pragma_index_list('rooms')`)
	if err != nil {
		return err
	}
	unique := ""
	for rows.Next() {
		var name, origin string
		if err := rows.Scan(&name, &origin); err != nil {
			rows.Close()
			return err
		}
		// origin 'u' is an index SQLite created for a UNIQUE column constraint.
		if origin == "u" {
			unique = name
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, c := range []struct{ table, column, typ string }{
		{"known_peers", "verified_at", "TEXT"},
		{"known_peers", "endpoint", "TEXT"},
		{"known_peers", "endpoint_at", "TEXT"},
		{"known_peers", "origin", "TEXT"},
		{"known_peers", "clash_noticed_at", "TEXT"},
		{"known_peers", "verified_by", "TEXT"},
		{"session_rooms", "left_at", "TEXT"},
		{"session_rooms", "paused_at", "TEXT"},
		{"session_rooms", "withheld_prompt", "TEXT"},
		{"rooms", "show_only", "INTEGER NOT NULL DEFAULT 0"},
		{"rooms", "issued_signer", "TEXT NOT NULL DEFAULT ''"},
		{"pending_offers", "enclave", "TEXT NOT NULL DEFAULT ''"},
	} {
		if err := addColumnIfMissing(db, c.table, c.column, c.typ); err != nil {
			return err
		}
	}
	// Dropped rather than left in place. It would be harmless -- it has a default
	// and nothing writes it -- but a column encoding a rule that was removed is a
	// rule somebody will later find and reinstate (D-166).
	if err := dropColumnIfPresent(db, "session_rooms", "injected"); err != nil {
		return err
	}
	// When a colleague's key failed a verification, which nothing records, since only an
	// invitation link and its reply verify a colleague and a link that is refused records nothing
	// (D-166, a column that encodes a rule the system does not hold is dropped by migration;
	// D-451, a colleague is verified only by an invitation link and its reply).
	if err := dropColumnIfPresent(db, "known_peers", "mismatched_at"); err != nil {
		return err
	}
	// An address belongs to a machine (D-103, an address belongs to a machine). This table held addresses with no peer
	// column, so nothing can be carried out of it -- which is the defect, not a
	// migration difficulty. Peers re-advertise on their next synchronization and
	// the rows rebuild themselves, in the place that names whose they are.
	if _, err := db.Exec(`DROP TABLE IF EXISTS room_peers`); err != nil {
		return err
	}
	if err := copyPeerEndpointsToMachines(db); err != nil {
		return err
	}
	if err := clearDerivedLabels(db); err != nil {
		return err
	}
	if unique == "" {
		return nil
	}

	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, stmt := range []string{
		`CREATE TABLE rooms_new (
		  room_id         TEXT PRIMARY KEY,
		  room_name       TEXT NOT NULL,
		  state           TEXT NOT NULL,
		  issued_sequence INTEGER NOT NULL DEFAULT 0,
		  issued_signer   TEXT NOT NULL DEFAULT '',
		  created_at      TEXT NOT NULL,
		  show_only       INTEGER NOT NULL DEFAULT 0
		)`,
		`INSERT INTO rooms_new (room_id, room_name, state, issued_sequence, issued_signer, created_at, show_only)
		   SELECT room_id, room_name, state, issued_sequence, issued_signer, created_at, show_only FROM rooms`,
		`DROP TABLE rooms`,
		`ALTER TABLE rooms_new RENAME TO rooms`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("rebuild rooms: %w", err)
		}
	}
	return tx.Commit()
}

// clearDerivedLabels empties every stored name that is the peer's derived name. A
// colleague given no name was once stored under it, so two colleagues whose keys
// derive one name looked like one name held by two keys, and the second was refused
// as a changed key (D-074). A derived name is shown and never stored (D-021, a derived
// name is a word pair computed from the key, never chosen).
func clearDerivedLabels(db *sql.DB) error {
	rows, err := db.Query(`SELECT peer_id, name FROM known_peers WHERE name <> ''`)
	if err != nil {
		return err
	}
	var derived []string
	for rows.Next() {
		var peer, name string
		if err := rows.Scan(&peer, &name); err != nil {
			rows.Close()
			return err
		}
		if name == PeerName(peer) {
			derived = append(derived, peer)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, peer := range derived {
		if _, err := db.Exec(`UPDATE known_peers SET name = '' WHERE peer_id = ?`, peer); err != nil {
			return err
		}
	}
	return nil
}

func (m *Membership) Close() error { return m.db.Close() }

// NameTakenError is a name already held by a different key.
//
// It is the only place a key change can surface. A peerId IS a key (D-042), so
// "the same person with a new key" is not expressible — to this machine it is
// simply a peer it has never seen. The one moment the two can be connected is
// when somebody records the new key under a name they already use, and that is
// what this catches (D-074).
type NameTakenError struct {
	Name     string
	Existing string // the key already known by that name
	Offered  string // the key being recorded
	// ExistingVerified says whether the user verified the key that holds the name. A
	// holder never verified exchanges nothing (D-054), so the refusal offers to forget
	// it (D-074, a name means one master key).
	ExistingVerified bool
}

func (e *NameTakenError) Error() string {
	if !e.ExistingVerified {
		return fmt.Sprintf(commandText("you already call a different key %q, one you never verified (%s), so nothing has passed between you and it. If you do not recognize it, /cogmer:peer-forget %s, then try again, or pick another name"),
			e.Name, e.Existing, e.Existing)
	}
	return fmt.Sprintf("you already know a different key as %q", e.Name)
}

// DerivedNameError is a name that is the fingerprint computed from the colleague's
// own key. The view shows it beside a colleague who is not verified, so as their
// name it would say nothing (D-021, a derived name is a word pair computed from the
// key, never chosen).
type DerivedNameError struct{ Name string }

func (e *DerivedNameError) Error() string {
	return fmt.Sprintf("%q is the fingerprint computed from their key, not a name; give them a name of your own", e.Name)
}

// Allow records a peer this machine knows. The identifier is a public key, so
// receiving one requires no confidentiality and creates no exposure (§25).
// SetPeerEndpoint records where a peer was last known to listen. It is a hint and
// is allowed to be wrong: §12 requires only that it be correct once, since a peer
// that has joined a room learns how to reach the others.
//
// The address is for a machine whose key this machine does not know apart from the
// peer's identifier: a pairing string or an invitation names a user and one address
// (D-053, `pair` records a bootstrap address for one of the colleague's machines).
// It is stored in machines under the peer's identifier as the machine key, which is
// what every address copied from known_peers has, and for a peer that is one machine
// it is true. The real key replaces it once the machine signs a request from there
// (RecordMachineAddress).
func (m *Membership) SetPeerEndpoint(peerID, endpoint string) error {
	if endpoint == "" {
		return nil
	}
	if !m.Knows(peerID) {
		// An address for a peer not recorded is not kept, as before machines
		// existed, since nothing could say whose it is.
		return nil
	}
	if err := m.setKnownPeerEndpoint(peerID, endpoint); err != nil {
		return err
	}
	return m.setMachineEndpointIfOwned(peerID, peerID, endpoint)
}

// setKnownPeerEndpoint writes known_peers.endpoint. Every reader has moved to
// machines (D-103, an address belongs to a machine and is stored in one place), and
// the column is still written in this build so that a downgrade to a build that
// reads it finds an address there. It goes once a release has shipped that reads
// machines alone.
func (m *Membership) setKnownPeerEndpoint(peerID, endpoint string) error {
	// Written on every synchronization a peer performs, which is often and almost
	// always the same value. Comparing first keeps that from being a database
	// write per poll, and the timestamp is only interesting when it moved.
	var cur, at sql.NullString
	if err := m.db.QueryRow(`SELECT endpoint, endpoint_at FROM known_peers WHERE peer_id = ?`,
		peerID).Scan(&cur, &at); err == nil && cur.String == endpoint && at.String != "" {
		return nil
	}
	_, err := m.db.Exec(`UPDATE known_peers SET endpoint = ?, endpoint_at = ? WHERE peer_id = ?`,
		endpoint, time.Now().UTC().Format(time.RFC3339), peerID)
	return err
}

// setMachineEndpointIfOwned is SetMachineEndpoint that leaves a machine recorded for
// another user alone and says nothing, for a write that is a hint: a bootstrap row
// whose key has since been given to a user by AssignMachineUser is not moved back.
func (m *Membership) setMachineEndpointIfOwned(machineKey, user, endpoint string) error {
	if cur, at := m.MachineEndpoint(machineKey); cur == endpoint && at != "" {
		return nil
	}
	_, err := m.db.Exec(`
		INSERT INTO machines (machine_key, user, endpoint, endpoint_at) VALUES (?,?,?,?)
		ON CONFLICT(machine_key) DO UPDATE SET endpoint = excluded.endpoint, endpoint_at = excluded.endpoint_at
		WHERE machines.user = excluded.user`,
		machineKey, user, endpoint, time.Now().UTC().Format(time.RFC3339))
	return err
}

// RecordMachineAddress records where one machine of user listens, as its signed
// sync request says (D-160, the address in a sync request is signed). The machine is
// given to user first when it was recorded under its own key, which is what an
// address copied from known_peers or a bootstrap address has, and a bootstrap row of
// the user at the same address is dropped, since the machine there is now known. The
// address is still written to known_peers as well (setKnownPeerEndpoint says why).
func (m *Membership) RecordMachineAddress(machineKey, user, endpoint string) error {
	if endpoint == "" {
		return nil
	}
	if machineKey != user {
		if err := m.AssignMachineUser(machineKey, user); err != nil {
			return err
		}
		if _, err := m.db.Exec(`DELETE FROM machines WHERE machine_key = ? AND user = ? AND endpoint = ?`,
			user, user, endpoint); err != nil {
			return err
		}
	}
	if cur, at := m.MachineEndpoint(machineKey); cur != endpoint || at == "" {
		if err := m.SetMachineEndpoint(machineKey, user, endpoint); err != nil {
			return err
		}
	}
	return m.setKnownPeerEndpoint(user, endpoint)
}

// AssignMachineUser gives a machine recorded under its own key to the user a chain
// has shown it speaks for. Every address copied from known_peers was recorded with
// the machine key as its user, since a peer was one machine then, and that row moves
// to its user once the user's master key is known (D-219, a user is a master key
// that certifies each of their machines). SetMachineEndpoint refuses to move
// a machine between users, and so does this: only a row whose user is its own key
// changes, and a machine already given to a user stays with that user. The rooms the machine joined move with
// it, so that a room whose sync targets are its joined machines keeps it as one.
func (m *Membership) AssignMachineUser(machineKey, user string) error {
	if machineKey == "" || user == "" {
		return errors.New("a machine to assign needs the machine and its user")
	}
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := assignMachineUserIn(tx, machineKey, user); err != nil {
		return err
	}
	return tx.Commit()
}

func assignMachineUserIn(tx *sql.Tx, machineKey, user string) error {
	for _, q := range []string{
		`UPDATE machines SET user = ? WHERE machine_key = ? AND user = machine_key`,
		`UPDATE room_machines SET user = ? WHERE machine_key = ? AND user = machine_key`,
	} {
		if _, err := tx.Exec(q, user, machineKey); err != nil {
			return err
		}
	}
	return nil
}

// PeerEndpoint is the address recorded most recently for any machine of one peer.
//
// The query that should always have been here. Its absence is why verification
// dialled every address this machine knew: there was no way to ask which one was a
// particular peer's, so it asked for all of them (D-103, an address belongs to a machine).
func (m *Membership) PeerEndpoint(peerID string) string {
	if all := m.PeerEndpointsOf(peerID); len(all) > 0 {
		return all[0]
	}
	return ""
}

// PeerEndpointsOf is the address of every machine recorded for one peer, the most
// recently advertised first, since an address is a snapshot of where a machine was
// and age is what tells one worth trying first (§4).
func (m *Membership) PeerEndpointsOf(peerID string) []string {
	rows, err := m.db.Query(`SELECT DISTINCT endpoint FROM machines
		WHERE user = ? AND endpoint IS NOT NULL AND endpoint <> ''
		ORDER BY endpoint_at DESC, machine_key`, peerID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var e string
		if rows.Scan(&e) == nil {
			out = append(out, e)
		}
	}
	return out
}

// PeerEndpoints is every machine-scope address worth trying. Room membership
// supplies others; these are the ones that exist before any room does.
func (m *Membership) PeerEndpoints() []string {
	rows, err := m.db.Query(`SELECT DISTINCT endpoint FROM machines WHERE endpoint IS NOT NULL AND endpoint <> ''`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var e string
		if rows.Scan(&e) == nil {
			out = append(out, e)
		}
	}
	return out
}

// EndpointOwners maps each recorded address to the peer whose machine it was
// recorded for, so that a state kept per address can be reported per person.
func (m *Membership) EndpointOwners() map[string]string {
	rows, err := m.db.Query(`SELECT endpoint, user FROM machines WHERE endpoint IS NOT NULL AND endpoint <> ''`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var e, p string
		if rows.Scan(&e, &p) == nil {
			out[e] = p
		}
	}
	return out
}

// MachineAt is the key of the machine an address is recorded for, or "" when none is. Only a row
// that names a machine key apart from its user is a machine's for certain, and a row recorded under
// one key for both is a machine's from before user identities or a user's bootstrap address, so the
// first kind is preferred.
func (m *Membership) MachineAt(endpoint string) string {
	var key string
	err := m.db.QueryRow(`SELECT machine_key FROM machines WHERE endpoint = ?
		ORDER BY (machine_key = user), endpoint_at DESC LIMIT 1`, endpoint).Scan(&key)
	if err != nil {
		return ""
	}
	return key
}

// NameFree reports whether a label may be attached to this peer.
//
// A name must mean one key. Without that, recording a substituted key under a
// colleague's name produced a second row and nothing said so — and `invite alice`
// would then admit whichever came back first, which is the failure the whole
// verification apparatus exists to prevent (D-074).
//
// An invitation by link checks the name the colleague is invited under when it is
// made, so a clash is found while the user is there to choose another (D-404, an
// invitation link and its reply verify two colleagues over a channel they trust).
// Label is the name this person gave one peer, or empty if they gave none.
//
// A label equal to the derived name is a placeholder rather than a choice, and
// reporting it as one would present a machine-made word pair as somebody's
// decision.
func (m *Membership) Label(peerID string) string {
	var name string
	if err := m.db.QueryRow(`SELECT name FROM known_peers WHERE peer_id = ?`, peerID).Scan(&name); err != nil {
		return ""
	}
	if name == PeerName(peerID) {
		return ""
	}
	return name
}

// Labels maps each known peer to the name this person gave it.
//
// The label is the only name that is both memorable and bound to one key: the
// display name is the peer's own claim and can be anything, and the derived name is
// computed from the key and means nothing to anybody weeks later (D-094).
func (m *Membership) Labels() map[string]string {
	out := map[string]string{}
	known, err := m.KnownPeers()
	if err != nil {
		return out
	}
	for _, p := range known {
		// A label equal to the derived name is a placeholder, not a choice, and
		// offering it as though somebody picked it would be a lie.
		if p.Name != "" && p.Name != PeerName(p.PeerID) {
			out[p.PeerID] = p.Name
		}
	}
	return out
}

// NameFree reports whether name may be given to peerID: it holds no mark that tells
// colleagues apart, and no other key has it as the name the user gives it (D-074, a
// name means one master key). A name derived from a key is a fingerprint and no name a
// user types, so it is never a clash (D-021).
func (m *Membership) NameFree(name, peerID string) error {
	if name == "" {
		return nil
	}
	if strings.Contains(name, standInMark) {
		return &ReservedMarkError{Name: name}
	}
	var existing, verified string
	if err := m.db.QueryRow(`SELECT peer_id, COALESCE(verified_at,'') FROM known_peers WHERE name = ? AND peer_id <> ?`,
		name, peerID).Scan(&existing, &verified); err == nil {
		return &NameTakenError{Name: name, Existing: existing, Offered: peerID, ExistingVerified: verified != ""}
	}
	return nil
}

// ReservedMarkError is a name holding the mark that separates a name from the end of a
// key, which would let one colleague's name copy how another is shown (D-316, a
// colleague the user has not named is shown by their claim with the end of their key).
type ReservedMarkError struct{ Name string }

func (e *ReservedMarkError) Error() string {
	return fmt.Sprintf("%q holds %s, which is reserved for telling colleagues apart by the end of their key; give a name without it", e.Name, standInMark)
}

// Allow records a colleague under name, or renames one, with a person present: a
// name another key holds is refused, for the person to choose another (D-074). Given
// no name, a colleague already recorded keeps the name they have, and one not yet
// recorded is recorded as RecordUnattended records them.
func (m *Membership) Allow(peerID, name string) error {
	return m.Record(peerID, name, "")
}

// Record is Allow with where the colleague came from, which is written when the
// colleague is first recorded.
func (m *Membership) Record(peerID, name, origin string) error {
	if err := CheckUserID(peerID); err != nil {
		return fmt.Errorf("refusing to record an identifier that names no key: %w", err)
	}
	if name == "" {
		if m.Knows(peerID) {
			return nil
		}
		_, err := m.RecordUnattended(nil, peerID, "", origin)
		return err
	}
	if name == PeerName(peerID) {
		return &DerivedNameError{Name: name}
	}
	if err := m.NameFree(name, peerID); err != nil {
		return err
	}
	return m.writeName(peerID, name, origin)
}

// writeName writes a colleague's name, recording them when they are new. A name
// another key has is written all the same, since it comes from the user, and the notice
// shows it (D-315); a new name answers the view's question and ends any dismissal of a
// clash (D-316).
func (m *Membership) writeName(peerID, name, origin string) error {
	_, err := m.db.Exec(`
		INSERT INTO known_peers (peer_id, name, added_at, origin) VALUES (?,?,?,NULLIF(?, ''))
		ON CONFLICT(peer_id) DO UPDATE SET name = excluded.name,
			clash_noticed_at = CASE WHEN known_peers.name = excluded.name THEN known_peers.clash_noticed_at END`,
		peerID, name, time.Now().UTC().Format(time.RFC3339), origin)
	if err != nil || name == "" {
		return err
	}
	_, err = m.db.Exec(`DELETE FROM naming_asked WHERE peer_id = ?`, peerID)
	return err
}

// Forget discards an identity entirely, so a later meeting is a first meeting
// again. Distinct from revoking, which withdraws admission to one room (§12).
//
// It leaves every room's guest list as it is, room_guests included, since a room's
// list belongs to the room and not to the user who forgets (D-073, forgetting a peer
// changes no room's guest list). The forgotten colleague's turns stop reaching this
// user because the colleague is unknown here and so unverified (D-054, verification
// gates synchronization and injection), while the room's other guests keep working
// with them.
func (m *Membership) Forget(peerID string) error {
	_, err := m.db.Exec(`DELETE FROM known_peers WHERE peer_id = ?`, peerID)
	if err == nil {
		_, _ = m.db.Exec(`DELETE FROM naming_asked WHERE peer_id = ?`, peerID)
		// Turns kept from a chain that broke are kept on the strength of the colleague the user
		// verified at its start, so forgetting either that colleague or the guest stops them too
		// (D-470, a room accepts the people its verified members verified).
		_, _ = m.db.Exec(`DELETE FROM chain_kept WHERE user = ? OR root = ?`, peerID, peerID)
	}
	return err
}

// Knows reports whether this machine holds a key for a peer. Verification
// confirms a key already on file, so there is nothing to confirm for a stranger.
func (m *Membership) Knows(peerID string) bool {
	var n int
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM known_peers WHERE peer_id = ?`, peerID).Scan(&n); err != nil {
		return false
	}
	return n > 0
}

// MarkVerifiedByLink records that the user confirmed an invitation link or its reply that came
// from this colleague over a channel the two trust (D-404, an invitation link and its reply
// verify two colleagues over a channel they trust). A colleague verified with no record of how
// keeps that, and a link never changes how a verified colleague was verified.
func (m *Membership) MarkVerifiedByLink(peerID string) error {
	if m.IsVerified(peerID) && m.VerifiedBy(peerID) == verifiedByWords {
		return nil
	}
	res, err := m.db.Exec(`UPDATE known_peers SET verified_at = ?, verified_by = ? WHERE peer_id = ?`,
		time.Now().UTC().Format(time.RFC3339), verifiedByLink, peerID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("%s is not a peer this machine knows", PeerName(peerID))
	}
	return nil
}

// How a colleague was verified: with no record of how, or by links over a channel the two trust.
const (
	verifiedByWords = "words"
	verifiedByLink  = "link"
)

// VerifiedBy is how a verified colleague was verified, verifiedByLink, or verifiedByWords for
// one verified with no record of how, or empty for one not verified.
func (m *Membership) VerifiedBy(peerID string) string {
	var at, by string
	if err := m.db.QueryRow(`SELECT COALESCE(verified_at,''), COALESCE(verified_by,'') FROM known_peers WHERE peer_id = ?`,
		peerID).Scan(&at, &by); err != nil || at == "" {
		return ""
	}
	if by == verifiedByLink {
		return verifiedByLink
	}
	return verifiedByWords
}

// VerifiedAt is when a peer was verified, or empty if they have not been. Reported
// so that "already paired" can say since when, which is the difference between an
// assertion and something a person can check against their memory.
func (m *Membership) VerifiedAt(peerID string) string {
	var at string
	if err := m.db.QueryRow(`SELECT COALESCE(verified_at,'') FROM known_peers WHERE peer_id = ?`,
		peerID).Scan(&at); err != nil {
		return ""
	}
	return at
}

// IsVerified reports whether a peer has been verified.
func (m *Membership) IsVerified(peerID string) bool {
	var at string
	if err := m.db.QueryRow(`SELECT COALESCE(verified_at,'') FROM known_peers WHERE peer_id = ?`, peerID).Scan(&at); err != nil {
		return false
	}
	return at != ""
}

// KnownPeers lists every colleague, by the name the user gives them. A colleague the
// user has not named has an empty name (D-316).
func (m *Membership) KnownPeers() ([]KnownPeer, error) {
	rows, err := m.db.Query(`SELECT peer_id, name, added_at, COALESCE(verified_at,''),
		COALESCE((SELECT mc.endpoint FROM machines mc WHERE mc.user = known_peers.peer_id
			AND mc.endpoint IS NOT NULL AND mc.endpoint <> '' ORDER BY mc.endpoint_at DESC LIMIT 1), ''),
		COALESCE(origin, ''), COALESCE(verified_by, '')
		FROM known_peers`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []KnownPeer
	for rows.Next() {
		var p KnownPeer
		if err := rows.Scan(&p.PeerID, &p.Name, &p.AddedAt, &p.VerifiedAt, &p.Endpoint, &p.Origin, &p.VerifiedBy); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].PeerID < out[j].PeerID
	})
	return out, nil
}

// recordNewRoom records a room created here under roomID, with a name no other room
// here has.
func (m *Membership) recordNewRoom(roomID string, showOnly bool) (Room, error) {
	for attempt := 0; attempt < 20; attempt++ {
		r := Room{
			RoomID: roomID, RoomName: NewRoomName(), State: "joined",
			CreatedAt: time.Now().UTC().Format(time.RFC3339), ShowOnly: showOnly,
		}
		// Asked rather than caught. A name this peer mints is one it is free to
		// mint differently, so avoiding a local clash costs nothing -- unlike a
		// name that arrives with a room somebody else already named.
		var taken int
		if err := m.db.QueryRow(`SELECT COUNT(*) FROM rooms WHERE room_name = ?`, r.RoomName).Scan(&taken); err != nil {
			return Room{}, err
		}
		if taken > 0 {
			continue
		}
		if _, err := m.db.Exec(`INSERT INTO rooms (room_id, room_name, state, created_at, show_only) VALUES (?,?,?,?,?)`,
			r.RoomID, r.RoomName, r.State, r.CreatedAt, boolInt(showOnly)); err != nil {
			return Room{}, err
		}
		return r, nil
	}
	return Room{}, fmt.Errorf("could not find an unused room name after 20 attempts")
}

// dropRoomRecord removes the record of a room whose founding failed before its first
// event was written, so that no room is left here with no guest list at all.
func (m *Membership) dropRoomRecord(roomID string) error {
	_, err := m.db.Exec(`DELETE FROM rooms WHERE room_id = ?`, roomID)
	return err
}

// roomHeldForTurns selects the rooms whose turns this machine holds: those a session here
// created or joined, and those it keeps as the user's default machine (D-443, the user's
// first machine is their default machine until the user designates another), leaving out
// those held only for their structure. Every reader of the rooms that sync asks for whole,
// or whose turns this machine keeps, reads only these.
const roomHeldForTurns = `state <> 'structure'`

// Rooms lists the rooms whose turns this machine holds, oldest first: those a session here
// created or joined, and those kept as the default with no session (SessionRooms lists the
// first alone). A room held only for its structure is not among them (StructureRooms lists
// those).
func (m *Membership) Rooms() ([]Room, error) {
	return m.roomsWhere(roomHeldForTurns)
}

// SessionRooms lists the rooms a session here created or joined, oldest first, leaving out
// those this machine keeps as the default with no session, so that what a session or a
// command here is told of the rooms here is what it would be told on a machine that is not
// the default.
func (m *Membership) SessionRooms() ([]Room, error) {
	return m.roomsWhere(`state = '` + roomJoined + `'`)
}

// roomJoined is the state of a room a session here created or joined, and roomKept that of an
// ordinary room the user's default machine holds the turns of with no session here (D-443).
const (
	roomJoined = "joined"
	roomKept   = "kept"
)

// kept says whether r is a room this machine keeps as the user's default with no session here.
func (r Room) kept() bool { return r.State == roomKept }

// StructureRooms lists the rooms this machine holds only for their structure: rooms
// on the user's lists that another of the user's machines joined and no session here
// has (D-442, every non-cloud machine of a user holds the structure of the user's
// ordinary rooms).
func (m *Membership) StructureRooms() ([]Room, error) {
	return m.roomsWhere(`state = '` + roomStructure + `'`)
}

// roomStructure is the state of a room this machine holds only for its structure.
const roomStructure = "structure"

// heldForStructure says whether r is a room this machine holds only for its structure.
func (r Room) heldForStructure() bool { return r.State == roomStructure }

func (m *Membership) roomsWhere(cond string) ([]Room, error) {
	rows, err := m.db.Query(`SELECT ` + roomCols + ` FROM rooms WHERE ` + cond + ` ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Room
	for rows.Next() {
		r, err := scanRoom(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

var errNoSuchRoom = errors.New("no such room")

// FindRoom resolves either identifier. A name is for people and an id is for
// machines, and a person typing one should not have to know which (§3.2).
//
// It reports three outcomes rather than two, because a name can now match more
// than one room. Returning "not found" for an ambiguous name would be a lie that
// sends someone looking for a room they are already in; returning whichever row
// came back first would pick on their behalf without saying so.
func (m *Membership) FindRoom(nameOrID string) (Room, error) {
	rows, err := m.db.Query(`SELECT `+roomCols+` FROM rooms
		WHERE (room_id = ? OR room_name = ?) AND `+roomHeldForTurns+` ORDER BY created_at`, nameOrID, nameOrID)
	if err != nil {
		return Room{}, err
	}
	defer rows.Close()
	var found []Room
	for rows.Next() {
		r, err := scanRoom(rows)
		if err != nil {
			return Room{}, err
		}
		found = append(found, r)
	}
	if err := rows.Err(); err != nil {
		return Room{}, err
	}
	switch len(found) {
	case 0:
		return Room{}, fmt.Errorf("%w: %q", errNoSuchRoom, nameOrID)
	case 1:
		return found[0], nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d rooms are called %q. Say which by its identity:", len(found), nameOrID)
	for _, r := range found {
		fmt.Fprintf(&b, "\n  %s  (%s, joined %s)", r.RoomID, r.State, r.CreatedAt)
	}
	return Room{}, errors.New(b.String())
}

// Invite admits a peer to a room. Nothing here issues a token: admission is a
// record that this peer may enter, proved later by possession of its key (D-026).
func (m *Membership) Invite(roomID, peerID string) error {
	if err := CheckUserID(peerID); err != nil {
		return fmt.Errorf("refusing to admit an identifier that names no key: %w", err)
	}
	_, err := m.db.Exec(`INSERT OR IGNORE INTO room_guests (room_id, peer_id) VALUES (?,?)`, roomID, peerID)
	return err
}

// Revoke withdraws admission to one room. It does not retract what that peer has
// already seen (§25).
func (m *Membership) Revoke(roomID, peerID string) error {
	_, err := m.db.Exec(`DELETE FROM room_guests WHERE room_id = ? AND peer_id = ?`, roomID, peerID)
	return err
}

// Guests is the users on a room's guest list: for a room whose events found it, the
// users its cached list admits (D-235, a room's one guest list decides whose events
// count), and otherwise the rows of room_guests.
func (m *Membership) Guests(roomID string) ([]string, error) {
	q := `SELECT peer_id FROM room_guests WHERE room_id = ? ORDER BY peer_id`
	if m.EventListed(roomID) {
		q = `SELECT user FROM room_guests_cache WHERE room_id = ? AND admitted = 1 ORDER BY user`
	}
	rows, err := m.db.Query(q, roomID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// EventListed reports whether a room's guest list is computed from its events,
// which is so when the room's events hold a valid founding self-invitation (D-240, a
// room's identifier is the hash of its creator and a random value). Such a list
// always holds its founder, so a room with a cached list is one and a room with none
// is not. A room joined here whose events have not arrived has none yet, and keeps
// room_guests as its list until they do.
func (m *Membership) EventListed(roomID string) bool {
	var n int
	err := m.db.QueryRow(`SELECT COUNT(*) FROM room_guests_cache WHERE room_id = ?`, roomID).Scan(&n)
	return err == nil && n > 0
}

// IsRoomMachine reports whether machine is recorded as one that joined the room.
func (m *Membership) IsRoomMachine(roomID, machine string) bool {
	var n int
	err := m.db.QueryRow(`SELECT COUNT(*) FROM room_machines WHERE room_id = ? AND machine_key = ?`, roomID, machine).Scan(&n)
	return err == nil && n > 0
}

// RecordRoomMachine records that machine, which speaks for user, has joined a room:
// a session there created or joined it, or it asked for the room and was admitted
// (D-103, a room's sync targets are the machines from which a session has joined
// it). A machine recorded once keeps its row, and its user is refreshed.
func (m *Membership) RecordRoomMachine(roomID, machine, user string) error {
	if roomID == "" || machine == "" || user == "" {
		return errors.New("a room's machine needs the room, the machine and its user")
	}
	_, err := m.db.Exec(`INSERT INTO room_machines (room_id, machine_key, user) VALUES (?,?,?)
		ON CONFLICT(room_id, machine_key) DO UPDATE SET user = excluded.user`, roomID, machine, user)
	return err
}

// ForgetColleagueRoomMachineAt deletes the record that a colleague's machine listening at addr
// holds a room's turns, once it answers that it holds only the room's structure, so that the room
// is not asked of it again. own is this machine's user, whose machines are left as they are, since
// the user's machines that hold a room's turns ask a structure holder for the room's structure
// (D-442, every non-cloud machine of a user holds the structure of the user's ordinary rooms). The
// machine is recorded again when its own request for the room's turns is admitted (D-103, a room's
// sync targets are the machines from which a session has joined it and the default machine of each
// guest).
func (m *Membership) ForgetColleagueRoomMachineAt(roomID, addr, own string) error {
	_, err := m.db.Exec(`DELETE FROM room_machines WHERE room_id = ? AND user <> ? AND machine_key IN
		(SELECT machine_key FROM machines WHERE endpoint = ? AND user <> ?)`, roomID, own, addr, own)
	return err
}

// RecordStructureMachine records that machine, a machine of user, asked this machine for a
// room's outlines, so that it holds the room's structure apart from its turns (D-442, every
// non-cloud machine of a user holds the structure of the user's ordinary rooms). It does not
// make the machine one that joined the room (RecordRoomMachine), since no session joined there.
func (m *Membership) RecordStructureMachine(roomID, machine, user string) error {
	if roomID == "" || machine == "" || user == "" {
		return errors.New("a room's structure holder needs the room, the machine and its user")
	}
	_, err := m.db.Exec(`INSERT INTO room_structure_machines (room_id, machine_key, user) VALUES (?,?,?)
		ON CONFLICT(room_id, machine_key) DO UPDATE SET user = excluded.user`, roomID, machine, user)
	return err
}

// StructureMachines lists the machines of user recorded as holding a room's structure apart
// from its turns, by key.
func (m *Membership) StructureMachines(roomID, user string) []string {
	rows, err := m.db.Query(`SELECT machine_key FROM room_structure_machines WHERE room_id = ? AND user = ?
		ORDER BY machine_key`, roomID, user)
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

// RoomMachines lists the machines recorded as having joined a room, by key.
func (m *Membership) RoomMachines(roomID string) []string {
	rows, err := m.db.Query(`SELECT machine_key FROM room_machines WHERE room_id = ? ORDER BY machine_key`, roomID)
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

// RoomMachineUsers is the users whose machines have joined a room, as RecordRoomMachine recorded
// them.
func (m *Membership) RoomMachineUsers(roomID string) []string {
	rows, err := m.db.Query(`SELECT DISTINCT user FROM room_machines WHERE room_id = ? ORDER BY user`, roomID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var u string
		if rows.Scan(&u) == nil {
			out = append(out, u)
		}
	}
	return out
}

// RecordRoom stores a room learned from an invitation. The guest did not create it
// and cannot invent its identity, so both come from the invitation.
//
// showOnly is the choice of the person on this machine, and it applies only when no
// session here has joined the room before: when the room is new here, held only for its
// structure, or kept as the default. A room a session here created or joined keeps what
// it was recorded with (D-200, each machine joins a room show-only or not, and its choice
// never changes), so the conflict clause leaves its setting alone.
func (m *Membership) RecordRoom(roomID, roomName string, showOnly bool) error {
	_, err := m.db.Exec(`
		INSERT INTO rooms (room_id, room_name, state, created_at, show_only) VALUES (?,?,'joined',?,?)
		ON CONFLICT(room_id) DO UPDATE SET
		  show_only = CASE WHEN rooms.state IN ('structure', 'kept') THEN excluded.show_only ELSE rooms.show_only END,
		  created_at = CASE WHEN rooms.state = 'structure' THEN excluded.created_at ELSE rooms.created_at END,
		  state = 'joined'`,
		roomID, roomName, time.Now().UTC().Format(time.RFC3339), boolInt(showOnly))
	return err
}

// promoteRoom records that a session here joined a room, as RecordRoom does, and, when this
// machine held the room only for its structure, makes it fetch the turns of the outlines it
// holds (D-442, every non-cloud machine of a user holds the structure of the user's ordinary
// rooms). The room's poll then counts an outline as not held (SyncState), so it asks for each
// such turn whole and takes it only when it hashes to the outline's digest (Insert), and asks
// it of the room's sync targets, among them each passkey user's machine that signed a turn the
// room holds, recorded as learnRoomMachine records one, so that the turns come from a
// colleague's machine while none of the user's machines that hold them is on (D-103, an
// address belongs to a machine and is stored in one place). A machine that signed only changes
// to the room's guest list or cutoffs is not recorded, since a machine that holds a room only
// for its structure signs cutoffs there and serves a colleague nothing (D-442). self is this
// machine's key.
func (m *Membership) promoteRoom(self, roomID, roomName string, showOnly bool) error {
	_, wasStructure := m.StructureRoomByID(roomID)
	if err := m.RecordRoom(roomID, roomName, showOnly); err != nil {
		return err
	}
	if !wasStructure {
		return nil
	}
	return m.fetchAgainstOutlines(self, roomID)
}

// keepRoom makes a room this machine holds only for its structure one it keeps as the user's
// default machine, with no session here and no choice of show-only, which the first session here to
// join it makes (D-200, each machine joins a room show-only or not, and its choice never changes;
// D-443, the user's first machine is their default machine until the user designates another). It
// then fetches the turns of the outlines it holds as promoteRoom has it, and records the user as a
// guest, so that a room whose structure has not reached it, such as one only the user's cloud
// sessions joined, admits the user's machines and cloud sessions that ask for it.
func (m *Membership) keepRoom(id *Identity, roomID string) error {
	res, err := m.db.Exec(`UPDATE rooms SET state = ? WHERE room_id = ? AND state = ?`, roomKept, roomID, roomStructure)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	if err := m.Invite(roomID, id.User); err != nil {
		return err
	}
	return m.fetchAgainstOutlines(id.PeerID, roomID)
}

// fetchAgainstOutlines records, as one of a room's machines, each passkey user's machine that
// signed a turn the room holds, as promoteRoom describes.
func (m *Membership) fetchAgainstOutlines(self, roomID string) error {
	if !roomExists(roomID) {
		return nil
	}
	s, err := OpenStore(roomID)
	if err != nil {
		return err
	}
	defer s.Close()
	signers, err := s.turnSigners(roomID)
	if err != nil {
		return err
	}
	for _, k := range signers {
		if err := m.recordTurnMachine(self, roomID, k[0], k[1]); err != nil {
			return err
		}
	}
	return nil
}

// RecordStructure records a room on the user's lists as held here for its structure,
// when this machine does not hold it already (D-442). The row makes no choice of
// show-only, which the first session here to join the room makes (D-200).
func (m *Membership) RecordStructure(roomID, roomName string) error {
	_, err := m.db.Exec(`
		INSERT INTO rooms (room_id, room_name, state, created_at) VALUES (?,?,'structure',?)
		ON CONFLICT(room_id) DO NOTHING`,
		roomID, roomName, time.Now().UTC().Format(time.RFC3339))
	return err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ShowOnlyFixedError is a request to join a room with a setting other than the one
// it was created or joined with here.
type ShowOnlyFixedError struct {
	Room Room
}

func (e *ShowOnlyFixedError) Error() string {
	if e.Room.ShowOnly {
		return fmt.Sprintf("%s was joined show-only on this machine, and that cannot change. Nothing in it is given to your agent, and it stays that way for this room.", e.Room.RoomName)
	}
	return fmt.Sprintf("%s was joined on this machine without --show-only, and that cannot change. Its conversation is given to your agent, and it stays that way for this room.", e.Room.RoomName)
}

// CheckShowOnly refuses a request for a setting other than the one a room already
// has here. A room not yet recorded has no setting to change.
//
// A room kept as the default has no setting yet, since no session here joined it.
func (m *Membership) CheckShowOnly(roomID string, want bool) error {
	if r, ok := m.RoomByID(roomID); ok && !r.kept() && r.ShowOnly != want {
		return &ShowOnlyFixedError{Room: r}
	}
	return nil
}

// RoomPeers lists where a room's other members might be. Endpoints go stale, so
// this is a set of things to try rather than a directory.
// ReserveSequence issues the next peer sequence for a room and records it HERE,
// outside the room's own database (D-029).
//
// The order is the whole point: reserve, then publish the event that uses the
// number. The reverse publishes a number with no record of it, so a crash between
// the two reissues it -- and a reissued sequence is a different event under an
// identifier a peer already holds, which D-027 quarantines and nobody can repair.
//
// It also survives losing the room. The record of what was issued lives with the
// identity, so a peer that loses a room database resumes above its high-water mark
// instead of restarting at 1 and colliding with everything it ever sent.
//
// The count belongs to the key that signs, signer. A key numbers its own events, so a
// key other than the one the count was kept for starts at 1, in the same transaction
// that records it as the count's key: a cloud session that certifies a new key keeps
// no gap behind it, which receivers would hold open, and no key ever reissues its own
// number (D-249, each key that signs in a room counts its own sequence from 1). A
// count kept before the key was recorded is the machine's own, and is taken as
// signer's.
func (m *Membership) ReserveSequence(roomID, signer string) (int64, error) {
	tx, err := m.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var issued int64
	var owner string
	if err := tx.QueryRow(`SELECT issued_sequence, issued_signer FROM rooms WHERE room_id = ?`, roomID).Scan(&issued, &owner); err != nil {
		return 0, fmt.Errorf("no record of room %s to reserve a sequence in: %w", roomID, err)
	}
	if owner != "" && owner != signer {
		issued = 0
	}
	issued++
	if _, err := tx.Exec(`UPDATE rooms SET issued_sequence = ?, issued_signer = ? WHERE room_id = ?`, issued, signer, roomID); err != nil {
		return 0, err
	}
	return issued, tx.Commit()
}

// IssuedSequence is the highest sequence this peer has ever issued in a room,
// whether or not the room still holds the events.
func (m *Membership) IssuedSequence(roomID string) int64 {
	var issued int64
	_ = m.db.QueryRow(`SELECT issued_sequence FROM rooms WHERE room_id = ?`, roomID).Scan(&issued)
	return issued
}

// IssuedSequenceFor is IssuedSequence for the key signer: 0 when the count was kept
// for another key, which signer's events never follow.
func (m *Membership) IssuedSequenceFor(roomID, signer string) int64 {
	var issued int64
	var owner string
	_ = m.db.QueryRow(`SELECT issued_sequence, issued_signer FROM rooms WHERE room_id = ?`, roomID).Scan(&issued, &owner)
	if owner != "" && owner != signer {
		return 0
	}
	return issued
}

// RoomPeers is where to reach the other members of a room.
//
// A join rather than a list of its own: a room's members are its guests, and an
// address belongs to a machine (D-103, an address belongs to a machine). Asking the question this way returns the
// identity alongside each address, which is what lets a failure be attributed and
// a peer that moves overwrite one row instead of adding another.
//
// self is excluded explicitly. You are a guest of your own rooms and are never in
// your own known-peers list, so the join would drop you anyway -- by the absence of
// a row, which is the right answer for the wrong reason and stops being right the
// moment somebody adds one.
//
// In a room whose list is room_guests, which is a room joined here whose events have not
// arrived, a guest is a user, and each machine of a guest's is a target, this user's own
// other machines included, joined on the user each machine belongs to (D-103, an address belongs to a machine; D-222,
// any two of a user's machines exchange the events of each room both have joined).
// self is this machine's own key, and the only machine left out.
//
// A room whose guest list is computed from its events has its sync targets in
// room_machines instead: the machines from which a session has joined it, and each
// guest's default machine, of users the list admits, and never another machine of a
// guest, which holds nothing of the room (D-103, a room's sync targets are the machines
// from which a session has joined it and the default machine of each guest). This user's
// default is recorded there from the user's lists (recordDefaultInRoom), and a
// colleague's when its own sync request is admitted. A machine of a user the list has expelled is not asked, so the room's
// identifier is not sent to them.
func (m *Membership) RoomPeers(roomID, self string) []string {
	q := `
		SELECT DISTINCT mc.endpoint FROM room_guests g
		JOIN machines mc ON mc.user = g.peer_id OR mc.machine_key = g.peer_id
		WHERE g.room_id = ? AND mc.machine_key <> ? AND mc.endpoint IS NOT NULL AND mc.endpoint <> ''`
	if m.EventListed(roomID) {
		q = `
		SELECT DISTINCT mc.endpoint FROM room_machines rm
		JOIN machines mc ON mc.machine_key = rm.machine_key
		JOIN room_guests_cache gc ON gc.room_id = rm.room_id AND gc.user = rm.user AND gc.admitted = 1
		WHERE rm.room_id = ? AND rm.machine_key <> ? AND mc.endpoint IS NOT NULL AND mc.endpoint <> ''`
	}
	rows, err := m.db.Query(q, roomID, self)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var e string
		if rows.Scan(&e) == nil {
			out = append(out, e)
		}
	}
	return out
}

// RoomByID resolves a room by its identity alone. FindRoom also accepts a name,
// which is right at a command line and wrong on the wire: room names collide by
// design (D-017), so a request naming one can address a room its sender did not
// mean. Anything arriving from a peer resolves here.
func (m *Membership) RoomByID(roomID string) (Room, bool) {
	if roomID == "" {
		return Room{}, false
	}
	r, err := scanRoom(m.db.QueryRow(`SELECT `+roomCols+` FROM rooms WHERE room_id = ? AND `+roomHeldForTurns, roomID))
	return r, err == nil
}

// StructureRoomByID resolves a room this machine holds only for its structure (D-442), by
// its identity alone, as RoomByID resolves a room held for its turns.
func (m *Membership) StructureRoomByID(roomID string) (Room, bool) {
	if roomID == "" {
		return Room{}, false
	}
	r, err := scanRoom(m.db.QueryRow(`SELECT `+roomCols+` FROM rooms WHERE room_id = ? AND state = ?`, roomID, roomStructure))
	return r, err == nil
}

// FindStructureRoom resolves a room this machine holds only for its structure (D-442, every
// non-cloud machine of a user holds the structure of the user's ordinary rooms) by its name or
// its identity, when exactly one such room answers to it.
func (m *Membership) FindStructureRoom(nameOrID string) (Room, bool) {
	rooms, err := m.StructureRooms()
	if err != nil {
		return Room{}, false
	}
	var found []Room
	for _, r := range rooms {
		if nameOrID != "" && (r.RoomID == nameOrID || r.RoomName == nameOrID) {
			found = append(found, r)
		}
	}
	if len(found) != 1 {
		return Room{}, false
	}
	return found[0], true
}

// holdsRoom reports whether this machine holds a room at all, for its turns or only
// for its structure.
func (m *Membership) holdsRoom(roomID string) bool {
	var n int
	err := m.db.QueryRow(`SELECT COUNT(*) FROM rooms WHERE room_id = ?`, roomID).Scan(&n)
	return err == nil && n > 0
}

// RoomForSession reports the room a session was put in, and never puts it in one.
//
// A session joins a room because somebody ran /team-create or /team-join inside it
// (D-064). It does not join one by being started while a machine-level setting
// happened to point somewhere: a room created and forgotten would otherwise be
// silently joined weeks later by a session in an unrelated repository, capturing
// and publishing without anyone doing anything. Nothing derives a room from a
// directory (D-015), so nothing else would have caught it either.
//
// A session in no room is an ordinary agent session: nothing captured,
// nothing injected, nothing shared (§12a).
func (m *Membership) RoomForSession(sessionID string) (Room, bool) {
	var roomID string
	if err := m.db.QueryRow(`SELECT room_id FROM session_rooms
		WHERE session_id = ? AND left_at IS NULL`, sessionID).Scan(&roomID); err != nil {
		return Room{}, false
	}
	return m.RoomByID(roomID)
}

// SessionBinding reports the room a session has ever been put in and whether it has
// left it. bound is false for a session that was never in a room.
func (m *Membership) SessionBinding(sessionID string) (room Room, left, bound bool) {
	var roomID string
	var leftAt sql.NullString
	if err := m.db.QueryRow(`SELECT room_id, left_at FROM session_rooms WHERE session_id = ?`,
		sessionID).Scan(&roomID, &leftAt); err != nil {
		return Room{}, false, false
	}
	room, _ = m.RoomByID(roomID)
	return room, leftAt.Valid, true
}

// LeaveSession stops a session sending its turns and receiving its colleagues', without
// foreclosing its return.
//
// What it does not do (D-071): it does not foreclose rejoining the same room, because
// §12a forbids MOVING to another room and returning to the one you were in is not a
// move, so the row is marked and not deleted; it does not touch the room's events, so
// the transcript as it accumulated stays as readable as it was a moment earlier; and it
// changes neither the room's guest list, which a guest changes by revoking (D-235, a
// room's one guest list, changed by any guest through events in the room), nor
// synchronization, which goes on for the machine's other sessions and for its copy of
// the room (D-449, a machine whose last session leaves a room keeps its turns).
func (m *Membership) LeaveSession(sessionID string) (Room, error) {
	room, ok := m.RoomForSession(sessionID)
	if !ok {
		if was, left, bound := m.SessionBinding(sessionID); bound && left {
			return Room{}, fmt.Errorf("this session already left %s", was.RoomName)
		}
		return Room{}, errors.New("this session is not in a room")
	}
	// Leaving ends a pause, so a session that rejoins sends its turns as any session that
	// joins does (D-462).
	_, err := m.db.Exec(`UPDATE session_rooms SET left_at = ?, paused_at = NULL WHERE session_id = ?`,
		time.Now().UTC().Format(time.RFC3339), sessionID)
	if err == nil {
		m.markLeft(sessionID)
	}
	return room, err
}

// BoundElsewhereError is a session being refused a second room.
//
// A typed error rather than a formatted string, because the refusal needs
// explaining and the explanation belongs where it is shown to a person, not
// inside an error value that tests compare and logs prefix with a timestamp
// (D-072). Both rooms are carried so the explanation can name them.
type BoundElsewhereError struct {
	Was    Room
	Wanted Room
}

func (e *BoundElsewhereError) Error() string {
	return fmt.Sprintf("this session has been in %s and cannot join %s", e.Was.RoomName, e.Wanted.RoomName)
}

// BindSession puts a session in a room, once and for good. §12a forbids moving it
// afterwards, because injected context cannot be withdrawn from a context window,
// so a second call for a session already bound is refused rather than obeyed.
func (m *Membership) BindSession(sessionID, roomID string) error {
	if sessionID == "" {
		return errors.New("no session to bind")
	}
	// Every room this session has EVER been in, not only the one it is in now. A
	// session that left is still barred from a different room -- otherwise leaving
	// would launder the move §12a forbids.
	var was string
	err := m.db.QueryRow(`SELECT room_id FROM session_rooms WHERE session_id = ?`, sessionID).Scan(&was)
	if err == nil {
		if was != roomID {
			prior, _ := m.RoomByID(was)
			wanted, _ := m.RoomByID(roomID)
			return &BoundElsewhereError{Was: prior, Wanted: wanted}
		}
		// Returning to the room it was in. Not a move, so permitted.
		m.markBound(sessionID)
		_, err := m.db.Exec(`UPDATE session_rooms SET left_at = NULL WHERE session_id = ?`, sessionID)
		return err
	}
	// The file comes first, so that no moment has the session bound without it (D-284).
	m.markBound(sessionID)
	_, err = m.db.Exec(`INSERT INTO session_rooms (session_id, room_id, joined_at) VALUES (?,?,?)`,
		sessionID, roomID, time.Now().UTC().Format(time.RFC3339))
	return err
}

// SessionsInRoom reports how many sessions are bound to a room, which is what
// presence is derived from rather than asserted.
func (m *Membership) SessionsInRoom(roomID string) int {
	var n int
	_ = m.db.QueryRow(`SELECT COUNT(*) FROM session_rooms WHERE room_id = ? AND left_at IS NULL`, roomID).Scan(&n)
	return n
}

// SessionIDsInRoom is the sessions bound to a room, by the identifiers they are stored
// under.
func (m *Membership) SessionIDsInRoom(roomID string) []string {
	rows, err := m.db.Query(`SELECT session_id FROM session_rooms WHERE room_id = ? AND left_at IS NULL ORDER BY session_id`, roomID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if rows.Scan(&s) == nil {
			out = append(out, s)
		}
	}
	return out
}

// IsGuest is the admission decision. Authentication established who is asking;
// this establishes whether they may (D-044, sync requests are signed).
//
// A room whose guest list is computed from its events asks that list, by user, and
// nothing else: room_guests holds no admission to it (D-235, a room's one guest list, changed by any guest through events in the room, decides whose events count) (D-045, admission is enforced).
func (m *Membership) IsGuest(roomID, peerID string) bool {
	if m.EventListed(roomID) {
		var admitted int
		err := m.db.QueryRow(`SELECT admitted FROM room_guests_cache WHERE room_id = ? AND user = ?`,
			roomID, peerID).Scan(&admitted)
		return err == nil && admitted == 1
	}
	var n int
	err := m.db.QueryRow(`SELECT COUNT(*) FROM room_guests WHERE room_id = ? AND peer_id = ?`,
		roomID, peerID).Scan(&n)
	return err == nil && n > 0
}

// GuestOfAHeldRoom reports whether user is on the guest list, as its events compute it, of a room
// this machine holds for its turns or its structure.
func (m *Membership) GuestOfAHeldRoom(user string) bool {
	var one int
	err := m.db.QueryRow(`SELECT 1 FROM room_guests_cache c JOIN rooms r ON r.room_id = c.room_id
		WHERE c.user = ? AND c.admitted = 1 LIMIT 1`, user).Scan(&one)
	return err == nil
}

// addColumnIfMissing is the whole of a column migration. CREATE TABLE IF NOT
// EXISTS ignores an existing table, so a column added to the schema above is
// absent from every database created before it and fails at first query rather
// than at open.
func addColumnIfMissing(db *sql.DB, table, column, typ string) error {
	rows, err := db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return err
	}
	defer rows.Close()
	any := false
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return err
		}
		any = true
		if n == column {
			return nil
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !any {
		return nil // no such table yet; the schema above will have made it
	}
	_, err = db.Exec("ALTER TABLE " + table + " ADD COLUMN " + column + " " + typ)
	return err
}

// dropColumnIfPresent removes a column that has stopped meaning anything. SQLite
// has supported DROP COLUMN since 3.35, and the column is unindexed and unreferenced
// here, which is the case it supports.
func dropColumnIfPresent(db *sql.DB, table, column string) error {
	rows, err := db.Query(`SELECT name FROM pragma_table_info(?)`, table)
	if err != nil {
		return err
	}
	defer rows.Close()
	found := false
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return err
		}
		if n == column {
			found = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if !found {
		return nil
	}
	_, err = db.Exec("ALTER TABLE " + table + " DROP COLUMN " + column)
	return err
}

// --- invitations that have arrived and not been accepted (D-105) ---

// Offer is a room somebody has admitted you to and told you about.
type Offer struct {
	RoomID    string
	RoomName  string
	Host      string
	Endpoint  string
	OfferedAt string
	// Enclave is the room's founding when the room is an enclave, checked to hash to RoomID
	// when it arrived (D-371).
	Enclave *EnclaveFounding
}

// RecordOffer stores an invitation delivered over the channel. Repeating one is
// ordinary rather than an error: a host that cannot tell whether the last delivery
// landed should send again, and the newest details win.
func (m *Membership) RecordOffer(o Offer) error {
	_, err := m.db.Exec(`
		INSERT INTO pending_offers (room_id, room_name, host_peer_id, endpoint, offered_at, enclave)
		VALUES (?,?,?,?,?,?)
		ON CONFLICT(room_id) DO UPDATE SET
			room_name = excluded.room_name,
			host_peer_id = excluded.host_peer_id,
			endpoint = excluded.endpoint,
			offered_at = excluded.offered_at,
			enclave = excluded.enclave`,
		o.RoomID, o.RoomName, o.Host, o.Endpoint, time.Now().UTC().Format(time.RFC3339), foundingText(o.Enclave, o.RoomID))
	return err
}

// Offers lists invitations waiting to be accepted.
func (m *Membership) Offers() []Offer {
	rows, err := m.db.Query(`SELECT room_id, room_name, host_peer_id, endpoint, offered_at, enclave
		FROM pending_offers ORDER BY offered_at`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Offer
	for rows.Next() {
		var o Offer
		var enclave string
		if rows.Scan(&o.RoomID, &o.RoomName, &o.Host, &o.Endpoint, &o.OfferedAt, &enclave) == nil {
			o.Enclave = parseFounding(enclave, o.RoomID)
			out = append(out, o)
		}
	}
	return out
}

// FindOffer resolves an offer by room name or id, so a person can accept one by
// typing the name they were shown.
func (m *Membership) FindOffer(nameOrID string) (Offer, bool) {
	var o Offer
	var enclave string
	err := m.db.QueryRow(`SELECT room_id, room_name, host_peer_id, endpoint, offered_at, enclave
		FROM pending_offers WHERE room_id = ? OR room_name = ?`, nameOrID, nameOrID).
		Scan(&o.RoomID, &o.RoomName, &o.Host, &o.Endpoint, &o.OfferedAt, &enclave)
	o.Enclave = parseFounding(enclave, o.RoomID)
	return o, err == nil
}

// foundingText is f as pending_offers keeps it, or "" for an ordinary room or a founding
// that does not found room.
func foundingText(f *EnclaveFounding, room string) string {
	if !f.founds(room) {
		return ""
	}
	raw, _ := json.Marshal(f)
	return string(raw)
}

// parseFounding reads a founding pending_offers kept, and is nil for "" or one that does not
// found room.
func parseFounding(s, room string) *EnclaveFounding {
	if s == "" {
		return nil
	}
	var f EnclaveFounding
	if json.Unmarshal([]byte(s), &f) != nil || !f.founds(room) {
		return nil
	}
	return &f
}

// DropOffer removes one once it has been accepted.
func (m *Membership) DropOffer(roomID string) error {
	_, err := m.db.Exec(`DELETE FROM pending_offers WHERE room_id = ?`, roomID)
	return err
}

// RoomsAdmitting lists the rooms a peer has been admitted to, which is what a host
// owes them an invitation for. Used to deliver whatever was waiting when a
// verification completes (D-105, an invitation is delivered to a paired guest as an offer over the paired channel).
func (m *Membership) RoomsAdmitting(peerID string) []Room {
	rows, err := m.db.Query(`
		SELECT r.room_id, r.room_name, r.state, r.created_at, r.show_only FROM rooms r
		WHERE r.room_id IN (`+admittingRooms+`) AND `+roomHeldForTurns, peerID, peerID)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []Room
	for rows.Next() {
		if r, err := scanRoom(rows); err == nil {
			out = append(out, r)
		}
	}
	return out
}

// admittingRooms selects the rooms that admit the peer given twice as parameters: a
// room whose events found it by its cached list, and any other by room_guests, as
// IsGuest decides.
const admittingRooms = `
	SELECT room_id FROM room_guests_cache WHERE user = ? AND admitted = 1
	UNION
	SELECT g.room_id FROM room_guests g WHERE g.peer_id = ?
	  AND NOT EXISTS (SELECT 1 FROM room_guests_cache c WHERE c.room_id = g.room_id)`

// WithheldFor counts the rooms a peer has been admitted to but cannot be told
// about, because the two have not verified each other (D-188). It is what turns
// "unverified" from a state into a reason.
func (m *Membership) WithheldFor(peerID string) int {
	if m.IsVerified(peerID) {
		return 0
	}
	var n int
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM rooms WHERE room_id IN (`+admittingRooms+`) AND `+roomHeldForTurns, peerID, peerID).Scan(&n); err != nil {
		return 0
	}
	return n
}

// --- the user identity's records, machines and cached guest lists ---

// copyPeerEndpointsToMachines gives every known peer with an address a machine row
// holding it, so that an address recorded before machines existed is not lost when
// its readers move there (D-103, an address belongs to a machine and is
// stored in one place). Today each peer is one machine whose key is its identifier,
// so the peer's identifier is both the machine key and the user. A machine already
// recorded is left alone, so running this on every open never overwrites an address
// written to machines itself.
func copyPeerEndpointsToMachines(db *sql.DB) error {
	_, err := db.Exec(`
		INSERT OR IGNORE INTO machines (machine_key, user, endpoint, endpoint_at)
		SELECT peer_id, peer_id, endpoint, endpoint_at FROM known_peers
		WHERE endpoint IS NOT NULL AND endpoint <> ''`)
	return err
}

// Identity record kinds, as stored in identity_records.kind.
const (
	RecordRemoval = "removal"
	RecordList    = "list"
	// RecordHosting is a hosted machine's two certificates, its operator's and the
	// operator key's of the machine (D-357, a hosted machine is marked by a certificate
	// from its operator's key).
	RecordHosting = "hosting"
	// RecordCustody is the user's passkey's word on where one of their machines runs (D-373,
	// the user's passkey attests where each of their machines runs).
	RecordCustody = "custody"
	// RecordCloudJoin is the user's passkey's word that one cloud session takes part in one room
	// (D-381, a passkey user's cloud session takes part in a room only with a record their
	// passkey signs for that session and room).
	RecordCloudJoin = "cloud-join"
	// RecordCloudTask is the user's passkey's certificate of a cloud task's key, kept with the
	// user it verified for, since the record names none (D-386, a cloud task is certified by one passkey assertion that also approves it for its first room).
	RecordCloudTask = "cloud-task"
)

// decodeExactly decodes body into v, refusing a field v does not have, so that a
// record of one kind cannot be stored as another kind whose fields it lacks.
func decodeExactly(body []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("trailing data after the record")
	}
	return nil
}

// identityRecordHash decodes body as the record kind names and returns the user
// it names and its hash, computed by the record itself. The hash is never taken
// from whoever sent the record, since a hash given for another body would hold
// the right record's key and keep it out under insert-or-ignore. A record under a
// scheme this build does not know is refused, because it hashes to zero, the
// lowest hash, which would win every tie it entered (D-238, identity records are
// signed over length-prefixed fields and carried as JSON).
func identityRecordHash(kind string, body []byte) (user string, hash [32]byte, err error) {
	var schemeErr error
	switch kind {
	case RecordRemoval:
		var r Removal
		if err = decodeExactly(body, &r); err == nil {
			_, schemeErr = r.signingBytes()
			user, hash = r.User, r.Hash()
		}
	case RecordList:
		var c ListChange
		if err = decodeExactly(body, &c); err == nil {
			_, schemeErr = c.signingBytes()
			user, hash = c.User, c.Hash()
		}
	case RecordCustody:
		var c MachineCustody
		if err = decodeExactly(body, &c); err == nil {
			_, schemeErr = c.signingBytes()
			user, hash = c.User, c.Hash()
		}
	case RecordCloudJoin:
		var j CloudJoin
		if err = decodeExactly(body, &j); err == nil {
			_, schemeErr = j.signingBytes()
			user, hash = j.User, j.Hash()
		}
	case RecordCloudTask:
		var k storedTask
		if err = decodeExactly(body, &k); err == nil {
			_, schemeErr = k.Task.signingBytes()
			user, hash = k.User, k.Task.Hash()
		}
	case RecordHosting:
		var h Hosting
		if err = decodeExactly(body, &h); err == nil {
			if _, schemeErr = h.Operator.signingBytes(); schemeErr == nil {
				_, schemeErr = h.Machine.signingBytes()
			}
			user, hash = h.Machine.User, h.Hash()
		}
	default:
		return "", [32]byte{}, fmt.Errorf("%q is not a kind of identity record", kind)
	}
	if err != nil {
		return "", [32]byte{}, fmt.Errorf("not a %s record: %w", kind, err)
	}
	if schemeErr != nil {
		return "", [32]byte{}, schemeErr
	}
	return user, hash, nil
}

// PutIdentityRecord stores one identity record of user under the hash the record
// itself gives, reporting the hash and whether the record was new. A record already
// held under its hash is left as it was, since a hash names one set of signed fields
// whoever sends it (D-238, identity records are signed over length-prefixed fields
// and carried as JSON). A body that does not decode as kind, or that names another
// user, is refused. Signatures are not checked here: whether a record is valid
// depends on the user's other records, which Resolve decides.
func (m *Membership) PutIdentityRecord(kind, user string, body []byte) (hash [32]byte, isNew bool, err error) {
	named, hash, err := identityRecordHash(kind, body)
	if err != nil {
		return [32]byte{}, false, err
	}
	// A custody record signed with its user left empty is its user's when its user's passkey made
	// its assertion, which Resolve checks (D-373, the user's passkey attests where each of their
	// machines runs).
	if user == "" || (named != user && !(kind == RecordCustody && named == "")) {
		return [32]byte{}, false, errors.New("the identity record names a user other than the one it is stored for")
	}
	res, err := m.db.Exec(`INSERT OR IGNORE INTO identity_records (hash, user, kind, body, received_at)
		VALUES (?,?,?,?,?)`,
		hex.EncodeToString(hash[:]), user, kind, string(body), time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return [32]byte{}, false, err
	}
	n, err := res.RowsAffected()
	return hash, n == 1, err
}

// IdentityRecordByHash is one stored record as it arrived, for a machine that
// asks for a record by its hash. Unlike IdentityRecords it returns any kind,
// a task's records among them, which a RecordSet has no place for.
func (m *Membership) IdentityRecordByHash(hash [32]byte) (kind string, body []byte, ok bool, err error) {
	var b string
	err = m.db.QueryRow(`SELECT kind, body FROM identity_records WHERE hash = ?`,
		hex.EncodeToString(hash[:])).Scan(&kind, &b)
	if err == sql.ErrNoRows {
		return "", nil, false, nil
	}
	if err != nil {
		return "", nil, false, err
	}
	return kind, []byte(b), true, nil
}

// IdentityRecords decodes every record held for user into the forms Resolve and
// MergeListChanges take. A row whose body does not decode is left out rather than
// failing the rest, because storage never decides validity and one bad record must
// not hide a user's good ones. A task's certificates and join records are kept in the
// table and not returned here, since a RecordSet has no place for them.
func (m *Membership) IdentityRecords(user string) (RecordSet, []ListChange, error) {
	var rs RecordSet
	var changes []ListChange
	rows, err := m.db.Query(`SELECT kind, body FROM identity_records WHERE user = ? ORDER BY hash`, user)
	if err != nil {
		return rs, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind, body string
		if err := rows.Scan(&kind, &body); err != nil {
			return rs, nil, err
		}
		raw := []byte(body)
		switch kind {
		case RecordCustody:
			var c MachineCustody
			if json.Unmarshal(raw, &c) == nil {
				rs.Custody = append(rs.Custody, c)
			}
		case RecordRemoval:
			var r Removal
			if json.Unmarshal(raw, &r) == nil {
				rs.Removals = append(rs.Removals, r)
			}
		case RecordList:
			var c ListChange
			if json.Unmarshal(raw, &c) == nil {
				changes = append(changes, c)
			}
		}
	}
	return rs, changes, rows.Err()
}

// IdentityUsers lists every user this machine holds an identity record for.
func (m *Membership) IdentityUsers() ([]string, error) {
	rows, err := m.db.Query(`SELECT DISTINCT user FROM identity_records ORDER BY user`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// KnownMachine is one machine of a user, with where it was last known to listen.
type KnownMachine struct {
	MachineKey string `json:"machineKey"`
	User       string `json:"user"`
	Name       string `json:"name,omitempty"`
	Endpoint   string `json:"endpoint,omitempty"`
	EndpointAt string `json:"endpointAt,omitempty"`
}

// SetMachineEndpoint records where one machine of user was last known to listen,
// recording the machine if it is new. A machine belongs to one user for good, since
// its key is what its user's certificate names, so an address offered for it under
// another user is refused rather than moving the machine.
func (m *Membership) SetMachineEndpoint(machineKey, user, endpoint string) error {
	if machineKey == "" || user == "" {
		return errors.New("a machine's address needs the machine and its user")
	}
	if endpoint == "" {
		return nil
	}
	res, err := m.db.Exec(`
		INSERT INTO machines (machine_key, user, endpoint, endpoint_at) VALUES (?,?,?,?)
		ON CONFLICT(machine_key) DO UPDATE SET endpoint = excluded.endpoint, endpoint_at = excluded.endpoint_at
		WHERE machines.user = excluded.user`,
		machineKey, user, endpoint, time.Now().UTC().Format(time.RFC3339))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("machine %.24s is recorded for another user", machineKey)
	}
	return nil
}

// MachineEndpoint is the address recorded for one machine and when it was
// recorded, or empty strings when there is none.
func (m *Membership) MachineEndpoint(machineKey string) (endpoint, at string) {
	var e, a sql.NullString
	if err := m.db.QueryRow(`SELECT endpoint, endpoint_at FROM machines WHERE machine_key = ?`,
		machineKey).Scan(&e, &a); err != nil {
		return "", ""
	}
	return e.String, a.String
}

// UserMachines lists the machines recorded for user, by key.
func (m *Membership) UserMachines(user string) ([]KnownMachine, error) {
	rows, err := m.db.Query(`SELECT machine_key, user, COALESCE(name,''), COALESCE(endpoint,''), COALESCE(endpoint_at,'')
		FROM machines WHERE user = ? ORDER BY machine_key`, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []KnownMachine
	for rows.Next() {
		var k KnownMachine
		if err := rows.Scan(&k.MachineKey, &k.User, &k.Name, &k.Endpoint, &k.EndpointAt); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// CacheGuestList replaces the cached guest list of g's room with g, in one
// transaction so that a reader never sees half of one list and half of another. Only
// who is admitted and the cutoffs are kept: the changes and discarded events are for
// the view, which computes them from the room's events. The cache is never
// authoritative and is rebuilt from the room's events whenever they change.
func (m *Membership) CacheGuestList(g *GuestList) error {
	if g == nil || g.Room == "" {
		return errors.New("a guest list to cache names no room")
	}
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, stmt := range []string{
		`DELETE FROM room_guests_cache WHERE room_id = ?`,
		`DELETE FROM room_guest_cutoffs WHERE room_id = ?`,
		`DELETE FROM room_vouches WHERE room_id = ?`,
	} {
		if _, err := tx.Exec(stmt, g.Room); err != nil {
			return err
		}
	}
	for user, admitted := range g.Admitted {
		if _, err := tx.Exec(`INSERT INTO room_guests_cache (room_id, user, admitted) VALUES (?,?,?)`,
			g.Room, user, boolInt(admitted)); err != nil {
			return err
		}
	}
	// A room's identifier fixes whether it is an enclave and which operators it allows, so a
	// room once known as an enclave stays one, though its events here hold no founding yet, as
	// on a machine the enclave refuses (D-374).
	if g.Enclave {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO enclave_rooms (room_id, custodians) VALUES (?, ?)`, g.Room, strings.Join(g.Custodians, " ")); err != nil {
			return err
		}
	}
	for user, machines := range g.Cutoffs {
		for machine, seq := range machines {
			if _, err := tx.Exec(`INSERT INTO room_guest_cutoffs (room_id, user, machine_key, sequence) VALUES (?,?,?,?)`,
				g.Room, user, machine, seq); err != nil {
				return err
			}
		}
	}
	letIn := map[[2]string]bool{}
	for _, c := range g.Changes {
		if c.Kind == GuestInvite && c.Author != c.Subject {
			letIn[[2]string{c.Author, c.Subject}] = true
		}
	}
	for i, v := range g.Vouches {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO room_vouches (room_id, voucher, subject, name, let_in, machine_key, sequence, position)
			VALUES (?,?,?,?,?,?,?,?)`,
			g.Room, v.Author, v.Subject, v.Name, boolInt(letIn[[2]string{v.Author, v.Subject}]), v.Machine, v.Sequence, i); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// CacheCutoffs replaces the cached cutoffs of room with cs, in one transaction so that a reader
// never sees half of one set and half of another.
func (m *Membership) CacheCutoffs(room string, cs []heldCutoff) error {
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM machine_cutoffs WHERE room_id = ?`, room); err != nil {
		return err
	}
	for _, c := range cs {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO machine_cutoffs (room_id, user, machine_key, notice, last, poster, poster_sequence)
			VALUES (?,?,?,?,?,?,?)`, room, c.User, c.Machine, hex.EncodeToString(c.Notice[:]), c.Last, c.Poster, c.PosterSeq); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// cutoffsOf is every cached cutoff of user's keys, in every room.
func (m *Membership) cutoffsOf(user string) []RoomCutoff {
	rows, err := m.db.Query(`SELECT room_id, machine_key, notice, last, poster, poster_sequence FROM machine_cutoffs
		WHERE user = ? ORDER BY room_id, poster, poster_sequence`, user)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []RoomCutoff
	for rows.Next() {
		var c RoomCutoff
		var notice string
		if err := rows.Scan(&c.Room, &c.Machine, &notice, &c.Last, &c.Poster, &c.PosterSeq); err != nil {
			return out
		}
		if b, err := hex.DecodeString(notice); err == nil && len(b) == 32 {
			copy(c.Notice[:], b)
			out = append(out, c)
		}
	}
	return out
}

// keepChosenCutoffs records the cutoffs the user chose on this machine's removal page for the
// notice whose hash is notice, before the notice is kept.
func (m *Membership) keepChosenCutoffs(notice [32]byte, chosen map[string]int64) error {
	tx, err := m.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for room, last := range chosen {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO chosen_cutoffs (notice, room_id, last) VALUES (?,?,?)`,
			hex.EncodeToString(notice[:]), room, last); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// chosenCutoff is the cutoff the user chose in room for the notice whose hash is notice, on this
// machine's removal page.
func (m *Membership) chosenCutoff(notice [32]byte, room string) (int64, bool) {
	var last int64
	err := m.db.QueryRow(`SELECT last FROM chosen_cutoffs WHERE notice = ? AND room_id = ?`,
		hex.EncodeToString(notice[:]), room).Scan(&last)
	return last, err == nil
}

// IsEnclave reports whether room's founding made it an enclave, as the room's events or an
// offer of it showed (D-374).
func (m *Membership) IsEnclave(room string) bool {
	var n int
	_ = m.db.QueryRow(`SELECT COUNT(*) FROM enclave_rooms WHERE room_id = ?`, room).Scan(&n)
	return n > 0
}

// RecordEnclaveFounding records room as an enclave when f, the founding an offer of it carried,
// founds it, so that a machine joining an enclave knows it is one before any of its guest events
// arrive, and a machine the enclave does not admit, which never receives them, asks for none of
// it and says in its view why (D-374). The founding fixes the type and the list of custodians by
// the room's identifier, so the room's guest events, once cached, say the same. A nil f, or one
// that does not found room, records nothing.
func (m *Membership) RecordEnclaveFounding(room string, f *EnclaveFounding) error {
	if !f.founds(room) {
		return nil
	}
	_, err := m.db.Exec(`INSERT OR IGNORE INTO enclave_rooms (room_id, custodians) VALUES (?, ?)`, room, strings.Join(f.Custodians, " "))
	return err
}

// EnclaveCustodians is the domains whose operators may hold the machines of the enclave room, as
// its founding names them (D-374).
func (m *Membership) EnclaveCustodians(room string) []string {
	var s string
	_ = m.db.QueryRow(`SELECT custodians FROM enclave_rooms WHERE room_id = ?`, room).Scan(&s)
	return strings.Fields(s)
}

// CachedGuestList is the cached guest list of room, or nil when none is cached,
// which a caller answers by computing the list from the room's events. A revoked
// user whose cutoffs are all 0 has no cutoff rows and comes back with no entry in
// Cutoffs, which Counts reads the same way as an empty one.
func (m *Membership) CachedGuestList(room string) (*GuestList, error) {
	g := &GuestList{Room: room, Admitted: map[string]bool{}, Cutoffs: map[string]map[string]int64{}}
	rows, err := m.db.Query(`SELECT user, admitted FROM room_guests_cache WHERE room_id = ?`, room)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var user string
		var admitted int
		if err := rows.Scan(&user, &admitted); err != nil {
			rows.Close()
			return nil, err
		}
		g.Admitted[user] = admitted != 0
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows, err = m.db.Query(`SELECT user, machine_key, sequence FROM room_guest_cutoffs WHERE room_id = ?`, room)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var user, machine string
		var seq int64
		if err := rows.Scan(&user, &machine, &seq); err != nil {
			return nil, err
		}
		if g.Cutoffs[user] == nil {
			g.Cutoffs[user] = map[string]int64{}
		}
		g.Cutoffs[user][machine] = seq
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(g.Admitted) == 0 && len(g.Cutoffs) == 0 {
		return nil, nil
	}
	g.Enclave = m.IsEnclave(room)
	g.Custodians = m.EnclaveCustodians(room)
	return g, nil
}

// execInTx runs statements as one transaction, rolled back if any of them fails.
func execInTx(db *sql.DB, statements string) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	if _, err := tx.Exec(statements); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}
