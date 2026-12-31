package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Event is the immutable append-only unit defined in spec §7. Once written it
// is never mutated; peers relay it verbatim (§13).
// An Event carries no identifier: every machine works out an event's identifier from its room,
// its signer and its sequence (Event.ID).
type Event struct {
	PeerID          string `json:"peerId"`
	PeerSequence    int64  `json:"peerSequence"`
	RoomID          string `json:"roomId"`
	Timestamp       string `json:"timestamp"`
	UserID          string `json:"userId"`
	UserDisplayName string `json:"userDisplayName"`
	MachineID       string `json:"machineId"`
	// OriginSessionID names the agent session a turn came from. It is opaque:
	// its host-specific format is a fact about the adapter
	// that captured it, not about this record.
	OriginSessionID string          `json:"originSessionId"`
	EventType       string          `json:"eventType"`
	Content         string          `json:"content"`
	Metadata        json.RawMessage `json:"metadata,omitempty"`
	// Signature is made by the key Signer names over signingBytes, and is what
	// distinguishes a relayed event from one the relayer composed (§13).
	Signature string `json:"signature,omitempty"`
	// SigVersion names the format Signature was made under, which is always 5 for an
	// event this build takes (D-441, an event is signed over a digest of its text and
	// metadata). It is deliberately NOT covered by the signature: an attacker who
	// alters it only causes verification to fail, since this build reads no other
	// format (D-058, a released signature scheme is current while its records are read).
	SigVersion int `json:"sigVersion,omitempty"`
	// Signer is the key that signed the event, a signed field. A machine signs for its
	// user, and names the user as the event's peer and its own key here, so that it can
	// be told apart from the user's other machines (D-239, an event a machine signs for
	// its user names the user and the signing key as signed fields).
	Signer string `json:"signer,omitempty"`
	// RemovalsSeen is the hashes, in hex and sorted, of the removal notices the signing machine has
	// seen for its user, a signed field (D-239, an event a machine signs for its user names the
	// user, the signing key and the removals seen), and a receiver that lacks one withholds the
	// event from the assistant until it has fetched it (D-221, an event whose removal notices the
	// receiver lacks is withheld from the assistant until fetched).
	RemovalsSeen []string `json:"removalsSeen,omitempty"`
	// Outline says the event is held or sent without its text and metadata, with Digest in their
	// place, and verifies over the same bytes as the whole event (D-441, an event is signed over a
	// digest of its text and metadata, so that its outline verifies without them).
	Outline bool `json:"outline,omitempty"`
	// Digest is the SHA-256, in hex, of the text and metadata as length-prefixed fields: what an
	// outline carries, and what a store records for every event it holds.
	Digest string `json:"digest,omitempty"`
	// Chain ties Signer to the user PeerID names, and is not signed: it is the
	// certificates' own signatures that make it true, so an event can be checked
	// wherever it arrives, relayed or fetched again after a lost database (D-239, an event a machine signs for its user names the signing key).
	Chain *Chain `json:"chain,omitempty"`
}

const (
	EventUserPrompt       = "USER_PROMPT"
	EventAssistantMessage = "ASSISTANT_MESSAGE"
	// EventUserImage carries images that a host showed after the prompt they belong to was
	// published. It names the prompt's event, and is no turn of the room (D-214).
	EventUserImage = "USER_IMAGE"
	// EventSessionLeft records that one session of its writer's left the room. It changes nobody's
	// place on the guest list, is no turn and is never given to an assistant among colleagues' turns:
	// each colleague's page shows it as a line of the room, and each colleague's session is told of
	// it once (D-521, a session leaving its room is recorded in the room for every colleague).
	EventSessionLeft = "SESSION_LEFT"
)

type Store struct {
	db *sql.DB
	// imageDir holds the room's pasted images as files named by their hash (D-213). It is
	// fixed when the store opens, since the state directory is resolved from the environment.
	imageDir string
	// id is the identifier the database made when it was made, which a database made
	// again in its place does not share (D-320).
	id string
}

// storeIdentitySchema holds the identifier a room database makes for itself when it is
// made, or when it is first opened by a program that has the table, so that a record
// kept elsewhere of a row in it can tell this database from one made again in its place.
const storeIdentitySchema = `
CREATE TABLE IF NOT EXISTS store_identity (id TEXT NOT NULL);
INSERT INTO store_identity (id) SELECT lower(hex(randomblob(16))) WHERE NOT EXISTS (SELECT 1 FROM store_identity);`

const schema = `
CREATE TABLE IF NOT EXISTS events (
  rowid_alias       INTEGER PRIMARY KEY AUTOINCREMENT,
  -- The event's identifier, which Insert works out from the room, the signer and the
  -- sequence and never takes from a sender (D-463, an event's identifier is worked out
  -- from its room, its signer and its sequence).
  event_id          TEXT NOT NULL UNIQUE,
  peer_id           TEXT NOT NULL,
  peer_sequence     INTEGER NOT NULL,
  room_id           TEXT NOT NULL,
  timestamp         TEXT NOT NULL,
  user_id           TEXT,
  user_display_name TEXT,
  machine_id        TEXT,
  origin_session_id TEXT,
  event_type        TEXT NOT NULL,
  -- The event's text and metadata, both NULL in a row that holds the event's outline
  -- alone, which digest still lets the signature be checked against (D-441, an event is
  -- signed over a digest of its text and metadata, so that its outline verifies without
  -- them).
  content           TEXT,
  metadata          TEXT,
  -- The SHA-256, in hex, of the text and metadata as length-prefixed fields, which the
  -- signature covers in their place. Every event is signed under format 5, so the store
  -- records no format.
  digest            TEXT NOT NULL,
  signature         TEXT NOT NULL,
  -- The key that signed the event: a machine signs for its user, and names the user as
  -- peer_id and its own key here (D-239, an event a machine signs for its user names the
  -- signing key).
  signer            TEXT NOT NULL,
  -- The chain that ties an event's signer to its user, as JSON, and the hex hashes of
  -- the removals the signer had seen, as a JSON array (D-239, an event a machine signs
  -- for its user names the signing key).
  chain             TEXT,
  removals_seen     TEXT,
  -- The bytes of the event's text, metadata and certificate chain, which a turn counts for
  -- against a retention (D-364, a daemon keeps of each room only the newest history its
  -- operator's configuration file allows).
  size              INTEGER NOT NULL,
  -- An event is identified by its signer, room and sequence, since each machine of a
  -- user numbers its own events (D-239, an event a machine signs for its user names the signing key; D-027, a sequence conflict is quarantined).
  UNIQUE(signer, peer_sequence)
);
CREATE INDEX IF NOT EXISTS idx_events_room ON events(room_id, rowid_alias);
CREATE INDEX IF NOT EXISTS idx_events_signer ON events(signer, peer_sequence);
-- A poll asks what each signer has issued in a room after a sequence, and what this
-- machine holds of each signer's run. Both are read through this index, so neither
-- reads the content of every event the room holds or sorts the room's history on every
-- poll.
CREATE INDEX IF NOT EXISTS idx_events_room_signer ON events(room_id, signer, peer_sequence);
-- A retention reads a room's turns from the newest back, with their sizes, and the last
-- event of each signer at or before a time, through these, so that neither reads the
-- content of the room's history (D-364).
CREATE INDEX IF NOT EXISTS idx_events_room_time ON events(room_id, timestamp, event_type, size);
CREATE INDEX IF NOT EXISTS idx_events_room_signer_time ON events(room_id, signer, timestamp, peer_sequence);

-- For each signer of a room, the highest sequence up to which the room holds every
-- one of the signer's events with its text, as the last poll found it. A poll reads the
-- signer's events from there, so that its cost is that of what arrived since and not of
-- the room's history. A store made before this table gains it when it opens, empty, and
-- the first poll fills it.
CREATE TABLE IF NOT EXISTS held_runs (
  room_id TEXT NOT NULL,
  signer  TEXT NOT NULL,
  through INTEGER NOT NULL,
  PRIMARY KEY (room_id, signer)
);

-- held_runs for a room held only for its structure, where a row that holds an event's
-- outline counts as held (D-442, every non-cloud machine of a user holds the structure of
-- the user's ordinary rooms). It is kept apart so that a room a session here joins, which
-- then asks for those events whole, starts from runs that never counted an outline, whatever
-- a poll for outlines still running writes here.
CREATE TABLE IF NOT EXISTS held_outline_runs (
  room_id TEXT NOT NULL,
  signer  TEXT NOT NULL,
  through INTEGER NOT NULL,
  PRIMARY KEY (room_id, signer)
);

-- For each machine that polled the room, the sequence of each signer up to which its
-- last poll said it held the signer's events, kept on a hosted machine, which
-- judges from it whether any machine lacks an event it holds (D-351, a hosted machine
-- keeps a file that says whether any machine lacks what it holds), and on any machine for
-- the user's default machine, whose poll says when a room this machine kept as the default
-- is held there (D-443, the user's first machine is their default machine until the user
-- designates another). A row whose signer
-- is empty says that the machine polled, which a poll that holds nothing shows by no
-- other row. A store made before this table gains it when it opens, empty. outlines is 1
-- for a machine that asked for the room's outlines, which is owed only the room's structure:
-- its changes to the guest list and its cutoffs (D-442, every non-cloud machine of a user
-- holds the structure of the user's ordinary rooms).
CREATE TABLE IF NOT EXISTS polled_held (
  room_id  TEXT NOT NULL,
  machine  TEXT NOT NULL,
  user     TEXT NOT NULL,
  signer   TEXT NOT NULL,
  through  INTEGER NOT NULL,
  outlines INTEGER NOT NULL DEFAULT 0,
  PRIMARY KEY (room_id, machine, signer)
);

-- Events that could not be stored because their signer and sequence were already
-- held by a DIFFERENT event. Quarantined rather than dropped: discarding one
-- destroys the evidence needed to tell lost state from a second event signed with
-- the machine's key (D-027, a sequence conflict is quarantined). The event held at
-- the slot is the row of events with the same signer and sequence.
CREATE TABLE IF NOT EXISTS event_conflicts (
  id                INTEGER PRIMARY KEY AUTOINCREMENT,
  detected_at       TEXT NOT NULL,
  room_id           TEXT NOT NULL,
  peer_id           TEXT NOT NULL,
  peer_sequence     INTEGER NOT NULL,
  incoming          TEXT NOT NULL,
  -- The key whose sequence collided (D-239, an event a machine signs for its user names the signing key).
  signer            TEXT NOT NULL
);

-- §19 delivery state, derived from evidence rather than recorded as intent.
--
-- A set rather than a watermark: delivery is confirmed per injection by
-- observing it in the transcript, so a lost injection leaves a hole that a
-- contiguous watermark could not represent. Can be compacted to a watermark
-- plus exceptions if the row count ever matters.
CREATE TABLE IF NOT EXISTS session_delivered (
  origin_session_id TEXT NOT NULL,
  event_id          TEXT NOT NULL,
  PRIMARY KEY (origin_session_id, event_id)
);

-- Injections offered to a session but not yet observed in its transcript.
-- content_hash is the sha256 of the exact block written to the hook's stdout;
-- Claude Code records that same text as a hook_success attachment, which is what
-- makes confirmation possible.
CREATE TABLE IF NOT EXISTS pending_injection (
  prompt_id         TEXT PRIMARY KEY,
  origin_session_id TEXT NOT NULL,
  event_ids         TEXT NOT NULL,
  content_hash      TEXT NOT NULL,
  created_at        TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_pending_session ON pending_injection(origin_session_id);

-- Where each session's last stop finished reading its transcript (D-318): the path, the byte
-- after the last complete line read, and the sha256 of the bytes before that byte. The next
-- stop reads from there.
CREATE TABLE IF NOT EXISTS transcript_cursor (
  origin_session_id TEXT PRIMARY KEY,
  path              TEXT NOT NULL,
  end_offset        INTEGER NOT NULL,
  tail_sha256       TEXT NOT NULL
);

-- Where each pasted image a room's events name stands on this machine (D-213). The event
-- names the image and its hash; this is whether the bytes are here yet. state is 'have' when
-- the file is stored and 'wanted' while it is still to be fetched from a peer.
CREATE TABLE IF NOT EXISTS images (
  sha256     TEXT PRIMARY KEY,
  media_type TEXT NOT NULL,
  size       INTEGER NOT NULL,
  state      TEXT NOT NULL,
  attempts   INTEGER NOT NULL DEFAULT 0,
  next_try   TEXT NOT NULL DEFAULT ''
);

-- The events that name each image, so that a request for an image finds the turns that name it
-- without reading the room's history. An event is keyed by its signer and sequence, which
-- identify it and never change (D-239, an event a machine signs for its user names the signing
-- key). A row is written in the transaction that stores its event, and deleted with it.
CREATE TABLE IF NOT EXISTS image_names (
  sha256        TEXT NOT NULL,
  signer        TEXT NOT NULL,
  peer_sequence INTEGER NOT NULL,
  PRIMARY KEY (sha256, signer, peer_sequence)
);
`

// roomExists reports whether a room already has a local replica.
func roomExists(room string) bool {
	_, err := os.Stat(filepath.Join(homeDir(), "rooms", room+".db"))
	return err == nil
}

func OpenStore(room string) (*Store, error) {
	dir := filepath.Join(homeDir(), "rooms")
	if err := ensureRoomsDir(); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, room+".db")
	// WAL keeps the UI's reads from blocking hook writes.
	if err := refuseEarlierStore(path); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"+sqliteCachePragma+sqliteWriteLock)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		return nil, fmt.Errorf("init schema: %w", err)
	}
	if _, err := db.Exec(refusalSchema); err != nil {
		return nil, fmt.Errorf("init refusals: %w", err)
	}
	if _, err := db.Exec(retentionSchema); err != nil {
		return nil, fmt.Errorf("init retention: %w", err)
	}
	if err := addColumnIfMissing(db, "polled_held", "outlines", "INTEGER NOT NULL DEFAULT 0"); err != nil {
		return nil, fmt.Errorf("init what polls held: %w", err)
	}
	if _, err := db.Exec(storeIdentitySchema); err != nil {
		return nil, fmt.Errorf("init the database's identifier: %w", err)
	}
	var id string
	if err := db.QueryRow(`SELECT id FROM store_identity LIMIT 1`).Scan(&id); err != nil {
		return nil, fmt.Errorf("read the database's identifier: %w", err)
	}
	return &Store{db: db, imageDir: filepath.Join(dir, room+".images"), id: id}, nil
}

func (s *Store) Close() error { return s.db.Close() }

// sqliteCachePragma sets the page cache of each connection to a room store or the
// membership store at 256KiB, against SQLite's 2MB. The allocator under SQLite keeps
// what a connection's cache has held until the connection closes, and a daemon keeps
// its connections open, so each one holds its whole cache from the first time a scan
// fills it for as long as the daemon runs, which is most of an idle daemon's memory on a
// store of a few days of turns.
const sqliteCachePragma = "&_pragma=cache_size(-256)"

// sqliteWriteLock makes every transaction begun with Begin on a room store or the
// membership store take the write lock when it begins (BEGIN IMMEDIATE), so that it
// waits out busy_timeout for another connection's write. A transaction begun deferred
// takes the lock at its first write, and in WAL mode SQLite fails that step with
// SQLITE_BUSY at once, without waiting, when another connection has written since the
// transaction's first read. Each of these transactions reads before it writes, and a
// prompt hook's write lost that way lost the prompt. A transaction begun read-only
// begins deferred.
const sqliteWriteLock = "&_txlock=immediate"

// ErrEarlierRoomStore is a room database whose events table an earlier build made, which holds
// events under a format this build does not read (D-441, an event is signed over a digest of its
// text and metadata, and format 5 is the only format a machine signs or reads). No such database is
// migrated, since its events cannot be signed again, so the store is refused and left as it is, an
// exception to D-127 (a change to a stored table is applied to existing stores when they open).
var ErrEarlierRoomStore = errors.New("this room's database was written by an earlier build of cogmer, whose events this cogmer does not read; it has been left untouched")

// refuseEarlierStore returns ErrEarlierRoomStore for a database whose events table lacks the
// digest column every store of this build has. It reads the file through a connection of its
// own that cannot write, before the store's connection, whose settings and schema would change
// the file, is opened.
func refuseEarlierStore(path string) error {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro&_pragma=busy_timeout(5000)")
	if err != nil {
		return err
	}
	defer db.Close()
	var tables, digest int
	if err := db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type = 'table' AND name = 'events'`).Scan(&tables); err != nil {
		return fmt.Errorf("read schema: %w", err)
	}
	if tables == 0 {
		return nil
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('events') WHERE name = 'digest'`).Scan(&digest); err != nil {
		return fmt.Errorf("read schema: %w", err)
	}
	if digest == 0 {
		return ErrEarlierRoomStore
	}
	return nil
}

// nextSequence returns this peer's next monotonic sequence number (§8).
// HighestSequence is the highest sequence this room holds from a peer. It is NOT
// where the next one comes from: a room that has lost its database reports 0 while
// the peer has issued hundreds, which is precisely the condition worth detecting
// rather than papering over (D-029).
//
// It is asked by signer, since a sequence is the signing machine's own (D-239, an event a machine
// signs for its user names the signing key).
func (s *Store) HighestSequence(signer string) (int64, error) {
	var seq sql.NullInt64
	err := s.db.QueryRow(`SELECT MAX(peer_sequence) FROM events WHERE signer = ?`, signer).Scan(&seq)
	if err != nil {
		return 0, err
	}
	return seq.Int64, nil
}

// Append durably commits a locally generated event before it is considered
// published (§23).
// The sequence is passed in rather than derived here, because deriving it from
// this database is exactly what breaks when this database is lost. It is reserved
// outside the room first -- see Membership.ReserveSequence and D-029.
func (s *Store) Append(seq int64, id *Identity, room, sessionID, eventType, content string, meta map[string]any) (*Event, error) {
	return s.AppendAs(seq, id, nil, room, sessionID, eventType, content, meta)
}

// AppendAs is Append with the removals this machine has seen: the event names the
// user as its peer and is signed for the user with those removals (D-239, an event a
// machine signs for its user names the signing key). An identity with no key or no
// user, as a simulated colleague's, leaves the event unsigned.
func (s *Store) AppendAs(seq int64, id *Identity, removalsSeen []string, room, sessionID, eventType, content string, meta map[string]any) (*Event, error) {
	var rawMeta json.RawMessage
	if meta != nil {
		if b, err := json.Marshal(meta); err == nil {
			rawMeta = b
		}
	}
	ev := &Event{
		PeerID:       id.Peer(),
		PeerSequence: seq,
		RoomID:       room,
		Timestamp:    time.Now().UTC().Format(time.RFC3339Nano),
		UserID:       id.UserID,
		// A name the user did not choose is never written into an event, which nothing can
		// change once it is signed (D-097, a pairing string carries a chosen name and never a guessed one).
		UserDisplayName: chosenName(id),
		MachineID:       id.MachineID,
		OriginSessionID: sessionID,
		EventType:       eventType,
		Content:         content,
		Metadata:        rawMeta,
	}
	if id.private != nil && id.HasUser() {
		ev.SignForUser(id.private, *id.Chain, removalsSeen)
	}
	res, err := s.Insert(ev)
	if err != nil {
		return nil, err
	}
	if res == InsertConflict {
		// Locally generated sequences come from MAX()+1, so this means the local
		// store is inconsistent rather than that a peer misbehaved.
		return nil, fmt.Errorf("local sequence %d for signer %s is already held by another event", ev.PeerSequence, ev.signerKey())
	}
	return ev, nil
}

// InsertResult distinguishes the three things that can happen on receipt. The
// middle and last cases look identical to a bare INSERT OR IGNORE, which is why
// this is not one.
type InsertResult int

const (
	// InsertStored: a new event was written.
	InsertStored InsertResult = iota
	// InsertDuplicate: the same event was already held. Ordinary redelivery --
	// this is what makes anti-entropy (§10) and transitive relay (§13) safe.
	InsertDuplicate
	// InsertConflict: this peer and sequence are already held by a DIFFERENT
	// event. Not a duplicate. Either the sending peer lost its state and
	// restarted its counter, or an event was forged.
	InsertConflict
)

func (r InsertResult) String() string {
	switch r {
	case InsertStored:
		return "stored"
	case InsertDuplicate:
		return "duplicate"
	default:
		return "conflict"
	}
}

// Insert stores an event, distinguishing redelivery from conflict.
//
// §8 makes (peerId, peerSequence) an event's identity, and §9 builds anti-entropy
// on the highest contiguous sequence per peer. Both assume a counter only moves
// forward. A peer that loses its room database restarts at 1 while others still
// hold higher numbers under its identifier, so everything it publishes afterwards
// collides.
//
// Absorbing that as a duplicate is silently wrong and unrecoverable: the sender
// believes it shared, the receiver never sees it, and anti-entropy cannot repair
// it because the sender's highest sequence is now BELOW what the receiver reports
// holding. So a conflict is quarantined and reported instead -- keeping the
// rejected event, because discarding it destroys the evidence that distinguishes
// lost state from forgery.
//
// A whole event that arrives for a row holding only its outline fills the row with its text and
// metadata when they hash to the outline's digest, and is reported as stored, since its text is
// new here. One whose text hashes to another digest differs in a signed field, so it is a
// conflict (D-441, an event is signed over a digest of its text and metadata, so that its outline
// verifies without them).
func (s *Store) Insert(ev *Event) (InsertResult, error) {
	digest, err := ev.digest()
	if err != nil {
		return InsertStored, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return InsertStored, err
	}
	defer tx.Rollback()

	signer := ev.signerKey()
	// An event is a redelivery only when the event held at its signer's sequence is the same
	// in every signed field. One that differs is a conflict: one key signed two events at one
	// sequence (D-027, a sequence conflict is quarantined). An event's identifier is worked out
	// from its room, its signer and its sequence, so no event shares another's identifier
	// without sharing its slot (D-463, an event's identifier is worked out from its room, its
	// signer and its sequence).
	held, err := heldEvent(tx, `signer = ? AND peer_sequence = ?`, signer, ev.PeerSequence)
	if err != nil {
		return InsertStored, err
	}
	if held != nil {
		if sameSignedEvent(held, ev) {
			if !held.Outline || ev.Outline {
				return InsertDuplicate, nil
			}
			if _, err := tx.Exec(`UPDATE events SET content = ?, metadata = ?, size = size + ? WHERE signer = ? AND peer_sequence = ?`,
				ev.Content, string(ev.Metadata), len(ev.Content)+len(ev.Metadata), signer, ev.PeerSequence); err != nil {
				return InsertStored, err
			}
			if err := nameImages(tx, signer, ev.PeerSequence, ev.Metadata); err != nil {
				return InsertStored, err
			}
			return InsertStored, tx.Commit()
		}
		raw, _ := json.Marshal(ev)
		if _, err := tx.Exec(`
			INSERT INTO event_conflicts
			  (detected_at, room_id, peer_id, peer_sequence, incoming, signer)
			SELECT ?,?,?,?,?,?
			WHERE NOT EXISTS (SELECT 1 FROM event_conflicts
			  WHERE signer = ? AND peer_sequence = ? AND incoming = ?)`,
			time.Now().UTC().Format(time.RFC3339Nano), ev.RoomID, ev.PeerID, ev.PeerSequence,
			string(raw), signer,
			signer, ev.PeerSequence, string(raw)); err != nil {
			return InsertConflict, err
		}
		return InsertConflict, tx.Commit()
	}

	// The chain is stored only for an event signed for a user, where it is checked against
	// signatures of its own.
	var chain, removals, content, meta sql.NullString
	if ev.forUser() && ev.Chain != nil {
		if b, err := json.Marshal(ev.Chain); err == nil {
			chain = sql.NullString{String: string(b), Valid: true}
		}
	}
	if b, err := json.Marshal(ev.RemovalsSeen); err == nil && len(ev.RemovalsSeen) > 0 {
		removals = sql.NullString{String: string(b), Valid: true}
	}
	if !ev.Outline {
		content = sql.NullString{String: ev.Content, Valid: true}
		meta = sql.NullString{String: string(ev.Metadata), Valid: true}
	}
	if _, err := tx.Exec(`
		INSERT INTO events
		  (event_id, peer_id, peer_sequence, room_id, timestamp, user_id,
		   user_display_name, machine_id, origin_session_id, event_type, content, metadata,
		   digest, signature, signer, chain, removals_seen, size)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		ev.ID(), ev.PeerID, ev.PeerSequence, ev.RoomID, ev.Timestamp, ev.UserID,
		ev.UserDisplayName, ev.MachineID, ev.OriginSessionID, ev.EventType, content,
		meta, hex.EncodeToString(digest[:]), ev.Signature, signer, chain, removals,
		len(content.String)+len(meta.String)+len(chain.String)); err != nil {
		return InsertStored, err
	}
	if !ev.Outline {
		if err := nameImages(tx, signer, ev.PeerSequence, ev.Metadata); err != nil {
			return InsertStored, err
		}
	}
	return InsertStored, tx.Commit()
}

// heldEvent is the event the condition finds, or nil when none does.
func heldEvent(tx *sql.Tx, where string, args ...any) (*Event, error) {
	rows, err := tx.Query(`SELECT `+selectCols+` FROM events WHERE `+where+` LIMIT 1`, args...)
	if err != nil {
		return nil, err
	}
	evs, err := scanEvents(rows)
	if err != nil || len(evs) == 0 {
		return nil, err
	}
	return &evs[0], nil
}

// sameSignedEvent reports whether two events agree in every field format 5 signs, the digest
// among them, so that an event and its outline are the same event. An event that names no signer
// is compared under the key it is stored under. The signature itself is not compared, since two
// encodings of one signature are the same event.
func sameSignedEvent(a, b *Event) bool {
	x, y := *a, *b
	x.Signer, y.Signer = a.signerKey(), b.signerKey()
	p, errA := x.signedFields()
	q, errB := y.signedFields()
	return errA == nil && errB == nil && bytes.Equal(p, q)
}

// signerKey is the key that signed an event, which is what its sequence numbers
// (D-239, an event a machine signs for its user names the signing key): the signed
// Signer field, or the peer for an event that names none, which no signature covers.
func (e *Event) signerKey() string {
	if e.Signer != "" {
		return e.Signer
	}
	return e.PeerID
}

// Conflict is a quarantined event, kept for diagnosis: a second event that the key Signer signed
// at a sequence where this store holds another. HeldAt and IncomingAt are the times the two events
// say they were written, which is what tells them apart for a person reading the report.
type Conflict struct {
	DetectedAt   string `json:"detectedAt"`
	RoomID       string `json:"roomId"`
	PeerID       string `json:"peerId"`
	Signer       string `json:"signer"`
	PeerSequence int64  `json:"peerSequence"`
	HeldAt       string `json:"heldAt"`
	IncomingAt   string `json:"incomingAt"`
}

func (s *Store) ListConflicts() ([]Conflict, error) {
	rows, err := s.db.Query(`SELECT c.detected_at, c.room_id, c.peer_id, c.signer, c.peer_sequence,
		COALESCE(e.timestamp, ''), COALESCE(json_extract(c.incoming, '$.timestamp'), '')
		FROM event_conflicts c LEFT JOIN events e ON e.signer = c.signer AND e.peer_sequence = c.peer_sequence
		ORDER BY c.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Conflict
	for rows.Next() {
		var c Conflict
		if err := rows.Scan(&c.DetectedAt, &c.RoomID, &c.PeerID, &c.Signer, &c.PeerSequence,
			&c.HeldAt, &c.IncomingAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func scanEvents(rows *sql.Rows) ([]Event, error) {
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		var content, meta, chain, removals sql.NullString
		var rowid int64
		if err := rows.Scan(&rowid, &e.PeerID, &e.PeerSequence, &e.RoomID, &e.Timestamp,
			&e.UserID, &e.UserDisplayName, &e.MachineID, &e.OriginSessionID, &e.EventType, &content,
			&meta, &e.Digest, &e.Signature, &e.Signer, &chain, &removals); err != nil {
			return nil, err
		}
		e.SigVersion = eventFormat
		e.Content, e.Outline = content.String, !content.Valid
		if chain.Valid && chain.String != "" {
			var c Chain
			if json.Unmarshal([]byte(chain.String), &c) == nil {
				e.Chain = &c
			}
		}
		if removals.Valid && removals.String != "" {
			_ = json.Unmarshal([]byte(removals.String), &e.RemovalsSeen)
		}
		if meta.Valid && meta.String != "" {
			e.Metadata = json.RawMessage(meta.String)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// selectCols is what scanEvents reads. A row whose content is NULL holds the event's outline.
const selectCols = `rowid_alias, peer_id, peer_sequence, room_id, timestamp,
	user_id, user_display_name, machine_id, origin_session_id, event_type, content, metadata,
	digest, signature, signer, chain, removals_seen`

// orderBy is the deterministic total order every peer must agree on (review B1).
//
// Local insert order is NOT it: two peers receive events in different orders and
// would render the same room differently. (timestamp, peer_id, peer_sequence) is
// total without further tie-breaking, because §8 makes peer_id plus peer_sequence
// unique. Timestamps are RFC3339 UTC with fixed formatting, so lexicographic
// comparison is chronological.
//
// Injection uses the same order (review B2): anti-entropy delivers old events
// late, so arrival order is not chronological, and injecting out of sequence is
// how a referent resolves to the wrong turn.
//
// The signer sits between the peer and the sequence because two machines of one
// user name one peer and number their events each from 1 (D-239, an event a machine
// signs for its user names the signing key).
const orderBy = `ORDER BY timestamp, peer_id, signer, peer_sequence`

func (s *Store) ListRoom(room string) ([]Event, error) {
	rows, err := s.db.Query(`SELECT `+selectCols+` FROM events WHERE room_id = ? `+orderBy, room)
	if err != nil {
		return nil, err
	}
	return scanEvents(rows)
}

// eachIdentityClaimAfter calls fn for each event of room stored after the row after,
// in the order they were stored, with only what an event says of its signer's
// identity records filled in, and returns the row and identifier of the last one. It
// reads through idx_events_room and never reads an event's content.
func (s *Store) eachIdentityClaimAfter(room string, after int64, fn func(Event)) (int64, string, error) {
	rows, err := s.db.Query(`SELECT rowid_alias, peer_id, room_id, signer, peer_sequence, removals_seen
		FROM events WHERE room_id = ? AND rowid_alias > ? ORDER BY rowid_alias`, room, after)
	if err != nil {
		return after, "", err
	}
	defer rows.Close()
	last, lastID := after, ""
	for rows.Next() {
		var e Event
		var removals sql.NullString
		if err := rows.Scan(&last, &e.PeerID, &e.RoomID, &e.Signer, &e.PeerSequence, &removals); err != nil {
			return after, "", err
		}
		lastID = e.ID()
		if removals.Valid && removals.String != "" {
			_ = json.Unmarshal([]byte(removals.String), &e.RemovalsSeen)
		}
		fn(e)
	}
	if err := rows.Err(); err != nil {
		return after, "", err
	}
	return last, lastID, nil
}

// eventAtRow is the identifier of the event stored at row, or "" when none is.
func (s *Store) eventAtRow(row int64) (string, error) {
	var id string
	err := s.db.QueryRow(`SELECT event_id FROM events WHERE rowid_alias = ?`, row).Scan(&id)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return id, err
}

// UndeliveredFor returns room events this agent session has not been confirmed
// to have received, excluding events the session itself produced -- those are
// already in its own context window (§19). Changes to the room's guest list and cutoffs
// are never given to an assistant, since they are no turn of the room (D-235, a room's one guest list, changed by any guest through events in the room, decides whose events count) (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post). Nor is a row that
// holds only an event's outline, whose text has not reached this machine (D-441, an event is
// signed over a digest of its text and metadata, so that its outline verifies without them).
// Only a prompt and an answer are given, named rather than every other type excluded, so that an
// event of a type a later release adds is never given by this one (D-513, an event of a type a
// machine does not know is kept and passed on, and never shown or given to an assistant).
func (s *Store) UndeliveredFor(room, sessionID string) ([]Event, error) {
	rows, err := s.db.Query(`SELECT `+selectCols+` FROM events
		WHERE room_id = ? AND origin_session_id != ? AND event_type IN (?, ?)
		  AND content IS NOT NULL
		  AND event_id NOT IN (SELECT event_id FROM session_delivered WHERE origin_session_id = ?)
		`+orderBy, room, sessionID, EventUserPrompt, EventAssistantMessage, sessionID)
	if err != nil {
		return nil, err
	}
	return scanEvents(rows)
}

// turnAuthors is every user who wrote a turn this store holds in room, sorted.
func (s *Store) turnAuthors(room string) []string {
	rows, err := s.db.Query(`SELECT DISTINCT peer_id FROM events WHERE room_id = ? AND event_type IN `+turnTypesSQL+`
		ORDER BY peer_id`, room)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if rows.Scan(&p) == nil {
			out = append(out, p)
		}
	}
	return out
}

// lastTurnTimes is, for each user with a turn in room, when their latest turn says it was written.
func (s *Store) lastTurnTimes(room string) map[string]time.Time {
	out := map[string]time.Time{}
	rows, err := s.db.Query(`SELECT peer_id, timestamp FROM events WHERE room_id = ? AND event_type IN `+turnTypesSQL, room)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var p, ts string
		if rows.Scan(&p, &ts) != nil {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, ts); err == nil && t.After(out[p]) {
			out[p] = t
		}
	}
	return out
}

// DeliveredEventIDs is every event any session on this machine has been confirmed to
// hold, for a view that says which turns the model has been given.
// deliveredTurnAuthorsNaming is each user other than self whose turn in room was given to session and
// holds every one of names as words, newest turn first, each once. It reads the newest turns given to
// the session, since a card asks about the turn the session is in.
func (s *Store) deliveredTurnAuthorsNaming(room, session, self string, names []string) ([]string, error) {
	rows, err := s.db.Query(`SELECT peer_id, content FROM events
		WHERE room_id = ? AND peer_id != ? AND content IS NOT NULL
		  AND event_id IN (SELECT event_id FROM session_delivered WHERE origin_session_id = ?)
		ORDER BY timestamp DESC LIMIT 200`, room, self, session)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	seen := map[string]bool{}
	for rows.Next() {
		var peer, content string
		if err := rows.Scan(&peer, &content); err != nil {
			return nil, err
		}
		if seen[peer] {
			continue
		}
		all := true
		for _, n := range names {
			if strings.TrimSpace(n) == "" || !containsWords(content, n) {
				all = false
				break
			}
		}
		if all {
			seen[peer] = true
			out = append(out, peer)
		}
	}
	return out, rows.Err()
}

func (s *Store) DeliveredEventIDs() (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT DISTINCT event_id FROM session_delivered`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

// HashBlock is the identity of an injected block: the sha256 of the exact text
// handed to the hook's stdout, whitespace-trimmed because Claude Code trims it
// before recording the attachment.
func HashBlock(text string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(text)))
	return hex.EncodeToString(sum[:])
}

// RecordPending notes that a block was offered to a session. Nothing is
// considered delivered until it is observed in that session's transcript.
func (s *Store) RecordPending(promptID, sessionID string, events []Event, text string) error {
	if len(events) == 0 || promptID == "" {
		return nil
	}
	ids := make([]string, len(events))
	for i, e := range events {
		ids[i] = e.ID()
	}
	blob, _ := json.Marshal(ids)
	_, err := s.db.Exec(`
		INSERT INTO pending_injection (prompt_id, origin_session_id, event_ids, content_hash, created_at)
		VALUES (?,?,?,?,?)
		ON CONFLICT(prompt_id) DO UPDATE SET
		  event_ids = excluded.event_ids, content_hash = excluded.content_hash`,
		promptID, sessionID, string(blob), HashBlock(text), time.Now().UTC().Format(time.RFC3339Nano))
	return err
}

// ConfirmDelivered marks as delivered every pending injection for this session
// whose block is present among the observed hashes. Transcript attachments
// accumulate across turns, so this is idempotent and self-healing: an injection
// missed at its own Stop is confirmed at a later one.
func (s *Store) ConfirmDelivered(sessionID string, observed []string) (int, error) {
	if len(observed) == 0 {
		return 0, nil
	}
	seen := make(map[string]bool, len(observed))
	for _, h := range observed {
		seen[h] = true
	}
	rows, err := s.db.Query(`SELECT prompt_id, event_ids, content_hash FROM pending_injection WHERE origin_session_id = ?`, sessionID)
	if err != nil {
		return 0, err
	}
	type pend struct{ promptID, ids string }
	var matched []pend
	for rows.Next() {
		var p pend
		var hash string
		if err := rows.Scan(&p.promptID, &p.ids, &hash); err != nil {
			rows.Close()
			return 0, err
		}
		if seen[hash] {
			matched = append(matched, p)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	for _, p := range matched {
		c, err := s.commitPendingRow(sessionID, p.promptID, p.ids)
		if err != nil {
			return n, err
		}
		n += c
	}
	return n, nil
}

// CommitPending is the degraded path for when a transcript carries no
// hook_success attachments at all -- the delivery evidence this design depends
// on is unavailable, so fall back to trusting that the turn carried the block.
func (s *Store) CommitPending(sessionID, promptID string) (int, error) {
	var ids string
	err := s.db.QueryRow(`SELECT event_ids FROM pending_injection WHERE prompt_id = ? AND origin_session_id = ?`,
		promptID, sessionID).Scan(&ids)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return s.commitPendingRow(sessionID, promptID, ids)
}

func (s *Store) commitPendingRow(sessionID, promptID, idsJSON string) (int, error) {
	var ids []string
	if err := json.Unmarshal([]byte(idsJSON), &ids); err != nil {
		return 0, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	for _, id := range ids {
		if _, err := tx.Exec(`INSERT OR IGNORE INTO session_delivered (origin_session_id, event_id) VALUES (?,?)`,
			sessionID, id); err != nil {
			return 0, err
		}
	}
	if _, err := tx.Exec(`DELETE FROM pending_injection WHERE prompt_id = ?`, promptID); err != nil {
		return 0, err
	}
	return len(ids), tx.Commit()
}

// The queries a poll makes, read through idx_events_room_signer so that none reads
// the content of every event in the room or sorts the room's history
// (TestAnIdlePollReadsNeitherTheRoomsContentNorSortsItsHistory).
const (
	nextSignerQuery = `SELECT signer FROM events WHERE room_id = ? AND signer > ? ORDER BY signer LIMIT 1`
	// heldQuery asks whether one sequence of a signer is held with its text. A row that
	// holds only the event's outline is not, so that a room a session here joined asks for
	// the event whole (D-442, every non-cloud machine of a user holds the structure of the
	// user's ordinary rooms).
	heldQuery = `SELECT 1 FROM events WHERE room_id = ? AND signer = ? AND peer_sequence = ? AND content IS NOT NULL`
	// runEndQuery is the first sequence of a signer held with its text after the one given
	// whose successor is not, which, when the sequence after the one given is held, is
	// where the run that starts there ends. It reads the index from the sequence given
	// up to that end and stops there.
	runEndQuery = `SELECT e.peer_sequence FROM events e WHERE e.room_id = ? AND e.signer = ? AND e.peer_sequence > ? AND e.content IS NOT NULL
		AND NOT EXISTS (SELECT 1 FROM events f WHERE f.room_id = e.room_id AND f.signer = e.signer AND f.peer_sequence = e.peer_sequence + 1 AND f.content IS NOT NULL)
		ORDER BY e.peer_sequence LIMIT 1`
	// heldOutlineQuery and runEndOutlineQuery are heldQuery and runEndQuery for a room held
	// only for its structure, where a row that holds an outline counts as held.
	heldOutlineQuery   = `SELECT 1 FROM events WHERE room_id = ? AND signer = ? AND peer_sequence = ?`
	runEndOutlineQuery = `SELECT e.peer_sequence FROM events e WHERE e.room_id = ? AND e.signer = ? AND e.peer_sequence > ?
		AND NOT EXISTS (SELECT 1 FROM events f WHERE f.room_id = e.room_id AND f.signer = e.signer AND f.peer_sequence = e.peer_sequence + 1)
		ORDER BY e.peer_sequence LIMIT 1`
)

// heldForm says whether a row that holds only an event's outline counts as held: in a room
// held only for its structure it does, and in a room a session here joined it does not, so
// that the event is asked for whole (D-442, every non-cloud machine of a user holds the
// structure of the user's ordinary rooms).
type heldForm bool

const (
	heldWhole    heldForm = false
	heldOutlines heldForm = true
)

// queries is the two queries a run is read through in this form, and the table its runs
// are kept in.
func (f heldForm) queries() (held, runEnd, runs string) {
	if f == heldOutlines {
		return heldOutlineQuery, runEndOutlineQuery, "held_outline_runs"
	}
	return heldQuery, runEndQuery, "held_runs"
}

// eventsAfterQuery reads the events after a sequence for each of n signers, each
// condition naming the room, a signer and the sequence the asker holds.
func eventsAfterQuery(n int) string {
	conds := make([]string, n)
	for i := range conds {
		conds[i] = `(room_id = ? AND signer = ? AND peer_sequence > ?)`
	}
	return `SELECT ` + selectCols + ` FROM events WHERE ` + strings.Join(conds, " OR ") + ` ` + orderBy
}

// SyncState reports the highest CONTIGUOUS sequence held from each peer (§9).
//
// Contiguous, not maximum: a gap means the events after it have not truly been
// received, and reporting the maximum would tell a peer we hold events we lack,
// which it would then never send.
//
// It is keyed by signer, the key whose sequence it is (D-239, an event a machine signs for its user
// names the signing key).
//
// A sequence this machine refused because its machine was past a cutoff, or not certified by a
// custody record held here,
// counts as held, so that it is not asked for again on every poll and a cut-off
// machine's later events do not leave a gap that keeps everything after it on offer
// (D-236, a revocation names the last turn that counts). A refusal is cleared when the
// event would count, and the sequence is then asked for again. A quarantined
// conflict counts as held too, so that a second event its key signed at a held sequence
// is quarantined once rather than asked for on every poll (D-027, a sequence
// conflict is quarantined).
//
// A row that holds only an event's outline is not held, so that a room a session here
// joined asks for the turns of the outlines it held for the room's structure, and takes each
// only when it hashes to the outline's digest (Insert). StructureState counts it.
func (s *Store) SyncState(room string) (map[string]int64, error) {
	return s.syncState(room, heldWhole)
}

// StructureState is SyncState for a room held only for its structure, where a row that holds
// an event's outline counts as held (D-442, every non-cloud machine of a user holds the
// structure of the user's ordinary rooms).
func (s *Store) StructureState(room string) (map[string]int64, error) {
	return s.syncState(room, heldOutlines)
}

func (s *Store) syncState(room string, form heldForm) (map[string]int64, error) {
	_, _, runsTable := form.queries()
	// Refused and quarantined sequences are few, and are read whole.
	extra := map[string]map[int64]bool{}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`SELECT signer, peer_sequence FROM refused_events`, nil},
		{`SELECT COALESCE(signer, peer_id), peer_sequence FROM event_conflicts WHERE room_id = ?`, []any{room}},
	} {
		rows, err := s.db.Query(q.sql, q.args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var k string
			var seq int64
			if err := rows.Scan(&k, &seq); err != nil {
				rows.Close()
				return nil, err
			}
			if extra[k] == nil {
				extra[k] = map[int64]bool{}
			}
			extra[k][seq] = true
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	// Each signer's run of stored events starts from where held_runs says an earlier
	// poll found it ended, so a poll reads only the events stored since, and nothing of
	// a room whose events have not changed but one probe for each signer. held_runs
	// only ever rises; the refused and quarantined sequences, which a refusal cleared can
	// remove, are added here at each poll. The turns a retention deleted count as held up
	// to the sequence it recorded for each signer, which is where the signer's run starts,
	// so that sync never asks for them again (D-364).
	signers, err := s.signers(room)
	if err != nil {
		return nil, err
	}
	dropped, err := s.Dropped(room)
	if err != nil {
		return nil, err
	}
	for k := range dropped {
		if !slices.Contains(signers, k) {
			signers = append(signers, k)
		}
	}
	runs := map[string]int64{}
	rows, err := s.db.Query(`SELECT signer, through FROM `+runsTable+` WHERE room_id = ?`, room)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var k string
		var through int64
		if err := rows.Scan(&k, &through); err != nil {
			rows.Close()
			return nil, err
		}
		runs[k] = through
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	state := map[string]int64{}
	for _, k := range signers {
		from := max(runs[k], dropped[k])
		stored, err := s.runFrom(room, k, from, form)
		if err != nil {
			return nil, err
		}
		if stored > runs[k] {
			if _, err := s.db.Exec(`INSERT INTO `+runsTable+` (room_id, signer, through) VALUES (?,?,?)
				ON CONFLICT(room_id, signer) DO UPDATE SET through = MAX(through, excluded.through)`,
				room, k, stored); err != nil {
				return nil, err
			}
		}
		at := stored
		for extra[k][at+1] {
			for extra[k][at+1] {
				at++
			}
			if at, err = s.runFrom(room, k, at, form); err != nil {
				return nil, err
			}
		}
		if at > 0 {
			state[k] = at
		}
	}
	for k, seqs := range extra {
		if _, ok := state[k]; ok {
			continue
		}
		at := state[k]
		for seqs[at+1] {
			at++
		}
		if at > 0 {
			state[k] = at
		}
	}
	return state, nil
}

// runFrom is the highest sequence of signer up to which room holds every stored
// event, in form, given that it holds every one up to after.
func (s *Store) runFrom(room, signer string, after int64, form heldForm) (int64, error) {
	heldQ, runEndQ, _ := form.queries()
	var one int
	err := s.db.QueryRow(heldQ, room, signer, after+1).Scan(&one)
	if err == sql.ErrNoRows {
		return after, nil
	}
	if err != nil {
		return after, err
	}
	var end int64
	if err := s.db.QueryRow(runEndQ, room, signer, after).Scan(&end); err != nil {
		return after, err
	}
	return end, nil
}

// turnSigners is every key that signed a turn of room, whole or as its outline, each with the
// peer its turns name. A key that signed only changes to the room's guest list or cutoffs is
// not among them.
func (s *Store) turnSigners(room string) ([][2]string, error) {
	rows, err := s.db.Query(`SELECT DISTINCT signer, peer_id FROM events WHERE room_id = ? AND event_type IN `+turnTypesSQL+`
		ORDER BY signer, peer_id`, room)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][2]string
	for rows.Next() {
		var k [2]string
		if err := rows.Scan(&k[0], &k[1]); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// signers is every key that signed an event of room, found by stepping through the
// index one key at a time, so that the room's history is never read to list them.
func (s *Store) signers(room string) ([]string, error) {
	var out []string
	last := ""
	for {
		var k string
		err := s.db.QueryRow(nextSignerQuery, room, last).Scan(&k)
		if err == sql.ErrNoRows {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		out = append(out, k)
		last = k
	}
}

// EventsSince returns what a peer reporting `have` is missing from this room,
// in the deterministic order so a receiver sees them as this peer does.
func (s *Store) EventsSince(room string, have map[string]int64) ([]Event, error) {
	signers, err := s.signers(room)
	if err != nil {
		return nil, err
	}
	var args []any
	for _, k := range signers {
		args = append(args, room, k, have[k])
	}
	if len(args) == 0 {
		return nil, nil
	}
	// Only the events after what the asker holds are read and sorted.
	rows, err := s.db.Query(eventsAfterQuery(len(args)/3), args...)
	if err != nil {
		return nil, err
	}
	return scanEvents(rows)
}

// TranscriptCursor is where the session's last stop finished reading its transcript, or the
// zero cursor when no stop has recorded one.
func (s *Store) TranscriptCursor(sessionID string) (transcriptCursor, error) {
	var c transcriptCursor
	err := s.db.QueryRow(`SELECT path, end_offset, tail_sha256 FROM transcript_cursor WHERE origin_session_id = ?`,
		sessionID).Scan(&c.Path, &c.Offset, &c.Sum)
	if err == sql.ErrNoRows {
		return transcriptCursor{}, nil
	}
	return c, err
}

// SaveTranscriptCursor records where the session's next stop starts reading.
func (s *Store) SaveTranscriptCursor(sessionID string, c transcriptCursor) error {
	_, err := s.db.Exec(`
		INSERT INTO transcript_cursor (origin_session_id, path, end_offset, tail_sha256) VALUES (?,?,?,?)
		ON CONFLICT(origin_session_id) DO UPDATE SET
		  path = excluded.path, end_offset = excluded.end_offset, tail_sha256 = excluded.tail_sha256`,
		sessionID, c.Path, c.Offset, c.Sum)
	return err
}

// PendingFor reports how many events the injection offered at a prompt holds while it awaits
// confirmation, and 0 once it is confirmed or when nothing was offered there.
func (s *Store) PendingFor(sessionID, promptID string) (int, error) {
	var ids string
	err := s.db.QueryRow(`SELECT event_ids FROM pending_injection WHERE prompt_id = ? AND origin_session_id = ?`,
		promptID, sessionID).Scan(&ids)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	var events []string
	if err := json.Unmarshal([]byte(ids), &events); err != nil {
		return 0, err
	}
	return len(events), nil
}

// PrunePending bounds unmatched pending rows, which accumulate only when
// injections genuinely never arrive.
func (s *Store) PrunePending(sessionID string, keep int) error {
	_, err := s.db.Exec(`
		DELETE FROM pending_injection
		WHERE origin_session_id = ? AND prompt_id NOT IN (
		  SELECT prompt_id FROM pending_injection WHERE origin_session_id = ?
		  ORDER BY created_at DESC LIMIT ?)`, sessionID, sessionID, keep)
	return err
}
