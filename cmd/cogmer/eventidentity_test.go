package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// An event's identifier is worked out by each receiver from the event's room, its signer and its
// sequence, so no event can take another's identifier (D-463, an event's identifier is worked out
// from its room, its signer and its sequence), and only one key signing two events at one sequence
// is a conflict (D-027, a sequence conflict is quarantined).

// withIdentifier is the wire form of ev as JSON, carrying id as the identifier field a sender could
// add, which is the most a signer can do to give its event another's identifier.
func withIdentifier(t *testing.T, ev Event, id string) []byte {
	t.Helper()
	raw, err := json.Marshal(toWire(ev))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	m["eventId"] = id
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// received is ev as a receiver decodes it from the wire form above.
func received(t *testing.T, raw []byte) Event {
	t.Helper()
	var w wireEvent
	if err := json.Unmarshal(raw, &w); err != nil {
		t.Fatal(err)
	}
	return fromWire(w)
}

// A guest who holds another guest's invitation signs an event of their own and sends it under the
// invitation's identifier. The machine that held the invitation takes the guest's event as the
// guest's own, and the invitation still counts there.
func TestAGuestsEventUnderAnInvitationsIdentifierLeavesTheInvitationCounting(t *testing.T) {
	ana, ben, cal, dee := newTestUser(t), newTestUser(t), newTestUser(t), newTestUser(t)
	a, rooms := newFounder(t, ana.machine(t, "laptop"), ana, 1)
	room := rooms[0]
	b := newUserPeer(t, room.RoomID, room.RoomName, ben.machine(t, "desktop"))
	c := newUserPeer(t, room.RoomID, room.RoomName, cal.machine(t, "tablet"))
	introduceUsers(t, a, b, room.RoomID)
	introduceUsers(t, a, c, room.RoomID)
	introduceUsers(t, b, c, room.RoomID)
	for _, u := range []string{ben.id, cal.id} {
		if err := a.d.InviteUser(room.RoomID, u); err != nil {
			t.Fatal(err)
		}
	}
	pull(t, b, a)
	pull(t, c, a)

	var target Event
	for _, e := range heldEvents(t, c, room.RoomID) {
		if g, ok := guestEventFrom(e); ok && g.Kind == GuestInvite && g.Subject == cal.id {
			target = e
		}
	}
	if target.Signature == "" {
		t.Fatal("the tablet does not hold the invitation of its user, so this test shows nothing")
	}

	// Ben's desktop signs an invitation of dee at the invitation's own sequence, which it has not
	// used, and sends it under the identifier of the invitation of cal.
	seq, err := b.store.HighestSequence(b.d.id.PeerID)
	if err != nil {
		t.Fatal(err)
	}
	if target.PeerSequence <= seq {
		t.Fatalf("the desktop has used the invitation's sequence %d, so this test shows nothing", target.PeerSequence)
	}
	content, _ := json.Marshal(approvedContent(t, b.d.id.User, room.RoomID, GuestInvite, dee.id, nil, nil))
	forged := Event{PeerSequence: target.PeerSequence, RoomID: room.RoomID, Timestamp: time.Now().UTC().Format(time.RFC3339Nano),
		UserDisplayName: "ben", EventType: GuestInvite, Content: string(content)}
	signFor(&forged, b.d.id)
	raw := withIdentifier(t, forged, target.ID())
	relay := servePeerTLSHandler(t, b.d, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`{"protocol":` + jsonNumber(wireVersion) + `,"roomId":"` + room.RoomID + `","events":[` + string(raw) + `]}`))
	}))
	if n, err := c.d.pullFrom(relay); err != nil || n != 1 {
		t.Fatalf("the tablet stored %d of the guest's events: %v", n, err)
	}

	if cs, _ := c.store.ListConflicts(); len(cs) != 0 {
		t.Errorf("the guest's event was set aside as a conflict with the invitation: %+v", cs)
	}
	g := c.d.guestList(room.RoomID)
	if g == nil || !g.Admitted[cal.id] || !g.Admitted[dee.id] {
		t.Fatalf("the tablet's list is %+v, want both the invitation of cal and the guest's invitation of dee counting", g)
	}
	resolved, _, err := c.d.resolveRoomGuests(c.store, room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	counted := map[string]bool{}
	for _, ch := range resolved.Changes {
		counted[ch.EventID] = true
	}
	if !counted[target.ID()] || !counted[forged.ID()] || forged.ID() == target.ID() {
		t.Errorf("the counted changes %+v leave out the invitation or the guest's event", resolved.Changes)
	}
}

// Every guest can work out the identifier of a revocation not yet made, so a guest who invites
// another, naming as lifted the identifiers of the revocations the founder's machine would make
// next, lifts none of them: the founder's later revocation of the invited guest expels them, since
// the invitation was made without seeing it (D-235, a room's one guest list).
func TestAnInvitationNamingRevocationsNotYetMadeLiftsNone(t *testing.T) {
	ana, ben, cal := newTestUser(t), newTestUser(t), newTestUser(t)
	a, rooms := newFounder(t, ana.machine(t, "laptop"), ana, 1)
	room := rooms[0]
	c := newUserPeer(t, room.RoomID, room.RoomName, cal.machine(t, "tablet"))
	introduceUsers(t, a, c, room.RoomID)
	for _, u := range []string{ben.id, cal.id} {
		if err := a.d.InviteUser(room.RoomID, u); err != nil {
			t.Fatal(err)
		}
	}
	pull(t, c, a)

	next, err := a.store.HighestSequence(a.d.id.PeerID)
	if err != nil {
		t.Fatal(err)
	}
	var predicted []string
	for seq := next + 1; seq <= next+4; seq++ {
		future := Event{RoomID: room.RoomID, Signer: a.d.id.PeerID, PeerSequence: seq}
		predicted = append(predicted, future.ID())
	}
	cr, ok := c.d.members.RoomByID(room.RoomID)
	if !ok {
		t.Fatal("the tablet does not hold the room")
	}
	c.d.mu.Lock()
	_, _, err = c.d.appendGuestEvent(c.store, cr, GuestInvite, approvedContent(t, c.d.id.User, room.RoomID, GuestInvite, ben.id, predicted, nil))
	c.d.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	pull(t, a, c)
	if err := a.d.RevokeUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	var revocation Event
	for _, e := range heldEvents(t, a, room.RoomID) {
		if g, ok := guestEventFrom(e); ok && g.Kind == GuestRevoke && g.Subject == ben.id {
			revocation = e
		}
	}
	found := false
	for _, id := range predicted {
		found = found || id == revocation.ID()
	}
	if !found {
		t.Fatalf("the revocation's identifier %s is not among those the invitation named, so this test shows nothing", revocation.ID())
	}
	if g := a.d.guestList(room.RoomID); g == nil || g.Admitted[ben.id] || !g.Admitted[cal.id] {
		t.Errorf("the founder's list is %+v, want ben expelled by the revocation and cal still a guest", g)
	}
}

// A guest signs an event of their own and sends it under the identifier of a removed machine's
// cutoff. A machine that holds the cutoff stores the guest's event as the guest's own, and the
// cutoff still counts there.
func TestAGuestsEventUnderACutoffsIdentifierLeavesTheCutoffCounting(t *testing.T) {
	s := testStore(t)
	poster, guest := testMachine(t), testMachine(t)
	removed := stateKeyFrom("removed/machine").id
	content, _ := json.Marshal(cutoffContent{Format: cutoffFormat, Notice: strings.Repeat("ab", 32), Machine: removed, Last: 3})
	cutoff := Event{PeerSequence: 4, RoomID: "test", Timestamp: "2026-12-28T10:00:00Z",
		EventType: EventMachineCutoff, Content: string(content)}
	signFor(&cutoff, poster)
	if res, err := s.Insert(&cutoff); err != nil || res != InsertStored {
		t.Fatalf("setup: %v %v", res, err)
	}
	if cs, err := s.roomCutoffs("test"); err != nil || len(cs) != 1 {
		t.Fatalf("the store holds the cutoffs %+v (%v), not the one posted, so this test shows nothing", cs, err)
	}

	own := Event{PeerSequence: cutoff.PeerSequence, RoomID: "test", Timestamp: "2026-12-28T10:01:00Z",
		EventType: EventUserPrompt, Content: "the guest's turn, sent under the cutoff's identifier"}
	signFor(&own, guest)
	ev := received(t, withIdentifier(t, own, cutoff.ID()))
	if err := ev.Verify(); err != nil {
		t.Fatalf("the guest's own event does not verify: %v", err)
	}
	if res, err := s.Insert(&ev); err != nil || res != InsertStored {
		t.Fatalf("the guest's event was %v (%v), want stored as an event of its own", res, err)
	}
	if ev.ID() == cutoff.ID() {
		t.Fatal("the guest's event took the cutoff's identifier")
	}
	cs, err := s.roomCutoffs("test")
	if err != nil || len(cs) != 1 || cs[0].Machine != removed || cs[0].Last != 3 {
		t.Errorf("the store counts the cutoffs %+v (%v), want the one posted", cs, err)
	}
	if conflicts, _ := s.ListConflicts(); len(conflicts) != 0 {
		t.Errorf("the guest's event was set aside as a conflict: %+v", conflicts)
	}
}

// One machine signing two different changes to the guest list at one sequence is a conflict: the
// second is set aside, neither counts, and the conflicts command names the machine, the sequence and
// when each of the two says it was written.
func TestTwoChangesOneMachineSignedAtOneSequenceCountForNobodyAndAreReported(t *testing.T) {
	s := testStore(t)
	inviter := testMachine(t)
	invite := func(user, at string) *Event {
		content, _ := json.Marshal(approvedContent(t, inviter.User, "test", GuestInvite, user, nil, nil))
		ev := &Event{PeerSequence: 5, RoomID: "test", Timestamp: at, EventType: GuestInvite, Content: string(content)}
		signFor(ev, inviter)
		return ev
	}
	first, second := invite(testMachine(t).User, "2026-12-28T10:00:00Z"), invite(testMachine(t).User, "2026-12-28T11:00:00Z")
	if first.ID() != second.ID() {
		t.Fatal("two events one key signed at one sequence in one room have different identifiers")
	}
	if res, err := s.Insert(first); err != nil || res != InsertStored {
		t.Fatalf("setup: %v %v", res, err)
	}
	if gevs, err := s.GuestEvents("test"); err != nil || len(gevs) != 1 {
		t.Fatalf("the store reads %d changes (%v) before the second, so this test shows nothing", len(gevs), err)
	}
	if res, err := s.Insert(second); err != nil || res != InsertConflict {
		t.Fatalf("a second change at the sequence was %v (%v), want a conflict", res, err)
	}
	if res, _ := s.Insert(first); res != InsertDuplicate {
		t.Errorf("the first change sent again was %v, want a duplicate", res)
	}
	if gevs, err := s.GuestEvents("test"); err != nil || len(gevs) != 0 {
		t.Errorf("the store counts %+v (%v) at a sequence its machine signed twice", gevs, err)
	}

	out := string(captureStdout(t, func() { reportConflicts(s, Room{RoomID: "test", RoomName: "misty-canyon"}) }))
	for _, want := range []string{"1 sequence conflict(s) in misty-canyon", inviter.PeerID, "sequence 5",
		"held:     written " + first.Timestamp, "rejected: written " + second.Timestamp} {
		if !strings.Contains(out, want) {
			t.Errorf("the conflicts command does not say %q:\n%s", want, out)
		}
	}
}

// One machine signing two different cutoffs at one sequence is a conflict, and neither counts.
func TestTwoCutoffsOneMachineSignedAtOneSequenceCountForNobody(t *testing.T) {
	s := testStore(t)
	poster := testMachine(t)
	removed := stateKeyFrom("removed/machine").id
	cutoff := func(last int64) *Event {
		content, _ := json.Marshal(cutoffContent{Format: cutoffFormat, Notice: strings.Repeat("ab", 32), Machine: removed, Last: last})
		ev := &Event{PeerSequence: 2, RoomID: "test", Timestamp: "2026-12-28T10:00:00Z", EventType: EventMachineCutoff, Content: string(content)}
		signFor(ev, poster)
		return ev
	}
	if res, err := s.Insert(cutoff(3)); err != nil || res != InsertStored {
		t.Fatalf("setup: %v %v", res, err)
	}
	if cs, err := s.roomCutoffs("test"); err != nil || len(cs) != 1 {
		t.Fatalf("the store counts the cutoffs %+v (%v) before the second, so this test shows nothing", cs, err)
	}
	if res, err := s.Insert(cutoff(9)); err != nil || res != InsertConflict {
		t.Fatalf("a second cutoff at the sequence was %v (%v), want a conflict", res, err)
	}
	if cs, err := s.roomCutoffs("test"); err != nil || len(cs) != 0 {
		t.Errorf("the store counts the cutoffs %+v (%v) at a sequence its machine signed twice", cs, err)
	}
}

// Each key that signs in a room numbers its events there from 1 (D-249, each key that signs in a
// room counts its own sequence from 1), so one key's events at one sequence in two rooms, and two
// machines' of one user at one sequence in one room, are different events with different
// identifiers.
func TestEventsAtOneSequenceOfAnotherRoomOrAnotherMachineHaveOtherIdentifiers(t *testing.T) {
	ana := newTestUser(t)
	laptop, desktop := ana.machine(t, "laptop"), ana.machine(t, "desktop")
	here, there, beside := signed(t, laptop, "a turn"), signed(t, laptop, "a turn"), signed(t, desktop, "a turn")
	there.RoomID = "another-room"
	signFor(there, laptop)
	if here.PeerID != beside.PeerID || here.PeerSequence != beside.PeerSequence {
		t.Fatal("the two machines' events are not one user's at one sequence, so this test shows nothing")
	}
	if here.ID() == there.ID() {
		t.Error("one key's events at one sequence in two rooms share an identifier")
	}
	if here.ID() == beside.ID() {
		t.Error("two machines' events of one user at one sequence share an identifier")
	}
}

func jsonNumber(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
