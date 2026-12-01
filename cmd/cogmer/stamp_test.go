package main

import (
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// A passkey user is accepted for a live act only with a stamp: a chain that carries none is
// refused until this machine holds one for the user, one that carries a stamp is accepted and
// leaves it held, and a recovery-phrase user needs none (D-370, a passkey user counts only with
// a stamp from cogmer's stamp service, which stamps only for a domain the root certifies).
func TestAPasskeyUserCountsForALiveActOnlyWithAStamp(t *testing.T) {
	now := time.Now()
	u := &hostedUser{p: newPasskeyUser(t, "stamp-user"), t: t}
	machine := stateKeyFrom("stamp-user/machine")
	bare := Chain{Shared: u.share(1), Machine: u.certify(1, machine, KindMachine, "laptop", 1),
		Custody: testCustody(t, u.p.key, u.id(), machine.id)}
	m := testMembership(t)
	if _, err := m.checkLiveChain(u.id(), machine.id, bare, now); err == nil || !strings.Contains(err.Error(), "no stamp") {
		t.Fatalf("a user with no stamp was accepted, or refused for another reason: %v", err)
	}
	stamped := bare
	stamped.Stamp = testStamp(t, u.id())
	if _, err := m.checkLiveChain(u.id(), machine.id, stamped, now); err != nil {
		t.Fatalf("a stamped user was refused: %v", err)
	}
	if err := m.StoreChain(stamped); err != nil {
		t.Fatal(err)
	}
	if _, err := m.checkLiveChain(u.id(), machine.id, bare, now); err != nil {
		t.Errorf("a user whose stamp this machine holds was refused: %v", err)
	}

	s := newStateUser("phrase-user")
	pm := stateKeyFrom("phrase-user/machine")
	pc := Chain{Shared: s.share(1), Machine: s.certify(1, pm, KindMachine, "desk", 1)}
	if _, err := m.checkLiveChain(s.id(), pm.id, pc, now); err != nil {
		t.Errorf("a recovery-phrase user was refused: %v", err)
	}
}

// A stamp counts only for the domain and the identifier it names, and only from a stamp key a
// root key certified.
func TestAStampCountsOnlyForItsUserFromACertifiedKey(t *testing.T) {
	u := &hostedUser{p: newPasskeyUser(t, "stamp-user"), t: t}
	other := newPasskeyUser(t, "another-user").id(t)
	machine := stateKeyFrom("stamp-user/machine")
	base := Chain{Shared: u.share(1), Machine: u.certify(1, machine, KindMachine, "laptop", 1)}

	uncertified := StampKeyCert{Scheme: stampKeyCertScheme, Root: newSoftRoot(t).rootID(t), Key: testStampKey.id,
		NotBefore: certTime(time.Now().Add(-time.Hour)), NotAfter: certTime(time.Now().Add(time.Hour))}
	h := uncertified.Hash()
	a := newSoftRoot(t).assert(t, h[:])
	uncertified.Assertion = &a

	for name, s := range map[string]UserStamp{
		"another domain":          SignStamp(testStampKey.priv, testStampKeyCert(t), "other.test", stampUserHash(u.id())),
		"another user":            SignStamp(testStampKey.priv, testStampKeyCert(t), testDomain, stampUserHash(other)),
		"a key no root certified": SignStamp(testStampKey.priv, uncertified, testDomain, stampUserHash(u.id())),
		"another key's signature": SignStamp(stateKeyFrom("not the stamp key").priv, testStampKeyCert(t), testDomain, stampUserHash(u.id())),
	} {
		c := base
		c.Stamp = &s
		if _, err := c.Verify(u.id(), machine.id); err == nil {
			t.Errorf("a stamp for %s verified", name)
		}
	}
	good := base
	good.Stamp = testStamp(t, u.id())
	if _, err := good.Verify(u.id(), machine.id); err != nil {
		t.Errorf("the user's own stamp did not verify: %v", err)
	}
}

// A user stamped while their domain was certified keeps using cogmer after the domain's
// certificate ends or its operator is revoked, and only the machine the operator hosts is
// refused (D-370).
func TestAStampedUserOutlivesTheirDomainsCertificateAndLosesOnlyTheHostedMachine(t *testing.T) {
	now := time.Now()
	for _, c := range []struct {
		name       string
		from, till time.Time
		revoke     bool
		refusal    string
	}{
		{"ended", now.Add(-2 * time.Hour), now.Add(-time.Hour), false, "ended"},
		{"revoked", now.Add(-time.Hour), now.Add(time.Hour), true, "revoked"},
	} {
		f := newHostedFixture(t, c.from, c.till)
		m := testMembership(t)
		if c.revoke {
			if took, err := m.HoldRevocations(signRevocations(t, f.root, 1, f.opKey.id)); err != nil || !took {
				t.Fatalf("%s: a list the root signed was not taken: %v", c.name, err)
			}
		}
		laptop := stateKeyFrom("hosted-user/laptop")
		own := Chain{Shared: f.user.share(1), Machine: f.user.certify(1, laptop, KindMachine, "laptop", 2), Stamp: f.chain.Stamp,
			Custody: testCustody(t, f.user.p.key, f.user.id(), laptop.id)}
		if _, err := m.checkLiveChain(f.user.id(), laptop.id, own, now); err != nil {
			t.Errorf("%s: the user's own machine was refused: %v", c.name, err)
		}
		if _, err := m.checkLiveChain(f.user.id(), f.machine.id, f.chain, now); err == nil || !strings.Contains(err.Error(), c.refusal) {
			t.Errorf("%s: the hosted machine was accepted, or refused for another reason: %v", c.name, err)
		}
	}
}

// A machine makes a user only with a stamp: when the stamp service refuses, the page says so
// and no user is made, and a user made with one carries it in the machine's chain.
func TestAUserIsMadeOnlyWithAStampAndItsChainCarriesIt(t *testing.T) {
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "the domain has no current certificate of the root", http.StatusForbidden)
	}))
	t.Cleanup(refusing.Close)
	t.Setenv("COGMER_STAMP_URL", refusing.URL)
	m := newMachine(t)
	p := newSoftPasskey(t)
	var start passkeyPage
	m.local(t, "/identity/passkey/create", createRequest{DisplayName: "Ann", MachineName: "laptop"}, &start)
	spki, err := x509.MarshalPKIXPublicKey(&p.key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	var first passkeyPage
	m.local(t, "/identity/passkey/created", passkeyCreated{Credential: "Y3JlZA", PublicKey: b64Strict.EncodeToString(spki)}, &first)
	if !strings.Contains(first.Error, "stamp service did not stamp") || first.Status == "sign" {
		t.Fatalf("a user the stamp service refused was taken on, or refused for another reason: %+v", first)
	}

	stamps := httptest.NewServer(testStampHandler(t))
	t.Cleanup(stamps.Close)
	t.Setenv("COGMER_STAMP_URL", stamps.URL)
	user := makePasskeyUser(t, m, p)
	if s := m.d.id.Chain.Stamp; s == nil || s.VerifyFor(user) != nil {
		t.Fatalf("the new user's chain carries no stamp of the user: %+v", s)
	}
}
