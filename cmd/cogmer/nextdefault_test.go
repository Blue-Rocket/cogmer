package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The page that removes the user's default first asks which of the user's other machines becomes
// the default, proposing a hosted machine when the user has one and otherwise the computer that
// last wrote a turn, never one the user declined, and the removal notice names the choice (D-443,
// the user's first machine is their default machine until the user designates another).

// proposeOn is what m's removal page is told before it asks anything about removing machine.
func proposeOn(t *testing.T, m *machine, machine string) removeProposeResponse {
	t.Helper()
	var res removeProposeResponse
	m.local(t, "/machines/remove/propose", removeRequest{Machine: machine}, &res)
	if res.Error != "" {
		t.Fatalf("the removal page was told %q", res.Error)
	}
	return res
}

// recordOrder is the kind and body of each of the user's identity records on m, in the order m
// stored them.
func recordOrder(t *testing.T, m *machine) (kinds []string, bodies []string) {
	t.Helper()
	rows, err := m.d.members.db.Query(`SELECT kind, body FROM identity_records WHERE user = ? ORDER BY rowid`, m.d.id.User)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var k, b string
		if err := rows.Scan(&k, &b); err != nil {
			t.Fatal(err)
		}
		kinds, bodies = append(kinds, k), append(bodies, b)
	}
	return kinds, bodies
}

// removeDefaultOn has m's page remove machine, the user's default, with next as the next default
// and answer as whether someone other than the user could still use it, and gives the notice the
// page sent to the signing page and what the page is told once the passkey signed it.
func removeDefaultOn(t *testing.T, m *machine, p *softPasskey, machine, answer, next string) (Removal, identityResult) {
	t.Helper()
	var page passkeyPage
	m.local(t, "/machines/remove", removeRequest{Machine: machine, Answer: answer, NextDefault: next}, &page)
	if page.Status != "sign" || page.Error != "" {
		t.Fatalf("the page was not sent to the signing page to remove the default: %+v", page)
	}
	raw, _ := json.Marshal(page.Record)
	var notice Removal
	if err := json.Unmarshal(raw, &notice); err != nil {
		t.Fatal(err)
	}
	var res identityResult
	m.localSign(t, p, page.Credential, page, &res)
	return notice, res
}

// Removing the default with the next default chosen puts the next default in the notice the
// passkey signs, so that a notice whose next default is changed after the tap does not verify, and
// records no designation beside it, and the default is then the chosen machine. A removal of the
// default that names no next default is refused while another machine could be the default (D-443,
// the user's first machine is their default machine until the user designates another; D-220, a
// removal is a notice, and each room's cutoff is an event the user's machines post).
func TestRemovingTheDefaultCarriesTheNextDefaultInTheSignedNotice(t *testing.T) {
	a, b, p := twoPasskeyMachines(t)
	keepAddresses(t, a, b)
	exchangeOn(t, b)
	b.d.settleDefault()
	user, laptop, desk := b.d.id.User, a.d.id.PeerID, b.d.id.PeerID
	if def := b.d.members.defaultMachine(user); def != laptop {
		t.Fatalf("the desk finds the default %s, not the laptop, so this test shows nothing", PeerName(def))
	}
	got := proposeOn(t, b, laptop)
	if !got.AsksNextDefault || len(got.NextDefaults) != 1 || got.NextDefaults[0].Machine != desk {
		t.Fatalf("the page is not asked for the next default, with the desk its one choice: %+v", got)
	}
	var refused passkeyPage
	b.local(t, "/machines/remove", removeRequest{Machine: laptop, Answer: removeHeld}, &refused)
	if refused.Error == "" || refused.Status == "sign" {
		t.Fatalf("a removal of the default naming no next default was sent to the signing page: %+v", refused)
	}

	before := len(designations(t, b.d.members, user))
	sent, res := removeDefaultOn(t, b, p, laptop, removeHeld, desk)
	if sent.NextDefault != desk {
		t.Fatalf("the notice sent to the signing page names the next default %q, not the desk", sent.NextDefault)
	}
	if res.Status != "removed" {
		t.Fatalf("the removal was answered %+v", res)
	}
	b.d.background.Wait()
	var kept Removal
	for _, r := range b.d.members.UserState(user, nil).Removals {
		if r.Machine == laptop {
			kept = r
		}
	}
	if kept.NextDefault != desk || kept.Verify() != nil {
		t.Fatalf("the notice kept does not verify naming the desk as the next default: %+v", kept)
	}
	forged := kept
	forged.NextDefault = stateKeyFrom("someone/else").id
	if forged.Verify() == nil {
		t.Error("a notice whose next default was changed after the passkey signed it verified")
	}
	if n := len(designations(t, b.d.members, user)); n != before {
		t.Errorf("the removal recorded %d designations beside the notice", n-before)
	}
	if def := b.d.members.defaultMachine(user); def != desk {
		t.Errorf("after the removal the default is %s, not the desk", PeerName(def))
	}
	// A designation the user makes later outranks the notice's next default.
	if c := b.d.members.listCounter(user, entryDefault); c < 2 {
		t.Errorf("the highest counter seen for the default is %d, below the notice's next default", c)
	}
}

// When the default removes itself on its own page, the notice names the machine the user chose,
// and every machine that takes the notice settles the default on it whatever order the notice and
// the designations reach it: with three machines, the desk, which holds a designation of itself
// that still counts, never becomes the default in place of the spare the user chose (D-443, the
// user's first machine is their default machine until the user designates another).
func TestADefaultThatRemovesItselfLeavesTheChosenMachineTheDefaultEverywhere(t *testing.T) {
	a, b, p := twoPasskeyMachines(t)
	c := newMachine(t)
	addMachine(t, a, c, "spare")
	keepAddresses(t, a, b, c)
	exchangeOn(t, b)
	exchangeOn(t, c)
	a.d.afterRetire = func() {}
	user, laptop, desk, spare := a.d.id.User, a.d.id.PeerID, b.d.id.PeerID, c.d.id.PeerID
	if a.d.members.defaultMachine(user) != laptop {
		t.Fatal("the laptop is not the default, so this test shows nothing")
	}
	// The desk holds a designation of itself, as a machine that once held none writes, which
	// counts after the laptop's removal and would make it the default.
	if err := b.d.members.writeListChangeAt(b.d.id, entryDefault, desk, 0); err != nil {
		t.Fatal(err)
	}
	notice, res := removeDefaultOn(t, a, p, laptop, "", spare)
	if res.Status != "removed" || notice.NextDefault != spare {
		t.Fatalf("the laptop's removal of itself naming the spare was answered %+v with %+v", res, notice)
	}
	a.d.background.Wait()

	kinds, bodies := recordOrder(t, a)
	_, deskChanges, _ := b.d.members.IdentityRecords(user)
	var custody, lists, removals [][2]string
	for i, k := range kinds {
		switch k {
		case RecordCustody:
			custody = append(custody, [2]string{k, bodies[i]})
		case RecordList:
			lists = append(lists, [2]string{k, bodies[i]})
		case RecordRemoval:
			removals = append(removals, [2]string{k, bodies[i]})
		}
	}
	for _, ch := range deskChanges {
		if ch.Signer == desk && ch.Entry == entryDefault {
			raw, _ := json.Marshal(ch)
			lists = append(lists, [2]string{RecordList, string(raw)})
		}
	}
	for name, order := range map[string][][][2]string{
		"the notice first":       {custody, removals, lists},
		"the designations first": {custody, lists, removals},
	} {
		m := testMembership(t)
		for _, group := range order {
			for _, r := range group {
				if _, _, err := m.PutIdentityRecord(r[0], user, []byte(r[1])); err != nil {
					t.Fatalf("%s: %v", name, err)
				}
			}
		}
		if def := m.defaultMachine(user); def != spare {
			t.Errorf("with %s the default settles on %s, not the spare", name, PeerName(def))
		}
	}

	a.d.pushIdentityRecords(time.Now())
	for _, m := range []*machine{b, c} {
		m.d.settleDefault()
		if def := m.d.members.defaultMachine(user); def != spare {
			t.Errorf("on %s the default is %s, not the spare", m.d.id.MachineID, PeerName(def))
		}
	}
}

// The page proposes a hosted machine of the user's over every computer, and otherwise the computer
// whose turn was written last, and never a hosted machine the user declined as the default, which it
// lists all the same.
func TestTheRemovalPageProposesAHostedMachineThenTheComputerThatLastWroteAndNeverADeclinedOne(t *testing.T) {
	a, b, p := twoPasskeyMachines(t)
	c := newMachine(t)
	addMachine(t, a, c, "spare")
	user, laptop := a.d.id.User, a.d.id.PeerID
	if a.d.members.defaultMachine(user) != laptop {
		t.Fatal("the laptop is not the default, so this test shows nothing")
	}
	if got := proposeOn(t, a, laptop); !got.AsksNextDefault || got.NextDefault != "" || len(got.NextDefaults) != 2 {
		t.Fatalf("with no turn of either computer held, the page proposes %q among %+v", got.NextDefault, got.NextDefaults)
	}

	spareRoom := sharedWith(t, a, c, "FROM THE LAPTOP")
	promptOn(t, c, "b-session", "spare-1", "FROM THE SPARE")
	pullOn(t, a, c.addr)
	deskRoom := sharedWith(t, a, b, "FROM THE LAPTOP AGAIN")
	promptOn(t, b, "b-session", "desk-1", "FROM THE DESK")
	pullOn(t, a, b.addr)
	if !holds(t, a, spareRoom, "FROM THE SPARE") || !holds(t, a, deskRoom, "FROM THE DESK") {
		t.Fatal("the laptop does not hold both computers' turns, so this test shows nothing")
	}
	if got := proposeOn(t, a, laptop); got.NextDefault != b.d.id.PeerID {
		t.Errorf("the page proposes %s, not the desk, whose turn was written last", PeerName(got.NextDefault))
	}
	promptOn(t, c, "b-session", "spare-2", "FROM THE SPARE AGAIN")
	pullOn(t, a, c.addr)
	if got := proposeOn(t, a, laptop); got.NextDefault != c.d.id.PeerID {
		t.Errorf("the page proposes %s, not the spare, whose turn was written last", PeerName(got.NextDefault))
	}

	hosted := hostedMachineOf(t, a, p)
	got := proposeOn(t, a, laptop)
	if got.NextDefault != hosted {
		t.Errorf("the page proposes %s, not the hosted machine", PeerName(got.NextDefault))
	}
	if err := a.d.members.writeListChange(a.d.id, entryDeclinedDefault+hosted, true); err != nil {
		t.Fatal(err)
	}
	got = proposeOn(t, a, laptop)
	if got.NextDefault != c.d.id.PeerID {
		t.Errorf("with the hosted machine declined the page proposes %s, not the spare", PeerName(got.NextDefault))
	}
	i := slices.IndexFunc(got.NextDefaults, func(x nextDefaultChoice) bool { return x.Machine == hosted })
	if i < 0 || !got.NextDefaults[i].Declined || !got.NextDefaults[i].Hosted {
		t.Errorf("the declined hosted machine is not listed as a declined hosted choice: %+v", got.NextDefaults)
	}
}

// A user whose default is their only machine that counts cannot remove it: the page is told to
// have the user add a machine first, and the removal is refused, until another machine is added,
// which the page then offers as the next default. The user, on 2026-12-15, of a stolen laptop that
// is their only machine: "no, they should add a new machine" (D-443, the user's first machine is
// their default machine until the user designates another).
func TestRemovingTheOnlyMachineThatCountsIsRefusedUntilAnotherIsAdded(t *testing.T) {
	a, p := newMachine(t), newSoftPasskey(t)
	user := makePasskeyUser(t, a, p)
	if a.d.members.defaultMachine(user) != a.d.id.PeerID {
		t.Fatal("the only machine is not the default, so this test shows nothing")
	}
	var told removeProposeResponse
	a.local(t, "/machines/remove/propose", removeRequest{Machine: a.d.id.PeerID}, &told)
	if !strings.Contains(told.Error, "Add a machine first") {
		t.Fatalf("the page is not told to have the user add a machine first: %+v", told)
	}
	shown := removeOnPage(t, a, told, a.d.id.PeerID)
	if !strings.Contains(shown.Shown, "Add a machine first") {
		t.Errorf("the page does not tell the user to add a machine first:\n%s", shown.Shown)
	}
	for _, x := range shown.Posted {
		if x.Path == "/machines/remove" {
			t.Errorf("the page posted a removal: %s", x.Body)
		}
	}
	var page passkeyPage
	a.local(t, "/machines/remove", removeRequest{Machine: a.d.id.PeerID}, &page)
	if page.Error == "" || page.Status == "sign" {
		t.Fatalf("the removal of the only machine was sent to the signing page: %+v", page)
	}

	b := newMachine(t)
	addMachine(t, a, b, "desk")
	got := proposeOn(t, a, a.d.id.PeerID)
	if !got.AsksNextDefault || len(got.NextDefaults) != 1 || got.NextDefaults[0].Machine != b.d.id.PeerID {
		t.Fatalf("once a machine is added the page is not offered it as the next default: %+v", got)
	}
	var added passkeyPage
	a.local(t, "/machines/remove", removeRequest{Machine: a.d.id.PeerID, NextDefault: b.d.id.PeerID}, &added)
	if added.Status != "sign" || added.Error != "" {
		t.Errorf("once a machine is added the removal naming it was not sent to the signing page: %+v", added)
	}
}

// The removal page of a machine that is the default asks first which machine becomes the default,
// with the proposed one picked, and sends the choice with the removal.
func TestTheRemovalPageAsksForTheNextDefaultAndSendsItWithTheRemoval(t *testing.T) {
	a, _, p := twoPasskeyMachines(t)
	hosted := hostedMachineOf(t, a, p)
	got := proposeOn(t, a, a.d.id.PeerID)
	shown := removeOnPage(t, a, got, a.d.id.PeerID)
	for _, want := range []string{"laptop is your default machine. Which machine becomes your default?", "keeps a copy of every ordinary room you are in",
		"<b>desk</b>", "<b>hosted</b>", `value="` + hosted + `" checked`} {
		if !strings.Contains(shown.Shown, want) {
			t.Errorf("before the removal the page does not show %q:\n%s", want, shown.Shown)
		}
	}
	if body := shown.removal(t); body.NextDefault != hosted {
		t.Errorf("the page sent the removal with the next default %q, not the hosted machine", body.NextDefault)
	}
}

// removePageRunner runs the identity page's script under node at its machines, presses the
// "Remove" button of the machine named by its fourth argument, prints what the page then shows,
// continues with the picked next default, answers the questions that follow as the user holding the
// machine would, and prints what the page posted. Every post to the removal's proposal is answered
// with the response in the third argument's file, and the removal itself with an error, so that the
// page posts nothing more.
const removePageRunner = `const fs = require('fs'), vm = require('vm');
const [page, stateFile, proposeFile, machine] = process.argv.slice(2);
const html = fs.readFileSync(page, 'utf8');
const script = html.slice(html.indexOf('<script>') + 8, html.lastIndexOf('</script>'));
const state = JSON.parse(fs.readFileSync(stateFile, 'utf8'));
const propose = JSON.parse(fs.readFileSync(proposeFile, 'utf8'));
const els = {}, posted = [];
const text = (s) => String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
globalThis.document = {
  getElementById: (id) => (els[id] ??= { id, innerHTML: '', onclick: null, value: '' }),
  createElement: () => { const o = { innerHTML: '' }; Object.defineProperty(o, 'textContent', { set(v) { o.innerHTML = text(v); } }); return o; },
  querySelector: (sel) => {
    const m = (els.stage?.innerHTML || '').match(/name="nextDefault" value="([^"]*)" checked/);
    return m ? { value: m[1] } : null;
  },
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
globalThis.fetch = async (path, opts) => {
  posted.push({ path, body: JSON.parse(opts.body) });
  const res = path === '/machines/remove/propose' ? propose : path === '/machines/remove' ? { error: 'stopped by the test' } : state;
  return { ok: true, json: async () => res, text: async () => '' };
};
const tick = () => new Promise(r => setTimeout(r, 50));
vm.runInThisContext(script);
(async () => {
  await tick();
  const listed = els.stage.innerHTML;
  const buttons = els['[data-remove]'] || {};
  buttons[machine].onclick();
  await tick();
  const shown = els.stage.innerHTML;
  if (els.nextOn) els.nextOn.onclick();
  await tick();
  for (const b of ['plain', 'held']) if (els[b] && els.stage.innerHTML.includes('id="' + b + '"')) { els[b].onclick(); break; }
  await tick();
  process.stdout.write(JSON.stringify({ listed, shown, offered: Object.keys(buttons), posted }), () => process.exit(0));
})();
`

// removalPage is what the machines page listed, what the removal page showed first and what it
// posted.
type removalPage struct {
	choosePage
	Listed string `json:"listed"`
}

// removal is the body the page posted to make the removal.
func (p removalPage) removal(t *testing.T) removeRequest {
	t.Helper()
	for _, x := range p.Posted {
		if x.Path == "/machines/remove" {
			var req removeRequest
			if err := json.Unmarshal(x.Body, &req); err != nil {
				t.Fatal(err)
			}
			return req
		}
	}
	t.Fatalf("the page posted no removal: %+v", p.Posted)
	return removeRequest{}
}

// removeOnPage runs the machines page of m under node with the proposal propose and has it remove
// machine, and gives what it showed first and posted.
func removeOnPage(t *testing.T, m *machine, propose removeProposeResponse, machine string) removalPage {
	t.Helper()
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed, so the identity page's script cannot run here")
	}
	m.use(t)
	raw, _ := json.Marshal(m.d.identityState())
	prop, _ := json.Marshal(propose)
	dir := t.TempDir()
	page, stateFile, proposeFile, runner := filepath.Join(dir, "identity.html"), filepath.Join(dir, "state.json"),
		filepath.Join(dir, "propose.json"), filepath.Join(dir, "run.cjs")
	for f, body := range map[string]string{page: identityPageSrc, stateFile: string(raw), proposeFile: string(prop), runner: removePageRunner} {
		if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out, err := exec.Command(node, runner, page, stateFile, proposeFile, machine).Output()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	var got removalPage
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("%v in %s", err, out)
	}
	got.Shown = strings.Join(strings.Fields(got.Shown), " ")
	got.Listed = strings.Join(strings.Fields(got.Listed), " ")
	return got
}

// A machine added after a removal of the default settles on the same default as the machine that
// made it, though it holds a designation of the removed machine that the other does not hold yet:
// one the removed machine signed before it learned of its removal, which reached the new machine
// from a machine that took it from the removed one. The notice's counter is the one the passkey
// signed, so a designation of the removed machine that arrives late neither raises it nor lets it
// outrank the designation the user made after the removal (D-443, the user's first machine is
// their default machine until the user designates another).
func TestAMachineAddedAfterARemovalSettlesOnTheSameDefault(t *testing.T) {
	a, b, p := twoPasskeyMachines(t)
	c := newMachine(t)
	addMachine(t, a, c, "spare")
	keepAddresses(t, a, b, c)
	exchangeOn(t, b)
	exchangeOn(t, c)
	user, laptop, desk, spare := a.d.id.User, a.d.id.PeerID, b.d.id.PeerID, c.d.id.PeerID
	if b.d.members.defaultMachine(user) != laptop {
		t.Fatal("the laptop is not the default, so this test shows nothing")
	}
	// The laptop, not yet knowing it is removed, designates itself one above what it has seen.
	late := SignListChange(a.d.id.private, user, entryDefault, `"`+laptop+`"`, a.d.members.listCounter(user, entryDefault)+1)

	if _, res := removeDefaultOn(t, b, p, laptop, removeHeld, desk); res.Status != "removed" {
		t.Fatalf("the desk's removal of the laptop was answered %+v", res)
	}
	b.d.background.Wait()
	if err := b.d.members.designateDefault(b.d.id, spare); err != nil {
		t.Fatal(err)
	}
	if def := b.d.members.defaultMachine(user); def != spare {
		t.Fatalf("after the user chose the spare the desk finds the default %s", PeerName(def))
	}

	added := testMembership(t)
	kinds, bodies := recordOrder(t, b)
	for i, k := range kinds {
		if _, _, err := added.PutIdentityRecord(k, user, []byte(bodies[i])); err != nil {
			t.Fatal(err)
		}
	}
	raw, _ := json.Marshal(late)
	if _, _, err := added.PutIdentityRecord(RecordList, user, raw); err != nil {
		t.Fatal(err)
	}
	if def := added.defaultMachine(user); def != spare {
		t.Errorf("the machine added after the removal settles on %s, not the spare the user chose", PeerName(def))
	}
}
