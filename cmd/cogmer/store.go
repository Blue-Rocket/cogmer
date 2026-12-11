package main

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// Event is the immutable append-only unit defined in spec §7. Once written it
// is never mutated; peers relay it verbatim (§13).
type Event struct {
	EventID         string `json:"eventId"`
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
	// Signature is made by the originating peer over signingBytes, and is what
	// distinguishes a relayed event from one the relayer composed (§13).
	Signature string `json:"signature,omitempty"`
	// SigVersion names the scheme Signature was made under, so that an event
	// signed before a field was added still verifies. Zero means "before this was
	// recorded", which is v2 -- the only scheme that existed then. It is
	// deliberately NOT covered by the signature: an attacker who alters it only
	// causes verification to fail, and every scheme is Ed25519 over length-prefixed
	// fields, so there is no weaker one to be downgraded to.
	SigVersion int `json:"sigVersion,omitempty"`
	// Signer is the key that signed the event. Under v3 it is always the peer's own
	// key, PeerID, and it is not among v3's signed fields, which never change (D-058,
	// signature schemes are kept, never replaced). It is stored so that a machine
	// signing for its user, whose events name the user as their peer, can be told
	// apart from the user's other machines (D-239, an event a machine signs for its
	// user names the user and the signing key as signed fields).
	Signer string `json:"signer,omitempty"`
	// IdentityVersion and RemovalsSeen are the shared-key version the signing
	// machine holds and the hashes, in hex and sorted, of the removals it has seen
	// for its user. Both are signed fields under v4 and absent under v3 (D-239, an
	// event a machine signs for its user names the shared-key version and the
	// removals seen), and a receiver that lacks them withholds the event from the
	// assistant until it has fetched them (D-221, an event whose identity version the receiver lacks is withheld until fetched).
	IdentityVersion uint64   `json:"identityVersion,omitempty"`
	RemovalsSeen    []string `json:"removalsSeen,omitempty"`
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
  content           TEXT,
  metadata          TEXT,
  signature         TEXT,
  -- Which signing scheme the signature column was made under. NULL or 0 means v2,
  -- the only scheme that existed before this column. An event is immutable and can
  -- never be re-signed, so this is what lets a field be added later without
  -- invalidating every event already written (D-058, signature schemes are kept, never replaced).
  sig_version       INTEGER,
  -- The key that signed the event. For a v3 event it is peer_id, and an event a
  -- machine signs for its user names the user as peer_id and the machine here
  -- (D-239, an event a machine signs for its user names the signing key). Its index
  -- is made in migrate, since a table made before the column cannot be indexed on
  -- it until the column is added.
  signer            TEXT,
  -- What a v4 event carries beyond v3's fields: the chain that ties its signer to
  -- its user, as JSON, the shared-key version its signer holds and the hex hashes of
  -- the removals it has seen, as a JSON array (D-239, an event a machine signs for its user names the signing key). NULL for a v3 event.
  chain             TEXT,
  identity_version  INTEGER,
  removals_seen     TEXT,
  -- The bytes of the event's text, metadata and certificate chain, which a turn counts for
  -- against a retention (D-364, a daemon keeps of each room only the newest history its
  -- operator's configuration file allows). NULL in a row an earlier program wrote, which is
  -- measured where it is read.
  size              INTEGER,
  -- An event is identified by its signer, room and sequence, since each machine of a
  -- user numbers its own events (D-239, an event a machine signs for its user names the signing key; D-027, a sequence conflict is quarantined).
  -- For a v3 event the signer is the peer, so this is the old (peer_id,
  -- peer_sequence) rule.
  UNIQUE(signer, peer_sequence)
);
CREATE INDEX IF NOT EXISTS idx_events_room ON events(room_id, rowid_alias);

-- For each signer of a room, the highest sequence up to which the room holds every
-- one of the signer's events, as the last poll found it. A poll reads the signer's
-- events from there, so that its cost is that of what arrived since and not of the
-- room's history. A store made before this table gains it when it opens, empty, and
-- the first poll fills it.
CREATE TABLE IF NOT EXISTS held_runs (
  room_id TEXT NOT NULL,
  signer  TEXT NOT NULL,
  through INTEGER NOT NULL,
  PRIMARY KEY (room_id, signer)
);

-- For each machine that polled the room, the sequence of each signer up to which its
-- last poll said it held the signer's events, kept only on a hosted machine, which
-- judges from it whether any machine lacks an event it holds (D-351, a hosted machine
-- keeps a file that says whether any machine lacks what it holds). A row whose signer
-- is empty says that the machine polled, which a poll that holds nothing shows by no
-- other row. A store made before this table gains it when it opens, empty.
CREATE TABLE IF NOT EXISTS polled_held (
  room_id TEXT NOT NULL,
  machine TEXT NOT NULL,
  user    TEXT NOT NULL,
  signer  TEXT NOT NULL,
  through INTEGER NOT NULL,
  PRIMARY KEY (room_id, machine, signer)
);

-- Events that could not be stored because their (peer_id, peer_sequence) was
-- already held by a DIFFERENT event. Quarantined rather than dropped: discarding
-- one destroys the evidence needed to tell lost peer state from forgery.
CREATE TABLE IF NOT EXISTS event_conflicts (
  id                INTEGER PRIMARY KEY AUTOINCREMENT,
  detected_at       TEXT NOT NULL,
  room_id           TEXT NOT NULL,
  peer_id           TEXT NOT NULL,
  peer_sequence     INTEGER NOT NULL,
  held_event_id     TEXT NOT NULL,
  incoming_event_id TEXT NOT NULL,
  incoming          TEXT NOT NULL,
  -- The key whose sequence collided, which for a v3 event is peer_id (D-239, an event a machine signs for its user names the signing key).
  signer            TEXT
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
	db, err := sql.Open("sqlite", path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)"+sqliteCachePragma+sqliteWriteLock)
	if err != nil {
		return nil, err
	}
	if _, err := db.Exec(schema); err != nil {
		return nil, fmt.Errorf("init schema: %w", err)
	}
	if err := migrate(db); err != nil {
		return nil, err
	}
	if _, err := db.Exec(refusalSchema); err != nil {
		return nil, fmt.Errorf("init refusals: %w", err)
	}
	if _, err := db.Exec(retentionSchema); err != nil {
		return nil, fmt.Errorf("init retention: %w", err)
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

// migrate brings an existing room's schema up to date.
//
// `CREATE TABLE IF NOT EXISTS` creates a table and then ignores it forever, so a
// room opened by a newer binary keeps whatever shape it was born with. Every
// column added since is therefore missing from every room that predates it --
// which surfaces not at open but at the first query that names it.
//
// Rooms are migrated rather than orphaned: a person who has been working in one
// should not lose it to a change that mattered only to us.
func migrate(db *sql.DB) error {
	have := map[string]bool{}
	rows, err := db.Query(`SELECT name FROM pragma_table_info('events')`)
	if err != nil {
		return fmt.Errorf("read schema: %w", err)
	}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return err
		}
		have[n] = true
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(have) == 0 {
		return nil // freshly created by the schema above
	}

	if have["claude_session_id"] && !have["origin_session_id"] {
		if _, err := db.Exec(`ALTER TABLE events RENAME COLUMN claude_session_id TO origin_session_id`); err != nil {
			return fmt.Errorf("migrate origin_session_id: %w", err)
		}
		have["origin_session_id"] = true
	}
	// Added columns, in the order they were introduced. Adding one here is the
	// whole of what a future migration needs.
	for _, add := range []struct{ name, ddl string }{
		{"signature", `ALTER TABLE events ADD COLUMN signature TEXT`},
		{"sig_version", `ALTER TABLE events ADD COLUMN sig_version INTEGER`},
	} {
		if !have[add.name] {
			if _, err := db.Exec(add.ddl); err != nil {
				return fmt.Errorf("migrate %s: %w", add.name, err)
			}
		}
	}
	for _, c := range []string{"signer TEXT", "chain TEXT", "identity_version INTEGER", "removals_seen TEXT", "size INTEGER"} {
		name, typ, _ := strings.Cut(c, " ")
		if err := addColumnIfMissing(db, "events", name, typ); err != nil {
			return fmt.Errorf("migrate %s: %w", name, err)
		}
	}
	if err := addColumnIfMissing(db, "event_conflicts", "signer", "TEXT"); err != nil {
		return fmt.Errorf("migrate event_conflicts signer: %w", err)
	}
	// Every event stored before the column was signed under v3 or earlier, by its
	// peer's own key, so its signer is its peer. Run on every open, and cheap once
	// done since the index finds the rows with no signer, so an event an older build
	// wrote after a downgrade gains its signer too.
	for _, stmt := range []string{
		`CREATE INDEX IF NOT EXISTS idx_events_signer ON events(signer, peer_sequence)`,
		`UPDATE events SET signer = peer_id WHERE signer IS NULL`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			return fmt.Errorf("migrate signer: %w", err)
		}
	}
	if err := rekeyEventsOnSigner(db); err != nil {
		return err
	}
	// A poll asks what each signer has issued in a room after a sequence, and what
	// this machine holds of each signer's run. Both are read through this index, so
	// neither reads the content of every event the room holds or sorts the room's
	// history on every poll. It is made after the rekey, which rebuilds the table
	// without it.
	if _, err := db.Exec(`CREATE INDEX IF NOT EXISTS idx_events_room_signer ON events(room_id, signer, peer_sequence)`); err != nil {
		return err
	}
	// A retention reads a room's turns from the newest back, with their sizes, and the last
	// event of each signer at or before a time, through these, so that neither reads the
	// content of the room's history (D-364).
	for _, stmt := range []string{
		`CREATE INDEX IF NOT EXISTS idx_events_room_time ON events(room_id, timestamp, event_type, size)`,
		`CREATE INDEX IF NOT EXISTS idx_events_room_signer_time ON events(room_id, signer, timestamp, peer_sequence)`,
	} {
		if _, err := db.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

// rekeyEventsOnSigner rebuilds an events table whose uniqueness is on (peer_id,
// peer_sequence) so that it is on (signer, peer_sequence). Two machines of one user
// name the same peer and number their events from 1 each (D-239, an event a machine signs for its user names the signing key), so under the old
// rule the second machine's events would all be set aside as conflicts. SQLite
// cannot drop a constraint in place, so the table is copied. Every row already has a
// signer, filled above, and for those rows signer is peer_id, so nothing that was
// unique stops being so.
func rekeyEventsOnSigner(db *sql.DB) error {
	var ddl string
	if err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type = 'table' AND name = 'events'`).Scan(&ddl); err != nil {
		return fmt.Errorf("read events schema: %w", err)
	}
	if !strings.Contains(strings.ReplaceAll(ddl, " ", ""), "UNIQUE(peer_id,peer_sequence)") {
		return nil
	}
	cols := `rowid_alias, event_id, peer_id, peer_sequence, room_id, timestamp, user_id,
		user_display_name, machine_id, origin_session_id, event_type, content, metadata,
		signature, sig_version, signer, chain, identity_version, removals_seen`
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	newTable := strings.Replace(schema[strings.Index(schema, "CREATE TABLE IF NOT EXISTS events ("):strings.Index(schema, "CREATE INDEX IF NOT EXISTS idx_events_room")],
		"CREATE TABLE IF NOT EXISTS events (", "CREATE TABLE events_rekeyed (", 1)
	for _, stmt := range []string{
		newTable,
		`INSERT INTO events_rekeyed (` + cols + `) SELECT ` + cols + ` FROM events`,
		`DROP TABLE events`,
		`ALTER TABLE events_rekeyed RENAME TO events`,
		`CREATE INDEX IF NOT EXISTS idx_events_room ON events(room_id, rowid_alias)`,
		`CREATE INDEX IF NOT EXISTS idx_events_signer ON events(signer, peer_sequence)`,
	} {
		if _, err := tx.Exec(stmt); err != nil {
			return fmt.Errorf("rekey events on signer: %w", err)
		}
	}
	return tx.Commit()
}

// nextSequence returns this peer's next monotonic sequence number (§8).
// HighestSequence is the highest sequence this room holds from a peer. It is NOT
// where the next one comes from: a room that has lost its database reports 0 while
// the peer has issued hundreds, which is precisely the condition worth detecting
// rather than papering over (D-029).
//
// It is asked by signer, since a sequence is the signing machine's own (D-239, an event a machine signs for its user names the signing key); for
// a v3 event the signer is the peer.
func (s *Store) HighestSequence(signer string) (int64, error) {
	var seq sql.NullInt64
	err := s.db.QueryRow(`SELECT MAX(peer_sequence) FROM events WHERE signer = ?`, signer).Scan(&seq)
	if err != nil {
		return 0, err
	}
	return seq.Int64, nil
}

// heldTurn is one turn of a signer as this store holds it, shown to a person who
// is choosing the last of the signer's turns that counts: its sequence, which is
// the number a cutoff names, when its author stated it was written, and the start
// of its text.
type heldTurn struct {
	Sequence int64  `json:"sequence"`
	At       string `json:"at"`
	Kind     string `json:"kind"`
	Text     string `json:"text"`
}

// recentTurnsBy is the newest n turns of signer this store holds, a prompt or an
// answer, newest first, each with the first 100 characters of its text on one line.
func (s *Store) recentTurnsBy(signer string, n int) []heldTurn {
	rows, err := s.db.Query(`SELECT peer_sequence, timestamp, event_type, COALESCE(content, '') FROM events
		WHERE signer = ? AND event_type IN (?, ?) ORDER BY peer_sequence DESC LIMIT ?`,
		signer, EventUserPrompt, EventAssistantMessage, n)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []heldTurn
	for rows.Next() {
		var t heldTurn
		if err := rows.Scan(&t.Sequence, &t.At, &t.Kind, &t.Text); err != nil {
			return out
		}
		t.Text = oneLine(t.Text, 100)
		out = append(out, t)
	}
	return out
}

// oneLine is the start of text on one line: whitespace runs become single spaces
// and the result is at most limit characters, ending in an ellipsis when it was cut.
func oneLine(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > limit {
		return string(r[:limit]) + "…"
	}
	return text
}

// sessionStarted is the earliest timestamp this store holds of any event of the
// agent sessions signer wrote turns for, under the same peer, as their author stated
// it, or "" when it holds none. It is for a person telling sessions apart, never for
// deciding what counts, since an author states its own times.
func (s *Store) sessionStarted(signer string) string {
	var at sql.NullString
	_ = s.db.QueryRow(`SELECT MIN(e.timestamp) FROM events e
		JOIN (SELECT DISTINCT peer_id, origin_session_id FROM events WHERE signer = ?) o
		ON e.peer_id = o.peer_id AND e.origin_session_id = o.origin_session_id`, signer).Scan(&at)
	return at.String
}

// Append durably commits a locally generated event before it is considered
// published (§23).
// The sequence is passed in rather than derived here, because deriving it from
// this database is exactly what breaks when this database is lost. It is reserved
// outside the room first -- see Membership.ReserveSequence and D-029.
func (s *Store) Append(seq int64, id *Identity, room, sessionID, eventType, content string, meta map[string]any) (*Event, error) {
	return s.AppendAs(seq, id, nil, room, sessionID, eventType, content, meta)
}

// AppendAs is Append for a machine that may speak for a user: the event names the
// user as its peer and is signed under v4 with the removals this machine has seen
// (D-239, an event a machine signs for its user names the signing key), and a machine with no user identity writes the v3 event Append always
// wrote.
func (s *Store) AppendAs(seq int64, id *Identity, removalsSeen []string, room, sessionID, eventType, content string, meta map[string]any) (*Event, error) {
	var rawMeta json.RawMessage
	if meta != nil {
		if b, err := json.Marshal(meta); err == nil {
			rawMeta = b
		}
	}
	ev := &Event{
		EventID:         fmt.Sprintf("%013d-%s", time.Now().UTC().UnixMilli(), randomID()),
		PeerID:          id.Peer(),
		PeerSequence:    seq,
		RoomID:          room,
		Timestamp:       time.Now().UTC().Format(time.RFC3339Nano),
		UserID:          id.UserID,
		UserDisplayName: id.UserDisplayName,
		MachineID:       id.MachineID,
		OriginSessionID: sessionID,
		EventType:       eventType,
		Content:         content,
		Metadata:        rawMeta,
	}
	if id.private != nil {
		ev.SignAs(id, removalsSeen)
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
func (s *Store) Insert(ev *Event) (InsertResult, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return InsertStored, err
	}
	defer tx.Rollback()

	signer := ev.signerKey()
	// An event is a redelivery only when the event held under its slot, or under its
	// identifier, is the same in every signed field. One that differs is a conflict,
	// whichever of the two it shares: an identifier is chosen by its signer, so a
	// signed event can carry another's, and treating it as a redelivery would drop
	// whichever arrived second (D-027, a sequence conflict is quarantined).
	held, err := heldEvent(tx, `signer = ? AND peer_sequence = ?`, signer, ev.PeerSequence)
	if err != nil {
		return InsertStored, err
	}
	if held == nil {
		if held, err = heldEvent(tx, `event_id = ?`, ev.EventID); err != nil {
			return InsertStored, err
		}
	}
	if held != nil {
		if sameSignedEvent(held, ev) {
			return InsertDuplicate, nil
		}
		raw, _ := json.Marshal(ev)
		if _, err := tx.Exec(`
			INSERT INTO event_conflicts
			  (detected_at, room_id, peer_id, peer_sequence, held_event_id, incoming_event_id, incoming, signer)
			SELECT ?,?,?,?,?,?,?,?
			WHERE NOT EXISTS (SELECT 1 FROM event_conflicts
			  WHERE signer = ? AND peer_sequence = ? AND held_event_id = ? AND incoming = ?)`,
			time.Now().UTC().Format(time.RFC3339Nano), ev.RoomID, ev.PeerID, ev.PeerSequence,
			held.EventID, ev.EventID, string(raw), signer,
			signer, ev.PeerSequence, held.EventID, string(raw)); err != nil {
			return InsertConflict, err
		}
		return InsertConflict, tx.Commit()
	}

	// The v4 fields are stored only for a v4 event, where they are signed or, for
	// the chain, checked against signatures of their own. A v3 event's claims in
	// them are not stored, since nothing checked them.
	var chain, removals sql.NullString
	var version sql.NullInt64
	if ev.SigVersion == 4 {
		if ev.Chain != nil {
			if b, err := json.Marshal(ev.Chain); err == nil {
				chain = sql.NullString{String: string(b), Valid: true}
			}
		}
		if b, err := json.Marshal(ev.RemovalsSeen); err == nil && len(ev.RemovalsSeen) > 0 {
			removals = sql.NullString{String: string(b), Valid: true}
		}
		version = sql.NullInt64{Int64: int64(ev.IdentityVersion), Valid: true}
	}
	if _, err := tx.Exec(`
		INSERT INTO events
		  (event_id, peer_id, peer_sequence, room_id, timestamp, user_id,
		   user_display_name, machine_id, origin_session_id, event_type, content, metadata,
		   signature, sig_version, signer, chain, identity_version, removals_seen, size)
		VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		ev.EventID, ev.PeerID, ev.PeerSequence, ev.RoomID, ev.Timestamp, ev.UserID,
		ev.UserDisplayName, ev.MachineID, ev.OriginSessionID, ev.EventType, ev.Content,
		string(ev.Metadata), ev.Signature, ev.SigVersion, signer, chain, version, removals,
		len(ev.Content)+len(ev.Metadata)+len(chain.String)); err != nil {
		return InsertStored, err
	}
	if err := nameImages(tx, signer, ev.PeerSequence, ev.Metadata); err != nil {
		return InsertStored, err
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

// sameSignedEvent reports whether two events agree in their scheme and in every
// field a scheme signs. The signature itself is not compared, since two encodings of
// one signature are the same event.
func sameSignedEvent(a, b *Event) bool {
	if a.SigVersion != b.SigVersion || a.signerKey() != b.signerKey() {
		return false
	}
	if !bytes.Equal(a.eventBytes(""), b.eventBytes("")) {
		return false
	}
	if a.SigVersion != 4 {
		return true
	}
	return a.IdentityVersion == b.IdentityVersion && slices.Equal(a.RemovalsSeen, b.RemovalsSeen)
}

// signerKey is the key that signed an event, which is what its sequence numbers
// (D-239, an event a machine signs for its user names the signing key). Under v4 it is the signed Signer field. Under v3 and earlier it is the
// peer, whatever the unsigned Signer field claims, since only the peer's own key
// signs those schemes.
func (e *Event) signerKey() string {
	if e.SigVersion == 4 && e.Signer != "" {
		return e.Signer
	}
	return e.PeerID
}

// machineKey is the key the user's records certify for the event's signer: the cloud
// key a session's certificate names for a cloud session's event, and the signer itself
// otherwise. A session key has no machine certificate of its own, so its events stand
// or fall with its cloud key, removed or suspended (D-216, a cloud session signs with a
// key of its own that the user's shared key vouches for). The chain was verified when
// the event was taken, so its session certificate names the signer's cloud key.
func (e *Event) machineKey() string {
	s := e.signerKey()
	if e.SigVersion == 4 && e.Chain != nil && e.Chain.Session != nil && e.Chain.Session.Session == s {
		return e.Chain.Machine.Machine
	}
	return s
}

// Conflict is a quarantined event, kept for diagnosis.
type Conflict struct {
	DetectedAt      string `json:"detectedAt"`
	RoomID          string `json:"roomId"`
	PeerID          string `json:"peerId"`
	PeerSequence    int64  `json:"peerSequence"`
	HeldEventID     string `json:"heldEventId"`
	IncomingEventID string `json:"incomingEventId"`
}

func (s *Store) ListConflicts() ([]Conflict, error) {
	rows, err := s.db.Query(`SELECT detected_at, room_id, peer_id, peer_sequence,
		held_event_id, incoming_event_id FROM event_conflicts ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Conflict
	for rows.Next() {
		var c Conflict
		if err := rows.Scan(&c.DetectedAt, &c.RoomID, &c.PeerID, &c.PeerSequence,
			&c.HeldEventID, &c.IncomingEventID); err != nil {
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
		var meta, sig, chain, removals sql.NullString
		var version sql.NullInt64
		var rowid int64
		if err := rows.Scan(&rowid, &e.EventID, &e.PeerID, &e.PeerSequence, &e.RoomID, &e.Timestamp,
			&e.UserID, &e.UserDisplayName, &e.MachineID, &e.OriginSessionID, &e.EventType, &e.Content,
			&meta, &sig, &e.SigVersion, &e.Signer, &chain, &version, &removals); err != nil {
			return nil, err
		}
		e.Signature = sig.String
		e.IdentityVersion = uint64(version.Int64)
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

const selectCols = `rowid_alias, event_id, peer_id, peer_sequence, room_id, timestamp,
	user_id, user_display_name, machine_id, origin_session_id, event_type, content, metadata,
	signature, COALESCE(sig_version, 0), COALESCE(signer, peer_id), chain, identity_version, removals_seen`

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
// user name one peer and number their events each from 1 (D-239, an event a machine signs for its user names the signing key). For a v3 event it
// is the peer, so the order of every room written before is unchanged.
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
	rows, err := s.db.Query(`SELECT rowid_alias, event_id, peer_id, room_id, COALESCE(sig_version, 0),
		COALESCE(signer, peer_id), identity_version, removals_seen
		FROM events WHERE room_id = ? AND rowid_alias > ? ORDER BY rowid_alias`, room, after)
	if err != nil {
		return after, "", err
	}
	defer rows.Close()
	last, lastID := after, ""
	for rows.Next() {
		var e Event
		var version sql.NullInt64
		var removals sql.NullString
		if err := rows.Scan(&last, &e.EventID, &e.PeerID, &e.RoomID, &e.SigVersion, &e.Signer, &version, &removals); err != nil {
			return after, "", err
		}
		lastID = e.EventID
		e.IdentityVersion = uint64(version.Int64)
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
// already in its own context window (§19). Changes to the room's guest list are
// never given to an assistant, since they are no turn of the room (D-235, a room's
// one guest list, changed by any guest through events in the room).
func (s *Store) UndeliveredFor(room, sessionID string) ([]Event, error) {
	rows, err := s.db.Query(`SELECT `+selectCols+` FROM events
		WHERE room_id = ? AND origin_session_id != ? AND event_type NOT IN (?, ?, ?, ?)
		  AND event_id NOT IN (SELECT event_id FROM session_delivered WHERE origin_session_id = ?)
		`+orderBy, room, sessionID, EventUserImage, GuestInvite, GuestRevoke, GuestAck, sessionID)
	if err != nil {
		return nil, err
	}
	return scanEvents(rows)
}

// DeliveredEventIDs is every event any session on this machine has been confirmed to
// hold, for a view that says which turns the model has been given.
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
		ids[i] = e.EventID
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
	// heldQuery asks whether one sequence of a signer is held.
	heldQuery = `SELECT 1 FROM events WHERE room_id = ? AND signer = ? AND peer_sequence = ?`
	// runEndQuery is the first held sequence of a signer after the one given whose
	// successor is not held, which, when the sequence after the one given is held, is
	// where the run that starts there ends. It reads the index from the sequence given
	// up to that end and stops there.
	runEndQuery = `SELECT e.peer_sequence FROM events e WHERE e.room_id = ? AND e.signer = ? AND e.peer_sequence > ?
		AND NOT EXISTS (SELECT 1 FROM events f WHERE f.room_id = e.room_id AND f.signer = e.signer AND f.peer_sequence = e.peer_sequence + 1)
		ORDER BY e.peer_sequence LIMIT 1`
)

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
// It is keyed by signer, the key whose sequence it is (D-239, an event a machine signs for its user names the signing key). For a v3 event the
// signer is the peer, so a peer on an older build reads the same map it always did.
//
// A sequence this machine refused because its machine was past a cutoff or suspended
// counts as held, so that it is not asked for again on every poll and a cut-off
// machine's later events do not leave a gap that keeps everything after it on offer
// (D-236, a revocation names the last turn that counts). A refusal is cleared when the
// event would count, and the sequence is then asked for again. A quarantined
// conflict counts as held too, so that an event whose identifier another event holds
// is quarantined once rather than asked for on every poll (D-027, a sequence
// conflict is quarantined).
func (s *Store) SyncState(room string) (map[string]int64, error) {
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
	rows, err := s.db.Query(`SELECT signer, through FROM held_runs WHERE room_id = ?`, room)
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
		stored, err := s.runFrom(room, k, from)
		if err != nil {
			return nil, err
		}
		if stored > runs[k] {
			if _, err := s.db.Exec(`INSERT INTO held_runs (room_id, signer, through) VALUES (?,?,?)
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
			if at, err = s.runFrom(room, k, at); err != nil {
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
// event, given that it holds every one up to after.
func (s *Store) runFrom(room, signer string, after int64) (int64, error) {
	var one int
	err := s.db.QueryRow(heldQuery, room, signer, after+1).Scan(&one)
	if err == sql.ErrNoRows {
		return after, nil
	}
	if err != nil {
		return after, err
	}
	var end int64
	if err := s.db.QueryRow(runEndQuery, room, signer, after).Scan(&end); err != nil {
		return after, err
	}
	return end, nil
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
