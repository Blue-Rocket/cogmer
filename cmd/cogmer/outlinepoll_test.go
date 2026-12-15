package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A machine that holds a room's structure apart from its turns polls the user's own machines
// for it, and is sent the room's changes to the guest list and its cutoffs whole and every other
// event as an outline (D-442, every non-cloud machine of a user holds the structure of the user's
// ordinary rooms; D-441, an event is signed over a digest of its text and metadata, so that its
// outline verifies without them).

// newStructurePeer is newUserPeer for a machine that holds the room only for its structure.
func newStructurePeer(t *testing.T, roomID, roomName string, id *Identity) *offlinePeer {
	t.Helper()
	setHome(t, t.TempDir())
	if err := recordEndpoint(sharedTestAddress); err != nil {
		t.Fatal(err)
	}
	m, err := OpenMembership()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	if err := m.RecordStructure(roomID, roomName); err != nil {
		t.Fatal(err)
	}
	d := &Daemon{id: id, members: m, stores: map[string]*Store{}}
	d.askRooms = func(_ string, rooms []Room) []Room { return rooms }
	t.Cleanup(d.closeStores)
	store, err := d.storeFor(roomID)
	if err != nil {
		t.Fatal(err)
	}
	up := &atomic.Bool{}
	up.Store(true)
	addr := servePeerTLSHandler(t, d, d.PeerRoutes())
	return &offlinePeer{d: d, store: store, addr: addr, up: up}
}

// outlinesAs is a sync request by id for a room's outlines, from what have says it holds.
func outlinesAs(t *testing.T, d *Daemon, id *Identity, roomID string, have map[string]int64) *httptest.ResponseRecorder {
	t.Helper()
	c, err := signRequestAs(id, roomID, "")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(syncRequest{Protocol: wireVersion, RoomID: roomID, Have: have, PeerID: c.PeerID, Timestamp: c.Timestamp,
		Nonce: c.Nonce, Signature: c.Signature, Signer: c.Signer, Chain: c.Chain, Outlines: true})
	w := httptest.NewRecorder()
	d.PeerRoutes().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/sync", bytes.NewReader(body)))
	return w
}

// answerOf is the events an answer carries, as the asker reads them.
func answerOf(t *testing.T, w *httptest.ResponseRecorder) syncResponse {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("the request was answered %d %s", w.Code, w.Body.String())
	}
	var out syncResponse
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// outlineHeld reports whether p holds the outline of the event whose digest is digest, as a row
// with no text.
func outlineHeld(t *testing.T, p *offlinePeer, roomID, digest string) bool {
	t.Helper()
	for _, e := range heldEvents(t, p, roomID) {
		if e.Digest == digest && e.Outline && e.Content == "" {
			return true
		}
	}
	return false
}

// turnOf is the event of room on p whose text is text.
func turnOf(t *testing.T, p *offlinePeer, roomID, text string) Event {
	t.Helper()
	for _, e := range heldEvents(t, p, roomID) {
		if e.Content == text {
			return e
		}
	}
	t.Fatalf("no event says %q", text)
	return Event{}
}

func TestAMachineThatHoldsARoomsStructureReceivesTurnsAsOutlinesAndStructureWhole(t *testing.T) {
	a, b := twoMachines(t)
	room := foundAndSay(t, a, "THE TURN ITSELF")
	a.d.exchangeSelfLists()
	if got := structureRoomIDs(t, b.d.members); !slices.Equal(got, []string{room.RoomID}) {
		t.Fatalf("the second machine holds %v for their structure", got)
	}
	keepAddresses(t, a, b)
	pullOn(t, b, a.addr)

	b.use(t)
	store, err := b.d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	evs, err := store.ListRoom(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	var outlines, whole int
	for _, e := range evs {
		if err := e.Verify(); err != nil {
			t.Errorf("a held row does not verify: %v", err)
		}
		switch {
		case isStructureEventType(e.EventType) && !e.Outline && e.Content != "":
			whole++
		case e.EventType == EventUserPrompt && e.Outline && e.Content == "" && len(e.Metadata) == 0:
			outlines++
		default:
			t.Errorf("the machine holding the structure holds %s outline=%v %q", e.EventType, e.Outline, e.Content)
		}
	}
	if whole == 0 || outlines != 1 {
		t.Errorf("the machine holds %d changes to the guest list whole and %d outlines, want the founding and one outline", whole, outlines)
	}
	if holds(t, b, room, "THE TURN ITSELF") {
		t.Error("the machine that holds only the room's structure holds the turn's text")
	}
}

func TestAColleaguesPollOfAStructureOnlyMachineGetsNoEvent(t *testing.T) {
	a, b := twoMachines(t)
	cal := newTestUser(t)
	calDesk := cal.machine(t, "desk")
	room := foundAndSay(t, a, "NOT FOR CAL FROM HERE")
	for _, m := range []*machine{a, b} {
		if err := m.d.members.Allow(cal.id, "cal"); err != nil {
			t.Fatal(err)
		}
		if err := m.d.members.MarkVerified(cal.id); err != nil {
			t.Fatal(err)
		}
	}
	a.use(t)
	if err := a.d.InviteUser(room.RoomID, cal.id); err != nil {
		t.Fatal(err)
	}
	a.d.exchangeSelfLists()
	pullOn(t, b, a.addr)
	if !b.d.members.IsGuest(room.RoomID, cal.id) {
		t.Fatal("the machine holding the structure does not hold cal as a guest, so this test shows nothing")
	}

	b.use(t)
	for name, w := range map[string]*httptest.ResponseRecorder{
		"whole":    syncAs(t, b.d, calDesk, room.RoomID),
		"outlines": outlinesAs(t, b.d, calDesk, room.RoomID, nil),
	} {
		if got := answerOf(t, w); len(got.Events) != 0 {
			t.Errorf("a colleague's poll for the %s room was answered with %d events", name, len(got.Events))
		}
	}
	if b.d.members.IsRoomMachine(room.RoomID, calDesk.PeerID) || len(b.d.members.StructureMachines(room.RoomID, cal.id)) != 0 {
		t.Error("the colleague's machine was recorded in a room held here only for its structure")
	}
}

func TestAnOutlinePollFromAnotherUsersMachineIsRefused(t *testing.T) {
	a := newMachine(t)
	makePasskeyUser(t, a, newSoftPasskey(t))
	cal := newTestUser(t)
	calDesk := cal.machine(t, "desk")
	room := foundAndSay(t, a, "WHOLE FOR CAL")
	if err := a.d.members.Allow(cal.id, "cal"); err != nil {
		t.Fatal(err)
	}
	if err := a.d.members.MarkVerified(cal.id); err != nil {
		t.Fatal(err)
	}
	a.use(t)
	if err := a.d.InviteUser(room.RoomID, cal.id); err != nil {
		t.Fatal(err)
	}
	if w := outlinesAs(t, a.d, calDesk, room.RoomID, nil); w.Code != http.StatusUnauthorized {
		t.Errorf("a colleague's request for outlines was answered %d %s", w.Code, w.Body.String())
	}
	if len(a.d.members.StructureMachines(room.RoomID, cal.id)) != 0 || a.d.members.IsRoomMachine(room.RoomID, calDesk.PeerID) {
		t.Error("the refused machine was recorded in the room")
	}
	// The same machine asking for the room whole is answered whole.
	got := answerOf(t, syncAs(t, a.d, calDesk, room.RoomID))
	if !slices.ContainsFunc(got.Events, func(e wireEvent) bool { return e.Content == "WHOLE FOR CAL" && e.Digest == "" }) {
		t.Errorf("the colleague's whole request was answered with %+v", got.Events)
	}
}

func TestAStructureOnlyPollerIsNotRecordedAsJoined(t *testing.T) {
	a, b := twoMachines(t)
	room := foundAndSay(t, a, "JOINED ONLY HERE")
	a.d.exchangeSelfLists()
	pullOn(t, b, a.addr)

	if a.d.members.IsRoomMachine(room.RoomID, b.d.id.PeerID) {
		t.Error("the machine that asked for outlines was recorded as one that joined the room")
	}
	if got := a.d.members.StructureMachines(room.RoomID, a.d.id.User); !slices.Equal(got, []string{b.d.id.PeerID}) {
		t.Errorf("the room's structure holders are %v, want the machine that asked for outlines", got)
	}
	if entry, _ := a.d.members.roomEntryOf(a.d.id.User, room.RoomID); slices.Contains(entry.Machines, b.d.id.PeerID) {
		t.Errorf("the user's room list names the structure holder as one that joined: %v", entry.Machines)
	}
}

func TestAStructureOnlyRoomIsPolledAtTheQuietRateAndNeverNudged(t *testing.T) {
	a, b := twoMachines(t)
	room := foundAndSay(t, a, "QUIET STRUCTURE")
	a.d.exchangeSelfLists()
	pullOn(t, b, a.addr)
	keepAddresses(t, a, b)

	pace := func(m *machine, addr string) pollDecision {
		m.use(t)
		return decidePoll(pollState{started: time.Now(), last: pollBroughtEvents}, m.d.pollFactsFor(addr, time.Now()), m.d.pacing(time.Second))
	}
	// The machine that holds the structure asks the machine that holds the turns, for the room's
	// outlines only, and at the quiet rate even after a poll that brought events.
	b.use(t)
	if !slices.Contains(b.d.syncTargets(), a.addr) {
		t.Fatalf("the structure holder does not ask the machine that holds the turns: %v", b.d.syncTargets())
	}
	held, err := b.d.heldRooms()
	if err != nil {
		t.Fatal(err)
	}
	if asked := b.d.roomsToAsk(a.addr, held); len(asked) != 1 || !asked[0].heldForStructure() {
		t.Errorf("the structure holder asks the other machine about %+v", asked)
	}
	if d := pace(b, a.addr); d.wait != quietPollCap || d.wakeable || d.nudgeable {
		t.Errorf("the structure holder polls the machine that holds the turns as %s", d.verbose())
	}
	// After a failed poll, a nudge does not end the wait either.
	if d := decidePoll(pollState{started: time.Now(), last: pollFailedNow, failures: 1}, b.d.pollFactsFor(a.addr, time.Now()), b.d.pacing(time.Second)); d.wakeable || d.nudgeable {
		t.Errorf("after a failed poll, the structure holder polls the machine that holds the turns as %s", d.verbose())
	}

	// The machine that holds the turns asks the structure holder for the room's structure at the
	// quiet rate, and never nudges it when a session there writes.
	a.use(t)
	if !slices.Contains(a.d.syncTargets(), b.addr) {
		t.Errorf("the machine that holds the turns does not ask the structure holder: %v", a.d.syncTargets())
	}
	if slices.Contains(a.d.members.RoomPeers(room.RoomID, a.d.id.PeerID), b.addr) || a.d.pollsFor(b.addr, room.RoomID) {
		t.Error("the structure holder is among the machines a write in the room nudges")
	}
	if d := pace(a, b.addr); d.wait != quietPollCap || d.wakeable || d.nudgeable {
		t.Errorf("the machine that holds the turns polls the structure holder as %s", d.verbose())
	}

	// A machine that joined the room is polled at once after a poll that brought events.
	joinByName(t, b, room.RoomName, "b-session")
	b.use(t)
	if d := pace(b, a.addr); d.wait != time.Second {
		t.Errorf("once a session joined the room, its machine polls the other as %s", d.verbose())
	}
}

func TestAnEnclavesOutlinesReachOnlyTheUsersMachinesItAdmits(t *testing.T) {
	ana := newPasskeyTestUser(t, "ana")
	a, enclave := newEnclaveFounder(t, ana.machine(t, "laptop"), ana)
	ordinary, err := a.d.FoundRoom(false, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range []Room{enclave, ordinary} {
		store, err := a.d.storeFor(r.RoomID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := a.d.appendLocal(store, r, "a", EventUserPrompt, "SAID IN "+r.RoomID, nil); err != nil {
			t.Fatal(err)
		}
	}

	outlineOfTurn := func(got syncResponse) bool {
		return slices.ContainsFunc(got.Events, func(e wireEvent) bool {
			ev := fromWire(e)
			return e.EventType == EventUserPrompt && e.Digest != "" && e.Content == "" && ev.Verify() == nil
		})
	}
	desk := ana.machine(t, "desk")
	if got := answerOf(t, outlinesAs(t, a.d, desk, enclave.RoomID, nil)); !outlineOfTurn(got) {
		t.Errorf("the user's machine the enclave admits was sent %+v", got.Events)
	}
	server := hostedCustodyMachine(t, ana, "server")
	if w := outlinesAs(t, a.d, server, enclave.RoomID, nil); w.Code != http.StatusUnauthorized {
		t.Errorf("the user's hosted machine the enclave does not allow was answered %d %s", w.Code, w.Body.String())
	}
	if got := answerOf(t, outlinesAs(t, a.d, server, ordinary.RoomID, nil)); !outlineOfTurn(got) {
		t.Errorf("the hosted machine was not sent the ordinary room's outlines, so the refusal above shows nothing: %+v", got.Events)
	}
	if slices.Contains(a.d.members.StructureMachines(enclave.RoomID, ana.id), server.PeerID) {
		t.Error("the refused machine was recorded as holding the enclave's structure")
	}
}

func TestAMachineReceivesNoOutlineOfAnEnclaveTurnWrittenBeforeItsUsersAdmission(t *testing.T) {
	ana, ben := newPasskeyTestUser(t, "ana"), newPasskeyTestUser(t, "ben")
	a, room := newEnclaveFounder(t, ana.machine(t, "laptop"), ana)
	desk := newUserPeer(t, room.RoomID, room.RoomName, ben.machine(t, "desk"))
	introduceUsers(t, a, desk, room.RoomID)
	a.say(t, room.RoomID, "a", EventUserPrompt, "BEFORE BEN")
	if err := a.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	a.say(t, room.RoomID, "a", EventUserPrompt, "AFTER BEN")
	before, after := turnOf(t, a, room.RoomID, "BEFORE BEN"), turnOf(t, a, room.RoomID, "AFTER BEN")
	pull(t, desk, a)
	if has(t, desk, room.RoomID, "BEFORE BEN") || !has(t, desk, room.RoomID, "AFTER BEN") {
		t.Fatal("ben's desk did not receive the enclave from ben's admission on")
	}
	// The desk holds the turn from before ben's admission, as a machine of ben's could only by a
	// fault, so that what it serves shows the admission's bound.
	if res, err := desk.store.Insert(&before); err != nil || res != InsertStored {
		t.Fatalf("the earlier turn was %v: %v", res, err)
	}

	laptop := newStructurePeer(t, room.RoomID, room.RoomName, ben.machine(t, "laptop"))
	copyColleague(t, laptop, a, room.RoomID)
	pull(t, laptop, desk)
	if outlineHeld(t, laptop, room.RoomID, before.Digest) {
		t.Error("ben's laptop received the outline of a turn written before ben's admission")
	}
	if !outlineHeld(t, laptop, room.RoomID, after.Digest) {
		t.Fatal("ben's laptop did not receive the outline of a turn written after ben's admission")
	}

	// A machine that holds only outlines serves them to another machine of the user's, which
	// receives the turns after the admission as the first did.
	third := newStructurePeer(t, room.RoomID, room.RoomName, ben.machine(t, "tablet"))
	copyColleague(t, third, a, room.RoomID)
	pull(t, third, laptop)
	if !outlineHeld(t, third, room.RoomID, after.Digest) || outlineHeld(t, third, room.RoomID, before.Digest) {
		t.Error("a machine that holds only outlines did not serve the outlines from ben's admission on")
	}
}

func TestAnOutlineOwedToAStructureHolderDoesNotKeepAHostedMachineOwing(t *testing.T) {
	t.Setenv("COGMER_TEST_NO_WAKE", "1")
	op := newTestOperator(t)
	ana := newPasskeyTestUser(t, "ana")
	h, rooms := newFounder(t, op.hostedMachine(t, ana, "hosted", "0wed."+testDomain), ana, 1)
	h.d.home = t.TempDir()
	room := rooms[0]
	if !h.d.keepsOwed() {
		t.Fatal("the hosted machine keeps no file, so this test shows nothing")
	}
	laptop := newStructurePeer(t, room.RoomID, room.RoomName, ana.machine(t, "laptop"))
	settled := func() {
		t.Helper()
		for i := 0; i < 2; i++ {
			pull(t, laptop, h)
		}
	}
	write := func(text string) {
		t.Helper()
		id := h.d.id
		seq, err := h.d.members.ReserveSequence(room.RoomID, id.PeerID)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := h.store.AppendAs(seq, id, nil, room.RoomID, "s", EventUserPrompt, text, nil); err != nil {
			t.Fatal(err)
		}
	}

	settled()
	if h.d.owesAnything() {
		t.Fatal("the hosted machine owes something to a structure holder that holds the room's structure")
	}
	write("A TURN THE LAPTOP HOLDS ONLY AS AN OUTLINE")
	if h.d.owesAnything() {
		t.Error("the outline of a turn owed to a structure holder keeps the hosted machine owing")
	}

	// A change to the guest list is owed until the structure holder's poll says it holds it.
	cal := newTestUser(t)
	if err := h.d.members.Allow(cal.id, "cal"); err != nil {
		t.Fatal(err)
	}
	if err := h.d.members.MarkVerified(cal.id); err != nil {
		t.Fatal(err)
	}
	if err := h.d.InviteUser(room.RoomID, cal.id); err != nil {
		t.Fatal(err)
	}
	if !h.d.owesAnything() {
		t.Error("a change to the guest list the structure holder lacks is not owed")
	}
	settled()
	if h.d.owesAnything() {
		t.Error("the hosted machine still owes once the structure holder holds the change to the guest list")
	}
}

// A retention never records a turn this machine holds only as an outline as deleted, so that
// the turn's text can still be taken into the row, and the outline is kept (D-442, every non-cloud machine of
// a user holds the structure of the user's ordinary rooms; D-364, a daemon keeps of each room only
// the newest history its operator's configuration file allows).
func TestARetentionNeverRecordsATurnHeldAsAnOutlineAsDeleted(t *testing.T) {
	setHome(t, t.TempDir())
	s, err := OpenStore("kept")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	id := testIdentity(t)
	for seq := int64(1); seq <= 5; seq++ {
		e := Event{EventID: fmt.Sprintf("evt-%d", seq), PeerID: id.PeerID, PeerSequence: seq, RoomID: "kept",
			Timestamp: fmt.Sprintf("2026-12-15T00:00:0%dZ", seq), EventType: EventUserPrompt,
			Content: strings.Repeat("x", 400_000)}
		e.Sign(id.private)
		if seq == 2 {
			e = outlineOf(t, e)
		}
		if res, err := s.Insert(&e); err != nil || res != InsertStored {
			t.Fatalf("event %d was %v: %v", seq, res, err)
		}
	}
	if _, err := s.Prune("kept", 1_000_000); err != nil {
		t.Fatal(err)
	}
	dropped, err := s.Dropped("kept")
	if err != nil {
		t.Fatal(err)
	}
	if got := dropped[id.PeerID]; got != 1 {
		t.Errorf("the retention recorded the signer's turns as deleted through %d, want 1, below the outline", got)
	}
	held, err := s.ListRoom("kept")
	if err != nil {
		t.Fatal(err)
	}
	var seqs []int64
	for _, e := range held {
		seqs = append(seqs, e.PeerSequence)
	}
	if !slices.Equal(seqs, []int64{2, 3, 4, 5}) {
		t.Errorf("the room holds sequences %v after the retention, want the outline and every turn after it", seqs)
	}
}
