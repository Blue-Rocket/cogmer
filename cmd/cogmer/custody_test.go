package main

import (
	"strings"
	"testing"
	"time"
)

// testCustody is the passkey key's word that machine runs on a computer user controls.
func testCustody(t testing.TB, key *softPasskey, user, machine string) *MachineCustody {
	t.Helper()
	c := NewCustody(user, machine, CustodyControlled, "")
	h := c.Hash()
	a := key.assert(t, h[:])
	c.Assertion = &a
	return &c
}

// A passkey user's machine counts for a live act only with a custody record its user's
// passkey signed for that machine key; one signed by another user's passkey or for another
// machine is refused, and a cloud key needs none (D-373, the user's passkey attests where
// each of their machines runs).
func TestAPasskeyUsersMachineCountsOnlyWithItsCustodyRecord(t *testing.T) {
	now := time.Now()
	u := &hostedUser{p: newPasskeyUser(t, "custody-user"), t: t}
	other := newPasskeyUser(t, "someone-else")
	machine, second := stateKeyFrom("custody-user/machine"), stateKeyFrom("custody-user/second")
	m := testMembership(t)
	bare := Chain{Shared: u.share(1), Machine: u.certify(1, machine, KindMachine, "laptop", 1), Stamp: testStamp(t, u.id())}
	if _, err := m.checkLiveChain(u.id(), machine.id, bare, now); err == nil || !strings.Contains(err.Error(), "of where it runs") {
		t.Fatalf("a machine with no custody record was accepted, or refused for another reason: %v", err)
	}
	good := bare
	good.Custody = testCustody(t, u.p.key, u.id(), machine.id)
	link, err := m.checkLiveChain(u.id(), machine.id, good, now)
	if err != nil {
		t.Fatalf("a machine with its custody record was refused: %v", err)
	}
	if link.Custody == nil || link.Custody.Text() != "a computer the user controls" {
		t.Errorf("the link carries custody %+v", link.Custody)
	}
	for name, c := range map[string]*MachineCustody{
		"signed by another user's passkey": testCustody(t, other.key, u.id(), machine.id),
		"for another machine":              testCustody(t, u.p.key, u.id(), second.id),
	} {
		bad := bare
		bad.Custody = c
		if _, err := m.checkLiveChain(u.id(), machine.id, bad, now); err == nil {
			t.Errorf("a custody record %s was accepted", name)
		}
	}
	held := NewCustody(u.id(), machine.id, CustodyHeld, "")
	if held.checkShape() == nil {
		t.Error("a computer someone holds was accepted without who holds it")
	}
	if NewCustody(u.id(), machine.id, CustodyHeld, "acme\x07").checkShape() == nil {
		t.Error("a holder with a control character was accepted")
	}
}

// A user made on the identity page signs, after the first certificate, where the machine
// runs, and a hosted machine's answer is the computer its operator holds, named by the
// operator's domain, whatever the page sends (D-373).
func TestMakingAUserSignsWhereTheMachineRunsAndAHostedMachineIsHeldByItsOperator(t *testing.T) {
	m := newMachine(t)
	p := newSoftPasskey(t)
	makePasskeyUser(t, m, p)
	c := m.d.id.Chain.Custody
	if c == nil || c.Where != CustodyControlled || c.Machine != m.d.id.PeerID {
		t.Fatalf("the new user's machine carries custody %+v", c)
	}
	hosted := &Daemon{id: &Identity{}, pageStatic: x25519FromEd25519(m.d.id.private)}
	if where, holder, _ := hosted.custodyAnswer(CustodyControlled, ""); where != CustodyHeld || holder != hosted.domain() {
		t.Errorf("a hosted machine's answer is %q by %q, not held by its operator's domain %q", where, holder, hosted.domain())
	}
	if where, holder, _ := m.d.custodyAnswer(CustodyHeld, "  Acme Corp "); where != CustodyHeld || holder != "Acme Corp" {
		t.Errorf("a machine's answer held by Acme Corp is %q by %q", where, holder)
	}
}

// A machine of a passkey user that carries no custody record, as after it was added from
// another, says so on its page, and the passkey's signature over where it runs joins its
// chain (D-373).
func TestAMachineWithNoCustodyRecordSignsOneFromItsPage(t *testing.T) {
	m := newMachine(t)
	p := newSoftPasskey(t)
	makePasskeyUser(t, m, p)
	next := *m.d.id
	chain := *next.Chain
	chain.Custody = nil
	next.Chain = &chain
	m.d.id = &next
	if !m.d.identityState().NeedsCustody {
		t.Fatal("the page does not ask a machine with no custody record where it runs")
	}
	var page passkeyPage
	m.local(t, "/identity/custody", createRequest{Custody: CustodyHeld, Holder: "my employer"}, &page)
	if page.Status != "sign" {
		t.Fatalf("the page was not sent to sign where the machine runs: %+v", page)
	}
	var done identityResult
	m.localSign(t, p, page.Credential, page, &done)
	if done.Status != "attested" || m.d.identityState().NeedsCustody {
		t.Fatalf("the custody record was not taken: %+v", done)
	}
	if c := m.d.id.Chain.Custody; c == nil || c.Text() != "a computer held by my employer" {
		t.Errorf("the machine carries custody %+v", c)
	}
}

// A colleague's machine whose custody record says it runs on a computer someone else holds is
// what the view and the pairing page show, with who holds it, and one on a computer the
// colleague controls is not (D-373).
func TestAColleaguesMachineHeldBySomeoneElseIsShownWithWhoHoldsIt(t *testing.T) {
	u := &hostedUser{p: newPasskeyUser(t, "colleague"), t: t}
	laptop, box := stateKeyFrom("colleague/laptop"), stateKeyFrom("colleague/build-box")
	m := testMembership(t)
	held := NewCustody(u.id(), box.id, CustodyHeld, "AWS")
	h := held.Hash()
	a := u.p.key.assert(t, h[:])
	held.Assertion = &a
	for _, c := range []Chain{
		{Shared: u.share(1), Machine: u.certify(1, laptop, KindMachine, "laptop", 1), Custody: testCustody(t, u.p.key, u.id(), laptop.id)},
		{Shared: u.share(1), Machine: u.certify(1, box, KindMachine, "build-box", 2), Custody: &held},
	} {
		if err := m.StoreChain(c); err != nil {
			t.Fatal(err)
		}
	}
	got := m.HeldElsewhere(u.id())
	if len(got) != 1 || got[0].Machine != "build-box" || got[0].Holder != "AWS" {
		t.Errorf("the colleague's machines held elsewhere are %+v, not build-box held by AWS", got)
	}
}

// A passkey user's cloud key counts only with a record of the cloud kind that their passkey
// signed, and a machine never with one (D-379, a passkey user's cloud key counts only with a
// record their passkey signs): a cloud key the shared key alone certified, as an operator that
// holds the shared key could make, is refused by the user's own machine.
func TestAPasskeyUsersCloudKeyCountsOnlyWithTheRecordTheirPasskeySigned(t *testing.T) {
	a := newMachine(t)
	p := newSoftPasskey(t)
	user := makePasskeyUser(t, a, p)
	cloud := stateKeyFrom("cloud").id
	cases := []struct {
		kind, where string
		ok          bool
	}{
		{KindCloud, CustodyCloud, true}, {KindCloud, "", false}, {KindCloud, CustodyControlled, false},
		{KindMachine, CustodyCloud, false}, {KindMachine, CustodyControlled, true},
	}
	for _, c := range cases {
		link := ChainLink{User: user, Machine: cloud, Kind: c.kind}
		if c.where != "" {
			cust := NewCustody(user, cloud, c.where, "")
			link.Custody = &cust
		}
		if err := checkCustody(user, link); (err == nil) != c.ok {
			t.Errorf("a %s key with a record of %q: %v", c.kind, c.where, err)
		}
	}

	signed := addCloudEnvSigned(t, a, p, "web")
	if s, err := parseCloudValue(signed); err != nil || s.custody == nil || s.custody.Where != CustodyCloud {
		t.Fatalf("the value the page shows carries no record of the cloud kind: %+v %v", s, err)
	}
	unsigned, _, err := a.d.addCloud("made by the shared key alone")
	if err != nil {
		t.Fatal(err)
	}
	c := newCloudMachine(t, unsigned)
	roundUntilRefused(c)
	if v := c.d.cloudListsView(); v == nil || !v.Refused {
		t.Fatalf("a cloud key with no record of the passkey's took the user's lists: %+v", v)
	}
}
