package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// An event of a type this build does not know, signed correctly, is what a later release's new
// event looks like to this one. It is kept and passed on, so that the room's history stays whole
// and a later event of its signer still arrives, and it is never shown or given to an assistant,
// since this build cannot say what it means (D-513, an event of a type a machine does not know is
// kept and passed on, and never shown or given to an assistant).

const inventedEventType = "COLLEAGUE_LEFT_SOMEDAY"

func TestAnEventOfATypeThisBuildDoesNotKnowIsKeptAndPassedOnAndNeverShownOrGiven(t *testing.T) {
	const room = "room-unknown-type"
	a := newOfflinePeer(t, room, "misty-canyon")
	b := newOfflinePeer(t, room, "misty-canyon")
	c := newOfflinePeer(t, room, "misty-canyon")
	introduce(t, a, b, room)
	introduce(t, b, c, room)
	introduce(t, a, c, room)

	a.say(t, room, "s", inventedEventType, "A LINE THIS BUILD CANNOT READ")
	a.say(t, room, "s", EventUserPrompt, "A PROMPT AFTER IT")

	if n := pull(t, b, a); n != 2 {
		t.Fatalf("the machine stored %d of the two events", n)
	}
	if !has(t, b, room, "A LINE THIS BUILD CANNOT READ") {
		t.Fatal("the event of an unknown type was not kept")
	}
	if n := pull(t, b, a); n != 0 {
		t.Fatalf("a second poll stored %d, so the unknown event left a gap that is asked across again", n)
	}

	pending, err := b.store.UndeliveredFor(room, "a-session-on-b")
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].Content != "A PROMPT AFTER IT" {
		t.Fatalf("an assistant would be given %d events, want only the prompt: %+v", len(pending), pending)
	}
	r := Room{RoomID: room, RoomName: "misty-canyon"}
	if text := FormatTeamContext(onlyCounting(append(pending, heldUnknown(t, b, room)), nil), fixedFacts{verified: true}); strings.Contains(text, "CANNOT READ") {
		t.Error("the injected block carries the event of an unknown type")
	}
	view, err := b.d.snapshot(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range view.Events {
		if e.EventType == inventedEventType || strings.Contains(e.Content, "CANNOT READ") {
			t.Errorf("the room's page shows the event of an unknown type: %+v", e)
		}
	}
	if log := formatRoomLog(r, heldEvents(t, b, room), func(Event) standing { return standingCounts }, randomID()); strings.Contains(log, "CANNOT READ") {
		t.Error("room-log prints the event of an unknown type")
	}

	// Passed on: a machine that reaches the writer only through this one receives it, and it
	// verifies there as the writer signed it.
	a.up.Store(false)
	if n := pull(t, c, b); n != 2 {
		t.Fatalf("the third machine stored %d of the two events through the second", n)
	}
	got := heldUnknown(t, c, room)
	if err := got.Verify(); err != nil {
		t.Fatalf("the relayed event of an unknown type does not verify: %v", err)
	}
}

// heldUnknown is the event of the invented type p holds in room.
func heldUnknown(t *testing.T, p *offlinePeer, roomID string) Event {
	t.Helper()
	for _, e := range heldEvents(t, p, roomID) {
		if e.EventType == inventedEventType {
			return e
		}
	}
	t.Fatal("no event of the invented type is held")
	return Event{}
}

// A machine that holds a room only for its structure keeps an event of a type it does not know as
// its outline, whether it arrives whole or as an outline, since a later release may count its new
// type as structure and send it whole. Refused, it would be asked for again at every poll.
func TestAStructureOnlyMachineKeepsTheOutlineOfAnEventOfAnUnknownTypeSentWhole(t *testing.T) {
	a, b := twoMachines(t)
	room := foundAndSay(t, a, "THE TURN ITSELF")
	a.d.exchangeSelfLists()
	keepAddresses(t, a, b)
	pullOn(t, b, a.addr)

	a.use(t)
	store, err := a.d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	ev, err := a.d.appendLocal(store, room, "s", inventedEventType, "STRUCTURE OF A LATER RELEASE", nil)
	if err != nil {
		t.Fatal(err)
	}
	whole := *ev
	relay := servePeerTLSHandler(t, a.d, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, syncResponse{Protocol: wireVersion, RoomID: room.RoomID, Events: []wireEvent{toWire(whole)}})
	}))
	pullOn(t, b, relay)

	b.use(t)
	bs, err := b.d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	evs, err := bs.ListRoom(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	kept := false
	for _, e := range evs {
		if e.EventType != inventedEventType {
			continue
		}
		if !e.Outline || e.Content != "" {
			t.Errorf("the structure-only machine holds the unknown event's text: outline=%v %q", e.Outline, e.Content)
		}
		if err := e.Verify(); err != nil {
			t.Errorf("the kept outline does not verify: %v", err)
		}
		kept = true
	}
	if !kept {
		t.Fatal("the structure-only machine refused the event of an unknown type")
	}
}

// A retention counts and deletes an event of a type this build does not know as it does a turn, so
// that what an operator's retention bounds holds for what a later release sends (D-513; D-364, a
// daemon keeps of each room only the newest history its operator's configuration file allows).
func TestARetentionDeletesAnEventOfATypeThisBuildDoesNotKnowAsATurn(t *testing.T) {
	ana := newTestUser(t)
	full, rooms := newFounder(t, ana.machine(t, "laptop"), ana, 1)
	room := rooms[0]
	noConfig(t, full)
	full.say(t, room.RoomID, "s", inventedEventType, "OLD UNKNOWN "+strings.Repeat("x", retainTurn))
	sayBig(t, full, room.RoomID, 0, 30)
	full.say(t, room.RoomID, "s", inventedEventType, "NEW UNKNOWN")
	writeConfig(t, full, `{"retention": "1MB"}`)
	full.d.retainPass()

	var old, recent bool
	for _, e := range heldEvents(t, full, room.RoomID) {
		old = old || strings.HasPrefix(e.Content, "OLD UNKNOWN")
		recent = recent || e.Content == "NEW UNKNOWN"
	}
	if old {
		t.Error("the retention kept an old event of an unknown type past its bound")
	}
	if !recent {
		t.Error("the retention deleted the newest event of an unknown type")
	}
	if turns, guests := turnsHeld(t, full, room.RoomID); len(turns) == 0 || len(turns) > 10 || guests == 0 {
		t.Errorf("the retention left turns %v and %d changes to the guest list", turns, guests)
	}
}

// An event of a type this build does not know changes nobody's place in the room or whom the room
// trusts, whatever its text says, since a change to membership or trust takes a new wire version
// (D-513). Its text here is an invitation's, naming a user nobody invited.
func TestAnEventOfAnUnknownTypeChangesNeitherTheGuestListNorTrust(t *testing.T) {
	ana, ben, cal := newTestUser(t), newTestUser(t), newTestUser(t)
	a, rooms := newFounder(t, ana.machine(t, "laptop"), ana, 1)
	room := rooms[0]
	b := newUserPeer(t, room.RoomID, room.RoomName, ben.machine(t, "desk"))
	introduceUsers(t, a, b, room.RoomID)
	if err := a.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	pull(t, b, a)
	raw, err := json.Marshal(guestContent{Format: guestFormatApproved, User: cal.id})
	if err != nil {
		t.Fatal(err)
	}
	a.say(t, room.RoomID, "", "GUEST_INVITE_SOMEDAY", string(raw))
	if n := pull(t, b, a); n != 1 {
		t.Fatalf("the machine stored %d events, want the one of an unknown type", n)
	}
	if b.d.members.IsGuest(room.RoomID, cal.id) {
		t.Error("an event of an unknown type made a user a guest")
	}
	if g := b.d.guestList(room.RoomID); g != nil && g.Admitted[cal.id] {
		t.Error("an event of an unknown type put a user on the guest list")
	}
	if b.d.trustIn(room.RoomID).acceptsEvent(cal.id, cal.id, 1) {
		t.Error("an event of an unknown type made the room trust a user")
	}
}
