package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// Software keys stand in for the root's two keys: a softPasskey for the root's site
// signs as the security key does once the signing tool has written the client data,
// and kmsDigestSign signs as the KMS key does (D-361, cogmer's root is an AWS KMS key
// and a security key kept offline, either of which signs).

// rootID is p's key written as a root key is, with no domain, even for a test that makes a
// root key from a user's passkey.
func (p *softPasskey) rootID(t testing.TB) string {
	t.Helper()
	id, _, _ := strings.Cut(p.ID(t), "@")
	return id
}

func newSoftRoot(t testing.TB) *softPasskey {
	t.Helper()
	p := newSoftPasskey(t)
	p.domain, p.rpID, p.origin = "", rootParty.site, rootParty.origin
	return p
}

// withRoots makes the given keys cogmer's root keys for one test, beside the test root.
func withRoots(t *testing.T, roots ...*softPasskey) {
	t.Helper()
	old := rootKeys
	rootKeys = nil
	for _, r := range roots {
		rootKeys = append(rootKeys, r.rootID(t))
	}
	t.Cleanup(func() { rootKeys = old })
}

func certTime(t time.Time) string { return t.UTC().Truncate(time.Second).Format(time.RFC3339) }

func signOperator(t *testing.T, root *softPasskey, domain, name string, key stateKey, from, until time.Time) OperatorCert {
	t.Helper()
	c := OperatorCert{Scheme: operatorCertScheme, Root: root.rootID(t), Name: name,
		Key: key.id, Domain: domain, NotBefore: certTime(from), NotAfter: certTime(until)}
	h := c.Hash()
	a := root.assert(t, h[:])
	c.Assertion = &a
	return c
}

func signRevocations(t *testing.T, root *softPasskey, version uint64, keys ...string) []byte {
	t.Helper()
	sort.Strings(keys)
	l := RevocationList{Scheme: revocationsScheme, Root: root.rootID(t), Version: version,
		Issued: certTime(time.Now()), Revoked: append([]string{}, keys...)}
	h := l.Hash()
	a := root.assert(t, h[:])
	l.Assertion = &a
	raw, err := json.Marshal(l)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// hostedFixture is a passkey user of the test domain with one machine an operator of that
// domain hosts, under a root the test makes the program's.
type hostedFixture struct {
	root    *softPasskey
	opKey   stateKey
	user    *hostedUser
	machine stateKey
	chain   Chain
}

// hostedUser is a passkey user with one shared key, under version 1, shaped as stateUser
// is so that a fixture reads the same.
type hostedUser struct {
	p    *passkeyUser
	t    testing.TB
	cert *SharedKeyCert
}

func (u *hostedUser) id() string { return u.p.id(u.t) }

func (u *hostedUser) share(v uint64) SharedKeyCert {
	if v != 1 {
		u.t.Fatalf("a hostedUser has only version 1, not %d", v)
	}
	if u.cert == nil {
		c := u.p.cert(u.t, "1", nil, nil)
		u.cert = &c
	}
	return *u.cert
}

func (u *hostedUser) certify(v uint64, m stateKey, kind, name string, serial uint64) MachineCert {
	return CertifyMachine(u.p.sharedKey("1").priv, u.id(), v, m.pub, kind, name, serial)
}

func newHostedFixture(t *testing.T, from, until time.Time) *hostedFixture {
	t.Helper()
	f := &hostedFixture{root: newSoftRoot(t), opKey: stateKeyFrom("operator/cogmer"),
		user: &hostedUser{p: newPasskeyUser(t, "hosted-user"), t: t}, machine: stateKeyFrom("hosted-user/machine")}
	withRoots(t, f.root)
	op := signOperator(t, f.root, testDomain, "cogmer", f.opKey, from, until)
	f.chain = Chain{
		Shared:  f.user.share(1),
		Machine: f.user.certify(1, f.machine, KindMachine, "hosted", 1),
		Hosting: &Hosting{Operator: op,
			Machine: CertifyHosted(f.opKey.priv, testDomain, f.user.id(), f.machine.pub, "k3x9q."+testDomain)},
		Stamp: testStamp(t, f.user.id()),
	}
	cust := NewCustody(f.user.id(), f.machine.id, CustodyHeld, testDomain)
	h := cust.Hash()
	a := f.user.p.key.assert(t, h[:])
	cust.Assertion = &a
	f.chain.Custody = &cust
	return f
}

func TestAnOperatorCertificateVerifiesUnderEitherRootKey(t *testing.T) {
	a, b := newSoftRoot(t), newSoftRoot(t)
	withRoots(t, a, b)
	now := time.Now()
	for _, root := range []*softPasskey{a, b} {
		c := signOperator(t, root, "cogmer.ai", "cogmer", stateKeyFrom("op"), now, now.Add(time.Hour))
		if err := c.Verify(); err != nil {
			t.Errorf("a certificate the root key %.16s signed is refused: %v", root.ID(t), err)
		}
	}
}

// kmsDigestSign signs hash as the root's signing tool has the KMS key sign it: the tool
// writes the authenticator data a security key would give for root.cogmer.ai, with the
// user present and verified and a counter of 0, and the client data with the hash as its
// challenge, and KMS signs the SHA-256 of the two (ECDSA_SHA_256, message type DIGEST)
// and returns the signature DER-encoded, as ecdsa.SignASN1 does here.
func kmsDigestSign(t *testing.T, key *ecdsa.PrivateKey, hash [32]byte) Assertion {
	t.Helper()
	site := sha256.Sum256([]byte("root.cogmer.ai"))
	authData := append(append([]byte{}, site[:]...), 0x01|0x04)
	authData = binary.BigEndian.AppendUint32(authData, 0)
	cdj := []byte(`{"type":"webauthn.get","challenge":"` + base64.RawURLEncoding.EncodeToString(hash[:]) + `","origin":"https://root.cogmer.ai"}`)
	cdHash := sha256.Sum256(cdj)
	digest := sha256.Sum256(append(append([]byte{}, authData...), cdHash[:]...))
	der, err := ecdsa.SignASN1(rand.Reader, key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	enc := base64.RawURLEncoding.EncodeToString
	return Assertion{AuthenticatorData: enc(authData), ClientDataJSON: enc(cdj), Signature: enc(der)}
}

// A record the root's KMS key signs through the signing tool verifies with the verifier
// every receiver runs, beside one the security key signs, and a signature from another
// key under the KMS key's name does not.
func TestARecordTheKMSKeySignsVerifiesAsTheRoots(t *testing.T) {
	kms, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	kmsID, err := P256IDFromPublic(&kms.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	backup := newSoftRoot(t)
	old := rootKeys
	rootKeys = []string{kmsID, backup.ID(t)}
	t.Cleanup(func() { rootKeys = old })
	now := time.Now()

	c := OperatorCert{Scheme: operatorCertScheme, Root: kmsID, Name: "cogmer",
		Key: stateKeyFrom("op").id, Domain: "cogmer.ai", NotBefore: certTime(now), NotAfter: certTime(now.Add(time.Hour))}
	a := kmsDigestSign(t, kms, c.Hash())
	c.Assertion = &a
	if err := c.Verify(); err != nil {
		t.Errorf("an operator certificate the KMS key signed is refused: %v", err)
	}

	l := RevocationList{Scheme: revocationsScheme, Root: kmsID, Version: 1, Issued: certTime(now),
		Revoked: []string{stateKeyFrom("revoked").id}}
	la := kmsDigestSign(t, kms, l.Hash())
	l.Assertion = &la
	if err := l.Verify(); err != nil {
		t.Errorf("a revocation list the KMS key signed is refused: %v", err)
	}

	other, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	forged := kmsDigestSign(t, other, c.Hash())
	c.Assertion = &forged
	if err := c.Verify(); err == nil {
		t.Error("a certificate naming the KMS key and signed by another key verified")
	}
}

func TestAnOperatorCertificateNotSignedByTheRootIsRefused(t *testing.T) {
	root, stranger := newSoftRoot(t), newSoftRoot(t)
	withRoots(t, root)
	now := time.Now()

	forged := signOperator(t, stranger, "cogmer.ai", "cogmer", stateKeyFrom("op"), now, now.Add(time.Hour))
	if err := forged.Verify(); err == nil || !strings.Contains(err.Error(), "not one of cogmer's root keys") {
		t.Errorf("a certificate signed by a key outside the program verified, or was refused for another reason: %v", err)
	}

	// A stranger's signature presented under the root's name does not verify.
	forged.Root = root.rootID(t)
	if err := forged.Verify(); err == nil {
		t.Error("a certificate naming the root and signed by another key verified")
	}

	// A certificate the root signed, with its name changed after, does not verify.
	good := signOperator(t, root, "cogmer.ai", "cogmer", stateKeyFrom("op"), now, now.Add(time.Hour))
	good.Name = "Someone Else"
	if err := good.Verify(); err == nil {
		t.Error("a certificate whose name changed after the root signed it verified")
	}

	// A user's passkey, even one whose key the program names as a root, signs for the
	// site cogmer.ai and never for the root's.
	user := newSoftPasskey(t)
	withRoots(t, user)
	c := signOperator(t, user, "cogmer.ai", "cogmer", stateKeyFrom("op"), now, now.Add(time.Hour))
	if err := c.Verify(); err == nil || !strings.Contains(err.Error(), "site other than root.cogmer.ai") {
		t.Errorf("an assertion for the user's site passed as the root's, or was refused for another reason: %v", err)
	}
}

func TestAnUnverifiedRootSignatureIsRefused(t *testing.T) {
	root := newSoftRoot(t)
	root.flags = flagUserPresent
	withRoots(t, root)
	now := time.Now()
	c := signOperator(t, root, "cogmer.ai", "cogmer", stateKeyFrom("op"), now, now.Add(time.Hour))
	if err := c.Verify(); err == nil || !strings.Contains(err.Error(), "did not verify the user") {
		t.Errorf("a root signature that says the user was not verified was accepted, or refused for another reason: %v", err)
	}
}

func TestTheProgramWithNoRootKeyAcceptsNoOperator(t *testing.T) {
	root := newSoftRoot(t)
	withRoots(t)
	now := time.Now()
	c := signOperator(t, root, "cogmer.ai", "cogmer", stateKeyFrom("op"), now, now.Add(time.Hour))
	if err := c.Verify(); err == nil {
		t.Error("an operator certificate verified with no root key in the program")
	}
}

func TestAHostedMachineChainVerifiesAndNamesItsOperator(t *testing.T) {
	now := time.Now()
	f := newHostedFixture(t, now.Add(-time.Hour), now.Add(time.Hour))
	link, err := f.chain.Verify(f.user.id(), f.machine.id)
	if err != nil {
		t.Fatal(err)
	}
	if link.Hosted == nil || link.Hosted.OperatorName != "cogmer" || link.Hosted.PublicName != "k3x9q."+testDomain {
		t.Fatalf("the chain's link does not name its operator and public name: %+v", link.Hosted)
	}
	if err := link.LiveAt(now); err != nil {
		t.Errorf("a hosted machine under a current operator certificate is refused: %v", err)
	}
}

func TestAHostedCertificateMustNameTheChainsMachineUserAndOperator(t *testing.T) {
	now := time.Now()
	f := newHostedFixture(t, now.Add(-time.Hour), now.Add(time.Hour))
	other := stateKeyFrom("hosted-user/other-machine")
	for name, change := range map[string]func(h *Hosting){
		"another machine": func(h *Hosting) {
			h.Machine = CertifyHosted(f.opKey.priv, testDomain, f.user.id(), other.pub, "k3x9q."+testDomain)
		},
		"another user": func(h *Hosting) {
			h.Machine = CertifyHosted(f.opKey.priv, testDomain, newPasskeyUser(t, "someone").id(t), f.machine.pub, "k3x9q."+testDomain)
		},
		"another operator": func(h *Hosting) {
			h.Machine = CertifyHosted(f.opKey.priv, "acme.test", f.user.id(), f.machine.pub, "k3x9q."+testDomain)
		},
		"a key the operator certificate does not name": func(h *Hosting) {
			h.Machine = CertifyHosted(stateKeyFrom("not-the-operator").priv, testDomain, f.user.id(), f.machine.pub, "k3x9q."+testDomain)
		},
		"a public name outside the operator's domain": func(h *Hosting) {
			h.Machine = CertifyHosted(f.opKey.priv, testDomain, f.user.id(), f.machine.pub, "k3x9q.example.com")
		},
		"a public name that only ends in the operator's domain": func(h *Hosting) {
			h.Machine = CertifyHosted(f.opKey.priv, testDomain, f.user.id(), f.machine.pub, "k3x9q.not"+testDomain)
		},
		"the operator's domain itself": func(h *Hosting) {
			h.Machine = CertifyHosted(f.opKey.priv, testDomain, f.user.id(), f.machine.pub, testDomain)
		},
		"a public name that is not a host name": func(h *Hosting) {
			h.Machine = CertifyHosted(f.opKey.priv, testDomain, f.user.id(), f.machine.pub, "K3X9Q."+testDomain)
		},
	} {
		c := f.chain
		h := *c.Hosting
		change(&h)
		c.Hosting = &h
		if _, err := c.Verify(f.user.id(), f.machine.id); err == nil {
			t.Errorf("a hosted-machine certificate for %s verified", name)
		}
	}

	// A cloud key is never hosted.
	cloud := stateKeyFrom("hosted-user/cloud")
	session := stateKeyFrom("hosted-user/session")
	sc := CertifySession(cloud.priv, f.user.id(), session.pub, now.Add(time.Hour))
	c := Chain{Shared: f.user.share(1), Machine: f.user.certify(1, cloud, KindCloud, "cloud", 2), Session: &sc,
		Hosting: &Hosting{Operator: f.chain.Hosting.Operator,
			Machine: CertifyHosted(f.opKey.priv, testDomain, f.user.id(), cloud.pub, "k3x9q."+testDomain)}}
	if _, err := c.Verify(f.user.id(), session.id); err == nil {
		t.Error("a cloud key's chain carrying hosting certificates verified")
	}
}

func TestAnExpiredOperatorCertificateRefusesALiveActAndLeavesEventsVerifying(t *testing.T) {
	now := time.Now()
	f := newHostedFixture(t, now.Add(-2*time.Hour), now.Add(-time.Hour))
	m := testMembership(t)
	if _, err := f.chain.Verify(f.user.id(), f.machine.id); err != nil {
		t.Fatalf("a hosted machine's chain stopped verifying when its operator certificate ended: %v", err)
	}
	if _, err := m.checkLiveChain(f.user.id(), f.machine.id, f.chain, now); err == nil || !strings.Contains(err.Error(), "ended") {
		t.Errorf("a live act under an ended operator certificate was accepted, or refused for another reason: %v", err)
	}

	g := newHostedFixture(t, now.Add(time.Hour), now.Add(2*time.Hour))
	if _, err := m.checkLiveChain(g.user.id(), g.machine.id, g.chain, now); err == nil || !strings.Contains(err.Error(), "starts") {
		t.Errorf("a live act under an operator certificate not yet started was accepted, or refused for another reason: %v", err)
	}
}

func TestARevokedOperatorIsRefused(t *testing.T) {
	now := time.Now()
	f := newHostedFixture(t, now.Add(-time.Hour), now.Add(time.Hour))
	m := testMembership(t)
	if _, err := m.checkLiveChain(f.user.id(), f.machine.id, f.chain, now); err != nil {
		t.Fatalf("a hosted machine is refused before any revocation: %v", err)
	}
	if took, err := m.HoldRevocations(signRevocations(t, f.root, 1, stateKeyFrom("another operator").id)); err != nil || !took {
		t.Fatalf("a list the root signed was not taken: %v", err)
	}
	if _, err := m.checkLiveChain(f.user.id(), f.machine.id, f.chain, now); err != nil {
		t.Fatalf("a list revoking another operator refused this one: %v", err)
	}
	if took, err := m.HoldRevocations(signRevocations(t, f.root, 2, f.opKey.id)); err != nil || !took {
		t.Fatalf("a newer list the root signed was not taken: %v", err)
	}
	if _, err := m.checkLiveChain(f.user.id(), f.machine.id, f.chain, now); err == nil || !strings.Contains(err.Error(), "revoked") {
		t.Errorf("a revoked operator's machine was accepted, or refused for another reason: %v", err)
	}
}

func TestAnOlderRevocationListIsNeverTaken(t *testing.T) {
	root := newSoftRoot(t)
	withRoots(t, root)
	m := testMembership(t)
	revoked := stateKeyFrom("revoked operator").id
	if took, err := m.HoldRevocations(signRevocations(t, root, 5, revoked)); err != nil || !took {
		t.Fatalf("version 5 was not taken: %v", err)
	}
	for _, v := range []uint64{4, 5} {
		took, err := m.HoldRevocations(signRevocations(t, root, v))
		if err != nil {
			t.Fatal(err)
		}
		if took {
			t.Errorf("a list of version %d was taken over version 5", v)
		}
	}
	l, ok := m.Revocations()
	if !ok || l.Version != 5 || !l.Revokes(revoked) {
		t.Errorf("the held list is version %d revoking %v, not version 5 with its operator", l.Version, l.Revoked)
	}
}

func TestAForgedRevocationListIsRefused(t *testing.T) {
	root, stranger := newSoftRoot(t), newSoftRoot(t)
	withRoots(t, root)
	m := testMembership(t)
	victim := stateKeyFrom("operator").id

	if _, err := m.HoldRevocations(signRevocations(t, stranger, 9, victim)); err == nil {
		t.Error("a list signed by a key outside the program was taken")
	}

	var l RevocationList
	if err := json.Unmarshal(signRevocations(t, root, 9), &l); err != nil {
		t.Fatal(err)
	}
	l.Revoked = []string{victim}
	raw, _ := json.Marshal(l)
	if _, err := m.HoldRevocations(raw); err == nil {
		t.Error("a list with a key added after the root signed it was taken")
	}

	l.Revoked, l.Version = nil, 10
	raw, _ = json.Marshal(l)
	if _, err := m.HoldRevocations(raw); err == nil {
		t.Error("a list with its version raised after the root signed it was taken")
	}

	l.Assertion = nil
	raw, _ = json.Marshal(l)
	if _, err := m.HoldRevocations(raw); err == nil {
		t.Error("an unsigned list was taken")
	}

	if _, ok := m.Revocations(); ok {
		t.Error("a list is held after only forged ones were offered")
	}
}

func TestTheDaemonFetchesTheListAndKeepsTheNewest(t *testing.T) {
	root := newSoftRoot(t)
	withRoots(t, root)
	m := testMembership(t)
	d := &Daemon{members: m}
	revoked := stateKeyFrom("revoked operator").id
	serve := signRevocations(t, root, 3, revoked)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(serve) }))
	defer srv.Close()
	ctx := context.Background()

	if err := d.fetchRevocations(ctx, srv.Client(), srv.URL); err != nil {
		t.Fatal(err)
	}
	if l, ok := m.Revocations(); !ok || l.Version != 3 {
		t.Fatalf("the fetched list was not held: version %d", l.Version)
	}

	// A server that turns to an older list, or to a forged one, leaves version 3 held.
	serve = signRevocations(t, root, 2)
	if err := d.fetchRevocations(ctx, srv.Client(), srv.URL); err != nil {
		t.Fatal(err)
	}
	serve = signRevocations(t, newSoftRoot(t), 4)
	if err := d.fetchRevocations(ctx, srv.Client(), srv.URL); err == nil {
		t.Error("a forged list fetched from the server was not refused")
	}
	if l, _ := m.Revocations(); l.Version != 3 || !l.Revokes(revoked) {
		t.Errorf("the held list is version %d, not 3", l.Version)
	}
}

func TestTheGuestViewNamesTheOperatorOfAHostedMachine(t *testing.T) {
	now := time.Now()
	f := newHostedFixture(t, now.Add(-time.Hour), now.Add(time.Hour))
	m := testMembership(t)
	if got := m.HostedBy(f.user.id(), now); len(got) != 0 {
		t.Fatalf("a user with no hosted machine is shown hosted: %v", got)
	}
	if err := m.StoreChain(f.chain); err != nil {
		t.Fatal(err)
	}
	if got := m.HostedBy(f.user.id(), now); len(got) != 1 || got[0] != (uiHosted{Operator: "cogmer"}) {
		t.Fatalf("the view shows %v for a machine cogmer hosts", got)
	}
	if _, err := m.HoldRevocations(signRevocations(t, f.root, 1, f.opKey.id)); err != nil {
		t.Fatal(err)
	}
	if got := m.HostedBy(f.user.id(), now); len(got) != 1 || got[0].Refused == "" {
		t.Errorf("the view does not say that a revoked operator's machine is refused: %v", got)
	}
}

func TestAHostedMachineCarriesTheCertificatesItsOperatorPutBesideItsIdentity(t *testing.T) {
	now := time.Now()
	f := newHostedFixture(t, now.Add(-time.Hour), now.Add(time.Hour))
	dir := t.TempDir()
	hosting := *f.chain.Hosting
	chain := f.chain
	chain.Hosting = nil
	id := &Identity{PeerID: f.machine.id, User: f.user.id(), Chain: &chain}
	attachHosting(id, dir)
	if id.Chain.Hosting != nil {
		t.Fatal("a machine with no hosting file carries hosting certificates")
	}
	raw, _ := json.Marshal(hosting)
	if err := os.WriteFile(filepath.Join(dir, hostingFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	attachHosting(id, dir)
	if id.Chain.Hosting == nil {
		t.Fatal("the hosting file's certificates were not added to the machine's chain")
	}

	// Certificates for another machine are left out.
	other := &Identity{PeerID: stateKeyFrom("elsewhere").id, User: f.user.id(), Chain: &Chain{}}
	attachHosting(other, dir)
	if other.Chain.Hosting != nil {
		t.Error("another machine's hosting certificates were added to this machine's chain")
	}
}

func TestThePluginCarriesTheRevocationListTheProgramCarries(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "plugin", "operator-revocations.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, releasedRevocations) {
		t.Error("plugin/operator-revocations.json differs from cmd/cogmer/operator-revocations.json, which the program carries; copy the plugin's list over the program's (D-358, each release carries the list beside checksums.txt and in the program)")
	}
}

// The signing bytes of each record are fixed by a hash computed once, so that an edit
// to a signing function fails here, where a test that signs and verifies a fresh record
// would change signer and verifier together (D-058, signature schemes are kept, never
// replaced).
func TestOperatorRecordsSignTheBytesTheirSchemeFixed(t *testing.T) {
	op := OperatorCert{Scheme: 1, Root: "p256:root", Name: "cogmer", Key: "ed25519:key",
		Domain: "cogmer.ai", NotBefore: "2026-12-01T00:00:00Z", NotAfter: "2027-12-01T00:00:00Z",
		Statement: "Keeps each room's turns for 90 days."}
	hc := HostedCert{Scheme: 1, Operator: "cogmer.ai", User: "p256:user", Machine: "ed25519:machine", PublicName: "k3x9q.cogmer.ai"}
	rl := RevocationList{Scheme: 1, Root: "p256:root", Version: 7, Issued: "2026-12-01T00:00:00Z", Revoked: []string{"ed25519:a", "ed25519:b"}}
	for name, h := range map[string][32]byte{"operator": op.Hash(), "hosted": hc.Hash(), "revocations": rl.Hash()} {
		got := hex.EncodeToString(h[:])
		if want := operatorVectors[name]; got != want {
			t.Errorf("the %s record hashes to %s, not %s: its signing bytes changed, which needs a new scheme", name, got, want)
		}
	}
}

var operatorVectors = map[string]string{
	"operator":    "44ac82ffeb1ad29789ab37108df24aac6b89a6e64f775b6ab08efe5e45b65119",
	"hosted":      "4f8cf3198f048f16dd01094e86962a8bbe49383ef44f2052ed3ba9453f35f653",
	"revocations": "3a4ff3b9fc4692b5a9825689fd52c313cc7aa9a644c9ad333ab997b5ac4853e4",
}

func TestARunningDaemonReadsTheHostingFileAgainWhenItChanges(t *testing.T) {
	now := time.Now()
	f := newHostedFixture(t, now.Add(-time.Hour), now.Add(time.Hour))
	dir := t.TempDir()
	chain := f.chain
	chain.Hosting = nil
	d := &Daemon{id: &Identity{PeerID: f.machine.id, User: f.user.id(), Chain: &chain},
		members: testMembership(t), home: dir}
	write := func(h Hosting) {
		t.Helper()
		raw, _ := json.Marshal(h)
		if err := os.WriteFile(filepath.Join(dir, hostingFile), raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	d.reloadHosting(false)
	if d.id.Chain.Hosting != nil {
		t.Fatal("a machine with no hosting file carries hosting certificates")
	}

	// The operator puts the certificates in place while the daemon runs.
	write(*f.chain.Hosting)
	d.reloadHosting(false)
	if d.id.Chain.Hosting == nil {
		t.Fatal("a hosting file written while the daemon ran was not read")
	}
	if got := d.members.HostedBy(f.user.id(), now); len(got) != 1 {
		t.Errorf("the certificates read while running were not kept with the user's records: %v", got)
	}

	// The operator renews its certificate, and the machine carries the new one.
	renewed := *f.chain.Hosting
	renewed.Operator = signOperator(t, f.root, testDomain, "cogmer", f.opKey, now.Add(-time.Hour), now.Add(48*time.Hour))
	write(renewed)
	d.reloadHosting(true)
	if d.id.Chain.Hosting == nil || d.id.Chain.Hosting.Operator.NotAfter != renewed.Operator.NotAfter {
		t.Error("a renewed operator certificate was not carried after the file was read again")
	}

	// The file removed, the machine speaks as one its user runs.
	if err := os.Remove(filepath.Join(dir, hostingFile)); err != nil {
		t.Fatal(err)
	}
	d.reloadHosting(false)
	if d.id.Chain.Hosting != nil {
		t.Error("the hosting certificates outlived the file that held them")
	}
}

// An operator hosts machines only for users of its own domain, so a certificate an
// operator's key gave a machine of a passkey user of another domain does not count, and one
// for a user of its own domain does (D-357, a hosted machine is marked by a certificate from
// its operator's key).
func TestAnOperatorHostsMachinesOnlyForUsersOfItsOwnDomain(t *testing.T) {
	root := newSoftRoot(t)
	withRoots(t, root)
	now := time.Now()
	opKey := stateKeyFrom("operator/acme")
	machine := stateKeyFrom("hosted/machine")
	user := newPasskeyUser(t, "ann").id(t)
	for _, c := range []struct {
		domain string
		ok     bool
	}{{testDomain, true}, {"acme.test", false}} {
		op := signOperator(t, root, c.domain, "an operator", opKey, now.Add(-time.Hour), now.Add(time.Hour))
		h := Hosting{Operator: op, Machine: CertifyHosted(opKey.priv, c.domain, user, machine.pub, "k3x9q."+c.domain)}
		_, err := h.Verify(user, machine.id)
		if (err == nil) != c.ok {
			t.Errorf("the operator of %s hosting a machine of a user of %s: %v", c.domain, testDomain, err)
		}
		if !c.ok && (err == nil || !strings.Contains(err.Error(), "only for its own users")) {
			t.Errorf("refused for another reason: %v", err)
		}
	}
	// A user whose master key comes from a recovery phrase belongs to no domain, so no
	// operator hosts a machine for them (D-357, a hosted machine is marked by a certificate
	// from its operator's key), however good the operator's certificates are.
	phrase := newStateUser("phrase-user").id()
	op0 := signOperator(t, root, testDomain, "an operator", opKey, now.Add(-time.Hour), now.Add(time.Hour))
	h := Hosting{Operator: op0, Machine: CertifyHosted(opKey.priv, testDomain, phrase, machine.pub, "k3x9q."+testDomain)}
	if _, err := h.Verify(phrase, machine.id); err == nil || !strings.Contains(err.Error(), "recovery phrase") {
		t.Errorf("a machine hosted for a recovery-phrase user was taken, or refused for another reason: %v", err)
	}
	// An operator at a subdomain hosts its own users under it, and neither a user of the parent
	// domain nor a name directly under the parent.
	sub := "hosting." + testDomain
	p := newSoftPasskey(t)
	p.domain, p.rpID, p.origin = sub, sub, "https://"+sub
	subUser := p.ID(t)
	op := signOperator(t, root, sub, "an operator", opKey, now.Add(-time.Hour), now.Add(time.Hour))
	for _, c := range []struct {
		user, name string
		ok         bool
	}{{subUser, "k3x9q." + sub, true}, {user, "k3x9q." + sub, false}, {subUser, "k3x9q." + testDomain, false}} {
		h := Hosting{Operator: op, Machine: CertifyHosted(opKey.priv, sub, c.user, machine.pub, c.name)}
		if _, err := h.Verify(c.user, machine.id); (err == nil) != c.ok {
			t.Errorf("the operator of %s hosting %.32s at %s: %v", sub, c.user, c.name, err)
		}
	}
}
