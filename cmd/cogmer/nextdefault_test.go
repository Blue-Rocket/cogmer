package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The page that removes the user's default first asks which of the user's other machines becomes
// the default, proposing a hosted machine when the user has one and otherwise the computer that
// last wrote a turn, never one the user declined, and records the choice before it makes the
// removal (D-443, the user's first machine is their default machine until the user designates
// another).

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

// Removing the default from another machine's page with the next default chosen records a
// designation of that machine one above the highest seen, before the removal notice, so that the
// designation reaches the user's other machines no later than the notice, and the default is then
// the chosen machine. A removal of the default that names no next default is refused while another
// machine could be the default.
func TestRemovingTheDefaultRecordsTheChosenNextDefaultBeforeTheNotice(t *testing.T) {
	a, b, p := twoPasskeyMachines(t)
	keepAddresses(t, a, b)
	exchangeOn(t, b)
	b.d.settleDefault()
	if def := b.d.members.defaultMachine(b.d.id.User); def != a.d.id.PeerID {
		t.Fatalf("the desk finds the default %s, not the laptop, so this test shows nothing", PeerName(def))
	}
	got := proposeOn(t, b, a.d.id.PeerID)
	if !got.AsksNextDefault || len(got.NextDefaults) != 1 || got.NextDefaults[0].Machine != b.d.id.PeerID {
		t.Fatalf("the page is not asked for the next default, with the desk its one choice: %+v", got)
	}

	var refused passkeyPage
	b.local(t, "/machines/remove", removeRequest{Machine: a.d.id.PeerID, Answer: removeHeld}, &refused)
	if refused.Error == "" || refused.Status == "sign" {
		t.Fatalf("a removal of the default naming no next default was sent to the signing page: %+v", refused)
	}

	before := b.d.members.listCounter(b.d.id.User, entryDefault)
	var page passkeyPage
	b.local(t, "/machines/remove", removeRequest{Machine: a.d.id.PeerID, Answer: removeHeld, NextDefault: b.d.id.PeerID}, &page)
	if page.Status != "sign" || page.Error != "" {
		t.Fatalf("the page was not sent to the signing page to remove the default: %+v", page)
	}
	var res identityResult
	b.localSign(t, p, page.Credential, page, &res)
	if res.Status != "removed" {
		t.Fatalf("the removal was answered %+v", res)
	}
	b.d.background.Wait()

	kinds, bodies := recordOrder(t, b)
	designated, removed := -1, -1
	for i := range kinds {
		switch kinds[i] {
		case RecordList:
			var c ListChange
			if json.Unmarshal([]byte(bodies[i]), &c) == nil && c.Entry == entryDefault && c.Signer == b.d.id.PeerID &&
				c.Counter == before+1 && c.designee() == b.d.id.PeerID && designated < 0 {
				designated = i
			}
		case RecordRemoval:
			var n Removal
			if json.Unmarshal([]byte(bodies[i]), &n) == nil && n.Machine == a.d.id.PeerID {
				removed = i
			}
		}
	}
	if designated < 0 {
		t.Fatalf("no designation of the desk with counter %d was recorded: %+v", before+1, designations(t, b.d.members, b.d.id.User))
	}
	if removed < 0 || designated > removed {
		t.Errorf("the designation was stored at %d and the removal notice at %d, not the designation first", designated, removed)
	}
	if def := b.d.members.defaultMachine(b.d.id.User); def != b.d.id.PeerID {
		t.Errorf("after the removal the default is %s, not the desk", PeerName(def))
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

// A user removing their last machine that counts is told that they will have no default until they
// add a machine, and the removal is made with no designation recorded.
func TestRemovingTheLastMachineThatCountsLeavesNoDefault(t *testing.T) {
	a, p := newMachine(t), newSoftPasskey(t)
	user := makePasskeyUser(t, a, p)
	if a.d.members.defaultMachine(user) != a.d.id.PeerID {
		t.Fatal("the only machine is not the default, so this test shows nothing")
	}
	got := proposeOn(t, a, a.d.id.PeerID)
	if !got.AsksNextDefault || len(got.NextDefaults) != 0 || got.NextDefault != "" {
		t.Fatalf("the page is not told that no machine could be the next default: %+v", got)
	}
	shown := removeOnPage(t, a, got, a.d.id.PeerID)
	if !strings.Contains(shown.Shown, "you will have no default machine until you add one") {
		t.Errorf("the page does not say the user will have no default:\n%s", shown.Shown)
	}
	before := len(designations(t, a.d.members, user))
	body := shown.removal(t)
	var page passkeyPage
	a.local(t, "/machines/remove", body, &page)
	if page.Status != "sign" || page.Error != "" {
		t.Fatalf("the page was not sent to the signing page to remove the last machine: %+v", page)
	}
	var res identityResult
	a.localSign(t, p, page.Credential, page, &res)
	if res.Status != "removed" {
		t.Fatalf("the removal was answered %+v", res)
	}
	if n := len(designations(t, a.d.members, user)); n != before {
		t.Errorf("the removal recorded %d designations", n-before)
	}
	if def := a.d.members.defaultMachine(user); def != "" {
		t.Errorf("after the last machine's removal the default is %s", PeerName(def))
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
  const buttons = els['[data-remove]'] || {};
  buttons[machine].onclick();
  await tick();
  const shown = els.stage.innerHTML;
  if (els.nextOn) els.nextOn.onclick();
  await tick();
  for (const b of ['plain', 'held']) if (els[b] && els.stage.innerHTML.includes('id="' + b + '"')) { els[b].onclick(); break; }
  await tick();
  process.stdout.write(JSON.stringify({ shown, offered: Object.keys(buttons), posted }), () => process.exit(0));
})();
`

// removalPage is what the removal page showed first and what it posted.
type removalPage struct {
	choosePage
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
	return got
}
