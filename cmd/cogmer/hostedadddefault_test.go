package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The account service's add page shows a box that makes a new hosted machine the user's default
// when their default is not hosted, and the new machine records the box's state in the user's lists
// once it has joined (D-439, a user with an identity gets a hosted machine through the account
// service, whose add page offers it as the default; D-443, the user's first machine is their default
// machine until the user designates another).

// addHostedWithBox has a new hosted machine join the identity of a passkey user whose first machine
// is laptop, sending the box as the page does, and returns the laptop and the hosted machine.
func addHostedWithBox(t *testing.T, box *bool) (laptop, hosted *machine) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	op := newTestOperator(t)
	laptop, p := newMachine(t), newSoftPasskey(t)
	makePasskeyUser(t, laptop, p)
	hosted = newMachine(t)
	if err := os.MkdirAll(hosted.d.homeDirectory(), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hosted.d.claimPath(), []byte(claimTokenHash("the right token")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h := &hostedMachine{d: hosted.d, socket: serveHostedSocket(t, hosted.d)}
	reachOnly(t, map[string]string{laptop.d.id.PeerID: laptop.addr})
	hosted.use(t)
	status, body := h.claimed(t, ctx, "the right token", newPageKey(t)).postJSON("/identity/passkey/join",
		hostedJoinRequest{Custody: hostedCustody(t, p, hosted.d.id.PeerID, CustodyHosted), User: p.ID(t),
			Credential: "Y3JlZA", Machines: []string{laptop.d.id.PeerID}, Default: box})
	if status != "200" || !hosted.d.id.HasUser() {
		t.Fatalf("the hosted machine did not join: %s %s", status, body)
	}
	hosted.d.background.Wait()
	// Every receiver refuses the new machine until its operator has certified it (D-412, a machine
	// whose custody record says it is hosted is judged with its operator's certificates), which the
	// operator does once it has joined.
	pub, err := PublicFromPeerID(hosted.d.id.PeerID)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(Hosting{Operator: op.cert, Machine: CertifyHosted(op.key.priv, testDomain, p.ID(t), pub, "k3x9q."+testDomain)})
	if err := os.WriteFile(filepath.Join(hosted.d.homeDirectory(), hostingFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	hosted.d.reloadHosting(true)
	exchangeOn(t, hosted)
	exchangeOn(t, laptop)
	return laptop, hosted
}

func TestAHostedMachineAddedWithTheBoxTickedBecomesTheDefault(t *testing.T) {
	ticked := true
	laptop, hosted := addHostedWithBox(t, &ticked)
	user, key := hosted.d.id.User, hosted.d.id.PeerID
	var made bool
	for _, c := range designations(t, hosted.d.members, user) {
		made = made || (c.Signer == key && c.Counter == 2 && c.designee() == key)
	}
	if !made {
		t.Errorf("the hosted machine signed no designation of itself one above the first run's: %+v", designations(t, hosted.d.members, user))
	}
	for name, m := range map[string]*machine{"the hosted machine": hosted, "the laptop": laptop} {
		if def := m.d.members.defaultMachine(user); def != key {
			t.Errorf("%s finds the default %s, not the hosted machine", name, PeerName(def))
		}
		if m.d.members.lists(user).declined[key] {
			t.Errorf("%s holds the hosted machine as declined", name)
		}
	}
}

func TestAHostedMachineAddedWithTheBoxUntickedIsNeverProposedAsTheDefaultButCanBeChosen(t *testing.T) {
	unticked := false
	laptop, hosted := addHostedWithBox(t, &unticked)
	user, key := hosted.d.id.User, hosted.d.id.PeerID
	for name, m := range map[string]*machine{"the hosted machine": hosted, "the laptop": laptop} {
		if !m.d.members.lists(user).declined[key] {
			t.Errorf("%s does not hold the user's declining of the hosted machine", name)
		}
		if def := m.d.members.defaultMachine(user); def != laptop.d.id.PeerID {
			t.Errorf("%s finds the default %s, not the laptop", name, PeerName(def))
		}
	}
	got := chooseOnPage(t, laptop, key)
	if !strings.Contains(strings.Join(got.Offered, ","), key) {
		t.Fatalf("the machines page does not offer the declined hosted machine as the default: %v", got.Offered)
	}
	designationFrom(t, laptop, got)
	laptop.d.background.Wait()
	if def := laptop.d.members.defaultMachine(user); def != key {
		t.Errorf("after the user chose it the default is %s, not the hosted machine", PeerName(def))
	}
}

func TestAHostedMachineAddedWithNoBoxRecordsNoChoice(t *testing.T) {
	laptop, hosted := addHostedWithBox(t, nil)
	user, key := hosted.d.id.User, hosted.d.id.PeerID
	for _, c := range designations(t, hosted.d.members, user) {
		if c.Signer == key {
			t.Errorf("the hosted machine signed a designation: %+v", c)
		}
	}
	for name, m := range map[string]*machine{"the hosted machine": hosted, "the laptop": laptop} {
		if _, ok := m.d.members.UserLists(user)[entryDeclinedDefault+key]; ok {
			t.Errorf("%s holds a declining of the hosted machine", name)
		}
		if def := m.d.members.defaultMachine(user); def != laptop.d.id.PeerID {
			t.Errorf("%s finds the default %s, not the laptop", name, PeerName(def))
		}
	}
}

// defaultBoxRunner runs the part of the hosted page's script that reads the address the account
// service sent the browser to, from joinFrom to the line that reads the kept claim, with the address
// given, and prints the join the page keeps to post and the address it leaves in the bar.
const defaultBoxRunner = `const fs = require('fs'), vm = require('vm');
const [script, hash] = process.argv.slice(2);
const src = fs.readFileSync(script, 'utf8');
const from = src.indexOf('function joinFrom(p)'), to = src.indexOf('let claiming = claimKept.get();');
if (from < 0 || to < from) throw new Error('the page no longer reads the claim where this test expects');
let kept = null, bar = null;
const ctx = {
  params: new URLSearchParams(hash),
  claimKept: { set(v) { kept = v; } },
  returnPage: () => undefined,
  history: { replaceState(_s, _t, url) { bar = url; } },
  location: { pathname: '/' },
  atob, TextDecoder, Uint8Array, JSON,
};
vm.runInNewContext(src.slice(from, to), ctx);
process.stdout.write(JSON.stringify({ join: kept && kept.join, bar }));
`

// The hosted page sends the add page's box, default=1 or default=0 in the address the account
// service sends the browser to, with the join, sends nothing for it when the address carries none,
// and clears it from the address with the claim's other parameters (D-439, a user with an identity
// gets a hosted machine through the account service, whose add page offers it as the default).
func TestTheHostedPagePassesTheDefaultBoxToTheJoinAndClearsItInNode(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node on PATH")
	}
	src := string(mustRead(t, "../../web/hosted/hosted.js"))
	if !strings.Contains(src, "claimStep('/identity/passkey/join', claiming.join)") {
		t.Fatal("the page no longer posts the kept join to /identity/passkey/join, so this test shows nothing")
	}
	dir := t.TempDir()
	script, runner := filepath.Join(dir, "hosted.js"), filepath.Join(dir, "run.cjs")
	for f, body := range map[string]string{script: src, runner: defaultBoxRunner} {
		if err := os.WriteFile(f, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	custody := base64.RawURLEncoding.EncodeToString([]byte(`{"where":"hosted"}`))
	yes, no := true, false
	for _, c := range []struct {
		param string
		want  *bool
	}{{"&default=1", &yes}, {"&default=0", &no}, {"", nil}} {
		out, err := exec.Command(node, runner, script, "claim=tok&custody="+custody+"&user=u&machines=m"+c.param+"&r=room").Output()
		if err != nil {
			t.Fatalf("node: %v\n%s", err, out)
		}
		var got struct {
			Join json.RawMessage `json:"join"`
			Bar  string          `json:"bar"`
		}
		if err := json.Unmarshal(out, &got); err != nil {
			t.Fatalf("%v in %s", err, out)
		}
		var join hostedJoinRequest
		if err := json.Unmarshal(got.Join, &join); err != nil {
			t.Fatalf("the page keeps the join %s, which the machine does not read: %v", got.Join, err)
		}
		switch {
		case c.want == nil && join.Default != nil:
			t.Errorf("with no box the page sends default %v", *join.Default)
		case c.want != nil && (join.Default == nil || *join.Default != *c.want):
			t.Errorf("with %q the page sends the join %s", c.param, got.Join)
		}
		if got.Bar != "/#r=room" {
			t.Errorf("with %q the page leaves the address %q", c.param, got.Bar)
		}
	}
}
