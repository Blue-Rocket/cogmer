package main

import (
	"crypto/ed25519"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// When the user designates another default, the machine that kept a room as the default with no
// session there holds it only for its structure once the new default has said it holds the room's
// turns, keeps every room a session joined on it, and leaves no room held by none of the user's
// machines in between (D-443, the user's first machine is their default machine until the user
// designates another).

// designate has from designate to as the user's default and the given machines exchange the lists,
// each settling the default as a daemon does after an exchange.
func designate(t *testing.T, from, to *machine, ms ...*machine) {
	t.Helper()
	if err := from.d.members.designateDefault(from.d.id, to.d.id.PeerID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		for _, m := range ms {
			exchangeOn(t, m)
			m.d.settleDefault()
		}
	}
	for _, m := range ms {
		if got := m.d.members.defaultMachine(m.d.id.User); got != to.d.id.PeerID {
			t.Fatalf("%s settled on the default %s, not the designated machine", m.d.id.PeerName, PeerName(got))
		}
	}
}

// holdsText says whether m holds the turn w of room with its text, and holdsOutline whether it
// holds the turn's outline alone.
func holdsText(t *testing.T, m *machine, room Room, w Event) bool {
	t.Helper()
	r := rowAt(t, m, room, w.signerKey(), w.PeerSequence)
	return r != nil && !r.Outline && r.Content == w.Content
}

func holdsOutline(t *testing.T, m *machine, room Room, w Event) bool {
	t.Helper()
	r := rowAt(t, m, room, w.signerKey(), w.PeerSequence)
	return r != nil && r.Outline && r.Content == "" && r.Digest == w.Digest
}

// structureOn says whether m holds room only for its structure.
func structureOn(t *testing.T, m *machine, room Room) bool {
	t.Helper()
	_, ok := m.d.members.StructureRoomByID(room.RoomID)
	return ok
}

func TestTheOldDefaultDeletesTheTurnsOfRoomsNoSessionJoinedOnceTheNewDefaultHoldsThem(t *testing.T) {
	a, b, c, room := structureHolder(t, "FROM THE DESK")
	for range 2 {
		pullOn(t, a, b.addr)
	}
	w := turnOn(t, b, room, "FROM THE DESK")
	if !keptOn(t, a, room.RoomID) || !holdsText(t, a, room, w) {
		t.Fatal("the default does not keep the room's turn, so this test shows nothing")
	}
	designate(t, a, c, a, c)
	if !keptOn(t, a, room.RoomID) || !holdsText(t, a, room, w) {
		t.Fatal("the old default gave up the room before the new default said it holds it")
	}
	for range 2 {
		pullOn(t, c, a.addr)
	}
	if !holdsText(t, c, room, w) {
		t.Fatal("the new default did not fetch the room's turn from the old one")
	}
	if !structureOn(t, a, room) || keptOn(t, a, room.RoomID) {
		t.Error("the old default still keeps the room once the new default holds its turns")
	}
	if !holdsOutline(t, a, room, w) {
		t.Errorf("the old default holds %+v, not the turn's outline", rowAt(t, a, room, w.signerKey(), w.PeerSequence))
	}
	// The old default goes on holding the room's structure, which it asks the new default for.
	pullOn(t, a, c.addr)
	if !structureOn(t, a, room) || !holdsOutline(t, a, room, w) {
		t.Error("the old default does not hold the room's structure after its next poll")
	}
}

func TestTheOldDefaultKeepsTheRoomsASessionJoinedOnIt(t *testing.T) {
	a, b, c, room := structureHolder(t, "FROM THE DESK")
	joined := foundAndSay(t, a, "FROM A SESSION ON THE LAPTOP")
	say1(t, a, joined, "AND AGAIN FROM THE LAPTOP")
	for range 2 {
		pullOn(t, a, b.addr)
	}
	designate(t, a, c, a, b, c)
	for range 3 {
		pullOn(t, c, a.addr)
	}
	for _, say := range []string{"FROM A SESSION ON THE LAPTOP", "AND AGAIN FROM THE LAPTOP"} {
		w := turnOn(t, a, joined, say)
		if !holdsText(t, c, joined, w) {
			t.Fatalf("the new default does not hold %q, so this test shows nothing", say)
		}
	}
	if !structureOn(t, a, room) {
		t.Fatal("the old default still keeps the room no session joined on it, so this test shows nothing")
	}
	r, ok := a.d.members.RoomByID(joined.RoomID)
	if !ok || r.kept() || r.heldForStructure() {
		t.Fatalf("the old default holds the room a session joined on it as %+v, %v", r, ok)
	}
	for _, say := range []string{"FROM A SESSION ON THE LAPTOP", "AND AGAIN FROM THE LAPTOP"} {
		if !holds(t, a, joined, say) {
			t.Errorf("the old default gave up %q, from a room a session joined on it", say)
		}
	}
	if v, ok := a.d.members.roomEntryOf(a.d.id.User, joined.RoomID); !ok || !strings.Contains(strings.Join(v.Machines, ","), a.d.id.PeerID) {
		t.Errorf("the lists no longer name the old default for the room a session joined on it: %+v", v)
	}
}

// A room only a cloud session joined, whose session has ended, is held only by the default. While
// the user moves the default, one of the user's machines holds its turn with its text at every
// step.
func TestNoRoomIsHeldByNoneOfTheUsersMachinesDuringTheHandOver(t *testing.T) {
	a, b := twoCloudMachines(t)
	keepAddresses(t, a, b)
	c, room := cloudRoom(t, a, "ONLY THE DEFAULT HOLDS THIS")
	pullOn(t, c, a.addr)
	for range 2 {
		pullOn(t, a, c.addr)
	}
	w := turnOn(t, a, room, "ONLY THE DEFAULT HOLDS THIS")
	held := func(step string) {
		t.Helper()
		if !holdsText(t, a, room, w) && !holdsText(t, b, room, w) {
			t.Fatalf("%s, none of the user's machines holds the turn", step)
		}
	}
	held("before the designation")
	// The session has ended: nothing asks it again.
	designate(t, b, b, a, b)
	held("once the lists name the new default")
	for i := range 3 {
		pullOn(t, b, a.addr)
		held("after the new default's poll " + string(rune('1'+i)))
		pullOn(t, a, b.addr)
		held("after the old default's poll " + string(rune('1'+i)))
	}
	if !holdsText(t, b, room, w) || !structureOn(t, a, room) || !holdsOutline(t, a, room, w) {
		t.Errorf("after the hand-over the new default holds the turn %v and the old one holds the room for its structure %v",
			holdsText(t, b, room, w), structureOn(t, a, room))
	}
}

// Two of the user's machines designated themselves at once, and each kept the room as the default
// until the lists settled on one. The other then holds the room only for its structure once the
// default has said it holds the room's turns, as the old default does.
func TestAMachineThatLostASimultaneousDesignationDeletesAsTheOldDefaultDoes(t *testing.T) {
	a, b, c, room := structureHolder(t, "FROM THE DESK")
	d := newMachine(t)
	addMachine(t, a, d, "phone")
	keepAddresses(t, a, b, c, d)
	exchangeOn(t, d)
	for _, m := range []*machine{c, d} {
		if err := m.d.members.designateDefault(m.d.id, m.d.id.PeerID); err != nil {
			t.Fatal(err)
		}
		m.d.settleDefault()
		for range 2 {
			pullOn(t, m, b.addr)
		}
	}
	w := turnOn(t, b, room, "FROM THE DESK")
	for _, m := range []*machine{c, d} {
		if !keptOn(t, m, room.RoomID) || !holdsText(t, m, room, w) {
			t.Fatalf("%s does not keep the room as the default it designated, so this test shows nothing", m.d.id.PeerName)
		}
	}
	for range 2 {
		for _, m := range []*machine{a, b, c, d} {
			exchangeOn(t, m)
			m.d.settleDefault()
		}
	}
	won := c
	lost := d
	if c.d.members.defaultMachine(c.d.id.User) == d.d.id.PeerID {
		won, lost = d, c
	}
	for _, m := range []*machine{a, b, c, d} {
		if got := m.d.members.defaultMachine(m.d.id.User); got != won.d.id.PeerID {
			t.Fatalf("%s settled on %s, not on %s", m.d.id.PeerName, PeerName(got), won.d.id.PeerName)
		}
	}
	if !keptOn(t, lost, room.RoomID) || !holdsText(t, lost, room, w) {
		t.Fatal("the machine that lost gave up the room before the default said it holds it")
	}
	for range 2 {
		pullOn(t, won, lost.addr)
	}
	if !structureOn(t, lost, room) || !holdsOutline(t, lost, room, w) {
		t.Error("the machine that lost the designation still keeps the room once the default holds its turns")
	}
	if !holdsText(t, won, room, w) {
		t.Error("the default does not hold the room's turn")
	}
	for range 2 {
		pullOn(t, won, a.addr)
	}
	if !structureOn(t, a, room) {
		t.Error("the first default still keeps the room once the default holds its turns")
	}
}

// When the old default's key is retired by a restore, the restored machine signs the designation
// that named its old key again under its new key, at the same counter, so that the default stays
// on the machine and does not move to one designated before it (D-367, a machine restored from a
// copy taken while it ran is given a new key, and its old key is retired with every event it
// signed still counting).
func TestARestoredDefaultKeepsBeingTheDefault(t *testing.T) {
	closedAddrs(t)
	a := newMachine(t)
	pk := newSoftPasskey(t)
	user := makePasskeyUser(t, a, pk)
	c := newMachine(t)
	addMachine(t, a, c, "desk")
	keepAddresses(t, a, c)
	// The user made the desk the default, and then the laptop again.
	for _, to := range []*machine{c, a} {
		if err := c.d.members.designateDefault(c.d.id, to.d.id.PeerID); err != nil {
			t.Fatal(err)
		}
	}
	exchangeOn(t, a)
	a.d.settleDefault()
	if got := a.d.members.defaultMachine(user); got != a.d.id.PeerID {
		t.Fatalf("setup: the default is %s, not the laptop", PeerName(got))
	}

	copied := t.TempDir()
	copyTree(t, a.d.home, filepath.Join(copied, stateDirName))
	setHome(t, copied)
	r, err := rekeyStateDirectory(filepath.Join(copied, stateDirName))
	if err != nil {
		t.Fatal(err)
	}
	b := startFrom(t, copied)
	var page passkeyPage
	b.local(t, "/identity/custody", struct{}{}, &page)
	var done identityResult
	b.localSign(t, pk, page.Credential, page, &done)
	if done.Status != "attested" {
		t.Fatalf("the passkey's signature over where the new key runs was not taken: %+v", done)
	}
	if !b.d.members.UserState(user, nil).Machines[r.Old].Retired {
		t.Fatal("the old key is not retired, so this test shows nothing")
	}
	b.d.background.Wait()
	if got := b.d.members.defaultMachine(user); got != r.New {
		t.Errorf("on the restored machine the default is %s, not its new key", PeerName(got))
	}
	keepAddresses(t, b, c)
	for range 2 {
		exchangeOn(t, b)
		b.d.settleDefault()
		exchangeOn(t, c)
		c.d.settleDefault()
	}
	if !c.d.members.UserState(user, nil).Machines[r.Old].Retired {
		t.Fatal("the desk did not take the old key's retirement, so this test shows nothing")
	}
	if got := c.d.members.defaultMachine(user); got != r.New {
		t.Errorf("on the desk the default is %s, not the restored machine's new key", PeerName(got))
	}
}

// hostedMachineOf makes a hosted machine of a's user, whose custody record the user's passkey p
// signed saying it is hosted, known to a, and gives its key.
func hostedMachineOf(t *testing.T, a *machine, p *softPasskey) string {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	key := PeerIDFromPublic(pub)
	cust := signedTestCustody(t, p, NewCustody(a.d.id.User, key, "hosted", 1, CustodyHosted), priv)
	if err := a.d.members.StoreChain(Chain{Stamp: testStamp(t, a.d.id.User), Custody: &cust}); err != nil {
		t.Fatal(err)
	}
	if _, ok := a.d.members.countingMachines(a.d.id.User)[key]; !ok {
		t.Fatal("the hosted machine does not count, so this test shows nothing")
	}
	return key
}

// choosePageRunner runs the identity page's script under node at its machines, presses the
// "Make default" button of the machine named by its third argument, then the page's confirming
// button, and prints what the page showed before confirming and what it posted.
const choosePageRunner = `const fs = require('fs'), vm = require('vm');
const [page, stateFile, machine] = process.argv.slice(2);
const html = fs.readFileSync(page, 'utf8');
const script = html.slice(html.indexOf('<script>') + 8, html.lastIndexOf('</script>'));
const state = JSON.parse(fs.readFileSync(stateFile, 'utf8'));
const els = {}, posted = [];
const text = (s) => String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
globalThis.document = {
  getElementById: (id) => (els[id] ??= { id, innerHTML: '', onclick: null, value: '' }),
  createElement: () => { const o = { innerHTML: '' }; Object.defineProperty(o, 'textContent', { set(v) { o.innerHTML = text(v); } }); return o; },
  querySelectorAll: (sel) => {
    const attr = sel.slice(1, -1), out = [];
    for (const m of (els.stage?.innerHTML || '').matchAll(new RegExp(attr + '="([^"]*)"', 'g'))) {
      const b = { dataset: {}, onclick: null };
      b.dataset[attr.replace(/^data-/, '')] = m[1];
      (els['[' + attr + ']'] ??= {})[m[1]] = b;
      out.push(b);
    }
    return out;
  },
};
globalThis.location = { hash: '#machines', pathname: '/identity', origin: 'http://127.0.0.1:4782' };
globalThis.history = { replaceState() {} };
globalThis.fetch = async (path, opts) => { posted.push({ path, body: JSON.parse(opts.body) }); return { ok: true, json: async () => state, text: async () => '' }; };
vm.runInThisContext(script);
setTimeout(() => {
  const buttons = els['[data-default]'] || {};
  if (!buttons[machine]) { process.stdout.write(JSON.stringify({ shown: els.stage.innerHTML, offered: Object.keys(buttons) }), () => process.exit(0)); return; }
  buttons[machine].onclick();
  const shown = els.stage.innerHTML;
  els.makeDefault.onclick();
  setTimeout(() => process.stdout.write(JSON.stringify({ shown, offered: Object.keys(buttons), posted }), () => process.exit(0)), 50);
}, 50);
`

type choosePage struct {
	Shown   string   `json:"shown"`
	Offered []string `json:"offered"`
	Posted  []struct {
		Path string          `json:"path"`
		Body json.RawMessage `json:"body"`
	} `json:"posted"`
}

// chooseOnPage runs the machines page of m under node and has it choose machine as the default,
// and gives what it showed and posted.
func chooseOnPage(t *testing.T, m *machine, machine string) choosePage {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed, so the identity page's script cannot run here")
	}
	m.use(t)
	raw, _ := json.Marshal(m.d.identityState())
	dir := t.TempDir()
	page, stateFile, runner := filepath.Join(dir, "identity.html"), filepath.Join(dir, "state.json"), filepath.Join(dir, "run.cjs")
	for f, body := range map[string]string{page: identityPageSrc, stateFile: string(raw), runner: choosePageRunner} {
		if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out, err := exec.Command(node, runner, page, stateFile, machine).Output()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var got choosePage
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("%v in %s", err, out)
	}
	got.Shown = strings.Join(strings.Fields(got.Shown), " ")
	return got
}

// designationFrom sends what the page posted to /machines/default to m's daemon, as the browser
// would.
func designationFrom(t *testing.T, m *machine, got choosePage) {
	t.Helper()
	for _, p := range got.Posted {
		if p.Path == "/machines/default" {
			var res identityResult
			m.local(t, p.Path, p.Body, &res)
			if res.Status != "designated" {
				t.Fatalf("the daemon answered the designation %+v", res)
			}
			return
		}
	}
	t.Fatalf("the page posted no designation: %+v", got.Posted)
}

// The machines page lets the user choose another of their machines as the default, says before
// they choose that the default keeps every ordinary room and that a computer serves them only while
// it is awake, and records the choice one above the highest designation seen (D-443, the user's
// first machine is their default machine until the user designates another).
func TestTheMachinesPageDesignatesAnotherDefault(t *testing.T) {
	a, b := twoMachines(t)
	keepAddresses(t, a, b)
	got := chooseOnPage(t, a, b.d.id.PeerID)
	if len(got.Offered) != 1 || got.Offered[0] != b.d.id.PeerID {
		t.Fatalf("the page offers %v as the default, not the desk alone", got.Offered)
	}
	for _, want := range []string{"Make desk your default machine?", "keeps a copy of every ordinary room you are in",
		"desk is a computer, so it serves your rooms only while it is awake", "laptop then keeps only the rooms a session joined on it"} {
		if !strings.Contains(got.Shown, want) {
			t.Errorf("before the user chooses, the page does not say %q:\n%s", want, got.Shown)
		}
	}
	before := a.d.members.listCounter(a.d.id.User, entryDefault)
	designationFrom(t, a, got)
	a.d.background.Wait()
	if def := a.d.members.defaultMachine(a.d.id.User); def != b.d.id.PeerID {
		t.Fatalf("after the choice the default is %s, not the desk", PeerName(def))
	}
	// The desk may already have signed the designation again under its own key, at the same
	// counter, so the one signed here is looked for among those held.
	var made bool
	for _, c := range designations(t, a.d.members, a.d.id.User) {
		made = made || (c.Signer == a.d.id.PeerID && c.Counter == before+1 && c.designee() == b.d.id.PeerID)
	}
	if !made {
		t.Errorf("no designation of the desk was signed here with counter %d: %+v", before+1, designations(t, a.d.members, a.d.id.User))
	}
	exchangeOn(t, b)
	if def := b.d.members.defaultMachine(b.d.id.User); def != b.d.id.PeerID {
		t.Errorf("the desk finds the default %s, not itself", PeerName(def))
	}
}

// A hosted machine the user declined as the default when it was added is still listed on the
// machines page as a choice, and choosing it makes it the default (D-439, a user with an identity
// gets a hosted machine through the account service, whose add page offers it as the default).
func TestADeclinedHostedMachineIsStillOfferedAsTheDefault(t *testing.T) {
	a, _, p := twoPasskeyMachines(t)
	a.use(t)
	hosted := hostedMachineOf(t, a, p)
	if err := a.d.members.writeListChange(a.d.id, entryDeclinedDefault+hosted, true); err != nil {
		t.Fatal(err)
	}
	if !a.d.members.lists(a.d.id.User).declined[hosted] {
		t.Fatal("the lists do not hold the user's declining, so this test shows nothing")
	}
	got := chooseOnPage(t, a, hosted)
	if !strings.Contains(strings.Join(got.Offered, ","), hosted) {
		t.Fatalf("the page does not offer the declined hosted machine as the default: %v", got.Offered)
	}
	if strings.Contains(got.Shown, "only while it is awake") {
		t.Errorf("the page says the hosted machine serves the rooms only while it is awake:\n%s", got.Shown)
	}
	designationFrom(t, a, got)
	a.d.background.Wait()
	if def := a.d.members.defaultMachine(a.d.id.User); def != hosted {
		t.Errorf("after the choice the default is %s, not the hosted machine", PeerName(def))
	}
}

// A colleague's machine that learned the old default as one of a room's machines stops asking it
// for the room once the old default handed the room over, since the old default answers that it
// holds the room only for its structure (D-103, a room's sync targets are the machines from which a
// session has joined it and the default machine of each guest; D-442, every non-cloud machine of a
// user holds the structure of the user's ordinary rooms).
func TestAColleagueStopsPollingAnOldDefaultThatHandedTheRoomOver(t *testing.T) {
	a, b, c, room := structureHolder(t, "FROM THE DESK")
	user := a.d.id.User
	ben := newTestUser(t)
	bp := newUserPeer(t, room.RoomID, room.RoomName, ben.machine(t, "desktop"))
	for _, pair := range []struct {
		m    *Membership
		peer string
	}{{a.d.members, ben.id}, {b.d.members, ben.id}, {bp.d.members, user}} {
		if err := pair.m.Allow(pair.peer, ""); err != nil {
			t.Fatal(err)
		}
		if err := pair.m.MarkVerified(pair.peer); err != nil {
			t.Fatal(err)
		}
	}
	b.use(t)
	if err := b.d.InviteUser(room.RoomID, ben.id); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		pullOn(t, a, b.addr)
	}
	// The colleague's machine learned the default as one of the room's machines, as from the
	// default's own request for the room.
	if err := bp.d.members.StoreChain(*a.d.id.Chain); err != nil {
		t.Fatal(err)
	}
	if err := bp.d.members.SetMachineEndpoint(a.d.id.PeerID, user, a.addr); err != nil {
		t.Fatal(err)
	}
	if err := bp.d.members.RecordRoomMachine(room.RoomID, a.d.id.PeerID, user); err != nil {
		t.Fatal(err)
	}
	if _, err := bp.d.pullFrom(a.addr); err != nil {
		t.Fatal(err)
	}
	if !has(t, bp, room.RoomID, "FROM THE DESK") || !bp.d.members.IsRoomMachine(room.RoomID, a.d.id.PeerID) {
		t.Fatal("the colleague's machine does not take the room from the default, so this test shows nothing")
	}

	designate(t, a, c, a, c)
	for range 2 {
		pullOn(t, c, a.addr)
	}
	if !structureOn(t, a, room) {
		t.Fatal("the old default did not hand the room over, so this test shows nothing")
	}
	if _, err := bp.d.pullFrom(a.addr); err != nil {
		t.Fatal(err)
	}
	if bp.d.members.IsRoomMachine(room.RoomID, a.d.id.PeerID) {
		t.Error("the colleague's machine still takes the old default for one of the room's machines")
	}
	if bp.d.members.EventListed(room.RoomID) && slices.Contains(bp.d.members.RoomPeers(room.RoomID, bp.d.id.PeerID), a.addr) {
		t.Error("the colleague's machine still asks the old default for the room")
	}
}
