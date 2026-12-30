package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A machine whose custody record says it is hosted is judged with its operator's certificates, so
// its chain leaving them out neither escapes a revocation nor an ended period, and a pair the
// receiver kept from an earlier chain is judged in its place, while a machine whose record says its
// user controls the computer needs none (D-357, a hosted machine is marked by a certificate from
// its operator's key; D-358, the root signs a numbered list of revoked operator keys; D-412, a
// machine whose custody record says it is hosted is judged with its operator's certificates).
func TestAHostedMachineThatLeavesOutItsOperatorsCertificatesIsStillJudgedByThem(t *testing.T) {
	now := time.Now()
	f := newHostedFixture(t, now.Add(-time.Hour), now.Add(time.Hour))
	m := testMembership(t)
	bare := f.chain
	bare.Hosting = nil
	if _, err := m.checkLiveChain(f.user.id(), f.machine.id, bare, now); err == nil {
		t.Error("a hosted machine passed a live act with no operator certificates and none kept")
	}
	controlled := bare
	cust := signedTestCustody(t, f.user.p.key, NewCustody(f.user.id(), f.machine.id, "machine", 1, CustodyControlled), f.machine.priv)
	controlled.Custody = &cust
	if _, err := m.checkLiveChain(f.user.id(), f.machine.id, controlled, now); err != nil {
		t.Errorf("a machine whose passkey says its user controls the computer needs an operator's certificates: %v", err)
	}
	if _, err := m.checkLiveChain(f.user.id(), f.machine.id, f.chain, now); err != nil {
		t.Fatalf("the full chain is refused: %v", err)
	}
	if err := m.StoreChain(f.chain); err != nil {
		t.Fatal(err)
	}
	if _, err := m.checkLiveChain(f.user.id(), f.machine.id, bare, now); err != nil {
		t.Errorf("the chain without the pair is refused though the pair kept here counts: %v", err)
	}
	if took, err := m.HoldRevocations(signRevocations(t, f.root, 2, f.opKey.id)); err != nil || !took {
		t.Fatal(took, err)
	}
	if _, err := m.checkLiveChain(f.user.id(), f.machine.id, bare, now); err == nil {
		t.Error("a revoked operator's machine passed a live act by leaving out its certificates")
	}

	g := newHostedFixture(t, now.Add(-2*time.Hour), now.Add(-time.Hour))
	m2 := testMembership(t)
	if err := m2.StoreChain(g.chain); err != nil {
		t.Fatal(err)
	}
	bare = g.chain
	bare.Hosting = nil
	if _, err := m2.checkLiveChain(g.user.id(), g.machine.id, bare, now); err == nil {
		t.Error("a machine whose operator's certificate ended passed a live act by leaving out its certificates")
	}
}

// A first-run record covers a record only in the slot of that record's kind, so its assertion
// verifies no removal, and nothing named in another kind's slot.
func TestAFirstRunRecordCoversARecordOnlyInItsOwnSlot(t *testing.T) {
	u := newPasskeyUser(t, "fr")
	id := u.id(t)
	firstRunOver := func(custody, task [32]byte) *Assertion {
		fr := FirstRun{Scheme: firstRunScheme, Custody: HashString(custody), Task: HashString(task)}
		fh := fr.Hash()
		a := u.key.assert(t, fh[:])
		a.FirstRun = &fr
		return &a
	}
	rem, err := NewRemoval(id, stateKeyFrom("fr/machine").id, true)
	if err != nil {
		t.Fatal(err)
	}
	rem.Assertion = firstRunOver(rem.Hash(), rem.Hash())
	if err := rem.Verify(); err == nil {
		t.Error("a removal verified under a first-run record")
	}
	// A custody record named only in the task's slot, and a task's certificate named only in the
	// custody slot, are covered by neither.
	machine, taskKey := stateKeyFrom("fr/first"), stateKeyFrom("fr/task")
	cust := NewCustody(id, machine.id, "first", 1, CustodyControlled).SignedBy(machine.priv)
	task := CloudTask{Scheme: cloudTaskScheme, Session: taskKey.id, Expires: time.Now().Add(time.Hour).UTC().Format(time.RFC3339)}
	cust.Assertion = firstRunOver(task.Hash(), cust.Hash())
	if err := cust.VerifyFor(id, machine.id); err == nil {
		t.Error("a custody record named in the task's slot verified")
	}
	task.Assertion = firstRunOver(task.Hash(), cust.Hash())
	if err := task.VerifyFor(id, taskKey.id); err == nil {
		t.Error("a task's certificate named in the custody slot verified")
	}
	// Each in its own slot verifies.
	a := firstRunOver(cust.Hash(), task.Hash())
	cust.Assertion, task.Assertion = a, a
	if err := cust.VerifyFor(id, machine.id); err != nil {
		t.Errorf("a custody record in its own slot is refused: %v", err)
	}
	if err := task.VerifyFor(id, taskKey.id); err != nil {
		t.Errorf("a task's certificate in its own slot is refused: %v", err)
	}
}

// A user whose identity was made from a recovery phrase is refused in the general release for a
// reply to an invitation link and an offer, and a machine of theirs is refused a connection though this
// machine knows the user (D-372, a state directory from a release before passkey identities is
// never run by the general release).
func TestAPhraseIdentityIsRefusedForAConnectionALinkReplyAndAnOffer(t *testing.T) {
	m := testMembership(t)
	trust := pinTrust{knows: func(string) bool { return true }, live: func(string, string, Chain) error { return nil }}
	u := newPhraseTestUser(t)
	pub, priv, _ := ed25519.GenerateKey(nil)
	c := u.chainFor(priv, "m")
	if _, err := m.checkLiveChain(u.id, PeerIDFromPublic(pub), c, time.Now()); err == nil {
		t.Error("a phrase identity's machine, which no passkey certifies, passed a live act")
	}
	if err := refuseColleagueWithoutPasskey(u.id); err == nil {
		t.Error("a phrase identity may reply to an invitation link or make an offer")
	}
	if err := pinChain(trust, "", PeerIDFromPublic(pub), c); err == nil {
		t.Error("a phrase identity's machine may connect")
	}
	p := newTestUser(t)
	ppub, ppriv, _ := ed25519.GenerateKey(nil)
	if err := refuseColleagueWithoutPasskey(p.id); err != nil {
		t.Errorf("a passkey user is refused: %v", err)
	}
	if err := pinChain(trust, "", PeerIDFromPublic(ppub), p.chainFor(ppriv, "m")); err != nil {
		t.Errorf("a passkey user's machine is refused a connection: %v", err)
	}
}

// A cloud task's certificate counts at a receiver for no more than the three days its user's
// machines renew it for, whatever expiry it names (D-386, a cloud task is certified by one passkey assertion).
func TestALiveActRefusesATaskWhoseCertificateEndsTooFarAhead(t *testing.T) {
	now := time.Now()
	ok := ChainLink{Kind: KindTask, Expires: now.Add(taskCertTTL).UTC().Format(time.RFC3339)}
	if err := ok.LiveAt(now); err != nil {
		t.Errorf("a task certificate of the usual life is refused: %v", err)
	}
	far := ChainLink{Kind: KindTask, Expires: now.Add(30 * 24 * time.Hour).UTC().Format(time.RFC3339)}
	if err := far.LiveAt(now); err == nil || !strings.Contains(err.Error(), "ends") {
		t.Errorf("a task certificate ending in 30 days passed: %v", err)
	}
}

// An event of a passkey user's machine counts only with a custody record of that machine, carried
// in its chain or kept here, and is left on offer until one arrives (D-373, the user's passkey
// attests where each of their machines runs).
func TestAnEventOfAMachineWithNoCustodyRecordDoesNotCount(t *testing.T) {
	m := testMembership(t)
	u := newPasskeyTestUser(t, "ev")
	pub, priv, _ := ed25519.GenerateKey(nil)
	c := u.chainFor(priv, "m")
	bare := c
	bare.Custody = nil
	if _, err := m.UserState(u.id, &bare).CheckEvent(bare, PeerIDFromPublic(pub)); !errors.Is(err, errNotCounting) {
		t.Errorf("an event of a machine with no custody record counted: %v", err)
	}
	if err := m.StoreChain(c); err != nil {
		t.Fatal(err)
	}
	if _, err := m.UserState(u.id, &bare).CheckEvent(bare, PeerIDFromPublic(pub)); err != nil {
		t.Errorf("an event of a machine whose custody record is kept here does not count: %v", err)
	}
}

// newStampKeyCert is the test root's certificate of key, counting for a year.
func newStampKeyCert(t testing.TB, key stateKey) StampKeyCert {
	t.Helper()
	now := time.Now()
	c := StampKeyCert{Scheme: stampKeyCertScheme, Root: testRoot().rootID(t), Key: key.id,
		NotBefore: certTime(now.Add(-time.Hour)), NotAfter: certTime(now.Add(365 * 24 * time.Hour))}
	h := c.Hash()
	a := testRoot().assert(t, h[:])
	c.Assertion = &a
	return c
}

// A stamp under a key the root's list names counts for nothing, a stamp from the next key
// replaces it, and the user counts again (D-370, a passkey user counts only with a stamp from
// cogmer's stamp service; D-414, the root withdraws a stamp key by naming it in its revocation
// list).
func TestAStampUnderAWithdrawnKeyCountsForNothingUntilTheUserIsStampedAgain(t *testing.T) {
	m := testMembership(t)
	u := newPasskeyTestUser(t, "st")
	pub, priv, _ := ed25519.GenerateKey(nil)
	c := u.chainFor(priv, "m")
	if _, err := m.checkLiveChain(u.id, PeerIDFromPublic(pub), c, time.Now()); err != nil {
		t.Fatalf("a stamped user is refused: %v", err)
	}
	if err := m.StoreChain(c); err != nil {
		t.Fatal(err)
	}
	if took, err := m.HoldRevocations(signRevocations(t, testRoot(), 1, testStampKey.id)); err != nil || !took {
		t.Fatal(took, err)
	}
	if _, err := m.checkLiveChain(u.id, PeerIDFromPublic(pub), c, time.Now()); err == nil {
		t.Error("a user stamped only under a withdrawn key passed a live act")
	}
	// A chain that carries the withdrawn stamp is still kept, as an event's chain is, without it.
	if err := m.StoreChain(c); err != nil {
		t.Errorf("a chain carrying a withdrawn stamp was not kept: %v", err)
	}
	next := stateKeyFrom("stamp key 2")
	_, domain, _ := splitUserID(u.id)
	s := SignStamp(next.priv, newStampKeyCert(t, next), domain, stampUserHash(u.id))
	c.Stamp = &s
	if _, err := m.checkLiveChain(u.id, PeerIDFromPublic(pub), c, time.Now()); err != nil {
		t.Errorf("a user stamped again under the next key is refused: %v", err)
	}
	if err := m.StoreChain(c); err != nil {
		t.Fatal(err)
	}
	if held, ok := m.Stamp(u.id); !ok || held.KeyCert.Key != next.id {
		t.Errorf("the new stamp did not replace the withdrawn one: %v %v", ok, held.KeyCert.Key)
	}
}

// A user of a domain whose operator the root has revoked counts again with a stamp from the next
// key, since a receiver checks no certificate of the user's domain and a stamp given again is the
// next key's stamp of the same domain and hash (D-414, the root withdraws a stamp key by naming it
// in its revocation list; D-370, a passkey user counts only with a stamp from cogmer's stamp
// service, which stamps again a user it stamped before whatever the domain's certificate says).
func TestAUserOfARevokedOperatorCountsAgainWithAStampFromTheNextKey(t *testing.T) {
	m := testMembership(t)
	u := newPasskeyTestUser(t, "lapsed")
	pub, priv, _ := ed25519.GenerateKey(nil)
	c := u.chainFor(priv, "m")
	operator := stateKeyFrom("operator/test")
	if took, err := m.HoldRevocations(signRevocations(t, testRoot(), 1, testStampKey.id, operator.id)); err != nil || !took {
		t.Fatal(took, err)
	}
	if _, err := m.checkLiveChain(u.id, PeerIDFromPublic(pub), c, time.Now()); err == nil {
		t.Fatal("a user stamped only under a withdrawn key passed a live act")
	}
	next := stateKeyFrom("stamp key 2")
	_, domain, _ := splitUserID(u.id)
	s := SignStamp(next.priv, newStampKeyCert(t, next), domain, stampUserHash(u.id))
	c.Stamp = &s
	if _, err := m.checkLiveChain(u.id, PeerIDFromPublic(pub), c, time.Now()); err != nil {
		t.Errorf("a user of a revoked operator stamped again under the next key is refused: %v", err)
	}
}

// A machine whose own stamp's key the root withdrew asks the stamp service for a new stamp and
// carries it in its chain.
func TestAMachineWhoseStampKeyIsWithdrawnIsStampedAgain(t *testing.T) {
	m := newMachine(t)
	user := makePasskeyUser(t, m, newSoftPasskey(t))
	if m.d.id.Chain.Stamp == nil || m.d.id.Chain.Stamp.KeyCert.Key != testStampKey.id {
		t.Fatalf("the new user was not stamped by the test stamp key: %+v", m.d.id.Chain.Stamp)
	}
	next := stateKeyFrom("stamp key 2")
	cert := newStampKeyCert(t, next)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req stampRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(SignStamp(next.priv, cert, req.Domain, req.UserHash))
	}))
	t.Cleanup(srv.Close)
	stampAt(t, srv.URL)
	m.d.renewWithdrawnStamp(context.Background())
	if m.d.id.Chain.Stamp.KeyCert.Key != testStampKey.id {
		t.Fatal("a machine whose stamp counts asked for another")
	}
	if took, err := m.d.members.HoldRevocations(signRevocations(t, testRoot(), 1, testStampKey.id)); err != nil || !took {
		t.Fatal(took, err)
	}
	m.d.renewWithdrawnStamp(context.Background())
	if s := m.d.id.Chain.Stamp; s == nil || s.KeyCert.Key != next.id || s.VerifyFor(user) != nil {
		t.Errorf("the machine was not stamped again under the next key: %+v", s)
	}
}

// The list held is verified each time it is read, so a list a root key the program no longer
// carries signed revokes nothing and holds no newer list back, and a list whose version is more
// than maxRevocationsStep above the one held is refused, so that no slip or stolen root key can
// issue a list no later one outranks (D-358, the root signs a numbered list of revoked keys).
func TestTheRevocationListHeldIsVerifiedOnReadAndMovesInBoundedSteps(t *testing.T) {
	oldRoot, newRoot := newSoftRoot(t), newSoftRoot(t)
	withRoots(t, oldRoot)
	m := testMembership(t)
	victim := stateKeyFrom("victim operator").id
	if took, err := m.HoldRevocations(signRevocations(t, oldRoot, maxRevocationsStep+1, victim)); err == nil || took {
		t.Errorf("a list %d versions above none held was taken: %v", maxRevocationsStep+1, err)
	}
	if took, err := m.HoldRevocations(signRevocations(t, oldRoot, 5, victim)); err != nil || !took {
		t.Fatal(took, err)
	}
	if took, err := m.HoldRevocations(signRevocations(t, oldRoot, 5+maxRevocationsStep+1)); err == nil || took {
		t.Errorf("a list more than %d versions above the one held was taken: %v", maxRevocationsStep, err)
	}
	withRoots(t, newRoot)
	if l, ok := m.Revocations(); ok && l.Revokes(victim) {
		t.Error("a list signed by a root key the program no longer carries still revokes")
	}
	if took, err := m.HoldRevocations(signRevocations(t, newRoot, 2)); err != nil || !took {
		t.Errorf("the new root's list was held back by one that no longer verifies: %v %v", took, err)
	}
}

// clientDataCases are client data and whether the daemon and the signing page both read them,
// which they do only for an object with each member's name once, compared exactly.
var clientDataCases = [][2]any{
	{`{"type":"webauthn.get","challenge":"a","origin":"https://x","crossOrigin":false}`, true},
	{`{"type":"webauthn.get","challenge":"a","origin":"https://x","origin":"https://y"}`, false},
	{`{"type":"a\"b","x":{"type":1,"type":2}}`, true},
	{`{"TYPE":"x","type":"y"}`, true},
	{`{"a":"\\","a":1}`, false},
	{`[1]`, false},
	{`{"type":"webauthn.get"} {}`, false},
}

// Client data is read with member names compared exactly and none twice, so a member in another
// case or a second member of one name cannot make the daemon read another origin or type than a
// browser wrote (D-330, a record the passkey signs is a WebAuthn assertion over the hash of its
// fields).
func TestClientDataIsReadWithExactNamesAndNoNameTwice(t *testing.T) {
	for _, c := range clientDataCases {
		_, err := parseClientData([]byte(c[0].(string)))
		if (err == nil) != c[1].(bool) {
			t.Errorf("client data %s read: %v, want %v", c[0], err == nil, c[1])
		}
	}
	p := newSoftPasskey(t)
	id := p.ID(t)
	var h [32]byte
	h[0] = 7
	p.clientData = func(ch string) string {
		return `{"type":"webauthn.create","challenge":"AAAA","origin":"https://evil.example","crossOrigin":true,"TYPE":"webauthn.get","Challenge":"` + ch + `","ORIGIN":"` + p.origin + `","CROSSORIGIN":false,"topOrigin":null}`
	}
	a := p.assert(t, h[:])
	if err := a.VerifyBy(id, h); err == nil {
		t.Error("client data whose members in another case name the signing page verified")
	}
}

// An operator certificate for a public suffix, under which unrelated parties register names of
// their own, is refused (D-356, the root certifies an operator's domain and key for a period).
func TestAnOperatorCertificateForAPublicSuffixIsRefused(t *testing.T) {
	root := newSoftRoot(t)
	withRoots(t, root)
	now := time.Now()
	for _, d := range []string{"co.uk", "github.io", "com.au"} {
		if err := signOperator(t, root, d, stateKeyFrom("op"), now, now.Add(time.Hour)).Verify(); err == nil {
			t.Errorf("an operator certificate for the public suffix %s verified", d)
		}
	}
	for _, d := range []string{"cogmer.ai", "example.co.uk", testDomain} {
		if err := signOperator(t, root, d, stateKeyFrom("op"), now, now.Add(time.Hour)).Verify(); err != nil {
			t.Errorf("an operator certificate for %s is refused: %v", d, err)
		}
	}
}

// A user's passkey counts for a record only when it signed at https://sign.<domain>, so a page
// served at the domain itself, or at any other name under it, gets no assertion a receiver counts,
// whatever record its script chooses (D-411, a passkey's assertion counts only when made at
// sign.<domain>).
func TestAPasskeyAssertionCountsOnlyWhenMadeAtTheSigningOrigin(t *testing.T) {
	p := newSoftPasskey(t)
	id := p.ID(t)
	var h [32]byte
	h[0] = 9
	for origin, want := range map[string]bool{
		"https://sign." + testDomain:  true,
		"https://" + testDomain:       false,
		"https://k3x9." + testDomain:  false,
		"https://start." + testDomain: false,
		"http://sign." + testDomain:   false,
	} {
		p.origin = origin
		a := p.assert(t, h[:])
		if err := a.VerifyBy(id, h); (err == nil) != want {
			t.Errorf("an assertion made at %s verified: %v, want %v", origin, err == nil, want)
		}
	}
}

// No machine invites a colleague who is not a passkey user into a room, by a guest-list change or
// by an offer (D-372, a state directory from a release before passkey identities is never run by
// the general release).
func TestNoMachineInvitesAColleagueWhoIsNotAPasskeyUser(t *testing.T) {
	a := newMachine(t)
	makePasskeyUser(t, a, newSoftPasskey(t))
	phrase := newPhraseTestUser(t).id
	room, err := a.d.foundRoom(false, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	// An invitation completes only once the user's passkey approves it (D-478, an act that changes who
	// may read a room or whom the user knows completes only on the user's passkey or a colleague's own
	// act), and even then not for a key that is no passkey user's.
	if err := a.d.members.Allow(phrase, "Phrase"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.d.carryOut(actRequest{Act: actInvite, RoomID: room.RoomID, Peer: phrase}, nil, ActApproval{}); err == nil || !strings.Contains(err.Error(), "not a passkey user") {
		t.Errorf("an approved invitation of a key that is no passkey user's was answered %v", err)
	}
	var offered sendOfferResponse
	a.local(t, "/offer/send", sendOfferRequest{Peer: phrase, RoomID: "room"}, &offered)
	if !strings.Contains(offered.Error, "not a passkey user") {
		t.Errorf("an offer to a key that is no passkey user's was answered %+v", offered)
	}
}
