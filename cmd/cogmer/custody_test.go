package main

import (
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// testCustody is the passkey key's word that the machine whose key is machine runs on a computer
// user controls, signed by that machine as well.
func testCustody(t testing.TB, key *softPasskey, user string, machine ed25519.PrivateKey) *MachineCustody {
	t.Helper()
	return testCustodyNamed(t, key, user, machine, "machine")
}

// testCustodyNamed is testCustody for a machine named name.
func testCustodyNamed(t testing.TB, key *softPasskey, user string, machine ed25519.PrivateKey, name string) *MachineCustody {
	t.Helper()
	c := signedTestCustody(t, key, NewCustody(user, PeerIDFromPublic(machine.Public().(ed25519.PublicKey)), name, 1, CustodyControlled), machine)
	return &c
}

// signedTestCustody is c with key's assertion over its hash and the signature of machine, the key
// it names.
func signedTestCustody(t testing.TB, key *softPasskey, c MachineCustody, machine ed25519.PrivateKey) MachineCustody {
	t.Helper()
	h := c.Hash()
	a := key.assert(t, h[:])
	c.Assertion = &a
	return c.SignedBy(machine)
}

// A passkey user's machine counts for a live act only with a custody record its user's
// passkey signed for that machine key; one signed by another user's passkey or for another
// machine is refused, and a cloud task needs none (D-373, the user's passkey attests where
// each of their machines runs).
func TestAPasskeyUsersMachineCountsOnlyWithItsCustodyRecord(t *testing.T) {
	now := time.Now()
	u := &hostedUser{p: newPasskeyUser(t, "custody-user"), t: t}
	other := newPasskeyUser(t, "someone-else")
	machine, second := stateKeyFrom("custody-user/machine"), stateKeyFrom("custody-user/second")
	m := testMembership(t)
	bare := Chain{Stamp: testStamp(t, u.id())}
	if _, err := m.checkLiveChain(u.id(), machine.id, bare, now); err == nil {
		t.Fatal("a machine with no custody record was accepted")
	}
	good := bare
	good.Custody = testCustody(t, u.p.key, u.id(), machine.priv)
	link, err := m.checkLiveChain(u.id(), machine.id, good, now)
	if err != nil {
		t.Fatalf("a machine with its custody record was refused: %v", err)
	}
	if link.Custody == nil || link.Custody.Text(link.User) != "a computer the user controls" {
		t.Errorf("the link carries custody %+v", link.Custody)
	}
	for name, c := range map[string]*MachineCustody{
		"signed by another user's passkey": testCustody(t, other.key, u.id(), machine.priv),
		"for another machine":              testCustody(t, u.p.key, u.id(), second.priv),
	} {
		bad := bare
		bad.Custody = c
		if _, err := m.checkLiveChain(u.id(), machine.id, bad, now); err == nil {
			t.Errorf("a custody record %s was accepted", name)
		}
	}
	for _, where := range []string{"held", "", "Controlled", "cloud"} {
		if NewCustody(u.id(), machine.id, "laptop", 1, where).checkShape() == nil {
			t.Errorf("a custody record saying %q was accepted", where)
		}
	}
}

// A user made on the identity page signs that the machine runs on a computer they control, and a hosted machine's answer is always hosted (D-373, the user's passkey attests where each of their machines runs).
func TestMakingAUserSignsWhereTheMachineRunsAndAHostedMachineSaysItIsHosted(t *testing.T) {
	m := newMachine(t)
	p := newSoftPasskey(t)
	makePasskeyUser(t, m, p)
	c := m.d.id.Chain.Custody
	if c == nil || c.Where != CustodyControlled || c.Machine != m.d.id.PeerID {
		t.Fatalf("the new user's machine carries custody %+v", c)
	}
	hosted := &Daemon{id: &Identity{}, pageStatic: x25519FromEd25519(m.d.id.private)}
	if where := hosted.custodyAnswer(); where != CustodyHosted {
		t.Errorf("a hosted machine's answer is %q, not %q", where, CustodyHosted)
	}
	if where := m.d.custodyAnswer(); where != CustodyControlled {
		t.Errorf("a machine that is not hosted answers %q, not %q", where, CustodyControlled)
	}
}

// A machine of a passkey user that carries no custody record, as after it was given a new key,
// says so on its page, and the passkey's signature over where it runs joins its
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
	m.local(t, "/identity/custody", struct{}{}, &page)
	if page.Status != "sign" {
		t.Fatalf("the page was not sent to sign where the machine runs: %+v", page)
	}
	var done identityResult
	m.localSign(t, p, page.Credential, page, &done)
	if done.Status != "attested" || m.d.identityState().NeedsCustody {
		t.Fatalf("the custody record was not taken: %+v", done)
	}
	if c := m.d.id.Chain.Custody; c == nil || c.Text(m.d.id.User) != "a computer the user controls" {
		t.Errorf("the machine carries custody %+v", c)
	}
}

// A colleague's machine whose custody record says it is hosted is what the pairing page and an
// enclave's newcomer notice show, with the colleague's domain, and one on a computer the
// colleague controls is not (D-373).
func TestAColleaguesHostedMachineIsShownWithTheirDomain(t *testing.T) {
	u := &hostedUser{p: newPasskeyUser(t, "colleague"), t: t}
	laptop, box := stateKeyFrom("colleague/laptop"), stateKeyFrom("colleague/build-box")
	m := testMembership(t)
	held := signedTestCustody(t, u.p.key, NewCustody(u.id(), box.id, "build-box", 1, CustodyHosted), box.priv)
	for _, c := range []Chain{
		{Custody: testCustody(t, u.p.key, u.id(), laptop.priv)},
		{Custody: &held},
	} {
		if err := m.StoreChain(c); err != nil {
			t.Fatal(err)
		}
	}
	_, domain, _ := splitUserID(u.id())
	got := m.HostedMachines(u.id())
	if len(got) != 1 || got[0].Machine != "build-box" || got[0].Domain != domain {
		t.Errorf("the colleague's hosted machines are %+v, not build-box hosted by %s", got, domain)
	}
}

// A custody record counts only with the signature of the machine key it names over the record's
// hash, beside the passkey's, so that a page whose script the user answers can make a record that
// counts only for a key it holds (D-445, a machine's certificate is the custody record its user's
// passkey signs).
func TestACustodyRecordCountsOnlyWithItsMachinesOwnSignature(t *testing.T) {
	u := &hostedUser{p: newPasskeyUser(t, "cosign-user"), t: t}
	machine, other := stateKeyFrom("cosign-user/machine"), stateKeyFrom("cosign-user/other")
	m := testMembership(t)
	signed := testCustody(t, u.p.key, u.id(), machine.priv)
	if err := signed.VerifyFor(u.id(), machine.id); err != nil {
		t.Fatalf("a record the passkey and its machine signed was refused: %v", err)
	}
	bare := *signed
	bare.Signature = ""
	byOther := signed.SignedBy(other.priv)
	for name, c := range map[string]MachineCustody{"with no machine's signature": bare, "signed by another key": byOther} {
		if err := c.VerifyFor(u.id(), machine.id); err == nil {
			t.Errorf("a record %s verified", name)
		}
		chain := Chain{Stamp: testStamp(t, u.id()), Custody: &c}
		if _, err := m.checkLiveChain(u.id(), machine.id, chain, time.Now()); err == nil {
			t.Errorf("a chain whose custody record is %s passed a live act", name)
		}
	}
	// The passkey's word alone is what a rename prepared on another machine's page is before that
	// machine signs, and it is never a record that counts.
	if err := bare.verifyPasskey(u.id(), machine.id); err != nil {
		t.Errorf("the passkey's assertion alone does not check: %v", err)
	}
}

// identityOnDisk is the identity file in m's state directory, as a restart would read it.
func identityOnDisk(t *testing.T, m *machine) Identity {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(m.d.homeDirectory(), "identity.json"))
	if err != nil {
		t.Fatal(err)
	}
	var id Identity
	if err := json.Unmarshal(raw, &id); err != nil {
		t.Fatal(err)
	}
	return id
}

// Every custody record a machine builds takes the next serial of the counter in identity.json,
// which is written before the machine signs, so that no serial is given twice whatever room
// databases are lost (D-445, a machine's certificate is the custody record its user's passkey signs).
func TestAMachineRecordsEachCustodySerialBeforeItSigns(t *testing.T) {
	m := newMachine(t)
	p := newSoftPasskey(t)
	makePasskeyUser(t, m, p)
	first := m.d.id.Chain.Custody
	if first == nil || first.Serial != 1 || identityOnDisk(t, m).CustodySerial != 1 {
		t.Fatalf("the first run's custody record is %+v with the counter at %d", first, identityOnDisk(t, m).CustodySerial)
	}
	var page passkeyPage
	m.local(t, "/identity/custody", struct{}{}, &page)
	rec, ok := page.Record.(map[string]any)
	if page.Status != "sign" || !ok || rec["serial"] != float64(2) || rec["signature"] == "" {
		t.Fatalf("the page was sent %+v", page)
	}
	if got := identityOnDisk(t, m).CustodySerial; got != 2 {
		t.Fatalf("the counter on disk is %d once the machine signed serial 2", got)
	}
	// The page that asks again is given the next serial, and the abandoned one is never given again.
	m.local(t, "/identity/custody", struct{}{}, &page)
	if rec, _ := page.Record.(map[string]any); rec["serial"] != float64(3) {
		t.Fatalf("the second request was given %+v", page.Record)
	}
	var done identityResult
	m.localSign(t, p, page.Credential, page, &done)
	if c := m.d.id.Chain.Custody; done.Status != "attested" || c.Serial != 3 || c.VerifyFor(m.d.id.User, m.d.id.PeerID) != nil {
		t.Fatalf("the record was not taken: %+v %+v", done, c)
	}
}

// A machine signs a custody record it is handed only when its serial is its counter's next: a
// lower serial is answered with the next, and a higher one refused, so that no page sets a serial
// the machine has not reached (D-445, a machine's certificate is the custody record its user's
// passkey signs; D-224, a conflict between identity records goes to the higher serial).
func TestAMachineSignsAHandedCustodyRecordOnlyAtItsNextSerial(t *testing.T) {
	m := newMachine(t)
	p := newSoftPasskey(t)
	user := makePasskeyUser(t, m, p)
	handed := func(serial uint64) MachineCustody {
		c := NewCustody(user, m.d.id.PeerID, "studio", serial, CustodyControlled)
		h := c.Hash()
		a := p.assert(t, h[:])
		c.Assertion = &a
		return c
	}
	var e errCustodySerial
	if _, err := m.d.signHandedCustody(m.d.id.User, handed(1)); !errors.As(err, &e) || e.next != 2 {
		t.Errorf("a serial the machine gave was answered %v", err)
	}
	if _, err := m.d.signHandedCustody(m.d.id.User, handed(9)); !errors.As(err, &e) || e.got <= e.next {
		t.Errorf("a serial above the next was answered %v", err)
	}
	if m.d.id.CustodySerial != 1 {
		t.Fatalf("a refused record moved the counter to %d", m.d.id.CustodySerial)
	}
	c, err := m.d.signHandedCustody(m.d.id.User, handed(2))
	if err != nil || c.VerifyFor(user, m.d.id.PeerID) != nil || identityOnDisk(t, m).CustodySerial != 2 {
		t.Fatalf("the next serial was not signed: %v", err)
	}
	// The same record handed again, as a hosted machine's page that tries its join again hands it, is
	// signed again, and another record with that serial is not.
	if again, err := m.d.signHandedCustody(m.d.id.User, handed(2)); err != nil || again.Signature != c.Signature {
		t.Errorf("the record handed again was not signed again: %v", err)
	}
	other := handed(2)
	other.Name = "other"
	h := other.Hash()
	a := p.assert(t, h[:])
	other.Assertion = &a
	if _, err := m.d.signHandedCustody(m.d.id.User, other); err == nil {
		t.Error("a second record with a serial the machine gave was signed")
	}
}

// Renaming a machine has the passkey sign a new custody record with the machine's next serial,
// which the renamed machine signs and takes, and its turns carry the new name; a machine whose
// counter has moved on answers with its next serial, and the page is sent to sign again with it
// (D-445, a machine's certificate is the custody record its user's passkey signs).
func TestRenamingAMachineIsANewCustodyRecordThePasskeyAndTheMachineSign(t *testing.T) {
	a, b, p := twoPasskeyMachines(t)
	a.d.exchangeSelfLists()

	var page passkeyPage
	a.local(t, "/machines/rename", renameRequest{Machine: a.d.id.PeerID, Name: "workbench"}, &page)
	if page.Status != "sign" {
		t.Fatalf("renaming this machine did not go to the signing page: %+v", page)
	}
	var done identityResult
	a.localSign(t, p, page.Credential, page, &done)
	if done.Status != "renamed" || a.d.id.Chain.Custody.Name != "workbench" || a.d.id.MachineID != "workbench" {
		t.Fatalf("this machine was not renamed: %+v %+v", done, a.d.id.Chain.Custody)
	}

	// The second machine gives a serial of its own meanwhile, so the record the page prepared for it
	// carries one it has given.
	held, _ := a.d.members.custodyOf(a.d.id.User, b.d.id.PeerID)
	if _, err := b.d.takeCustodySerial(); err != nil {
		t.Fatal(err)
	}
	a.local(t, "/machines/rename", renameRequest{Machine: b.d.id.PeerID, Name: "studio"}, &page)
	if rec, _ := page.Record.(map[string]any); page.Status != "sign" || rec["serial"] != float64(held.Serial+1) {
		t.Fatalf("renaming the other machine was sent %+v", page)
	}
	var again passkeyPage
	a.local(t, "/identity/passkey/signed", signedBy(t, p, page.Credential, page), &again)
	if rec, _ := again.Record.(map[string]any); again.Status != "sign" || rec["serial"] != float64(held.Serial+2) {
		t.Fatalf("the machine that had given the serial did not send the page to sign again with its next: %+v", again)
	}
	a.localSign(t, p, again.Credential, again, &done)
	if done.Status != "renamed" {
		t.Fatalf("the other machine was not renamed: %+v", done)
	}
	if c := b.d.id.Chain.Custody; c == nil || c.Name != "studio" || c.Serial != held.Serial+2 || b.d.id.MachineID != "studio" {
		t.Fatalf("the renamed machine carries %+v", b.d.id.Chain.Custody)
	}
	names := map[string]string{}
	for _, v := range a.d.machineViews() {
		names[v.Machine] = v.Name
	}
	if names[a.d.id.PeerID] != "workbench" || names[b.d.id.PeerID] != "studio" {
		t.Errorf("the first machine lists the machines as %v", names)
	}
}

// A custody record signed with its user left empty, as a machine added with the passkey alone is,
// counts for the user whose passkey signed it and for no other, the chain naming that user beside
// the record, and a chain that names its user twice or names another is refused (D-373, the user's
// passkey attests where each of their machines runs; D-330, a record the passkey signs is a WebAuthn
// assertion over the hash of its fields, its scheme among them).
func TestACustodyRecordThatNamesNoUserCountsForThePasskeyThatSignedIt(t *testing.T) {
	p, other := newSoftPasskey(t), newSoftPasskey(t)
	m := stateKeyFrom("empty-user/desk")
	c := signedTestCustody(t, p, NewCustody("", m.id, "desk", 1, CustodyControlled), m.priv)
	if err := c.VerifyFor(p.ID(t), m.id); err != nil {
		t.Fatalf("the record was refused for the user whose passkey signed it: %v", err)
	}
	if err := c.VerifyFor(other.ID(t), m.id); err == nil {
		t.Fatal("the record counted for a user whose passkey did not sign it")
	}
	chain := Chain{}.withCustody(p.ID(t), c)
	if chain.UserID() != p.ID(t) {
		t.Fatalf("the chain speaks for %q", chain.UserID())
	}
	if _, err := chain.Verify(p.ID(t), m.id); err != nil {
		t.Fatalf("the chain that names the user beside the record was refused: %v", err)
	}
	if _, err := chain.Verify(other.ID(t), m.id); err == nil {
		t.Fatal("the chain verified for another user")
	}
	named := signedTestCustody(t, p, NewCustody(p.ID(t), m.id, "desk", 2, CustodyControlled), m.priv)
	twice := Chain{Custody: &named, User: p.ID(t)}
	if _, err := twice.Verify(p.ID(t), m.id); err == nil {
		t.Fatal("a chain that names its user beside a record that names one verified")
	}
	if (Chain{}).withCustody(p.ID(t), named).User != "" {
		t.Fatal("a chain names a user beside a record that names one")
	}
	s := Resolve(p.ID(t), RecordSet{Custody: []MachineCustody{c}})
	if !s.Current(m.id) {
		t.Fatalf("the record did not count among the user's records: %+v", s.Discarded)
	}
}
