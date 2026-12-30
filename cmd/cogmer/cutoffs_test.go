package main

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Cutoffs as events: each of the user's machines that holds a room posts a removed machine's cutoff
// there, and a receiver counts the machine's turns up to the lowest cutoff that counts once each
// notice that removes it has one (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post) (D-444, each machine of the user that finds no cutoff following from a removal notice in a room whose structure it holds posts one) (D-221, an event whose removal notices the receiver lacks is withheld from the assistant until fetched).

// removeNamed is the passkey's notice that removes machine, saying whether someone other than the
// user could still use it and naming the cutoffs given, room by room.
func (u *passkeyUser) removeNamed(t testing.TB, machine string, othersCanUse bool, cutoffs map[string]int64) Removal {
	t.Helper()
	r, err := NewNamedRemoval(u.id(t), machine, othersCanUse, cutoffs, "", 0)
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
	unheld := u.removeNamed(t, lost.id, false, nil)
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
	second := u.removeNamed(t, lost.id, false, nil)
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
		return Event{EventType: EventMachineCutoff, SigVersion: eventFormat, Signer: poster, PeerID: "u", RoomID: "r", PeerSequence: 4, Content: content}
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
	own := ev(string(good))
	own.PeerID = poster
	if _, ok := cutoffEventFrom(own); ok {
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

// A user who changes a proposal on the removal page has the notice name the cutoff the user chose,
// sealed, and every machine of the user's posts that cutoff and no other, since a receiver takes no
// other in a room the notice names one for (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post).
func TestCutoffsChosenOnTheRemovalPageAreNamedInTheNoticeAndPostedAsNamed(t *testing.T) {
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
	if named, ok := notice.NamedCutoff(room.RoomID); !ok || named != chosen || notice.OthersCanUse {
		t.Fatalf("the notice names %d, %v for the room, not the chosen %d: %+v", named, ok, chosen, notice)
	}
	if raw, _ := json.Marshal(notice); strings.Contains(string(raw), room.RoomID) || len(notice.Cutoffs)%sealedCutoffPad != 0 {
		t.Fatalf("the notice names the room in the clear, or is not padded: %s", raw)
	}
	cs := heldCutoffs(t, a, room)
	if len(cs) != 1 || cs[0].Last != chosen {
		t.Fatalf("the page's machine posted %+v, not the chosen cutoff %d", cs, chosen)
	}

	// The other machine, given the notice before the page's cutoff, posts the named cutoff, not the
	// last turn it holds.
	raw, _ := json.Marshal(notice)
	if _, _, err := c.d.members.PutIdentityRecord(RecordRemoval, notice.User, raw); err != nil {
		t.Fatal(err)
	}
	c.use(t)
	if n := c.d.postCutoffs(); n != 1 {
		t.Fatalf("another machine posted %d cutoffs for a notice naming one", n)
	}
	if cs := heldCutoffs(t, c, room); len(cs) != 1 || cs[0].Last != chosen || cs[0].Poster != c.d.id.PeerID {
		t.Fatalf("the other machine posted %+v, not the named cutoff %d", cs, chosen)
	}
	pullOn(t, c, a.addr)
	st := c.d.members.UserState(c.d.id.User, nil)
	if !st.Counts(b.d.id.PeerID, b.d.id.PeerID, room.RoomID, chosen) || st.Counts(b.d.id.PeerID, b.d.id.PeerID, room.RoomID, last) {
		t.Fatal("the other machine does not count the removed machine's turns up to the chosen cutoff")
	}
}

// A cutoff that differs from the one the notice names in its room counts for nothing, whichever of
// the user's machines posts it, so that a copied machine key cannot mark the removed machine's turns,
// or put out the guests it let in, past where the user's passkey put them out; in a room the notice
// names no cutoff for, the lowest cutoff of the user's machines applies (D-220, a removal is a notice, and each room's cutoff is an event the user's machines post).
func TestACopiedKeyCannotPostACutoffOtherThanTheOneTheNoticeNames(t *testing.T) {
	u := newPasskeyUser(t, "named")
	lost, desk, copied := stateKeyFrom("named/lost"), stateKeyFrom("named/desk"), stateKeyFrom("named/copied")
	custody := []MachineCustody{*u.chain(t, lost, "lost").Custody, *u.chain(t, desk, "desk").Custody, *u.chain(t, copied, "copied").Custody}
	n := u.removeNamed(t, lost.id, false, map[string]int64{"r": 5})
	rs := RecordSet{Custody: custody, Removals: []Removal{n}}
	state := func(cs ...RoomCutoff) *UserState {
		s := Resolve(u.id(t), rs)
		s.Cutoffs = cs
		return s
	}
	cut := func(room string, last int64, poster stateKey, seq int64) RoomCutoff {
		return RoomCutoff{Room: room, Machine: lost.id, Notice: n.Hash(), Last: last, Poster: poster.id, PosterSeq: seq}
	}
	if s := state(cut("r", 2, copied, 9)); s.keyStanding(lost.id, "r", 1) != keyAwaitingCutoff || s.hasCutoff("r", n.Hash()) {
		t.Fatal("a cutoff the notice does not name counted in a room it names one for")
	}
	s := state(cut("r", 5, desk, 3), cut("r", 2, copied, 9))
	if !s.Counts(lost.id, lost.id, "r", 5) || !s.PastCutoff(lost.id, "r", 6) {
		t.Fatal("a lower cutoff the notice does not name moved the named cutoff earlier")
	}
	if s := state(cut("r", 5, copied, 9)); !s.Counts(lost.id, lost.id, "r", 5) {
		t.Fatal("the named cutoff does not count whichever of the user's machines posted it")
	}
	if s := state(cut("other", 3, desk, 4), cut("other", 1, copied, 9)); !s.PastCutoff(lost.id, "other", 2) || !s.Counts(lost.id, lost.id, "other", 1) {
		t.Fatal("in a room the notice names no cutoff for, the lowest of the user's machines' cutoffs does not apply")
	}
	if _, ok := n.NamedCutoff("other"); ok {
		t.Fatal("the notice names a cutoff for a room it was not given")
	}
}

// removalPageRunner runs the identity page's script under node with a daemon whose removal route
// proposes the cutoffs in the file given, opens the cutoff step for the answer given, runs the steps
// given, each a room's index and the turn picked there or "confirm", and prints, as JSON, what the
// step shows at the start, what each room's sentence says after each pick, and the cutoffs that the
// removal was sent with.
const removalPageRunner = `const fs = require('fs'), vm = require('vm');
const [page, proposalFile, answer, steps] = process.argv.slice(2);
const html = fs.readFileSync(page, 'utf8');
const script = html.slice(html.indexOf('<script>') + 8, html.lastIndexOf('</script>'));
const proposal = JSON.parse(fs.readFileSync(proposalFile, 'utf8'));
const els = {};
const text = (s) => String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
globalThis.document = {
  getElementById: (id) => (els[id] ??= { id, innerHTML: '', onclick: null, value: '' }),
  createElement: () => { const o = { innerHTML: '' }; Object.defineProperty(o, 'textContent', { set(v) { o.innerHTML = text(v); } }); return o; },
  querySelectorAll: () => [],
};
globalThis.location = { hash: '#machines', pathname: '/identity', origin: 'http://127.0.0.1:4782' };
globalThis.history = { replaceState() {} };
const sent = [];
globalThis.fetch = async (path, opts) => {
  const body = opts && opts.body ? JSON.parse(opts.body) : {};
  if (path === '/machines/remove/propose') return { ok: true, json: async () => proposal };
  if (path === '/machines/remove') { sent.push(body); return { ok: true, json: async () => ({ error: 'stopped by the test' }) }; }
  return { ok: true, json: async () => ({ hasUser: true, passkey: true, machines: [] }), text: async () => '' };
};
vm.runInThisContext(script);
(async () => {
  await new Promise(r => setTimeout(r, 10));
  await removePropose('desk', answer);
  const out = { shown: els.stage.innerHTML, said: [], sent };
  for (const step of JSON.parse(steps)) {
    if (step === 'confirm') { els.confirm.onclick(); await new Promise(r => setTimeout(r, 10)); continue; }
    pickCutoff(step[0], step[1]);
    out.said.push(els['say' + step[0]].innerHTML);
  }
  process.stdout.write(JSON.stringify(out), () => process.exit(0));
})();
`

type removalPageRun struct {
	Shown string          `json:"shown"`
	Said  []string        `json:"said"`
	Sent  []removeRequest `json:"sent"`
}

// runRemovalPage runs the removal page's cutoff step under node for proposal and answer, taking
// steps in order, or skips without node.
func runRemovalPage(t *testing.T, proposal removeProposeResponse, answer string, steps ...any) removalPageRun {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed, so the identity page's script cannot run here")
	}
	dir := t.TempDir()
	rawProposal, _ := json.Marshal(proposal)
	rawSteps, _ := json.Marshal(steps)
	page, proposalFile, runner := filepath.Join(dir, "identity.html"), filepath.Join(dir, "proposal.json"), filepath.Join(dir, "run.cjs")
	for f, b := range map[string]string{page: identityPageSrc, proposalFile: string(rawProposal), runner: removalPageRunner} {
		if err := os.WriteFile(f, []byte(b), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(node, runner, page, proposalFile, answer, string(rawSteps))
	cmd.Env = append(os.Environ(), "TZ=UTC")
	raw, err := cmd.Output()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, raw)
	}
	var run removalPageRun
	if err := json.Unmarshal(raw, &run); err != nil {
		t.Fatalf("the runner printed %s: %v", raw, err)
	}
	run.Shown = strings.Join(strings.Fields(run.Shown), " ")
	return run
}

// The removal page presents each room's cutoff as a turn: the room's name, the turn its turns count
// up to by when it was written and how it begins, and how many of the machine's later turns will not
// count, or that none of its turns count. The machine's newest turns are listed open under it, with
// the proposed turn picked and none of them as the earliest choice, each prompt labelled as the
// removed machine's and each reply as the assistant's. Picking a turn moves the cutoff and the
// sentence, and the removal is sent with the cutoffs picked, or with none when the user picked the
// proposals (D-220, a removal is a notice, and each room's cutoff is an event the user's machines
// post). The proposal here names a sequence past the newest turn, as when the machine's last event
// held is a change to the guest list, and picking that turn again keeps the proposal.
func TestTheRemovalPageGivesEachRoomsCutoffAsATurnAndMovesItWhenOneIsPickedInNode(t *testing.T) {
	turns := []heldTurn{
		{Sequence: 10, At: "2026-12-14T15:12:00Z", Kind: EventUserPrompt, Text: "can you check the migration before we ship the release candidate tonight"},
		{Sequence: 9, At: "2026-12-14T15:10:00Z", Kind: EventAssistantMessage, Text: "the tests pass"},
		{Sequence: 8, At: "2026-12-14T15:09:00Z", Kind: EventUserPrompt, Text: "run the tests"},
		{Sequence: 5, At: "2026-12-13T09:00:00Z", Kind: EventAssistantMessage, Text: "done <b>here</b>"},
	}
	proposal := removeProposeResponse{Name: "desk", Rooms: []removalRoom{{Room: "r1", RoomName: "design", Last: 12, Proposed: 12, Turns: turns}}}

	run := runRemovalPage(t, proposal, removeWiped, []any{0, 8}, []any{0, 5}, []any{0, 0}, []any{0, 12}, "confirm", []any{0, 9}, "confirm")
	for _, want := range []string{
		"<b>design</b> — <span id=\"say0\">counts up to <i>Dec 14, 3:12 PM: 'can you check the migration before we…'</i>.</span>",
		`<input type="radio" name="cut0" data-room="0" value="12" checked><span><span class="hint">Dec 14, 3:12 PM · prompt</span> can you check the migration`,
		`value="9"><span><span class="hint">Dec 14, 3:10 PM · assistant</span> the tests pass</span>`,
		`value="0"><span>None of its turns</span>`,
		"done &lt;b&gt;here&lt;/b&gt;",
	} {
		if !strings.Contains(run.Shown, want) {
			t.Errorf("the cutoff step does not show %q:\n%s", want, run.Shown)
		}
	}
	for _, gone := range []string{`type="number"`, "<details", ">you<"} {
		if strings.Contains(run.Shown, gone) {
			t.Errorf("the cutoff step shows %q:\n%s", gone, run.Shown)
		}
	}
	wantSaid := []string{
		"counts up to <i>Dec 14, 3:09 PM: 'run the tests'</i>. 2 later turns won't count.",
		"counts up to <i>Dec 13, 9:00 AM: 'done &lt;b&gt;here&lt;/b&gt;'</i>. 3 later turns won't count.",
		"none of its turns count.",
		"counts up to <i>Dec 14, 3:12 PM: 'can you check the migration before we…'</i>.",
		"counts up to <i>Dec 14, 3:10 PM: 'the tests pass'</i>. 1 later turn won't count.",
	}
	if strings.Join(run.Said, "\n") != strings.Join(wantSaid, "\n") {
		t.Errorf("picking turns says\n%s\nnot\n%s", strings.Join(run.Said, "\n"), strings.Join(wantSaid, "\n"))
	}
	if len(run.Sent) != 2 || run.Sent[0].Cutoffs != nil || run.Sent[1].Cutoffs["r1"] != 9 || run.Sent[1].Answer != removeWiped {
		t.Errorf("the removal was sent as %+v, not first with the proposals and then with turn 9", run.Sent)
	}

	proposal.Rooms[0].Proposed = 0
	others := runRemovalPage(t, proposal, removeOthersCanUse, []any{0, 10}, "confirm")
	if !strings.Contains(others.Shown, `<b>design</b> — <span id="say0">none of its turns count.</span>`) ||
		!strings.Contains(others.Shown, `value="0" checked><span>None of its turns</span>`) {
		t.Errorf("for a machine someone else could use, the cutoff step shows:\n%s", others.Shown)
	}
	if len(others.Said) != 1 || others.Said[0] != "counts up to <i>Dec 14, 3:12 PM: 'can you check the migration before we…'</i>." {
		t.Errorf("picking the newest turn says %q", others.Said)
	}
	if len(others.Sent) != 1 || others.Sent[0].Cutoffs["r1"] != 10 {
		t.Errorf("the removal was sent as %+v, not with turn 10", others.Sent)
	}
}

// A turn the page's machine holds only as its outline, as in a room it holds only for its structure,
// is listed and named by its time, with "text not yet on this machine" in place of its words (D-442,
// every non-cloud machine of a user holds the structure of the user's ordinary rooms).
func TestTheRemovalPageNamesATurnHeldAsAnOutlineByItsTimeInNode(t *testing.T) {
	turns := []heldTurn{
		{Sequence: 7, At: "2026-12-14T15:12:00Z", Kind: EventUserPrompt, Outline: true},
		{Sequence: 6, At: "2026-12-14T15:10:00Z", Kind: EventAssistantMessage, Text: "the tests pass"},
	}
	proposal := removeProposeResponse{Name: "desk", Rooms: []removalRoom{{Room: "r1", RoomName: "design", Last: 7, Proposed: 7, Turns: turns}}}
	run := runRemovalPage(t, proposal, removeWiped, []any{0, 6}, []any{0, 7})
	for _, want := range []string{
		"<b>design</b> — <span id=\"say0\">counts up to <i>Dec 14, 3:12 PM: text not yet on this machine</i>.</span>",
		`value="7" checked><span><span class="hint">Dec 14, 3:12 PM · prompt</span> <i>text not yet on this machine</i></span>`,
	} {
		if !strings.Contains(run.Shown, want) {
			t.Errorf("the cutoff step does not show %q:\n%s", want, run.Shown)
		}
	}
	wantSaid := []string{
		"counts up to <i>Dec 14, 3:10 PM: 'the tests pass'</i>. 1 later turn won't count.",
		"counts up to <i>Dec 14, 3:12 PM: text not yet on this machine</i>.",
	}
	if strings.Join(run.Said, "\n") != strings.Join(wantSaid, "\n") {
		t.Errorf("picking turns says\n%s\nnot\n%s", strings.Join(run.Said, "\n"), strings.Join(wantSaid, "\n"))
	}
}
