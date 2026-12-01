package main

import (
	"context"
	"crypto/ed25519"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// signStatement is an operator certificate for domain whose statement is statement.
func signStatement(t *testing.T, root *softPasskey, domain, statement string, from time.Time) OperatorCert {
	t.Helper()
	c := OperatorCert{Scheme: operatorCertScheme, Root: root.rootID(t), Name: "an operator",
		Key: stateKeyFrom("operator/" + domain).id, Domain: domain, NotBefore: certTime(from),
		NotAfter: certTime(from.Add(365 * 24 * time.Hour)), Statement: statement}
	h := c.Hash()
	a := root.assert(t, h[:])
	c.Assertion = &a
	return c
}

// The root signs an operator's statement with the rest of its certificate, so a statement
// changed after signing does not verify, and one with a control character or past its bound
// is refused (D-380).
func TestAnOperatorsStatementIsSignedAndBounded(t *testing.T) {
	root := newSoftRoot(t)
	withRoots(t, root)
	c := signStatement(t, root, testDomain, "Keeps each room's turns for 90 days.", time.Now().Add(-time.Hour))
	if err := c.Verify(); err != nil {
		t.Fatalf("a signed statement does not verify: %v", err)
	}
	changed := c
	changed.Statement = "Departs from nothing."
	if changed.Verify() == nil {
		t.Error("a statement changed after the root signed it verified")
	}
	for name, s := range map[string]string{"a control character": "keeps logs\x07", "too long": strings.Repeat("a", maxStatement+1)} {
		if signStatement(t, root, testDomain, s, time.Now()).Verify() == nil {
			t.Errorf("a statement with %s verified", name)
		}
	}
	if signStatement(t, root, testDomain, "line one\nline two", time.Now()).Verify() != nil {
		t.Error("a statement of two lines was refused")
	}
}

// A colleague's chain carries the certificate of their domain, which a receiver keeps when it
// verifies and is newer than the one held, and shows: the statement for a domain whose
// operator departs from cogmer's commitments, "no disclosure" for a colleague whose chains
// carried none, and nothing for a domain that departs from none or for the viewer's own
// (D-380).
func TestAColleaguesDomainStatementIsKeptFromTheirChainAndShown(t *testing.T) {
	root := newSoftRoot(t)
	withRoots(t, root)
	t.Setenv("COGMER_DOMAIN", "viewer.test")
	viewer := newMachine(t)
	colleague := newPasskeyTestUser(t, "kim")
	pub, _, _ := ed25519.GenerateKey(nil)
	chain := colleague.chainFor(pub, "laptop")

	if got := viewer.d.disclosureOf(colleague.id); got == nil || !got.None || got.Domain != testDomain {
		t.Fatalf("a colleague whose chain carried no certificate is shown %+v", got)
	}

	older := signStatement(t, root, testDomain, "Keeps each room's turns for 90 days.", time.Now().Add(-48*time.Hour))
	newer := signStatement(t, root, testDomain, "Keeps each room's turns for 30 days.", time.Now().Add(-time.Hour))
	chain.Domain = &newer
	if err := viewer.d.members.StoreChain(chain); err != nil {
		t.Fatal(err)
	}
	chain.Domain = &older
	if err := viewer.d.members.StoreChain(chain); err != nil {
		t.Fatal(err)
	}
	if got := viewer.d.disclosureOf(colleague.id); got == nil || got.Statement != newer.Statement {
		t.Fatalf("the colleague is shown %+v, not the newer statement", got)
	}
	t.Setenv("COGMER_DOMAIN", testDomain)
	if got := viewer.d.disclosureOf(colleague.id); got != nil {
		t.Errorf("a colleague of the viewer's own domain is shown %+v", got)
	}
	t.Setenv("COGMER_DOMAIN", "viewer.test")

	other := signStatement(t, root, "acme.test", "Departs.", time.Now())
	chain.Domain = &other
	if err := viewer.d.members.StoreChain(chain); err != nil {
		t.Fatal(err)
	}
	if _, ok := viewer.d.members.DomainCert("acme.test"); ok {
		t.Error("a certificate of another domain than the chain's user's was kept")
	}

	none := signStatement(t, root, testDomain, "", time.Now())
	chain.Domain = &none
	if err := viewer.d.members.StoreChain(chain); err != nil {
		t.Fatal(err)
	}
	if got := viewer.d.disclosureOf(colleague.id); got != nil {
		t.Errorf("a domain whose operator departs from nothing is shown %+v", got)
	}

}

// A user's machine fetches its domain's certificate with the daily revocation list and keeps
// a newer one, which its chain then carries, and keeps an older one never (D-380).
func TestAMachineRefreshesItsDomainsCertificateAndItsChainCarriesIt(t *testing.T) {
	root := newSoftRoot(t)
	withRoots(t, root)
	a, _, _ := twoPasskeyMachines(t)
	_, domain, _ := splitUserID(a.d.id.User)
	served := signStatement(t, root, domain, "Keeps each room's turns for 90 days.", time.Now().Add(time.Hour))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { writeJSON(w, served) }))
	defer srv.Close()
	t.Setenv("COGMER_DOMAIN_CERT_URL", srv.URL)

	if !a.d.refreshDomainCert(context.Background()) {
		t.Fatal("a newer certificate of the domain was not kept")
	}
	a.d.reloadHosting(true)
	if a.d.id.Chain.Domain == nil || a.d.id.Chain.Domain.Statement != served.Statement {
		t.Fatalf("the machine's chain carries %+v, not the certificate it kept", a.d.id.Chain.Domain)
	}
	if a.d.identityState().Statement != served.Statement {
		t.Error("the machine's own page does not show its domain's statement")
	}
	served = signStatement(t, root, domain, "An older statement.", time.Now().Add(-72*time.Hour))
	if a.d.refreshDomainCert(context.Background()) {
		t.Error("an older certificate of the domain was kept")
	}
}
