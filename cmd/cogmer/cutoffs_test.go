package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// Cutoffs as events: each of the user's machines that holds a room posts a removed machine's cutoff
// there, and a receiver counts the machine's turns up to the lowest cutoff that counts once each
// notice that removes it has one (D-220, a removal is a notice, and each room's cutoff is an event
// the user's machines post; D-444, each machine of the user that finds no cutoff following from a
// removal notice in a room whose structure it holds posts one; D-221, an event whose removal
// notices the receiver lacks is withheld from the assistant until fetched).

// removeChosen is the passkey's notice that removes machine, saying whether someone other than the
// user could still use it and naming the machine that served a page where the user chose cutoffs.
func (u *passkeyUser) removeChosen(t testing.TB, machine string, othersCanUse bool, servedBy string) Removal {
	t.Helper()
	r, err := NewChosenRemoval(u.id(t), machine, othersCanUse, servedBy)
	if err != nil {
		t.Fatal(err)
	}
	h := r.Hash()
	a := u.key.assert(t, h[:])
	r.Assertion = &a
	return r
}

// A removed key's turns are held until each notice that removes it has a cutoff in the room, then
// count up to the lowest cutoff that counts, and a cutoff counts only when its poster counts at the
// cutoff's own sequence.
func TestARemovedKeysTurnsCountUpToTheLowestCutoffOnceEachNoticeHasOne(t *testing.T) {
	u := newPasskeyUser(t, "cut")
	lost, desk, laptop := stateKeyFrom("cut/lost"), stateKeyFrom("cut/desk"), stateKeyFrom("cut/laptop")
	custody := []MachineCustody{*u.chain(t, lost, "lost").Custody, *u.chain(t, desk, "desk").Custody, *u.chain(t, laptop, "laptop").Custody}
	first := u.remove(t, lost.id)
	rs := RecordSet{Custody: custody, Removals: []Removal{first}}
	state := func(cs ...RoomCutoff) *UserState {
		s := Resolve(u.id(t), rs)
		s.Cutoffs = cs
		return s
	}
	cut := func(n Removal, last int64, poster stateKey, seq int64) RoomCutoff {
		return RoomCutoff{Room: "r", Machine: lost.id, Notice: n.Hash(), Last: last, Poster: poster.id, PosterSeq: seq}
	}

	s := state()
	if s.Counts(lost.id, lost.id, "r", 1) || s.PastCutoff(lost.id, "r", 1) || s.keyStanding(lost.id, "r", 1) != keyAwaitingCutoff {
		t.Fatal("a removed machine's turn with no cutoff is not held for one")
	}
	s = state(cut(first, 5, desk, 10))
	if !s.Counts(lost.id, lost.id, "r", 5) || !s.PastCutoff(lost.id, "r", 6) {
		t.Fatal("a cutoff at 5 does not count turn 5 and refuse turn 6")
	}
	if s.keyStanding(lost.id, "other", 1) != keyAwaitingCutoff {
		t.Fatal("a cutoff of one room let a turn of another count")
	}
	s = state(cut(first, 5, desk, 10), cut(first, 3, laptop, 7))
	if !s.PastCutoff(lost.id, "r", 4) || !s.Counts(lost.id, lost.id, "r", 3) {
		t.Fatal("the lower of two cutoffs does not apply")
	}

	// A cutoff of a key by itself, one naming a notice of another machine and one naming no
	// notice held count for nothing.
	other := u.remove(t, desk.id)
	unheld := u.removeChosen(t, lost.id, false, "")
	self := RoomCutoff{Room: "r", Machine: lost.id, Notice: first.Hash(), Last: 9, Poster: lost.id, PosterSeq: 10}
	for name, c := range map[string]RoomCutoff{
		"a key's cutoff of itself":          self,
		"a cutoff naming another's notice":  cut(other, 9, laptop, 3),
		"a cutoff naming a notice not held": cut(unheld, 9, laptop, 3),
		"a cutoff posted by an unknown key": {Room: "r", Machine: lost.id, Notice: first.Hash(), Last: 9, Poster: stateKeyFrom("cut/x").id, PosterSeq: 1},
	} {
		if s := state(c); s.keyStanding(lost.id, "r", 1) != keyAwaitingCutoff {
			t.Errorf("%s released the removed machine's turns", name)
		}
	}

	// A later notice holds the turns again until it has a cutoff of its own, and the earlier
	// notice's cutoff still bounds them.
	second := u.removeChosen(t, lost.id, false, "")
	rs.Removals = append(rs.Removals, second)
	s = state(cut(first, 5, desk, 10))
	if s.Counts(lost.id, lost.id, "r", 2) || !s.PastCutoff(lost.id, "r", 6) {
		t.Fatal("a later notice with no cutoff does not hold the turns, or lifted the earlier cutoff")
	}
	s = state(cut(first, 5, desk, 10), cut(second, 8, laptop, 4))
	if !s.Counts(lost.id, lost.id, "r", 5) || !s.PastCutoff(lost.id, "r", 6) {
		t.Fatal("a cutoff of the later notice moved the earlier one later")
	}

	// A cutoff whose poster was removed counts only within the poster's own cutoff.
	rs.Removals = []Removal{first, other}
	deskCut := RoomCutoff{Room: "r", Machine: desk.id, Notice: other.Hash(), Last: 10, Poster: laptop.id, PosterSeq: 2}
	if s := state(cut(first, 5, desk, 10)); s.keyStanding(lost.id, "r", 1) != keyAwaitingCutoff {
		t.Fatal("a cutoff from a removed poster with no cutoff of its own counted")
	}
	if s := state(cut(first, 5, desk, 10), deskCut); !s.Counts(lost.id, lost.id, "r", 5) {
		t.Fatal("a cutoff posted within its poster's own cutoff does not count")
	}
	deskCut.Last = 9
	if s := state(cut(first, 5, desk, 10), deskCut); s.keyStanding(lost.id, "r", 1) != keyAwaitingCutoff {
		t.Fatal("a cutoff posted past its poster's own cutoff counted")
	}

	// A retirement holds nothing back, and a cloud task's key is judged as a machine's.
	rs.Removals = []Removal{u.retire(t, lost.id)}
	if s := state(); !s.Counts(lost.id, lost.id, "r", 99) {
		t.Fatal("a retired key's turn awaits a cutoff")
	}
	task := stateKeyFrom("cut/task")
	rs.Removals = []Removal{u.remove(t, task.id)}
	s = Resolve(u.id(t), rs)
	s.Tasks = map[string]bool{task.id: true}
	if s.CountsTask(task.id, "r", 1) {
		t.Fatal("a removed task's turn counted with no cutoff")
	}
	n := rs.Removals[0]
	s.Cutoffs = []RoomCutoff{{Room: "r", Machine: task.id, Notice: n.Hash(), Last: 2, Poster: desk.id, PosterSeq: 1}}
	if !s.CountsTask(task.id, "r", 2) || s.CountsTask(task.id, "r", 3) {
		t.Fatal("a removed task's turns do not count up to its cutoff")
	}
}

// A cutoff's content is read strictly, and a key's cutoff of itself is no cutoff.
func TestACutoffEventIsReadOnlyInItsOwnFormat(t *testing.T) {
	m := stateKeyFrom("cut/m").id
	poster := stateKeyFrom("cut/p").id
	notice := strings.Repeat("ab", 32)
	ev := func(content string) Event {
		return Event{EventType: EventMachineCutoff, SigVersion: 4, Signer: poster, PeerID: "u", RoomID: "r", PeerSequence: 4, Content: content}
	}
	good, _ := json.Marshal(cutoffContent{Format: cutoffFormat, Notice: notice, Machine: m, Last: 3})
	c, ok := cutoffEventFrom(ev(string(good)))
	if !ok || c.Last != 3 || c.Machine != m || c.Poster != poster || c.PosterSeq != 4 || hex.EncodeToString(c.Notice[:]) != notice {
		t.Fatalf("a cutoff read as %+v, %v", c, ok)
	}
	for name, content := range map[string]string{
		"an unknown field":    `{"format":1,"notice":"` + notice + `","machine":"` + m + `","last":3,"extra":1}`,
		"a later format":      `{"format":2,"notice":"` + notice + `","machine":"` + m + `","last":3}`,
		"a negative cutoff":   `{"format":1,"notice":"` + notice + `","machine":"` + m + `","last":-1}`,
		"an uppercase notice": `{"format":1,"notice":"` + strings.ToUpper(notice) + `","machine":"` + m + `","last":3}`,
		"a short notice":      `{"format":1,"notice":"abcd","machine":"` + m + `","last":3}`,
		"a key of itself":     `{"format":1,"notice":"` + notice + `","machine":"` + poster + `","last":3}`,
	} {
		if _, ok := cutoffEventFrom(ev(content)); ok {
			t.Errorf("%s read as a cutoff", name)
		}
	}
	v3 := ev(string(good))
	v3.SigVersion = 3
	if _, ok := cutoffEventFrom(v3); ok {
		t.Error("a cutoff not signed for a user read as one")
	}
}

// heldCutoffs is every cutoff m holds in room.
func heldCutoffs(t *testing.T, m *machine, room Room) []heldCutoff {
	t.Helper()
	m.use(t)
	store, err := m.d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	cs, err := store.roomCutoffs(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

// lastHeld is the highest of key's sequences m holds in room.
func lastHeld(t *testing.T, m *machine, room Room, key string) int64 {
	t.Helper()
	store, err := m.d.storeFor(room.RoomID)
	if err != nil {
		t.Fatal(err)
	}
	n, err := store.lastOf(room.RoomID, key)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// A machine removed while in the user's hands has its turns counted up to the last one the
// removing machine holds, which that machine posts as the room's cutoff, so a session is given
// them, and a later turn of the machine is not stored (D-252, a removed machine the user holds is
// asked to erase its key when it next answers).
func TestARemovalOfAMachineInTheUsersHandsPostsACutoffAtItsLastHeldTurn(t *testing.T) {
	a, b, p := twoPasskeyMachines(t)
	room := sharedWith(t, a, b, "FROM THE LAPTOP")
	say1(t, b, room, "DESK ONE")
	say1(t, b, room, "DESK TWO")
	pullOn(t, a, b.addr)
	if err := a.d.members.BindSession("a-session", room.RoomID); err != nil {
		t.Fatal(err)
	}
	last := lastHeld(t, a, room, b.d.id.PeerID)
	if res := removeOn(t, a, p, b.d.id.PeerID, removeHeld); res.Status != "removed" {
		t.Fatalf("removing: %+v", res)
	}
	cs := heldCutoffs(t, a, room)
	if len(cs) != 1 || cs[0].Machine != b.d.id.PeerID || cs[0].Last != last || cs[0].Poster != a.d.id.PeerID {
		t.Fatalf("the removing machine posted %+v, not one cutoff at %d", cs, last)
	}
	got := promptOn(t, a, "a-session", "p1", "hello")
	if !strings.Contains(got, "DESK ONE") || !strings.Contains(got, "DESK TWO") {
		t.Errorf("the removed machine's turns up to its cutoff were not given: %s", got)
	}
	st, _ := pageAndExport(t, a, room)
	if e := shownTurn(st, "DESK TWO"); e == nil || e.Marked != "" {
		t.Errorf("a turn within the cutoff is shown as %+v", e)
	}
	// The identity loop's next pass posts nothing more.
	if n := a.d.postCutoffs(); n != 0 {
		t.Errorf("a second pass posted %d cutoffs", n)
	}
	// A turn the removed machine signs after its cutoff is refused.
	say1(t, b, room, "DESK AFTER")
	bs, _ := b.d.storeFor(room.RoomID)
	evs, _ := bs.ListRoom(room.RoomID)
	var after *Event
	for i := range evs {
		if evs[i].Content == "DESK AFTER" {
			after = &evs[i]
		}
	}
	a.use(t)
	a.d.mu.Lock()
	err := a.d.judgeEvent(after)
	a.d.mu.Unlock()
	if !errors.Is(err, errNotCounting) {
		t.Errorf("a turn past the cutoff was judged %v", err)
	}
}

// A user who changes a proposal on the removal page has the notice say so and name the machine
// that served the page, which posts the cutoff the user chose, and the user's other machines post
// none in a room that machine holds (D-444).
func TestCutoffsChosenOnTheRemovalPageArePostedByThePagesMachineAlone(t *testing.T) {
	a, b, p := twoPasskeyMachines(t)
	room := sharedWith(t, a, b, "FROM THE LAPTOP")
	say1(t, b, room, "DESK ONE")
	say1(t, b, room, "DESK TWO")
	pullOn(t, a, b.addr)
	c := newMachine(t)
	addMachine(t, a, c, "tablet")
	joinByName(t, c, room.RoomName, "c-session")
	pullOn(t, c, a.addr)
	keepAddresses(t, a, b, c)

	var proposal removeProposeResponse
	a.local(t, "/machines/remove/propose", removeRequest{Machine: b.d.id.PeerID, Answer: removeWiped}, &proposal)
	last := lastHeld(t, a, room, b.d.id.PeerID)
	if len(proposal.Rooms) != 1 || proposal.Rooms[0].Proposed != last || proposal.Rooms[0].Last != last || len(proposal.Rooms[0].Turns) == 0 {
		t.Fatalf("the page proposes %+v, not the last held turn %d with the newest turns", proposal, last)
	}
	if proposal.Rooms[0].Turns[0].Text != "DESK TWO" {
		t.Errorf("the newest turn listed is %+v", proposal.Rooms[0].Turns[0])
	}
	var others removeProposeResponse
	a.local(t, "/machines/remove/propose", removeRequest{Machine: b.d.id.PeerID, Answer: removeOthersCanUse}, &others)
	if len(others.Rooms) != 1 || others.Rooms[0].Proposed != 0 {
		t.Fatalf("for a machine someone else could use the page proposes %+v", others)
	}
	var self removeProposeResponse
	a.local(t, "/machines/remove/propose", removeRequest{Machine: a.d.id.PeerID}, &self)
	if len(self.Rooms) != 0 {
		t.Fatalf("a page removing its own machine offers cutoffs: %+v", self)
	}

	var refused passkeyPage
	a.local(t, "/machines/remove", removeRequest{Machine: b.d.id.PeerID, Answer: removeWiped, Cutoffs: map[string]int64{room.RoomID: last + 1}}, &refused)
	if refused.Error == "" {
		t.Fatal("a cutoff past the last turn held was sent to the signing page")
	}
	chosen := last - 1
	var page passkeyPage
	a.local(t, "/machines/remove", removeRequest{Machine: b.d.id.PeerID, Answer: removeWiped, Cutoffs: map[string]int64{room.RoomID: chosen}}, &page)
	if page.Status != "sign" {
		t.Fatalf("the removal was not sent to the signing page: %+v", page)
	}
	var res identityResult
	a.localSign(t, p, page.Credential, page, &res)
	if res.Status != "removed" {
		t.Fatalf("removing: %+v", res)
	}
	var notice Removal
	for _, r := range a.d.members.UserState(a.d.id.User, nil).Removals {
		notice = r
	}
	if !notice.ChoseCutoffs || notice.ServedBy != a.d.id.PeerID || notice.OthersCanUse {
		t.Fatalf("the notice says %+v", notice)
	}
	cs := heldCutoffs(t, a, room)
	if len(cs) != 1 || cs[0].Last != chosen {
		t.Fatalf("the page's machine posted %+v, not the chosen cutoff %d", cs, chosen)
	}

	// The other machine holds the notice and posts nothing in the room the page's machine holds.
	raw, _ := json.Marshal(notice)
	if _, _, err := c.d.members.PutIdentityRecord(RecordRemoval, notice.User, raw); err != nil {
		t.Fatal(err)
	}
	c.use(t)
	if n := c.d.postCutoffs(); n != 0 {
		t.Fatalf("another machine posted %d cutoffs for a notice whose user chose them", n)
	}
	pullOn(t, c, a.addr)
	st := c.d.members.UserState(c.d.id.User, nil)
	if !st.Counts(b.d.id.PeerID, b.d.id.PeerID, room.RoomID, chosen) || st.Counts(b.d.id.PeerID, b.d.id.PeerID, room.RoomID, last) {
		t.Fatal("the other machine does not count the removed machine's turns up to the chosen cutoff")
	}
}
