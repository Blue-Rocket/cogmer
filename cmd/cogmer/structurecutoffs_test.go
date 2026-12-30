package main

import (
	"encoding/json"
	"testing"
	"time"
)

// A machine that holds a room only for its structure posts a removed machine's cutoff there, from
// the turns it holds as outlines, and sends no nudge for it; a notice whose user chose cutoffs is
// left to the page's machine in every room whose structure that machine holds (D-444, each machine
// of the user that finds no cutoff following from a removal notice in a room whose structure it
// holds posts one; D-442, every non-cloud machine of a user holds the structure of the user's
// ordinary rooms).

// structureOnThird is three machines of one user: a, which founded the room; b, whose session
// joined it and wrote say there, and which a test removes; and c, which holds the room only for its
// structure, taken from a, which holds every turn.
func structureOnThird(t *testing.T, say ...string) (a, b, c *machine, p *softPasskey, room Room) {
	t.Helper()
	a, b, p = twoPasskeyMachines(t)
	c = newMachine(t)
	addMachine(t, a, c, "tablet")
	room = sharedWith(t, a, b, "FROM THE LAPTOP")
	for _, s := range say {
		say1(t, b, room, s)
	}
	pullOn(t, a, b.addr)
	keepAddresses(t, a, b, c)
	a.d.exchangeSelfLists()
	pullOn(t, c, a.addr)
	if _, ok := c.d.members.StructureRoomByID(room.RoomID); !ok {
		t.Fatal("the third machine does not hold the room for its structure, so this test shows nothing")
	}
	if got, want := lastHeld(t, c, room, b.d.id.PeerID), lastHeld(t, a, room, b.d.id.PeerID); got != want || got == 0 {
		t.Fatalf("the third machine holds the removed machine's turns up to %d, and the first up to %d", got, want)
	}
	return a, b, c, p, room
}

// giveNotice has m hold the user's newest removal notice that on holds.
func giveNotice(t *testing.T, on, m *machine) Removal {
	t.Helper()
	var notice Removal
	for _, r := range on.d.members.UserState(on.d.id.User, nil).Removals {
		notice = r
	}
	putNotice(t, m, notice)
	return notice
}

func putNotice(t *testing.T, m *machine, notice Removal) {
	t.Helper()
	raw, _ := json.Marshal(notice)
	if _, _, err := m.d.members.PutIdentityRecord(RecordRemoval, notice.User, raw); err != nil {
		t.Fatal(err)
	}
}

// A machine whose page removes a machine, and which holds a room only for its structure, posts the
// removed machine's cutoff there, and the machine that holds the room's turns takes it from it and
// owes none of its own.
func TestAMachineThatHoldsARoomsStructurePostsItsCutoff(t *testing.T) {
	a, b, c, p, room := structureOnThird(t, "DESK ONE")
	if res := removeOn(t, c, p, b.d.id.PeerID, removeOthersCanUse); res.Status != "removed" {
		t.Fatalf("removing: %+v", res)
	}
	cs := heldCutoffs(t, c, room)
	if len(cs) != 1 || cs[0].Machine != b.d.id.PeerID || cs[0].Last != 0 || cs[0].Poster != c.d.id.PeerID {
		t.Fatalf("the structure holder posted %+v, not one cutoff of none of the removed machine's turns", cs)
	}

	giveNotice(t, c, a)
	pullOn(t, a, c.addr)
	if cs := heldCutoffs(t, a, room); len(cs) != 1 || cs[0].Poster != c.d.id.PeerID {
		t.Fatalf("the machine that holds the turns holds %+v, not the structure holder's cutoff", cs)
	}
	a.use(t)
	if n := a.d.postCutoffs(); n != 0 {
		t.Errorf("the machine that holds the turns posted %d cutoffs beside the structure holder's", n)
	}
}

// A machine removed while in the user's hands is cut off, on a machine that holds the room only for
// its structure, at the last of its turns that machine holds as an outline (D-252, a removed machine
// the user holds is asked to erase its key when it next answers).
func TestAStructureOnlyMachinePostsTheLastOutlinedTurnForAMachineInTheUsersHands(t *testing.T) {
	a, b, c, p, room := structureOnThird(t, "DESK ONE", "DESK TWO")
	last := lastHeld(t, a, room, b.d.id.PeerID)
	store, err := c.d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	var outline bool
	if err := store.db.QueryRow(`SELECT content IS NULL FROM events WHERE room_id = ? AND signer = ? AND peer_sequence = ?`,
		room.RoomID, b.d.id.PeerID, last).Scan(&outline); err != nil || !outline {
		t.Fatalf("the structure holder does not hold the removed machine's turn %d as an outline: %v", last, err)
	}
	if res := removeOn(t, c, p, b.d.id.PeerID, removeHeld); res.Status != "removed" {
		t.Fatalf("removing: %+v", res)
	}
	cs := heldCutoffs(t, c, room)
	if len(cs) != 1 || cs[0].Last != last || cs[0].Poster != c.d.id.PeerID {
		t.Fatalf("the structure holder posted %+v, not one cutoff at the last outlined turn %d", cs, last)
	}
}

// A user who chooses a cutoff on the page of a machine that holds a room only for its structure,
// where the page lists the removed machine's turns by their time, has that machine post it, and the
// machine that holds the room's turns posts none, though no session joined the room on the page's
// machine (D-220, a removal is a notice, and each room's cutoff is an event the user's machines
// post).
func TestCutoffsTheUserChoseAreLeftToThePagesMachineInEveryOrdinaryRoomWhetherOrNotASessionJoinedItThere(t *testing.T) {
	a, b, c, p, room := structureOnThird(t, "DESK ONE", "DESK TWO")
	last := lastHeld(t, a, room, b.d.id.PeerID)

	var proposal removeProposeResponse
	c.local(t, "/machines/remove/propose", removeRequest{Machine: b.d.id.PeerID, Answer: removeWiped}, &proposal)
	if len(proposal.Rooms) != 1 || proposal.Rooms[0].Room != room.RoomID || proposal.Rooms[0].Last != last || proposal.Rooms[0].Proposed != last {
		t.Fatalf("the structure holder's page proposes %+v, not the last outlined turn %d", proposal, last)
	}
	if turns := proposal.Rooms[0].Turns; len(turns) == 0 || turns[0].Sequence != last || !turns[0].Outline || turns[0].Text != "" || turns[0].At == "" {
		t.Fatalf("the structure holder's page lists %+v, not the newest turn by its time with no text", turns)
	}

	chosen := last - 1
	var page passkeyPage
	c.local(t, "/machines/remove", removeRequest{Machine: b.d.id.PeerID, Answer: removeWiped, Cutoffs: map[string]int64{room.RoomID: chosen}}, &page)
	if page.Status != "sign" {
		t.Fatalf("the removal was not sent to the signing page: %+v", page)
	}
	var res identityResult
	c.localSign(t, p, page.Credential, page, &res)
	if res.Status != "removed" {
		t.Fatalf("removing: %+v", res)
	}
	if cs := heldCutoffs(t, c, room); len(cs) != 1 || cs[0].Last != chosen {
		t.Fatalf("the page's machine posted %+v, not the chosen cutoff %d", cs, chosen)
	}

	notice := giveNotice(t, c, a)
	if !notice.ChoseCutoffs || notice.ServedBy != c.d.id.PeerID {
		t.Fatalf("the notice says %+v", notice)
	}
	a.use(t)
	if n := a.d.postCutoffs(); n != 0 {
		t.Fatalf("the machine that holds the turns posted %d cutoffs for a notice whose user chose them on the structure holder's page", n)
	}
	pullOn(t, a, c.addr)
	st := a.d.members.UserState(a.d.id.User, nil)
	if !st.Counts(b.d.id.PeerID, b.d.id.PeerID, room.RoomID, chosen) || st.Counts(b.d.id.PeerID, b.d.id.PeerID, room.RoomID, last) {
		t.Error("the machine that holds the turns does not count the removed machine's turns up to the chosen cutoff")
	}
}

// Under a notice whose user chose cutoffs on the page of a machine an enclave does not admit, the
// user's other machines post the automatic cutoff in the enclave, whose structure the page's machine
// does not hold, and none in an ordinary room, whose structure it does (D-374, an enclave is a room
// type fixed at creation, which admits only machines on computers their users control or hosted by
// operators it allows).
func TestAnEnclaveThatDoesNotAdmitThePagesMachineGetsTheAutomaticCutoff(t *testing.T) {
	a, b, p := twoPasskeyMachines(t)
	ordinary := foundAndSay(t, a, "ORDINARY")
	a.use(t)
	enclave, err := a.d.FoundRoom(false, true)
	if err != nil {
		t.Fatal(err)
	}
	say1(t, a, enclave, "IN THE ENCLAVE")
	keepAddresses(t, a, b)
	a.d.exchangeSelfLists()
	pullOn(t, b, a.addr)
	for _, r := range []Room{ordinary, enclave} {
		if _, ok := b.d.members.StructureRoomByID(r.RoomID); !ok {
			t.Fatalf("the second machine does not hold %s for its structure", r.RoomName)
		}
	}

	// A hosted machine of the user's, which no enclave without custodians admits, served the page.
	u := &passkeyUser{key: p}
	hosted := stateKeyFrom("structure-cutoffs/hosted")
	custody := signedTestCustody(t, p, NewCustody(u.id(t), hosted.id, "hosted", 1, CustodyHosted), hosted.priv)
	raw, _ := json.Marshal(custody)
	if _, _, err := b.d.members.PutIdentityRecord(RecordCustody, u.id(t), raw); err != nil {
		t.Fatal(err)
	}
	b.use(t)
	if !b.d.holdsStructure(hosted.id, ordinary.RoomID) {
		t.Fatal("the hosted machine does not count for the user, so this test shows nothing")
	}
	putNotice(t, b, u.removeChosen(t, a.d.id.PeerID, false, hosted.id))

	b.use(t)
	if n := b.d.postCutoffs(); n != 1 {
		t.Fatalf("the second machine posted %d cutoffs, not one in the enclave", n)
	}
	cs := heldCutoffs(t, b, enclave)
	if want := lastHeld(t, b, enclave, a.d.id.PeerID); len(cs) != 1 || cs[0].Last != want || cs[0].Poster != b.d.id.PeerID {
		t.Errorf("the enclave holds %+v, not the automatic cutoff at %d", cs, want)
	}
	if cs := heldCutoffs(t, b, ordinary); len(cs) != 0 {
		t.Errorf("the ordinary room, whose structure the page's machine holds, holds %+v", cs)
	}
}

// A retirement of a restored machine's old key gets a cutoff from a machine that holds a room only
// for its structure once that machine has exchanged the room with a peer, at the last of the old
// key's turns it holds as outlines, and only one; a removal of that key then gets its own (D-367, a
// machine restored from a copy taken while it ran is given a new key, and its old key is retired).
func TestARetirementGetsACutoffFromAStructureOnlyMachineOnceItExchangedTheRoom(t *testing.T) {
	a, b, c, p, room := structureOnThird(t, "DESK ONE")
	u := &passkeyUser{key: p}
	putNotice(t, c, u.retire(t, b.d.id.PeerID))
	c.use(t)
	if n := c.d.postCutoffs(); n != 0 {
		t.Fatalf("a retirement got %d cutoffs before the machine exchanged the room", n)
	}
	pullOn(t, c, a.addr)
	if n := c.d.postCutoffs(); n != 1 {
		t.Fatalf("a retirement got %d cutoffs once the machine exchanged the room, not one", n)
	}
	store, _ := c.d.storeFor(room.RoomID)
	want, err := store.lastOf(room.RoomID, b.d.id.PeerID)
	if err != nil || want == 0 {
		t.Fatalf("the structure holder holds no outline of the old key's turns: %d %v", want, err)
	}
	if cs := heldCutoffs(t, c, room); len(cs) != 1 || cs[0].Last != want {
		t.Fatalf("a retirement got the cutoffs %+v, want one at %d", cs, want)
	}
	pullOn(t, c, a.addr)
	if n := c.d.postCutoffs(); n != 0 {
		t.Fatalf("a retirement got %d more cutoffs from a machine that posted one", n)
	}
	putNotice(t, c, u.remove(t, b.d.id.PeerID))
	c.use(t)
	if n := c.d.postCutoffs(); n != 1 {
		t.Errorf("a removal of the same key got %d cutoffs, not one", n)
	}
}

// A machine that posts a cutoff in a room it holds only for its structure nudges none of the user's
// other machines and wakes none of the addresses it polls (D-442, a machine that holds only the
// structure sends no nudge for the room; D-306, a machine nudges the machines it shares a room with
// when it writes an event).
func TestPostingACutoffInAStructureRoomNudgesNobody(t *testing.T) {
	a, b, c, p, room := structureOnThird(t, "DESK ONE")
	// A structure holder records no machine as one that joined the room, so a record of the machine
	// that holds the turns is made here, which a nudge sent from the room would reach: what keeps
	// the cutoff from nudging is then the room being held only for its structure.
	if err := c.d.members.RecordRoomMachine(room.RoomID, a.d.id.PeerID, a.d.id.User); err != nil {
		t.Fatal(err)
	}
	if len(c.d.members.RoomPeers(room.RoomID, c.d.id.PeerID)) == 0 {
		t.Fatal("the structure holder has no machine it could nudge for the room, so this test shows nothing")
	}
	if res := removeOn(t, c, p, b.d.id.PeerID, removeOthersCanUse); res.Status != "removed" {
		t.Fatalf("removing: %+v", res)
	}
	if cs := heldCutoffs(t, c, room); len(cs) != 1 {
		t.Fatalf("the structure holder posted %+v", cs)
	}
	c.d.background.Wait()
	// The removed machine's own turns nudged the first machine as the test began, so only a nudge
	// from the structure holder's address counts.
	nudged := func() bool {
		a.d.pace.mu.Lock()
		defer a.d.pace.mu.Unlock()
		return !a.d.pace.wokenAddr[c.addr].IsZero()
	}
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if nudged() {
			t.Fatal("posting a cutoff in a room held only for its structure nudged the machine that holds its turns")
		}
	}
	c.d.pace.mu.Lock()
	woken := c.d.pace.woken[room.RoomID]
	c.d.pace.mu.Unlock()
	if !woken.IsZero() {
		t.Error("posting a cutoff in a room held only for its structure woke the addresses the room is asked of")
	}
}
