package main

import (
	"bytes"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"
)

// --- how a user's identity records reach the machines that need them ---
//
// Two paths, for two questions. A receiver holding an event that names a removal notice it lacks
// asks for the notice by hash from any machine, since the user's passkey signed it and the receiver
// checks it itself, and withholds the event from every assistant until it has it (D-221, an event
// whose removal notices the receiver lacks is withheld from the assistant until fetched). And a
// machine holding a removal notice of its own user sends it to every colleague it knows until one
// machine of each says it has it, and a machine that receives one copies it to its own user's other
// machines until each says so (D-225, a machine sends each removal to every colleague it knows until
// each acknowledges; D-222, a machine tells every machine it knows of each machine it adds, until
// each has acknowledged).
//
// Both run on a loop of their own, never on a hook's path, so a session waits on
// neither (§3.1, first, do no harm).

// propagationSchema is membership.db's record of what is wanted and what is owed. It
// is kept there, beside the identity records, and not in memory, so that a restart
// resends and fetches again what it had not finished (the pattern "persist anything
// before publishing it").
const propagationSchema = `
-- A removal notice an event named that this machine lacks. want is the notice's hex hash
-- (D-320, the scan for identity records that events name reads only the events stored since
-- its last pass). room_id, signer and source say where the event was and who sent it, so the
-- signer and the machine it came from are asked first.
CREATE TABLE IF NOT EXISTS identity_wants (
  user     TEXT NOT NULL,
  want     TEXT NOT NULL,
  room_id  TEXT NOT NULL DEFAULT '',
  signer   TEXT NOT NULL DEFAULT '',
  source   TEXT NOT NULL DEFAULT '',
  attempts INTEGER NOT NULL DEFAULT 0,
  next_try TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (user, want)
);
-- A record owed to a target until the target acknowledges it. target is a colleague's
-- user identifier, for whom one machine acknowledging counts, one of this user's
-- own machines, each of which must (D-225), or, for a removal notice this machine made,
-- the user's domain, whose copy of chains files it (D-402). A removal notice is owed by its hash, and a
-- cutoff of kind cutoff by its event identifier, with the room it is an event of in
-- room_id, which is empty for a notice (D-444, each machine of the user that finds no
-- cutoff following from a removal notice in a room whose structure it holds posts one).
CREATE TABLE IF NOT EXISTS identity_push (
  hash        TEXT NOT NULL,
  kind        TEXT NOT NULL,
  target      TEXT NOT NULL,
  target_kind TEXT NOT NULL,
  attempts    INTEGER NOT NULL DEFAULT 0,
  next_try    TEXT NOT NULL DEFAULT '',
  acked_at    TEXT,
  room_id     TEXT NOT NULL DEFAULT '',
  -- When the row was first owed, after which a hosted machine counts it as owed for a
  -- week at most (D-351, a hosted machine keeps a file that says whether any machine
  -- lacks what it holds). Set by stampQueued, and added to a table made before it.
  queued_at   TEXT,
  PRIMARY KEY (hash, target)
);
-- How far the scan for lacking records has read each room's events: the row of the
-- last event it read, that event's identifier, and the identifier of the room database
-- it read, which each room database makes when it is made (D-320). It is kept here,
-- beside the wants, so that a want lost with membership.db is lost with the record of
-- the scan that made it, and the room's events are read again. A room database made
-- again has another identifier, and is read from its first event. A record an earlier
-- program wrote has no database identifier, and the event's identifier says whether the
-- room database holds the event the scan stopped at. store_id is added to a table made
-- before it.
CREATE TABLE IF NOT EXISTS identity_scanned (
  room_id  TEXT PRIMARY KEY,
  through  INTEGER NOT NULL,
  event_id TEXT NOT NULL,
  store_id TEXT NOT NULL DEFAULT ''
);`

const (
	pushToUser    = "user"
	pushToMachine = "machine"
	// pushToCopy is a removal notice owed to the copy of chains that the user's domain keeps,
	// whose target is the domain, which the machine that made the removal files there (D-402,
	// every machine's custody record is filed with the domain's copy of chains).
	pushToCopy = "copy"

	// The signed request carries a room identifier, and these stand in its place for
	// the two routes that serve no room, so that a signature made for one route, or
	// for a room's sync, cannot be presented at another (D-044, sync requests are
	// signed). Neither can name a room, since a room's identifier is a hash.
	identityFetchScope = protocolNamespace + "/identity-fetch"
	identityPushScope  = protocolNamespace + "/identity-push"

	// maxFetchHashes bounds one fetch request.
	maxFetchHashes = 256
)

// pushAttemptLimit is how many failed attempts a record owed to a target gets before it is no
// longer sent: a week of attempts at the longest backoff. A machine that has been away longer
// learns of the record from a machine that is ahead of it when it returns (D-221, an event
// whose removal notices the receiver lacks is withheld from the assistant until fetched),
// and a record owed to a machine that can never answer, such as a cloud session that ended,
// would otherwise be sent every ten minutes for good (D-268, a record is owed to no removed machine and for a bounded run of failed attempts).
const pushAttemptLimit = 7 * 24 * 6

// propagationBackoff is the wait after the nth failed attempt to fetch or to push,
// doubling from 5s to 10 minutes, so a colleague offline for a day costs a request
// every ten minutes and one back after an hour is reached within ten.
func propagationBackoff(attempts int) time.Duration {
	wait := 5 * time.Second
	for i := 1; i < attempts && wait < 10*time.Minute; i++ {
		wait *= 2
	}
	return min(wait, 10*time.Minute)
}

// --- the withhold rule (D-221) ---

// identityLacks reports whether an event signed for a user names a removal this state does not
// hold. A removal named in a form that is no hash can never be fetched, and is lacking for good,
// which holds the event: a signer that names one has said nothing a receiver can check.
func identityLacks(st *UserState, ev Event) bool {
	if !ev.forUser() {
		return false
	}
	return st.Lacks(removalHashes(ev.RemovalsSeen))
}

// removalHashes reads the hex hashes an event names. One that does not read as a hash
// becomes the zero hash, which no valid removal has, so it stays lacking.
func removalHashes(hexes []string) [][32]byte {
	out := make([][32]byte, 0, len(hexes))
	for _, h := range hexes {
		var a [32]byte
		if b, err := hex.DecodeString(h); err == nil && len(b) == 32 {
			copy(a[:], b)
		}
		out = append(out, a)
	}
	return out
}

// onlyIdentityKnown drops the events signed for a user whose records this machine
// lacks, and those whose machine does not count in what it holds, which a removal
// fetched after the event was stored can make so (D-221; D-220, a removal is a notice, and each room's cutoff is an event the user's machines post). A dropped event stays stored, is shown in the
// view, and is marked there as not yet given to the assistant, since it was never
// delivered. It is given at the first prompt after the records arrive, with no limit
// on how long that takes. One resolution per signing machine, from membership.db and
// the event's own chain, which a machine's own events were never stored from, so a
// prompt waits on no network.
func (d *Daemon) onlyIdentityKnown(evs []Event, roomID string) []Event {
	states := map[string]*UserState{}
	out := evs[:0:0]
	for _, e := range evs {
		if !e.forUser() {
			out = append(out, e)
			continue
		}
		key := e.PeerID + " " + e.signerKey()
		st, ok := states[key]
		if !ok {
			st = d.members.UserState(e.PeerID, e.Chain)
			states[key] = st
		}
		if identityLacks(st, e) || !st.Counts(e.signerKey(), e.signerKey(), roomID, e.PeerSequence) {
			continue
		}
		out = append(out, e)
	}
	return out
}

// wantsFor is the removal notices to fetch for an event the state lacks them for.
func wantsFor(st *UserState, ev Event) []string {
	var out []string
	for i, h := range removalHashes(ev.RemovalsSeen) {
		if _, ok := st.Removals[h]; !ok && h != ([32]byte{}) {
			out = append(out, strings.ToLower(ev.RemovalsSeen[i]))
		}
	}
	return out
}

// WantIdentity records the records an event names that this machine lacks, with
// where the event was and who sent it. A want already recorded is left as it is.
func (m *Membership) WantIdentity(user string, wants []string, roomID, signer, source string) error {
	for _, w := range wants {
		if _, err := m.db.Exec(`INSERT OR IGNORE INTO identity_wants (user, want, room_id, signer, source)
			VALUES (?,?,?,?,?)`, user, w, roomID, signer, source); err != nil {
			return err
		}
	}
	return nil
}

type identityWant struct {
	User, Want, RoomID, Signer, Source string
	Attempts                           int
}

// dueIdentityWants is every want whose next attempt is due, by user.
func (m *Membership) dueIdentityWants(now time.Time) (map[string][]identityWant, error) {
	rows, err := m.db.Query(`SELECT user, want, room_id, signer, source, attempts FROM identity_wants
		WHERE next_try = '' OR next_try <= ? ORDER BY user, want`, now.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]identityWant{}
	for rows.Next() {
		var w identityWant
		if err := rows.Scan(&w.User, &w.Want, &w.RoomID, &w.Signer, &w.Source, &w.Attempts); err != nil {
			return nil, err
		}
		out[w.User] = append(out[w.User], w)
	}
	return out, rows.Err()
}

func (m *Membership) dropIdentityWant(user, want string) error {
	_, err := m.db.Exec(`DELETE FROM identity_wants WHERE user = ? AND want = ?`, user, want)
	return err
}

func (m *Membership) identityWantFailed(w identityWant, now time.Time) error {
	_, err := m.db.Exec(`UPDATE identity_wants SET attempts = ?, next_try = ? WHERE user = ? AND want = ?`,
		w.Attempts+1, now.Add(propagationBackoff(w.Attempts+1)).UTC().Format(time.RFC3339Nano), w.User, w.Want)
	return err
}

// noteLacking records what a just-stored event names that this machine lacks.
func (d *Daemon) noteLacking(ev Event, source string) {
	d.noteLackingIn(nil, ev, source)
}

// noteLackingIn is noteLacking with the users' states kept in states, so that a scan
// of many events resolves each user's records once. A nil states resolves them for
// this event alone.
func (d *Daemon) noteLackingIn(states map[string]*UserState, ev Event, source string) {
	if !ev.forUser() {
		return
	}
	st := states[ev.PeerID]
	if st == nil {
		st = d.members.UserState(ev.PeerID, nil)
		if states != nil {
			states[ev.PeerID] = st
		}
	}
	if !identityLacks(st, ev) {
		return
	}
	if err := d.members.WantIdentity(ev.PeerID, wantsFor(st, ev), ev.RoomID, ev.signerKey(), source); err != nil {
		log.Printf("identity: could not record what %.12s names and this machine lacks: %v", ev.ID(), err)
	}
}

// scanWithheld records a want for every stored event whose records this machine
// lacks and that no earlier pass has read, so that an event stored before this
// build, one stored by a process that stopped before it recorded the want, or one
// whose want was lost with membership.db, is fetched all the same. Each pass reads a
// room's events from the one after where the last pass stopped, as identity_scanned
// records it, so a start of the daemon reads only what arrived since the last pass
// of the one before. It runs at each turn of the identity loop.
func (d *Daemon) scanWithheld() {
	rooms, err := d.members.Rooms()
	if err != nil {
		return
	}
	states := map[string]*UserState{}
	for _, room := range rooms {
		store, err := d.storeFor(room.RoomID)
		if err != nil {
			continue
		}
		after, err := d.members.identityScannedThrough(room.RoomID, store)
		if err != nil {
			continue
		}
		last, lastID, err := store.eachIdentityClaimAfter(room.RoomID, after, func(e Event) {
			d.noteLackingIn(states, e, "")
		})
		if err != nil || last <= after {
			continue
		}
		if err := d.members.setIdentityScanned(room.RoomID, last, lastID, store.id); err != nil {
			log.Printf("identity: could not record how far %s's events were read: %v", room.RoomName, err)
		}
	}
}

// identityScannedThrough is the row after which the scan reads room's events: where
// the last pass stopped in this room database, or 0 when no pass has read the room or
// the pass read another database, one this database was made again in place of. A
// database never numbers a row again, and a retention deletes rows without renumbering
// any, so the row a pass stopped at needs no event there (D-320, D-364).
func (m *Membership) identityScannedThrough(room string, s *Store) (int64, error) {
	var through int64
	var id, storeID string
	err := m.db.QueryRow(`SELECT through, event_id, store_id FROM identity_scanned WHERE room_id = ?`, room).Scan(&through, &id, &storeID)
	if err == sql.ErrNoRows {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if storeID != "" {
		if storeID != s.id {
			return 0, nil
		}
		return through, nil
	}
	held, err := s.eventAtRow(through)
	if err != nil {
		return 0, err
	}
	if held != id {
		return 0, nil
	}
	return through, nil
}

func (m *Membership) setIdentityScanned(room string, through int64, eventID, storeID string) error {
	_, err := m.db.Exec(`INSERT INTO identity_scanned (room_id, through, event_id, store_id) VALUES (?,?,?,?)
		ON CONFLICT(room_id) DO UPDATE SET through = excluded.through, event_id = excluded.event_id, store_id = excluded.store_id`,
		room, through, eventID, storeID)
	return err
}

// RunIdentity fetches the records events name, posts the cutoffs this machine owes for
// its user's removal notices, pushes the records owed to colleagues and to this user's
// other machines, sends the offers owed to colleagues, and asks each removed machine owed it to erase its key, on a loop of
// its own, which ends once this machine has removed itself and erased
// its own key (D-252, a removed machine the user holds is asked to erase its key when it
// next answers).
func (d *Daemon) RunIdentity(every time.Duration) {
	for {
		now := time.Now()
		// A hosting file an operator changed is read within one interval (D-357, a hosted
		// machine is marked by a certificate from its operator's key).
		d.reloadHosting(false)
		d.scanWithheld()
		d.fetchIdentityWants(now)
		d.noteRemovalsKept()
		d.postCutoffs()
		d.postVouches()
		d.pushIdentityRecords(now)
		d.sendOwedOffers(now)
		d.askErasures(now)
		if d.eraseOnceDelivered() {
			return
		}
		time.Sleep(every)
	}
}

// --- the fetch route ---

type identityFetchRequest struct {
	Protocol int `json:"protocol"`
	// Hashes names records by the hex of their hash, of any kind and any user.
	Hashes []string `json:"hashes,omitempty"`
	// Credentials, as a sync request carries them, with identityFetchScope as the room.
	RoomID    string `json:"roomId"`
	PeerID    string `json:"peerId"`
	Timestamp string `json:"timestamp"`
	Nonce     string `json:"nonce"`
	Signature string `json:"signature"`
	Endpoint  string `json:"endpoint,omitempty"`
	Signer    string `json:"signer,omitempty"`
	Chain     *Chain `json:"chain,omitempty"`
}

// identityRecordWire is one record as it travels: its kind and its JSON (D-238,
// identity records are signed over length-prefixed fields and carried as JSON).
type identityRecordWire struct {
	Kind   string          `json:"kind"`
	Record json.RawMessage `json:"record"`
}

type identityFetchResponse struct {
	Protocol int                  `json:"protocol"`
	Records  []identityRecordWire `json:"records"`
}

// mayExchangeIdentity is who may fetch records from this machine or push them to it:
// this machine's own user, from another of the user's machines, and any user or peer
// this machine knows. A stranger is refused, so that a machine is not a directory of
// whom its user knows for anyone who reaches it.
func (d *Daemon) mayExchangeIdentity(peer string) bool {
	return d.isSelf(peer) || d.members.Knows(peer)
}

// verifyIdentityRequest establishes who signed a request to one of the identity
// routes, and that this machine exchanges records with them.
func (d *Daemon) verifyIdentityRequest(scope string, cred syncRequest, r *http.Request) error {
	if cred.RoomID != scope {
		return errors.New("the request is not signed for this route")
	}
	if err := connectedAs(r, cred.requestMachine()); err != nil {
		return err
	}
	// No room: verifyRequest skips admission and verification for an empty room,
	// and the scope stands in the signed room field.
	if err := d.verifyRequest(cred, ""); err != nil {
		return err
	}
	if !d.mayExchangeIdentity(cred.PeerID) {
		return fmt.Errorf("%s is not a peer this machine knows", PeerName(cred.PeerID))
	}
	return nil
}

// handleIdentityFetch answers with the records this machine holds of those asked for,
// whichever user they are of, as /blob does for an image (D-213, a pasted image is
// sent to peers). A record proves itself by its signatures, so serving one discloses
// nothing a chain in an event does not.
func (d *Daemon) handleIdentityFetch(w http.ResponseWriter, r *http.Request) {
	var req identityFetchRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !speaks(req.Protocol) {
		http.Error(w, "unsupported protocol", http.StatusBadRequest)
		return
	}
	cred := syncRequest{PeerID: req.PeerID, RoomID: req.RoomID, Timestamp: req.Timestamp, Nonce: req.Nonce,
		Signature: req.Signature, Endpoint: req.Endpoint, Signer: req.Signer, Chain: req.Chain}
	if err := d.verifyIdentityRequest(identityFetchScope, cred, r); err != nil {
		log.Printf("identity: refused a fetch: %v", err)
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	if len(req.Hashes) > maxFetchHashes {
		http.Error(w, "too many records in one request", http.StatusBadRequest)
		return
	}
	out := identityFetchResponse{Protocol: wireVersion, Records: []identityRecordWire{}}
	for _, h := range req.Hashes {
		var hash [32]byte
		b, err := hex.DecodeString(h)
		if err != nil || len(b) != 32 {
			continue
		}
		copy(hash[:], b)
		kind, body, ok, err := d.members.IdentityRecordByHash(hash)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		if ok {
			out.Records = append(out.Records, identityRecordWire{Kind: kind, Record: body})
		}
	}
	writeJSON(w, out)
}

// --- fetching ---

// identitySources is where to ask for a user's records, in order: the machine that
// signed each event that named them, the machine it arrived from, the admitted
// machines of each room it was in, the user's own machines, then this user's own
// other machines, which hold what this user's machines copy between them (D-221,
// asking only the sender lets a thief withhold the records; D-222).
func (d *Daemon) identitySources(user string, wants []identityWant) []string {
	seen := map[string]bool{}
	var out []string
	add := func(a string) {
		if a != "" && !seen[a] {
			seen[a] = true
			out = append(out, a)
		}
	}
	for _, w := range wants {
		if e, _ := d.members.MachineEndpoint(w.Signer); w.Signer != d.id.PeerID {
			add(e)
		}
		add(w.Source)
	}
	for _, w := range wants {
		if w.RoomID != "" {
			for _, a := range d.members.RoomPeers(w.RoomID, d.id.PeerID) {
				add(a)
			}
		}
	}
	for _, u := range []string{user, d.id.User} {
		if u == "" {
			continue
		}
		ms, _ := d.members.UserMachines(u)
		for _, m := range ms {
			if m.MachineKey != d.id.PeerID {
				add(m.Endpoint)
			}
		}
	}
	return out
}

// fetchIdentityWants makes one pass over the wants that are due, and returns how many
// it satisfied. A want is satisfied when its removal is held.
func (d *Daemon) fetchIdentityWants(now time.Time) int {
	due, err := d.members.dueIdentityWants(now)
	if err != nil {
		return 0
	}
	satisfied := 0
	for user, wants := range due {
		remaining := wants
		for _, addr := range d.identitySources(user, wants) {
			records, err := d.requestIdentity(addr, user, remaining)
			if err != nil {
				continue
			}
			d.keepFetched(user, remaining, records)
			remaining = d.settleWants(user, remaining)
			if len(remaining) == 0 {
				break
			}
		}
		satisfied += len(wants) - len(remaining)
		for _, w := range remaining {
			if w.Attempts%5 == 0 {
				log.Printf("identity: could not fetch %s of %s (attempt %d)", w.Want, PeerName(user), w.Attempts+1)
			}
			_ = d.members.identityWantFailed(w, now)
		}
	}
	if satisfied > 0 {
		log.Printf("identity: fetched %d record(s) that events named", satisfied)
		d.notify()
	}
	return satisfied
}

// keepFetched stores the records a machine answered with that were asked for: a
// removal whose hash was named, since a machine could otherwise fill this one's store
// with anything. PutIdentityRecord
// computes each hash itself, so a record sent under another's hash is not that one.
func (d *Daemon) keepFetched(user string, wants []identityWant, records []identityRecordWire) {
	named := map[string]bool{}
	for _, w := range wants {
		named[w.Want] = true
	}
	for _, rec := range records {
		if rec.Kind != RecordRemoval {
			continue
		}
		if _, hash, err := identityRecordHash(rec.Kind, rec.Record); err != nil || !named[hex.EncodeToString(hash[:])] {
			continue
		}
		if _, _, err := d.keepUserRecord(rec.Kind, user, rec.Record); err != nil {
			log.Printf("identity: a fetched %s record of %s was not kept: %v", rec.Kind, PeerName(user), err)
		}
	}
}

// settleWants drops the wants the records now held satisfy and returns the rest.
func (d *Daemon) settleWants(user string, wants []identityWant) []identityWant {
	var rest []identityWant
	for _, w := range wants {
		done := false
		if b, err := hex.DecodeString(w.Want); err == nil && len(b) == 32 {
			var h [32]byte
			copy(h[:], b)
			_, _, held, _ := d.members.IdentityRecordByHash(h)
			done = held
		}
		if done {
			_ = d.members.dropIdentityWant(user, w.Want)
			continue
		}
		rest = append(rest, w)
	}
	return rest
}

// requestIdentity asks one machine for the records of user that wants name.
func (d *Daemon) requestIdentity(addr, user string, wants []identityWant) ([]identityRecordWire, error) {
	req := identityFetchRequest{Protocol: wireVersion}
	for _, w := range wants {
		req.Hashes = append(req.Hashes, w.Want)
	}
	var out identityFetchResponse
	if err := d.postSigned(addr, "/identity/fetch", identityFetchScope, false, &req, func(c requestCreds) {
		req.RoomID, req.PeerID, req.Timestamp, req.Nonce, req.Signature = identityFetchScope, c.PeerID, c.Timestamp, c.Nonce, c.Signature
		req.Endpoint, req.Signer, req.Chain = c.Endpoint, c.Signer, c.Chain
	}, &out); err != nil {
		return nil, err
	}
	return out.Records, nil
}

// postSigned signs a request for scope, posts it to path at addr and decodes the
// answer. fill writes the credentials into the request before it is encoded. wake says
// to wake a hosted machine first, which a record pushed to it needs and a fetch from it,
// a poll for records, does not (D-350, a sender wakes a hosted machine before a request
// that must reach it, and never before a poll).
func (d *Daemon) postSigned(addr, path, scope string, wake bool, body any, fill func(requestCreds), out any) error {
	conf, err := d.clientConfig("")
	if err != nil {
		return err
	}
	timeout := 20 * time.Second
	if wake {
		timeout = d.wakeFor(addr, timeout)
	}
	client, err := clientFor(addr, timeout, conf)
	if err != nil {
		return err
	}
	cred, err := signRequestAs(d.id, scope, AdvertisedEndpoint())
	if err != nil {
		return err
	}
	fill(cred)
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	resp, err := client.Post(peerURL(path), "application/json", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s answered %s", shortEndpoint(addr), resp.Status)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
}

// --- the push route ---

type identityPushRequest struct {
	Protocol int             `json:"protocol"`
	Kind     string          `json:"kind"`
	Record   json.RawMessage `json:"record"`
	// Credentials, as a sync request carries them, with identityPushScope as the room.
	RoomID    string `json:"roomId"`
	PeerID    string `json:"peerId"`
	Timestamp string `json:"timestamp"`
	Nonce     string `json:"nonce"`
	Signature string `json:"signature"`
	Endpoint  string `json:"endpoint,omitempty"`
	Signer    string `json:"signer,omitempty"`
	Chain     *Chain `json:"chain,omitempty"`
}

type identityPushResponse struct {
	Protocol int `json:"protocol"`
	// Ack is the hex hash of the record, which this machine now holds. The sender
	// counts the record delivered only on it (the pattern "treat something as
	// delivered only once the receiver has said it has it").
	Ack string `json:"ack"`
}

// pushedKind reports whether a machine pushes records of kind: a removal notice, which changes
// whose events count (D-225, a machine sends each removal to every colleague it knows until each
// acknowledges).
func pushedKind(kind string) bool { return kind == RecordRemoval }

// maxPushedRecords is how many removal notices this machine keeps for one user. A user makes one
// only when a machine is lost, removed or restored, so a count near this is a machine pushing
// records to fill this one's disk.
const maxPushedRecords = 1024

// pushedRecordSigned refuses a pushed removal notice that the passkey of the user it names did
// not sign, before it is kept.
func pushedRecordSigned(kind string, body []byte) error {
	switch kind {
	case RecordRemoval:
		var r Removal
		if err := json.Unmarshal(body, &r); err != nil {
			return err
		}
		return r.Verify()
	}
	return fmt.Errorf("%q is not a record that is pushed", kind)
}

// pushedRecordsFull reports whether this machine keeps as many pushed records of user
// as maxPushedRecords allows and does not already hold the one hash names.
func (m *Membership) pushedRecordsFull(user string, hash [32]byte) bool {
	var held, n int
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM identity_records WHERE hash = ?`, hex.EncodeToString(hash[:])).Scan(&held); err != nil || held > 0 {
		return false
	}
	if err := m.db.QueryRow(`SELECT COUNT(*) FROM identity_records WHERE user = ? AND kind = ?`,
		user, RecordRemoval).Scan(&n); err != nil {
		return true
	}
	return n >= maxPushedRecords
}

// handleIdentityPush stores a removal notice a colleague or
// another of this user's machines sent, acknowledges it by its hash, and, when it came
// from a colleague and is new here, owes it to each of this user's other machines
// (D-225, one machine of the colleague acknowledging counts, and it copies the record
// to the colleague's other machines). A record about a user this machine does not know
// is refused, since it has nobody's events to judge by it.
func (d *Daemon) handleIdentityPush(w http.ResponseWriter, r *http.Request) {
	var req identityPushRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !speaks(req.Protocol) {
		http.Error(w, "unsupported protocol", http.StatusBadRequest)
		return
	}
	cred := syncRequest{PeerID: req.PeerID, RoomID: req.RoomID, Timestamp: req.Timestamp, Nonce: req.Nonce,
		Signature: req.Signature, Endpoint: req.Endpoint, Signer: req.Signer, Chain: req.Chain}
	if err := d.verifyIdentityRequest(identityPushScope, cred, r); err != nil {
		log.Printf("identity: refused a push: %v", err)
		http.Error(w, "unauthenticated", http.StatusUnauthorized)
		return
	}
	if !pushedKind(req.Kind) {
		http.Error(w, "not a record that is pushed", http.StatusBadRequest)
		return
	}
	user, hash, err := identityRecordHash(req.Kind, req.Record)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !d.mayExchangeIdentity(user) {
		http.Error(w, "a record of a user this machine does not know", http.StatusForbidden)
		return
	}
	if err := pushedRecordSigned(req.Kind, req.Record); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if d.members.pushedRecordsFull(user, hash) {
		http.Error(w, "this machine holds as many pushed records of that user as it keeps", http.StatusInsufficientStorage)
		return
	}
	_, isNew, err := d.keepUserRecord(req.Kind, user, req.Record)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if isNew && !d.isSelf(req.PeerID) {
		if err := d.members.oweToOwnMachines(hex.EncodeToString(hash[:]), req.Kind, d.id, cred.requestMachine()); err != nil {
			log.Printf("identity: could not record that the user's other machines are owed %s: %v", req.Kind, err)
		}
	}
	if isNew {
		log.Printf("identity: %s of %s pushed by %s", req.Kind, PeerName(user), PeerName(req.PeerID))
		// A notice of this machine's user can name the next default, which settles here at once
		// (D-443, the user's first machine is their default machine until the user designates another).
		if user == d.id.User {
			d.settleDefault()
		}
		d.notify()
	}
	writeJSON(w, identityPushResponse{Protocol: wireVersion, Ack: hex.EncodeToString(hash[:])})
}

// keepUserRecord keeps a record that another machine sent. For a record of this machine's user, it
// first applies each removal held and not applied when the record is a change to the lists, and
// applies a removal it keeps, so that a removed machine's change that arrives after its removal is
// never carried (D-458, a removed machine's changes to the user's lists are signed again by the
// user's other machines). A record of another user is kept as it is.
func (d *Daemon) keepUserRecord(kind, user string, body []byte) ([32]byte, bool, error) {
	own := user == d.id.User
	if own && kind == RecordList {
		if err := d.members.applyRemovals(d.id); err != nil {
			log.Printf("lists: a removal was not applied to the user's lists: %v", err)
		}
	}
	h, isNew, err := d.members.PutIdentityRecord(kind, user, body)
	if err == nil && own && isNew && kind == RecordRemoval {
		if err := d.members.applyRemovals(d.id); err != nil {
			log.Printf("lists: a removal was not applied to the user's lists: %v", err)
		}
	}
	return h, isNew, err
}

// --- pushing ---

// notRemoved is an SQL condition, with its arguments, that leaves out each machine of user
// that a removal removes, since a removed machine is told nothing (D-252, a reachable machine
// is asked to erase its keys before it is removed). It is empty when none is removed.
func (m *Membership) notRemoved(user, column string) (string, []any) {
	st := m.UserState(user, nil)
	var args []any
	for key, ms := range st.Machines {
		if ms.Removed {
			args = append(args, key)
		}
	}
	if len(args) == 0 {
		return "", nil
	}
	return " AND " + column + " NOT IN (?" + strings.Repeat(",?", len(args)-1) + ")", args
}

// oweToOwnMachines records that each of this user's other machines is owed a record,
// apart from the machine it came from.
func (m *Membership) oweToOwnMachines(hash, kind string, id *Identity, from string) error {
	if !id.HasUser() {
		return nil
	}
	cond, extra := m.notRemoved(id.User, "machine_key")
	if _, err := m.db.Exec(`INSERT OR IGNORE INTO identity_push (hash, kind, target, target_kind)
		SELECT ?, ?, machine_key, ? FROM machines WHERE user = ? AND machine_key <> ? AND machine_key <> ?`+cond,
		append([]any{hash, kind, pushToMachine, id.User, id.PeerID, from}, extra...)...); err != nil {
		return err
	}
	return m.stampQueued(time.Now())
}

// stampQueued records now as when each owed row that has no such time was first owed:
// the rows just added, and those an earlier program added.
func (m *Membership) stampQueued(now time.Time) error {
	_, err := m.db.Exec(`UPDATE identity_push SET queued_at = ? WHERE queued_at IS NULL`, now.UTC().Format(time.RFC3339))
	return err
}

// owePushes records, for every removal notice of this machine's
// own user, that every colleague who speaks for a user, and each of this user's other
// machines, is owed it. It is run before each pass, so a record from any path, a
// colleague paired later and a machine added later are all owed what they lack, and
// a row once acknowledged stays so and is not sent again. The cutoffs owed to colleagues
// (oweCutoff) are owed to users, so the deletion of what a removed machine was owed leaves
// them.
func (m *Membership) owePushes(id *Identity) error {
	if !id.HasUser() {
		return nil
	}
	if _, err := m.db.Exec(`INSERT OR IGNORE INTO identity_push (hash, kind, target, target_kind)
		SELECT r.hash, r.kind, k.peer_id, ? FROM identity_records r, known_peers k
		WHERE r.user = ? AND r.kind = ? AND k.peer_id <> ? AND k.peer_id <> ?
		  AND k.peer_id IN (SELECT user FROM identity_records)`,
		pushToUser, id.User, RecordRemoval, id.User, id.PeerID); err != nil {
		return err
	}
	cond, extra := m.notRemoved(id.User, "mc.machine_key")
	if _, err := m.db.Exec(`INSERT OR IGNORE INTO identity_push (hash, kind, target, target_kind)
		SELECT r.hash, r.kind, mc.machine_key, ? FROM identity_records r, machines mc
		WHERE r.user = ? AND r.kind = ? AND mc.user = ? AND mc.machine_key <> ?`+cond,
		append([]any{pushToMachine, id.User, RecordRemoval, id.User, id.PeerID}, extra...)...); err != nil {
		return err
	}
	if err := m.stampQueued(time.Now()); err != nil {
		return err
	}
	// What was owed to a machine before a removal removed it is owed no more.
	for _, key := range extra {
		if _, err := m.db.Exec(`DELETE FROM identity_push WHERE target = ? AND target_kind = ? AND acked_at IS NULL`, key, pushToMachine); err != nil {
			return err
		}
	}
	return nil
}

type owedPush struct {
	Hash, Kind, Target, TargetKind string
	// RoomID is the room a cutoff is an event of, and empty for a removal notice.
	RoomID   string
	Attempts int
}

func (m *Membership) duePushes(now time.Time) ([]owedPush, error) {
	rows, err := m.db.Query(`SELECT hash, kind, target, target_kind, room_id, attempts FROM identity_push
		WHERE acked_at IS NULL AND attempts < ? AND (next_try = '' OR next_try <= ?) ORDER BY target, hash`,
		pushAttemptLimit, now.UTC().Format(time.RFC3339Nano))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []owedPush
	for rows.Next() {
		var p owedPush
		if err := rows.Scan(&p.Hash, &p.Kind, &p.Target, &p.TargetKind, &p.RoomID, &p.Attempts); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (m *Membership) pushAcked(p owedPush, now time.Time) error {
	_, err := m.db.Exec(`UPDATE identity_push SET acked_at = ? WHERE hash = ? AND target = ?`,
		now.UTC().Format(time.RFC3339), p.Hash, p.Target)
	return err
}

func (m *Membership) pushFailed(p owedPush, now time.Time) error {
	_, err := m.db.Exec(`UPDATE identity_push SET attempts = ?, next_try = ? WHERE hash = ? AND target = ?`,
		p.Attempts+1, now.Add(propagationBackoff(p.Attempts+1)).UTC().Format(time.RFC3339Nano), p.Hash, p.Target)
	return err
}

// pushTargets is where a target is reached: every machine of a colleague this machine
// knows an address for, any one of which acknowledging counts, or the one machine.
func (d *Daemon) pushTargets(p owedPush) []string {
	if p.TargetKind == pushToMachine {
		e, _ := d.members.MachineEndpoint(p.Target)
		if e == "" {
			return nil
		}
		return []string{e}
	}
	ms, _ := d.members.UserMachines(p.Target)
	var out []string
	for _, m := range ms {
		if m.Endpoint != "" {
			out = append(out, m.Endpoint)
		}
	}
	return out
}

// pushIdentityRecords makes one pass over the records owed, and returns how many
// were acknowledged. The rows are written before anything is sent, so a restart
// resends what was not acknowledged.
func (d *Daemon) pushIdentityRecords(now time.Time) int {
	if err := d.members.owePushes(d.id); err != nil {
		log.Printf("identity: could not record what is owed: %v", err)
	}
	due, err := d.members.duePushes(now)
	if err != nil {
		return 0
	}
	acked := 0
	for _, p := range due {
		if d.pushOne(p) {
			acked++
			_ = d.members.pushAcked(p, now)
			continue
		}
		if p.Attempts%5 == 0 {
			to := PeerName(p.Target)
			if p.TargetKind == pushToCopy {
				to = "the copy of chains at " + p.Target
			}
			log.Printf("identity: %s %.12s has not reached %s yet (attempt %d)", p.Kind, p.Hash, to, p.Attempts+1)
		}
		_ = d.members.pushFailed(p, now)
	}
	// A record owed, acknowledged or given up on changes whether this machine owes
	// anything (D-351, a hosted machine keeps a file that says whether any machine lacks
	// what it holds).
	if len(due) > 0 {
		d.owedChanged()
	}
	return acked
}

// pushOne sends one record to its target's machines in turn until one acknowledges it: a
// cutoff to the colleague's machines in its room, a removal notice to the identity route, and a
// notice owed to the domain's copy of chains to the copy, whose answer of success acknowledges it.
func (d *Daemon) pushOne(p owedPush) bool {
	if p.Kind == pushKindCutoff {
		return d.pushCutoff(p)
	}
	if p.TargetKind == pushToCopy {
		return d.fileNotice(p)
	}
	var h [32]byte
	b, err := hex.DecodeString(p.Hash)
	if err != nil || len(b) != 32 {
		return false
	}
	copy(h[:], b)
	kind, body, ok, err := d.members.IdentityRecordByHash(h)
	if err != nil || !ok {
		return false
	}
	for _, addr := range d.pushTargets(p) {
		req := identityPushRequest{Protocol: wireVersion, Kind: kind, Record: body}
		var out identityPushResponse
		err := d.postSigned(addr, "/identity/push", identityPushScope, true, &req, func(c requestCreds) {
			req.RoomID, req.PeerID, req.Timestamp, req.Nonce, req.Signature = identityPushScope, c.PeerID, c.Timestamp, c.Nonce, c.Signature
			req.Endpoint, req.Signer, req.Chain = c.Endpoint, c.Signer, c.Chain
		}, &out)
		if err == nil && out.Ack == p.Hash {
			return true
		}
	}
	return false
}
