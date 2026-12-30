package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// designations is every designation of the default that m holds, signed by any key.
func designations(t *testing.T, m *Membership, user string) []ListChange {
	t.Helper()
	_, changes, err := m.IdentityRecords(user)
	if err != nil {
		t.Fatal(err)
	}
	var out []ListChange
	for _, c := range changes {
		if c.Entry == entryDefault {
			out = append(out, c)
		}
	}
	return out
}

// The first run records the first machine as the user's default with counter 1, which every
// designation the user later makes outranks by counting up from it (D-443, the user's first machine
// is their default machine until the user designates another).
func TestTheFirstMachineDesignatesItselfTheDefaultWithCounterOne(t *testing.T) {
	a := newMachine(t)
	user := makePasskeyUser(t, a, newSoftPasskey(t))
	ds := designations(t, a.d.members, user)
	if len(ds) != 1 || ds[0].Counter != 1 || ds[0].Signer != a.d.id.PeerID || ds[0].designee() != a.d.id.PeerID {
		t.Fatalf("the first run recorded the designations %+v, not one of this machine with counter 1", ds)
	}
	if got := a.d.members.defaultMachine(user); got != a.d.id.PeerID {
		t.Fatalf("the default is %q, not the first machine", got)
	}
	// A machine added while the first answers takes the designation with the user's records and
	// designates nothing of its own.
	b := newMachine(t)
	addMachine(t, a, b, "desk")
	if got := b.d.members.defaultMachine(user); got != a.d.id.PeerID {
		t.Errorf("the added machine finds the default %q, not the first machine", got)
	}
	if ds := designations(t, b.d.members, user); len(ds) != 1 {
		t.Errorf("the added machine holds the designations %+v", ds)
	}
}

// A machine that holds no designation takes itself as the default with counter 0, and any
// designation recorded at a first run, on the machines page or on the page that adds a hosted
// machine, whose counter is at least 1, outranks it (D-443, the user's first machine is their default machine until the user designates another).
func TestAMachineHoldingNoDesignationTakesItselfAtCounterZeroWhichAnyRecordedDesignationOutranks(t *testing.T) {
	u := newTestUser(t)
	here, other := u.machine(t, "laptop"), u.machine(t, "desk")
	m := listsMachine(t, here, other)
	if got := m.defaultMachine(u.id); got != "" {
		t.Fatalf("setup: the user has the default %q", got)
	}
	if err := m.settleDefault(here); err != nil {
		t.Fatal(err)
	}
	ds := designations(t, m, u.id)
	if len(ds) != 1 || ds[0].Counter != 0 || ds[0].Signer != here.PeerID || ds[0].designee() != here.PeerID {
		t.Fatalf("the machine recorded %+v, not a designation of itself with counter 0", ds)
	}
	if got := m.defaultMachine(u.id); got != here.PeerID {
		t.Fatalf("the default is %q, not the machine that took itself", got)
	}
	if err := m.settleDefault(here); err != nil || len(designations(t, m, u.id)) != 1 {
		t.Fatalf("settling again wrote another designation: %v", err)
	}

	putChange(t, m, other, entryDefault, other.PeerID, 1)
	if got := m.defaultMachine(u.id); got != other.PeerID {
		t.Fatalf("the default is %q, not the recorded designation's machine", got)
	}
	if err := m.settleDefault(here); err != nil {
		t.Fatal(err)
	}
	if got := m.defaultMachine(u.id); got != other.PeerID || len(designations(t, m, u.id)) != 2 {
		t.Errorf("after settling, the default is %q with designations %+v", got, designations(t, m, u.id))
	}
}

// Two of the user's machines designating defaults before either hears of the other's write the
// same counter, and every machine settles on the designation with the lower hash once it holds
// both (D-228, a user's colleagues, verifications, labels and rooms belong to the user and are copied between the user's machines).
func TestTwoDesignationsMadeAtOnceSettleOnTheLowerHashEverywhere(t *testing.T) {
	a, b := twoMachines(t)
	user := a.d.id.User
	if err := a.d.members.designateDefault(a.d.id, b.d.id.PeerID); err != nil {
		t.Fatal(err)
	}
	if err := b.d.members.designateDefault(b.d.id, a.d.id.PeerID); err != nil {
		t.Fatal(err)
	}
	var made []ListChange
	for _, m := range []*machine{a, b} {
		for _, c := range designations(t, m.d.members, user) {
			if c.Counter == 2 {
				made = append(made, c)
			}
		}
	}
	if len(made) != 2 {
		t.Fatalf("the two designations are %+v, not one on each machine with counter 2", made)
	}
	ha, hb := made[0].Hash(), made[1].Hash()
	want := made[0].designee()
	if bytes.Compare(hb[:], ha[:]) < 0 {
		want = made[1].designee()
	}
	for range 2 {
		a.use(t)
		a.d.exchangeSelfLists()
		b.use(t)
		b.d.exchangeSelfLists()
	}
	ga, gb := a.d.members.defaultMachine(user), b.d.members.defaultMachine(user)
	if ga != want || gb != want {
		t.Errorf("the machines settled on %s and %s, not on %s, the lower hash's", PeerName(ga), PeerName(gb), PeerName(want))
	}
}

// A cloud session never takes itself as the default, whether its daemon runs a task's chain or runs
// in a cloud container, and a designation naming a cloud task's key is no default (D-230, a cloud
// task or a cloud session is never a machine of the user's own; D-443, the user's first machine is
// their default machine).
func TestACloudSessionNeverTakesItselfTheDefault(t *testing.T) {
	u := newTestUser(t)
	here := u.machine(t, "laptop")
	m := listsMachine(t, here)
	task := u.machine(t, "task")
	task.Chain = &Chain{Task: &CloudTask{}, User: u.id}
	if err := m.settleDefault(task); err != nil {
		t.Fatal(err)
	}
	if ds := designations(t, m, u.id); len(ds) != 0 {
		t.Fatalf("a task's daemon recorded %+v", ds)
	}
	t.Setenv("CLAUDE_CODE_REMOTE", "true")
	if err := m.settleDefault(here); err != nil {
		t.Fatal(err)
	}
	if ds := designations(t, m, u.id); len(ds) != 0 {
		t.Fatalf("a daemon in a cloud container recorded %+v", ds)
	}
	t.Setenv("CLAUDE_CODE_REMOTE", "")
	putChange(t, m, here, entryDefault, testMachine(t).PeerID, 5)
	if got := m.defaultMachine(u.id); got != "" {
		t.Errorf("a designation of a key no custody record certifies is the default %q", got)
	}
}

// A counter of 0 comes only from a change that skipped the rule that a counter is one more than
// the highest seen, except in a machine's designation of itself as the default (D-443, the user's first machine is their default machine until the user designates another).
func TestAListChangeWithCounterZeroIsRefusedForAnyEntryButASelfDesignation(t *testing.T) {
	k := testIDKeys(t)
	self, _ := json.Marshal(k.machine.id)
	other, _ := json.Marshal(k.other.id)
	for name, c := range map[string]ListChange{
		"a label":                     SignListChange(k.machine.priv, k.master.id, entryColleague+k.other.id+":"+fieldLabel, `"Ana"`, 0),
		"a designation of another":    SignListChange(k.machine.priv, k.master.id, entryDefault, string(other), 0),
		"a declined default":          SignListChange(k.machine.priv, k.master.id, entryDeclinedDefault+k.machine.id, "true", 0),
		"a designation of no machine": SignListChange(k.machine.priv, k.master.id, entryDefault, `"`+PeerName(k.machine.id)+`"`, 0),
	} {
		if err := c.VerifyBy(k.machine.pub); err == nil || !strings.Contains(err.Error(), "counter 0") {
			t.Errorf("%s with counter 0: got %v", name, err)
		}
	}
	if err := SignListChange(k.machine.priv, k.master.id, entryDefault, string(self), 0).VerifyBy(k.machine.pub); err != nil {
		t.Errorf("a designation of its own signer with counter 0 was refused: %v", err)
	}
}

// A designation naming a machine the user removed never wins, even over one with a lower counter
// naming a machine that counts, so that a stale designation leaves the user's default where the
// user's other designations put it (D-443, the user's first machine is their default machine until the user designates another).
func TestADesignationNamingARemovedMachineIsNotTheDefault(t *testing.T) {
	u := newTestUser(t)
	here, other, old := u.machine(t, "laptop"), u.machine(t, "desk"), u.machine(t, "old")
	m := listsMachine(t, here, other, old)
	putChange(t, m, other, entryDefault, other.PeerID, 1)
	putChange(t, m, other, entryDefault, old.PeerID, 2)
	if got := m.defaultMachine(u.id); got != old.PeerID {
		t.Fatalf("setup: the default is %q, not the machine designated last", got)
	}
	putRemoval(t, m, u.remove(t, old.PeerID))
	if got := m.defaultMachine(u.id); got != other.PeerID {
		t.Errorf("with the designated machine removed the default is %q, not the machine designated before it", got)
	}
}

// The default signs again under its own key a designation of itself that another machine made, at
// the same counter, so that the designation outlives the removal of the machine that made it, whose
// changes no longer count (D-443, the user's first machine is their default machine until the user designates another).
func TestTheDefaultRewritesItsDesignationSoItOutlivesTheMachineThatMadeIt(t *testing.T) {
	u := newTestUser(t)
	here, other := u.machine(t, "laptop"), u.machine(t, "desk")
	m := listsMachine(t, here, other)
	putChange(t, m, other, entryDefault, other.PeerID, 1)
	putChange(t, m, other, entryDefault, here.PeerID, 2)
	if err := m.settleDefault(here); err != nil {
		t.Fatal(err)
	}
	var own []ListChange
	for _, c := range designations(t, m, u.id) {
		if c.Signer == here.PeerID {
			own = append(own, c)
		}
	}
	if len(own) != 1 || own[0].Counter != 2 || own[0].designee() != here.PeerID {
		t.Fatalf("the default signed %+v, not its designation again at counter 2", own)
	}
	if err := m.settleDefault(here); err != nil || len(designations(t, m, u.id)) != 3 {
		t.Fatalf("settling again wrote another designation: %v", err)
	}
	putRemoval(t, m, u.remove(t, other.PeerID))
	if got := m.defaultMachine(u.id); got != here.PeerID {
		t.Errorf("with the machine that made the designation removed, the default is %q", got)
	}
}

// machinesPageRunner runs the identity page's script under node, opened at its machines, with a
// daemon whose state is the file given, and prints what the page shows.
const machinesPageRunner = `const fs = require('fs'), vm = require('vm');
const [page, stateFile] = process.argv.slice(2);
const html = fs.readFileSync(page, 'utf8');
const script = html.slice(html.indexOf('<script>') + 8, html.lastIndexOf('</script>'));
const state = JSON.parse(fs.readFileSync(stateFile, 'utf8'));
const els = {};
const text = (s) => String(s).replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
globalThis.document = {
  getElementById: (id) => (els[id] ??= { id, innerHTML: '', onclick: null, value: '' }),
  createElement: () => { const o = { innerHTML: '' }; Object.defineProperty(o, 'textContent', { set(v) { o.innerHTML = text(v); } }); return o; },
  querySelectorAll: () => [],
};
globalThis.location = { hash: '#machines', pathname: '/identity', origin: 'http://127.0.0.1:4782' };
globalThis.history = { replaceState() {} };
globalThis.fetch = async () => ({ ok: true, json: async () => state, text: async () => '' });
vm.runInThisContext(script);
setTimeout(() => process.stdout.write(els.stage.innerHTML, () => process.exit(0)), 50);
`

// The machines page marks the user's default machine, and no other (D-443, the user's first machine is their default machine until the user designates another).
func TestTheMachinesPageShowsTheDefault(t *testing.T) {
	a, _ := twoMachines(t)
	a.use(t)
	views := a.d.machineViews()
	for _, v := range views {
		if v.Default != (v.Machine == a.d.id.PeerID) {
			t.Fatalf("the machines page's machines are %+v, with only the first machine the default", views)
		}
	}
	if len(views) != 2 {
		t.Fatalf("the page lists %+v", views)
	}
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed, so the identity page's script cannot run here")
	}
	st := a.d.identityState()
	raw, _ := json.Marshal(st)
	dir := t.TempDir()
	page, stateFile, runner := filepath.Join(dir, "identity.html"), filepath.Join(dir, "state.json"), filepath.Join(dir, "run.cjs")
	for f, body := range map[string]string{page: identityPageSrc, stateFile: string(raw), runner: machinesPageRunner} {
		if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out, err := exec.Command(node, runner, page, stateFile).Output()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	shown := strings.Join(strings.Fields(string(out)), " ")
	nameA, nameB := "laptop", "desk"
	if !strings.Contains(shown, "<b>"+nameA+"</b> <span class=\"hint\">default machine</span>") {
		t.Errorf("the page does not mark %s the default:\n%s", nameA, shown)
	}
	if strings.Count(shown, "default machine") != 1 || !strings.Contains(shown, "<b>"+nameB+"</b></td>") {
		t.Errorf("the page marks more than the default:\n%s", shown)
	}
}
