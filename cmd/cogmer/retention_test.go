package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

// The retention tests use turns of 100,000 bytes, so that a retention of 1MB keeps about ten.
const retainTurn = 100_000

// writeConfig writes the operator's configuration file for p and points p at it.
func writeConfig(t *testing.T, p *offlinePeer, body string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	p.d.configPath = path
}

// noConfig points p at a configuration file that does not exist.
func noConfig(t *testing.T, p *offlinePeer) {
	t.Helper()
	p.d.configPath = filepath.Join(t.TempDir(), "absent.json")
}

// sayBig writes n turns of retainTurn bytes, each naming its number.
func sayBig(t *testing.T, p *offlinePeer, room string, from, n int) {
	t.Helper()
	for i := from; i < from+n; i++ {
		p.say(t, room, "s", EventUserPrompt, fmt.Sprintf("turn %03d ", i)+strings.Repeat("x", retainTurn))
	}
}

// turnsHeld is the numbers of the big turns p holds, oldest first, and how many changes to the
// guest list it holds.
func turnsHeld(t *testing.T, p *offlinePeer, room string) (turns []string, guests int) {
	t.Helper()
	for _, e := range heldEvents(t, p, room) {
		switch {
		case isGuestEventType(e.EventType):
			guests++
		case strings.HasPrefix(e.Content, "turn "):
			turns = append(turns, e.Content[5:8])
		}
	}
	return turns, guests
}

// retainedRoom is a founded room whose founder, on a machine with no configuration file, wrote
// 30 big turns after inviting a colleague, whose machine is the second peer.
func retainedRoom(t *testing.T) (full, other *offlinePeer, room Room) {
	t.Helper()
	ana, ben := newTestUser(t), newTestUser(t)
	full, rooms := newFounder(t, ana.machine(t, "laptop"), ana, 1)
	room = rooms[0]
	other = newUserPeer(t, room.RoomID, room.RoomName, ben.machine(t, "hosted"), ben)
	introduceUsers(t, full, other, room.RoomID)
	if err := full.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	noConfig(t, full)
	full.d.retainPass()
	sayBig(t, full, room.RoomID, 0, 30)
	return full, other, room
}

// A daemon with no configuration file keeps every turn (D-364, a daemon keeps of each room only
// the newest history its operator's configuration file allows).
func TestADaemonWithNoConfigurationFileKeepsEveryTurn(t *testing.T) {
	full, _, room := retainedRoom(t)
	full.d.retainPass()
	if turns, _ := turnsHeld(t, full, room.RoomID); len(turns) != 30 {
		t.Fatalf("a machine with no file holds %d of its 30 turns", len(turns))
	}
}

// A daemon whose file sets a retention deletes the turns past it, oldest first, and keeps the
// changes to the guest list.
func TestADaemonWithARetentionKeepsOnlyItsNewestTurns(t *testing.T) {
	full, _, room := retainedRoom(t)
	writeConfig(t, full, `{"retention": "1MB"}`)
	full.d.retainPass()
	turns, guests := turnsHeld(t, full, room.RoomID)
	if len(turns) == 0 || len(turns) > 10 || turns[len(turns)-1] != "029" {
		t.Fatalf("a retention of 1MB left turns %v", turns)
	}
	if guests != 2 {
		t.Fatalf("the retention left %d of the room's 2 changes to its guest list", guests)
	}
	dropped, _ := full.store.Dropped(room.RoomID)
	if dropped[full.d.id.PeerID] == 0 {
		t.Fatalf("no deleted sequence was recorded: %v", dropped)
	}
}

// A file that is not JSON, or whose retention is not a size of at least 1MB, applies no
// retention, so a mistyped file never deletes a turn.
func TestAMalformedRetentionKeepsEveryTurn(t *testing.T) {
	for _, body := range []string{`retention: 1MB`, `{"retention": "5"}`, `{"retention": "lots"}`, `{"retention": -1}`, `[]`} {
		full, _, room := retainedRoom(t)
		writeConfig(t, full, body)
		full.d.retainPass()
		if turns, _ := turnsHeld(t, full, room.RoomID); len(turns) != 30 {
			t.Errorf("the file %q left %d of 30 turns", body, len(turns))
		}
	}
}

// A setting the daemon does not know is ignored and the retention beside it applies, and a file
// with no retention keeps every turn.
func TestAnUnknownSettingLeavesTheRetentionApplied(t *testing.T) {
	full, _, room := retainedRoom(t)
	writeConfig(t, full, `{"retention": "1MB", "idleStop": "10m"}`)
	full.d.retainPass()
	if turns, _ := turnsHeld(t, full, room.RoomID); len(turns) > 10 {
		t.Fatalf("a retention beside an unknown setting left %d turns", len(turns))
	}

	full2, _, room2 := retainedRoom(t)
	writeConfig(t, full2, `{"idleStop": "10m"}`)
	full2.d.retainPass()
	if turns, _ := turnsHeld(t, full2, room2.RoomID); len(turns) != 30 {
		t.Fatalf("a file with no retention left %d of 30 turns", len(turns))
	}
}

// A machine with a retention asks only for the turns inside its window, receives every change to
// the guest list however old, and never fetches again a turn it deleted, while the machine it
// syncs with, which has no file, keeps every turn.
func TestAMachineWithARetentionNeverFetchesTheTurnsOutsideIt(t *testing.T) {
	full, kept, room := retainedRoom(t)
	writeConfig(t, kept, `{"retention": "1MB"}`)
	kept.d.retainPass()

	counter := &syncCounter{}
	counted := counter.wrap(t, full)
	pull(t, kept, &offlinePeer{d: full.d, store: full.store, addr: counted})
	turns, guests := turnsHeld(t, kept, room.RoomID)
	if len(turns) == 0 || len(turns) > 10 || turns[len(turns)-1] != "029" {
		t.Fatalf("the machine with a retention took turns %v", turns)
	}
	if guests != 2 {
		t.Fatalf("the machine with a retention took %d of the room's 2 changes to its guest list", guests)
	}
	if got := counter.turnsSent(); got != len(turns) {
		t.Fatalf("the machine was sent %d turns and kept %d, so it was sent turns outside its window", got, len(turns))
	}

	// New turns push older ones out, and neither poll nor pass brings any back.
	sayBig(t, full, room.RoomID, 30, 10)
	pull(t, kept, full)
	kept.d.retainPass()
	for i := 0; i < 3; i++ {
		if n := pull(t, kept, full); n != 0 {
			t.Fatalf("a poll after the pass stored %d events", n)
		}
	}
	turns, _ = turnsHeld(t, kept, room.RoomID)
	if len(turns) > 10 || turns[len(turns)-1] != "039" || turns[0] <= "029" {
		t.Fatalf("after more turns the machine holds %v", turns)
	}
	// What it deleted counts as held, so its poll says it holds every sequence of the founder.
	have, err := kept.store.SyncState(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	if top, _ := full.store.HighestSequence(full.d.id.PeerID); have[full.d.id.PeerID] != top {
		t.Fatalf("the machine says it holds the founder's events through %d, of %d", have[full.d.id.PeerID], top)
	}

	// A turn it deleted is not stored again, whoever sends it.
	all, _ := full.store.ListRoom(room.RoomID)
	var old Event
	for _, e := range all {
		if strings.HasPrefix(e.Content, "turn 000") {
			old = e
		}
	}
	resend := servePeerTLSHandler(t, full.d, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, syncResponse{Protocol: wireVersion, RoomID: room.RoomID, Events: []wireEvent{toWire(old)}})
	}))
	if n, err := kept.d.pullFrom(resend); err != nil || n != 0 {
		t.Fatalf("a deleted turn sent again was stored (%d): %v", n, err)
	}

	// The colleague's machine, with no file, keeps everything after syncing both ways.
	kept.say(t, room.RoomID, "s", EventUserPrompt, "turn 040 from the machine with a retention")
	pull(t, full, kept)
	full.d.retainPass()
	if turns, _ := turnsHeld(t, full, room.RoomID); len(turns) != 41 {
		t.Fatalf("the machine with no file holds %d of 41 turns", len(turns))
	}
}

// A machine that lacks the turns another deleted names the run it holds past them, so that it is
// not sent that run again at every poll, and the page of the machine that deleted them names the
// colleagues whose machines hold them.
func TestAMachineLackingDeletedTurnsIsNotSentTheRestAgainAndThePageSaysWhoHoldsThem(t *testing.T) {
	full, kept, room := retainedRoom(t)
	writeConfig(t, kept, `{"retention": "1MB"}`)
	kept.d.retainPass()
	pull(t, kept, full)

	// The founder holds everything, and says so when it polls.
	pull(t, full, kept)
	st, err := kept.d.snapshot(room)
	if err != nil {
		t.Fatal(err)
	}
	if st.Kept == nil || !st.Kept.Dropped || st.Kept.Retention != "1MB" {
		t.Fatalf("the page of the machine with a retention is told %+v", st.Kept)
	}
	if len(st.Kept.HeldBy) != 1 || st.Kept.HeldBy[0] != full.d.id.Peer() {
		t.Fatalf("the page names %v as holding the earlier turns, want the founder %s", st.Kept.HeldBy, full.d.id.Peer())
	}

	// A third guest's machine reaches only the machine with a retention.
	cal := newTestUser(t)
	third := newUserPeer(t, room.RoomID, room.RoomName, cal.machine(t, "tablet"), cal)
	introduceUsers(t, kept, third, room.RoomID)
	introduceUsers(t, full, third, room.RoomID)
	if err := full.d.InviteUser(room.RoomID, cal.id); err != nil {
		t.Fatal(err)
	}
	pull(t, kept, full)
	noConfig(t, third)
	third.d.retainPass()
	counter := &syncCounter{}
	via := &offlinePeer{d: kept.d, store: kept.store, addr: counter.wrap(t, kept)}
	pull(t, third, via)
	first := counter.turnsSent()
	if first == 0 {
		t.Fatal("the third machine was sent no turn")
	}
	for i := 0; i < 3; i++ {
		pull(t, third, via)
	}
	if again := counter.turnsSent() - first; again != 0 {
		t.Fatalf("the third machine was sent %d turns again after it held them", again)
	}
	st, _ = kept.d.snapshot(room)
	for _, u := range st.Kept.HeldBy {
		if u == third.d.id.Peer() {
			t.Fatal("the page names a machine that lacks the earlier turns as holding them")
		}
	}
	st3, _ := third.d.snapshot(room)
	if st3.Kept == nil || !st3.Kept.Missing || st3.Kept.Dropped {
		t.Fatalf("the third machine's page is told %+v, want that earlier turns have not reached it", st3.Kept)
	}
	// The export says the same as the page, so that a part of the room is never taken for
	// the whole (D-218, the export is the whole room as text-only Markdown).
	if out := exportMarkdown(st, time.Now()); !strings.Contains(out, "Earlier turns of this room are not kept on this machine, which keeps the newest 1MB") {
		t.Errorf("the export of the machine with a retention does not say where its turns begin:\n%.400s", out)
	}
	if out := exportMarkdown(st3, time.Now()); !strings.Contains(out, "Earlier turns of this room have not reached this machine.") {
		t.Errorf("the export of the machine that lacks earlier turns does not say so:\n%.400s", out)
	}

	// The founder's machine is never told of a boundary.
	stf, _ := full.d.snapshot(room)
	if stf.Kept != nil {
		t.Fatalf("the founder's page is told %+v", stf.Kept)
	}
}

// The page draws the boundary above the oldest turn once it holds the oldest the machine holds.
func TestThePageSaysWhenEarlierTurnsAreNotKeptHere(t *testing.T) {
	src := staticPageScripts(t)
	if n := strings.Count(src, "atStart: !more"); n != 1 {
		t.Errorf("the paged page tells the drawing whether it holds the oldest turn %d times, want once", n)
	}
	page := string(uiPage)
	for what, want := range map[string]string{
		"the place above the feed":            `<div id="kept" hidden></div>`,
		"drawn only at the oldest turn":       "kept.hidden=!k||!atStart;",
		"that earlier turns are not kept":     "Earlier turns of this room are not kept on this machine",
		"who holds them":                      "They are held by the machines of: ",
		"that none says it holds them":        "No machine that has asked this one for the room says it holds them.",
		"that earlier turns have not arrived": "Earlier turns of this room have not reached this machine.",
	} {
		if n := strings.Count(page, want); n != 1 {
			t.Errorf("%s: the page holds %q %d times, want once", what, want, n)
		}
	}
}

// syncCounter counts the turns a machine's sync answers carry.
type syncCounter struct {
	mu    sync.Mutex
	turns int
}

func (c *syncCounter) turnsSent() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.turns
}

// wrap serves p's routes at a new address, counting the turns each sync answer carries.
func (c *syncCounter) wrap(t *testing.T, p *offlinePeer) string {
	t.Helper()
	routes := p.d.PeerRoutes()
	return servePeerTLSHandler(t, p.d, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sync" {
			routes.ServeHTTP(w, r)
			return
		}
		rec := httptest.NewRecorder()
		routes.ServeHTTP(rec, r)
		body, _ := io.ReadAll(rec.Body)
		var out syncResponse
		if json.Unmarshal(body, &out) == nil {
			c.mu.Lock()
			for _, e := range out.Events {
				if isTurnType(e.EventType) {
					c.turns++
				}
			}
			c.mu.Unlock()
		}
		for k, v := range rec.Header() {
			w.Header()[k] = v
		}
		w.WriteHeader(rec.Code)
		_, _ = io.Copy(w, bytes.NewReader(body))
	}))
}

// A machine that deleted the earliest turns of a room from before user identities computes the
// same guest list as one that holds every turn, since each signer's first event from before
// them, which makes its user a founder, is never deleted (D-243, a room from before user
// identities takes one guest list, founded by the users whose machines wrote its turns).
func TestAPrunedMachineFoundsARoomFromBeforeUsersAsAnUnprunedOneDoes(t *testing.T) {
	a := newOfflinePeer(t, oldRoom, oldRoomName)
	b := newOfflinePeer(t, oldRoom, oldRoomName)
	introduce(t, a, b, oldRoom)
	a.say(t, oldRoom, "s", EventUserPrompt, "before a")
	b.say(t, oldRoom, "s", EventUserPrompt, "before b")
	settle(t, a, b, Room{RoomID: oldRoom})
	aKey, bKey := a.d.id.PeerID, b.d.id.PeerID
	ub := becomeTestUser(t, b, "bob-desktop")
	ua := becomeTestUser(t, a, "alice-laptop")
	// Each machine holds the link of the other's key to its user, as the move release records it.
	linkAsTheMoveReleaseDid(t, a.d.members, bKey, ub.id)
	linkAsTheMoveReleaseDid(t, b.d.members, aKey, ua.id)
	sayBig(t, a, oldRoom, 0, 30)
	settle(t, a, b, Room{RoomID: oldRoom})
	noConfig(t, a)
	writeConfig(t, b, `{"retention": "1MB"}`)
	b.d.retainPass()
	if turns, _ := turnsHeld(t, b, oldRoom); len(turns) > 10 {
		t.Fatalf("the machine with a retention holds %d turns", len(turns))
	}
	list := func(p *offlinePeer) string {
		t.Helper()
		g, _, err := p.d.resolveRoomGuests(p.store, oldRoom)
		if err != nil {
			t.Fatal(err)
		}
		var users []string
		for u, ok := range g.Admitted {
			if ok {
				users = append(users, u)
			}
		}
		sort.Strings(users)
		return strings.Join(users, ",")
	}
	if pruned, full := list(b), list(a); pruned != full || strings.Count(full, ",") != 1 {
		t.Fatalf("the pruned machine admits %q and the unpruned one %q, want the same two users", pruned, full)
	}

	// A machine that keeps a window is sent each signer's first event from before user
	// identities however far outside the window it falls.
	signers, _ := a.store.signers(oldRoom)
	from := map[string]int64{}
	for _, k := range signers {
		from[k] = 1 << 40
	}
	page, _, err := a.store.EventsPage(oldRoom, map[string]int64{}, from)
	if err != nil {
		t.Fatal(err)
	}
	var firsts []string
	for _, e := range page {
		if e.PeerSequence == 1 && e.SigVersion != 4 {
			firsts = append(firsts, e.Content)
		}
	}
	sort.Strings(firsts)
	if strings.Join(firsts, ",") != "before a,before b" {
		t.Fatalf("a page past every turn carries the first events %q", firsts)
	}
}

// A room whose machine deleted every turn it wrote, under its retention, is not reported as a
// lost room when it is opened (D-169, a lost room state is reported when the room is opened).
func TestDeletedOwnTurnsAreNotReportedAsALostRoom(t *testing.T) {
	full, kept, room := retainedRoom(t)
	for i := 0; i < 3; i++ {
		kept.say(t, room.RoomID, "s", EventUserPrompt, "an early turn of the machine with a retention")
	}
	writeConfig(t, kept, `{"retention": "1MB"}`)
	kept.d.retainPass()
	for i := 0; i < 3; i++ {
		sayBig(t, full, room.RoomID, 30+5*i, 5)
		pull(t, kept, full)
		kept.d.retainPass()
	}
	if top, _ := kept.store.HighestSequence(kept.d.id.PeerID); top != 0 {
		t.Fatalf("the machine still holds its own turns through %d, so this test shows nothing", top)
	}
	buf := captureLog(t)
	if _, err := restarted(t, kept.d).storeFor(room.RoomID); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(buf.String(), "ROOM STATE LOST") {
		t.Fatalf("a room whose own turns a retention deleted was reported lost:\n%s", buf.String())
	}
}

// The identity scan's record of where its last pass stopped names a row, and a retention that
// deletes that row leaves the scan continuing from it rather than reading the room again from
// its first event (D-320, the scan for identity records reads only the events stored since its
// last pass).
func TestTheIdentityScanContinuesPastARowARetentionDeleted(t *testing.T) {
	full, _, room := retainedRoom(t)
	evs, err := full.store.ListRoom(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	var row int64
	var id string
	if err := full.store.db.QueryRow(`SELECT rowid_alias, event_id FROM events WHERE content LIKE 'turn 001 %'`).Scan(&row, &id); err != nil {
		t.Fatalf("setup: %v (%d events)", err, len(evs))
	}
	if err := full.d.members.setIdentityScanned(room.RoomID, row, id, full.store.id); err != nil {
		t.Fatal(err)
	}
	writeConfig(t, full, `{"retention": "1MB"}`)
	full.d.retainPass()
	if held, _ := full.store.eventAtRow(row); held != "" {
		t.Fatal("the retention kept the row the scan stopped at, so this test shows nothing")
	}
	if got, err := full.d.members.identityScannedThrough(room.RoomID, full.store); err != nil || got != row {
		t.Fatalf("the scan starts after row %d (%v), want %d", got, err, row)
	}
}

// A room database made again in place of one the scan read is read from its first event, even
// on a machine whose retention has recorded deletions in the new database, since the scan's
// record names the database it was made in (D-320).
func TestTheIdentityScanReadsARoomDatabaseMadeAgainFromItsStart(t *testing.T) {
	full, _, room := retainedRoom(t)
	var row int64
	var id string
	if err := full.store.db.QueryRow(`SELECT rowid_alias, event_id FROM events ORDER BY rowid_alias DESC LIMIT 1`).Scan(&row, &id); err != nil {
		t.Fatal(err)
	}
	if err := full.d.members.setIdentityScanned(room.RoomID, row, id, full.store.id); err != nil {
		t.Fatal(err)
	}
	var path string
	if err := full.store.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&path); err != nil {
		t.Fatal(err)
	}
	full.d.storesMu.Lock()
	delete(full.d.stores, room.RoomID)
	full.d.storesMu.Unlock()
	full.store.Close()
	for _, suffix := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(path + suffix); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	setHome(t, filepath.Dir(filepath.Dir(path)))
	again, err := full.d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	// One answer that carries the turns outside the machine's window records deletions in
	// the new database before anything is stored in it.
	if _, err := again.RecordDropped(room.RoomID, map[string]int64{full.d.id.PeerID: 5}); err != nil {
		t.Fatal(err)
	}
	if got, err := full.d.members.identityScannedThrough(room.RoomID, again); err != nil || got != 0 {
		t.Fatalf("the scan of a database made again starts after row %d (%v), want its first event", got, err)
	}
}

// retainImage is the size the image retention tests give each image, twice a big turn's text.
const retainImage = 2 * retainTurn

// sayWithImage writes a short turn naming its number and an image of retainImage bytes whose hash
// is made from key, so that turns given the same key name the same image. The image's file is
// never stored on any machine.
func sayWithImage(t *testing.T, p *offlinePeer, room string, i int, key string) {
	t.Helper()
	sha := fmt.Sprintf("%064x", key)
	if len(sha) > 64 {
		sha = sha[:64]
	}
	meta := map[string]any{"images": []map[string]any{{"n": 1, "sha256": sha, "type": "image/png", "size": retainImage}}}
	if _, err := p.d.appendLocal(p.store, Room{RoomID: room}, "s", EventUserPrompt, fmt.Sprintf("turn %03d [Image #1]", i), meta); err != nil {
		t.Fatal(err)
	}
}

// retainedImageRoom is retainedRoom's two machines, whose founder wrote 30 short turns each naming an
// image, which is a different image for each turn when distinct is set and the same one otherwise.
func retainedImageRoom(t *testing.T, distinct bool) (full, other *offlinePeer, room Room) {
	t.Helper()
	ana, ben := newTestUser(t), newTestUser(t)
	full, rooms := newFounder(t, ana.machine(t, "laptop"), ana, 1)
	room = rooms[0]
	other = newUserPeer(t, room.RoomID, room.RoomName, ben.machine(t, "hosted"), ben)
	introduceUsers(t, full, other, room.RoomID)
	if err := full.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	noConfig(t, full)
	full.d.retainPass()
	for i := 0; i < 30; i++ {
		key := "the same image"
		if distinct {
			key = fmt.Sprintf("image %03d", i)
		}
		sayWithImage(t, full, room.RoomID, i, key)
	}
	return full, other, room
}

// A turn counts the images it names against the bound, so a room of short turns with an image
// each keeps no more than the bound's worth of images, and an image that several turns name
// counts once (D-364, a daemon keeps of each room only the newest history its operator's
// configuration file allows).
func TestAnImageHeavyRoomIsCutAtTheBoundCountingItsImages(t *testing.T) {
	full, _, room := retainedImageRoom(t, true)
	writeConfig(t, full, `{"retention": "1MB"}`)
	full.d.retainPass()
	turns, _ := turnsHeld(t, full, room.RoomID)
	if len(turns) == 0 || len(turns) > 1_000_000/retainImage || turns[len(turns)-1] != "029" {
		t.Fatalf("a retention of 1MB left turns %v of short turns with an image of %d bytes each", turns, retainImage)
	}

	same, _, room2 := retainedImageRoom(t, false)
	writeConfig(t, same, `{"retention": "1MB"}`)
	same.d.retainPass()
	if turns, _ := turnsHeld(t, same, room2.RoomID); len(turns) != 30 {
		t.Fatalf("30 short turns naming one image kept %d turns, so the image counted more than once", len(turns))
	}
}

// The machine that asks and the machine that answers count images alike, so the asker is sent
// only the turns inside its window, though it holds none of their images' files, and its own
// pass then deletes nothing more.
func TestTheAskerAndTheAnswererAgreeOnAWindowWithImages(t *testing.T) {
	full, kept, room := retainedImageRoom(t, true)
	writeConfig(t, kept, `{"retention": "1MB"}`)
	kept.d.retainPass()

	counter := &syncCounter{}
	counted := counter.wrap(t, full)
	pull(t, kept, &offlinePeer{d: full.d, store: full.store, addr: counted})
	turns, _ := turnsHeld(t, kept, room.RoomID)
	if len(turns) == 0 || len(turns) > 1_000_000/retainImage || turns[len(turns)-1] != "029" {
		t.Fatalf("the machine with a retention took turns %v", turns)
	}
	if got := counter.turnsSent(); got != len(turns) {
		t.Fatalf("the machine was sent %d turns and kept %d, so the answer's window was not the asker's", got, len(turns))
	}
	kept.d.retainPass()
	if after, _ := turnsHeld(t, kept, room.RoomID); len(after) != len(turns) {
		t.Fatalf("the asker's pass cut %v to %v, so the two machines' windows differ", turns, after)
	}
}
