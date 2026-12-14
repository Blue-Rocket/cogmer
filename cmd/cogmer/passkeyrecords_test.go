package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math/rand"
	"strings"
	"testing"
)

// A user whose master key is a passkey, with shared keys and machines named as the
// Ed25519 tests name theirs, so that hashes are the same on every run.
type passkeyUser struct {
	name   string
	key    *softPasskey
	shared map[string]stateKey
}

func newPasskeyUser(t testing.TB, name string) *passkeyUser {
	t.Helper()
	scalar := sha256.Sum256([]byte("passkey-test/" + name))
	priv, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), scalar[:])
	if err != nil {
		t.Fatal(err)
	}
	p := newSoftPasskey(t)
	p.key = priv
	return &passkeyUser{name: name, key: p, shared: map[string]stateKey{}}
}

func (u *passkeyUser) id(t testing.TB) string { return u.key.ID(t) }

func (u *passkeyUser) sharedKey(label string) stateKey {
	k, ok := u.shared[label]
	if !ok {
		k = stateKeyFrom(u.name + "/shared/" + label)
		u.shared[label] = k
	}
	return k
}

// cert has the passkey certify the shared key named label after previous.
func (u *passkeyUser) cert(t testing.TB, label string, previous *SharedKeyCert, disowns *[32]byte) SharedKeyCert {
	t.Helper()
	c := NewPasskeySharedCert(u.id(t), previous, disowns, u.sharedKey(label).pub)
	return u.sign(t, c)
}

func (u *passkeyUser) sign(t testing.TB, c SharedKeyCert) SharedKeyCert {
	t.Helper()
	h := c.Hash()
	a := u.key.assert(t, h[:])
	c.Assertion = &a
	return c
}

func (u *passkeyUser) certify(t testing.TB, label string, version uint64, m stateKey, name string, serial uint64) MachineCert {
	return CertifyMachine(u.sharedKey(label).priv, u.id(t), version, m.pub, KindMachine, name, serial)
}

// remove is the passkey's notice that removes machine.
func (u *passkeyUser) remove(t testing.TB, machine string) Removal {
	t.Helper()
	r, err := NewRemoval(u.id(t), machine, true)
	if err != nil {
		t.Fatal(err)
	}
	h := r.Hash()
	a := u.key.assert(t, h[:])
	r.Assertion = &a
	return r
}

// retire is the passkey's retirement of machine, signed as a restore signs it, over a restore
// record that names it beside a custody record's hash.
func (u *passkeyUser) retire(t testing.TB, machine string) Removal {
	t.Helper()
	r, err := NewRetirement(u.id(t), machine)
	if err != nil {
		t.Fatal(err)
	}
	other := sha256.Sum256([]byte("a custody record"))
	rec := RestoreRecord{Scheme: restoreScheme, Custody: HashString(other), Retires: HashString(r.Hash())}
	h := rec.Hash()
	a := u.key.assert(t, h[:])
	a.Restore = &rec
	r.Assertion = &a
	return r
}

func TestAPasskeysChainOfCertificatesMakesEachVersionItsLength(t *testing.T) {
	u := newPasskeyUser(t, "ann")
	c1 := u.cert(t, "one", nil, nil)
	c2 := u.cert(t, "two", &c1, nil)
	c3 := u.cert(t, "three", &c2, nil)
	if c1.Version != 1 || c2.Version != 2 || c3.Version != 3 {
		t.Fatalf("versions %d, %d, %d, want 1, 2, 3", c1.Version, c2.Version, c3.Version)
	}
	laptop, desk := stateKeyFrom("ann/laptop"), stateKeyFrom("ann/desk")
	s := Resolve(u.id(t), RecordSet{
		Shared:   []SharedKeyCert{c3, c1, c2},
		Machines: []MachineCert{u.certify(t, "one", 1, desk, "desk", 1), u.certify(t, "three", 3, laptop, "laptop", 2)},
	})
	if s.Current != 3 || len(s.Discarded) != 0 {
		t.Fatalf("current %d, discarded %+v; want 3 and none", s.Current, s.Discarded)
	}
	for v, label := range map[uint64]string{1: "one", 2: "two", 3: "three"} {
		if s.SharedKeys[v] != u.sharedKey(label).id {
			t.Errorf("the shared key of version %d is not the one its certificate names", v)
		}
	}
	if !s.Machines[laptop.id].Current || s.Machines[desk.id].Current {
		t.Error("the machine under the newest key is not current, or the one under the first is not suspended")
	}
}

// A hostile page that has the passkey sign a certificate chooses its fields, and a
// version far above the user's, a link to nothing or a jump past the next version
// counts for nothing (D-310, a shared key's version is the length of the chain).
func TestAPassKeysCertificateWhoseVersionIsNotItsChainsLengthCountsForNothing(t *testing.T) {
	u := newPasskeyUser(t, "ann")
	c1 := u.cert(t, "one", nil, nil)
	jump := NewPasskeySharedCert(u.id(t), &c1, nil, u.sharedKey("jump").pub)
	jump.Version = 1 << 40
	jump = u.sign(t, jump)
	orphan := NewPasskeySharedCert(u.id(t), &c1, nil, u.sharedKey("orphan").pub)
	orphan.Previous = HashString(sha256.Sum256([]byte("no certificate")))
	orphan = u.sign(t, orphan)
	if err := jump.Verify(); err != nil {
		t.Fatalf("the jump does not verify alone, so the test shows nothing: %v", err)
	}
	s := Resolve(u.id(t), RecordSet{Shared: []SharedKeyCert{c1, jump, orphan}})
	if s.Current != 1 {
		t.Fatalf("current is %d, want 1", s.Current)
	}
	wantDiscarded(t, s, jump.Hash(), "shared", "is not one more than 1")
	wantDiscarded(t, s, orphan.Hash(), "shared", "is not held")

	// A link that arrives later lets the certificate after it count.
	c2 := u.cert(t, "two", &c1, nil)
	c3 := u.cert(t, "three", &c2, nil)
	if s := Resolve(u.id(t), RecordSet{Shared: []SharedKeyCert{c1, c3}}); s.Current != 1 {
		t.Fatalf("a certificate whose link is missing counted: current %d", s.Current)
	}
	if s := Resolve(u.id(t), RecordSet{Shared: []SharedKeyCert{c1, c3, c2}}); s.Current != 3 {
		t.Fatalf("with its link held, current is %d, want 3", s.Current)
	}
}

// The longest chain wins, and between two of one length the lowest hash, so the user's
// next certificate outranks one a hostile page had signed, and every machine certified
// under a branch that lost is discarded.
func TestTheLongestChainWinsThenTheLowestHash(t *testing.T) {
	u := newPasskeyUser(t, "ann")
	c1 := u.cert(t, "one", nil, nil)
	a := u.cert(t, "a", &c1, nil)
	b := u.cert(t, "b", &c1, nil)
	win, lose, winLabel, loseLabel := a, b, "a", "b"
	if hashLess(b.Hash(), a.Hash()) {
		win, lose, winLabel, loseLabel = b, a, "b", "a"
	}
	m1, m2 := stateKeyFrom("ann/m1"), stateKeyFrom("ann/m2")
	machines := []MachineCert{u.certify(t, winLabel, 2, m1, "m1", 1), u.certify(t, loseLabel, 2, m2, "m2", 2)}
	s := Resolve(u.id(t), RecordSet{Shared: []SharedKeyCert{c1, a, b}, Machines: machines})
	if s.Current != 2 || s.SharedKeys[2] != u.sharedKey(winLabel).id {
		t.Fatalf("of two of one length the lowest hash did not win: current %d", s.Current)
	}
	wantDiscarded(t, s, lose.Hash(), "shared", "does not lead to the winning certificate")
	wantDiscarded(t, s, machines[1].Hash(), "machine", "not signed by the winning shared key of version 2")

	// The certificate after the one that lost outranks the one that won.
	next := u.cert(t, "next", &lose, nil)
	s = Resolve(u.id(t), RecordSet{Shared: []SharedKeyCert{c1, a, b, next}, Machines: machines})
	if s.Current != 3 || s.SharedKeys[2] != u.sharedKey(loseLabel).id {
		t.Fatalf("a longer chain did not win: current %d", s.Current)
	}
	wantDiscarded(t, s, win.Hash(), "shared", "does not lead to the winning certificate")
	if s.Machines[m2.id] == nil || s.Machines[m2.id].Current {
		t.Error("a machine under the chain's version 2 is not held and suspended")
	}
}

func TestResolvingAPasskeysChainDoesNotDependOnTheOrderOfRecords(t *testing.T) {
	u := newPasskeyUser(t, "ann")
	c1 := u.cert(t, "one", nil, nil)
	a := u.cert(t, "a", &c1, nil)
	b := u.cert(t, "b", &c1, nil)
	c := u.cert(t, "c", &a, nil)
	d := u.cert(t, "d", &b, nil)
	recs := []SharedKeyCert{c1, a, b, c, d}
	want := Resolve(u.id(t), RecordSet{Shared: recs})
	r := rand.New(rand.NewSource(1))
	for i := 0; i < 50; i++ {
		r.Shuffle(len(recs), func(i, j int) { recs[i], recs[j] = recs[j], recs[i] })
		got := Resolve(u.id(t), RecordSet{Shared: recs})
		if got.Current != want.Current || got.SharedKeys[2] != want.SharedKeys[2] || got.SharedKeys[3] != want.SharedKeys[3] {
			t.Fatalf("order %d settled on another chain", i)
		}
	}
}

func TestAPasskeyCertificateDisownsOnlyOneBeforeItInItsChain(t *testing.T) {
	u := newPasskeyUser(t, "ann")
	c1 := u.cert(t, "one", nil, nil)
	hostile := u.cert(t, "hostile", &c1, nil)
	elsewhere := u.cert(t, "elsewhere", &c1, nil)
	hh, eh := hostile.Hash(), elsewhere.Hash()
	good := u.cert(t, "good", &hostile, &hh)
	bad := u.cert(t, "bad", &hostile, &eh)
	s := Resolve(u.id(t), RecordSet{Shared: []SharedKeyCert{c1, hostile, elsewhere, good, bad}})
	wantDiscarded(t, s, bad.Hash(), "shared", "not before it in its chain")
	if _, ok := discardedFor(s, good.Hash()); ok {
		t.Fatal("a certificate that disowns the one before it was discarded")
	}
	first := NewPasskeySharedCert(u.id(t), nil, &hh, u.sharedKey("first").pub)
	if err := u.sign(t, first).Verify(); err == nil || !strings.Contains(err.Error(), "none is before it") {
		t.Fatalf("a first certificate that disowns one verified: %v", err)
	}
}

// Each scheme signs for its own kind of master, so neither kind of record passes for
// the other's.
func TestAPasskeysAndAnEd25519MastersCertificatesDoNotPassForEachOther(t *testing.T) {
	u := newPasskeyUser(t, "ann")
	ed := newStateUser("bob")
	good := u.cert(t, "one", nil, nil)

	withSig := good
	withSig.Signature = "AAAA"
	edFields := ed.share(1)
	edFields.Previous = HashString(good.Hash())
	noAssertion := good
	noAssertion.Assertion = nil
	edUser := NewPasskeySharedCert(ed.id(), nil, nil, u.sharedKey("one").pub)
	edUser = u.sign(t, edUser)
	for name, c := range map[string]SharedKeyCert{
		"a passkey's certificate with an Ed25519 signature": withSig,
		"an Ed25519 certificate with a passkey's field":     edFields,
		"a passkey's certificate with no assertion":         noAssertion,
		"a passkey's certificate for an Ed25519 user":       edUser,
	} {
		if err := c.Verify(); err == nil {
			t.Errorf("%s verified", name)
		}
	}
	s := Resolve(u.id(t), RecordSet{Shared: []SharedKeyCert{good, CertifySharedKey(ed.master.priv, 5, ed.sharedKey(5).pub)}})
	if s.Current != 1 {
		t.Fatalf("current %d, want 1", s.Current)
	}
}

func TestTheChallengeAPasskeySignsIsTheRecordsHash(t *testing.T) {
	u := newPasskeyUser(t, "ann")
	c := u.cert(t, "one", nil, nil)
	other := NewPasskeySharedCert(u.id(t), nil, nil, u.sharedKey("other").pub)
	other.Assertion = c.Assertion
	if err := other.Verify(); err == nil || !strings.Contains(err.Error(), "not the record's hash") {
		t.Fatalf("an assertion over another certificate verified: %v", err)
	}
	stranger := newPasskeyUser(t, "eve")
	theirs := NewPasskeySharedCert(stranger.id(t), nil, nil, u.sharedKey("one").pub)
	h := theirs.Hash()
	a := u.key.assert(t, h[:])
	theirs.Assertion = &a
	if err := theirs.Verify(); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("a certificate naming another user verified under this user's passkey: %v", err)
	}
}

// A removal notice the passkey signed removes the machine it names, a machine the notice's own
// page runs on included, with no rank against the machine's certificate (D-224, a conflict between
// identity records goes to the higher serial, then to the lowest hash), and none of the machine's
// events counts until a room's cutoff is posted (D-220, a removal is a notice, and each room's
// cutoff is an event the user's machines post).
func TestThePasskeysRemovalOfAMachineTakesEffect(t *testing.T) {
	u := newPasskeyUser(t, "ann")
	c1 := u.cert(t, "one", nil, nil)
	m := stateKeyFrom("ann/lost")
	cert := u.certify(t, "one", 1, m, "lost", 1)
	rem := u.remove(t, m.id)
	s := Resolve(u.id(t), RecordSet{
		Shared:   []SharedKeyCert{c1},
		Machines: []MachineCert{cert},
		Removals: []Removal{rem},
	})
	if ms := s.Machines[m.id]; ms == nil || !ms.Removed || ms.Retired {
		t.Fatalf("the passkey's removal did not remove the machine: %+v", ms)
	}
	if s.Counts(m.id, m.id, "r", 1) {
		t.Fatal("a removed machine's event counted with no cutoff posted")
	}
	chain := Chain{Shared: c1, Machine: cert}
	if _, err := s.CheckEvent(chain, m.id); err != nil {
		t.Fatalf("a removed machine's event chain was refused, so its event would have no verdict once a cutoff arrives: %v", err)
	}
	if _, err := s.Check(chain, m.id); err == nil || !strings.Contains(err.Error(), "removed") {
		t.Fatalf("a removed machine's live act was not refused: %v", err)
	}
	body, _ := json.Marshal(rem)
	if err := pushedRecordSigned(RecordRemoval, body); err != nil {
		t.Fatalf("a pushed removal the passkey signed was refused: %v", err)
	}

	changed := rem
	changed.OthersCanUse = false
	eve := newPasskeyUser(t, "eve")
	byEve := eve.remove(t, m.id)
	byEve.User = u.id(t)
	unsigned := rem
	unsigned.Assertion = nil
	chose := rem
	chose.ChoseCutoffs = true
	for name, r := range map[string]Removal{
		"a notice whose answer changed after signing":                 changed,
		"a notice signed by another passkey":                          byEve,
		"a notice with no assertion":                                  unsigned,
		"a notice that says cutoffs were chosen and names no machine": chose,
	} {
		if err := r.Verify(); err == nil {
			t.Errorf("%s verified", name)
		}
	}
}

// A retirement leaves every event of the key it retires counting and refuses the key for a live
// act, and counts only when signed through a restore record (D-367, a machine restored from a
// copy taken while it ran is given a new key, and its old key is retired with every event it
// signed still counting; D-397). A removal beside it limits the machine as it would alone.
func TestARetirementLeavesEveryEventCountingAndCountsOnlyThroughARestore(t *testing.T) {
	u := newPasskeyUser(t, "ret")
	c1 := u.cert(t, "one", nil, nil)
	m := stateKeyFrom("ret/old")
	cert := u.certify(t, "one", 1, m, "server", 1)
	ret := u.retire(t, m.id)
	rs := RecordSet{Shared: []SharedKeyCert{c1}, Machines: []MachineCert{cert}, Removals: []Removal{ret}}
	s := Resolve(u.id(t), rs)
	if ms := s.Machines[m.id]; ms == nil || !ms.Removed || !ms.Retired || !s.Counts(m.id, m.id, "r", 99) {
		t.Fatalf("a retired key's events do not all count: %+v", ms)
	}
	if _, err := s.Check(Chain{Shared: c1, Machine: cert}, m.id); err == nil {
		t.Fatal("a retired key's live act was accepted")
	}
	rs.Removals = append(rs.Removals, u.remove(t, m.id))
	if s := Resolve(u.id(t), rs); s.Machines[m.id].Retired || s.Counts(m.id, m.id, "r", 1) {
		t.Fatal("a removal beside a retirement left the machine's events counting")
	}

	alone, _ := NewRetirement(u.id(t), m.id)
	h := alone.Hash()
	a := u.key.assert(t, h[:])
	alone.Assertion = &a
	if err := alone.Verify(); err == nil {
		t.Fatal("a retirement signed over its own hash, not through a restore record, verified")
	}
	plain := u.remove(t, m.id)
	rec := RestoreRecord{Scheme: restoreScheme, Custody: HashString(sha256.Sum256([]byte("x"))), Retires: HashString(plain.Hash())}
	rh := rec.Hash()
	ra := u.key.assert(t, rh[:])
	ra.Restore = &rec
	plain.Assertion = &ra
	if err := plain.Verify(); err == nil {
		t.Fatal("a removal not marked as a retirement verified through a restore record")
	}
	if _, err := NewRemoval(u.id(t), m.id, true); err != nil {
		t.Fatal(err)
	}
	if r := (Removal{Scheme: removalScheme, User: u.id(t), Machine: m.id, Retirement: true, OthersCanUse: true}); r.checkShape() == nil {
		t.Fatal("a retirement that says someone else could use the machine has a shape")
	}
}

func TestARemovalForAnotherUserIsRefused(t *testing.T) {
	u, v := newPasskeyUser(t, "me"), newPasskeyUser(t, "them")
	m := stateKeyFrom("me/m")
	r := v.remove(t, m.id)
	s := Resolve(u.id(t), RecordSet{
		Shared:   []SharedKeyCert{u.cert(t, "one", nil, nil)},
		Machines: []MachineCert{u.certify(t, "one", 1, m, "laptop", 1)},
		Removals: []Removal{r},
	})
	if s.Machines[m.id].Removed {
		t.Fatal("another user's removal took effect")
	}
	wantDiscarded(t, s, r.Hash(), "removal", "another user")
}

func TestARemovalUnderAnUnknownSchemeNeverEntersRemovals(t *testing.T) {
	u := newPasskeyUser(t, "scheme")
	m := stateKeyFrom("scheme/m")
	r := u.remove(t, m.id)
	r.Scheme = 99
	s := Resolve(u.id(t), RecordSet{
		Shared:   []SharedKeyCert{u.cert(t, "one", nil, nil)},
		Machines: []MachineCert{u.certify(t, "one", 1, m, "laptop", 1)},
		Removals: []Removal{r},
	})
	if _, ok := s.Removals[[32]byte{}]; ok || len(s.Removals) != 0 {
		t.Fatal("a removal under an unknown scheme entered Removals")
	}
	if s.Machines[m.id].Removed {
		t.Fatal("a removal under an unknown scheme took effect")
	}
	wantDiscarded(t, s, [32]byte{}, "removal", "upgrade")
	if !s.Lacks(1, [][32]byte{{}}) {
		t.Fatal("the zero hash reads as a removal this state holds")
	}
}

func TestARemovalArrivingBeforeItsMachinesCertificateWaitsForIt(t *testing.T) {
	u := newPasskeyUser(t, "before")
	m := stateKeyFrom("before/m")
	r := u.remove(t, m.id)
	c1 := u.cert(t, "one", nil, nil)
	cert := u.certify(t, "one", 1, m, "laptop", 1)
	rs := RecordSet{Shared: []SharedKeyCert{c1}, Removals: []Removal{r}}

	s := Resolve(u.id(t), rs)
	if _, ok := s.Removals[r.Hash()]; !ok {
		t.Fatal("a valid removal of a machine not yet certified was dropped")
	}
	if _, err := s.Check(Chain{Shared: c1, Machine: cert}, m.id); err == nil {
		t.Fatal("the chain of a machine with a removal held was accepted")
	}
	rs.Machines = []MachineCert{cert}
	if s = Resolve(u.id(t), rs); !s.Machines[m.id].Removed {
		t.Fatalf("machine = %+v once its certificate arrived, want removed", s.Machines[m.id])
	}
}

func TestLacksNamesAHigherVersionOrAnUnknownRemoval(t *testing.T) {
	u := newPasskeyUser(t, "lacks")
	m := stateKeyFrom("lacks/m")
	r := u.remove(t, m.id)
	c1 := u.cert(t, "one", nil, nil)
	s := Resolve(u.id(t), RecordSet{Shared: []SharedKeyCert{c1, u.cert(t, "two", &c1, nil)}, Removals: []Removal{r}})
	other := u.remove(t, stateKeyFrom("lacks/n").id)
	for _, c := range []struct {
		version  uint64
		removals [][32]byte
		want     bool
	}{
		{2, nil, false},
		{1, [][32]byte{r.Hash()}, false},
		{3, nil, true},
		{2, [][32]byte{r.Hash(), other.Hash()}, true},
	} {
		if got := s.Lacks(c.version, c.removals); got != c.want {
			t.Errorf("Lacks(%d, %d removals) = %v, want %v", c.version, len(c.removals), got, c.want)
		}
	}
}

// The bytes each passkey record signs, as D-330 lays them out, for fixed fields. The
// expected hashes were computed from D-330's description by a program apart from this
// code, so an edit to the signing bytes fails here even when signer and verifier
// change together (D-058, signature schemes are kept, never replaced). Never change
// them to make this pass: a change to the bytes is a new scheme beside these.
func TestTheBytesAPasskeySignsAreTheOnesD330LaysOut(t *testing.T) {
	const user = "p256:A-NpJn6EH9se07nRCN202sqq4BT3nev4kBS6QHXPkVmj@cogmer.ai"
	const shared = "ed25519:ebVWLo_mVPlAeLES6KmLp5AfhTrmlb7X4OORC60ElmQ"
	if _, _, err := UserKey(user); err != nil {
		t.Fatalf("the fixed user does not read: %v", err)
	}
	c1 := SharedKeyCert{Scheme: passkeySharedScheme, User: user, Version: 1, SharedKey: shared}
	c2 := SharedKeyCert{Scheme: passkeySharedScheme, User: user, Version: 2, SharedKey: shared,
		Previous: HashString(c1.Hash()), Disowns: HashString(c1.Hash())}
	r13, err := NewRemoval(user, shared, true)
	if err != nil {
		t.Fatal(err)
	}
	chose := Removal{Scheme: removalScheme, User: user, Machine: shared, ChoseCutoffs: true, ServedBy: shared}
	retire, err := NewRetirement(user, shared)
	if err != nil {
		t.Fatal(err)
	}
	for name, got := range map[string][32]byte{"c1": c1.Hash(), "c2": c2.Hash(), "r13": r13.Hash(), "r13chose": chose.Hash(), "r13retire": retire.Hash()} {
		if want := frozenPasskeyHashes[name]; hex.EncodeToString(got[:]) != want {
			t.Errorf("%s hashes to %x, want %s", name, got, want)
		}
	}
}

var frozenPasskeyHashes = map[string]string{
	"c1":        "f12ddccbf7401b85245af3d8ed471edf4aee9fc2fad8c4b1765168d6a2ec8f6a",
	"c2":        "7651a626e0f8ec7da331d936f3c40959d6c3afc03321f4cb6a83d1f7418a9044",
	"r13":       "c6800e3d66f0fa09b815384bf25367ea5d249a6afdb38bb66eddf58106725b42",
	"r13chose":  "43b6e7066556d5ba6238c7bc6f09683c827edc099c7b57738ea333bddd39ca03",
	"r13retire": "b910eedd22ac16da29acad25de5baa0e63c8ec8b2392ad9e4149ffccf1b9708b",
}

// A passkey's user is a colleague as an Ed25519 user is: recorded, named, admitted to
// a room, found by name and by identifier, and shown with the end of their key, which
// is written without its prefix (D-309, a user's master key is a passkey for their
// domain's site).
func TestAPasskeysUserIsRecordedAdmittedAndShownAsAnyUserIs(t *testing.T) {
	m := testMembership(t)
	ann := newPasskeyUser(t, "ann").id(t)
	if err := CheckUserID(ann); err != nil {
		t.Fatalf("a passkey's identifier is not a user: %v", err)
	}
	if err := CheckUserID("p256:" + strings.Repeat("A", 44)); err == nil {
		t.Fatal("an identifier that is no point on P-256 was taken as a user")
	}
	if err := m.Allow(ann, "ann"); err != nil {
		t.Fatalf("recording a passkey's user: %v", err)
	}
	if !m.Knows(ann) || m.Label(ann) != "ann" {
		t.Fatalf("the user is not known as ann: knows %v, label %q", m.Knows(ann), m.Label(ann))
	}
	room, err := m.CreateRoom(stateKeyFrom("me").id, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Invite(room.RoomID, ann); err != nil {
		t.Fatalf("admitting a passkey's user: %v", err)
	}
	for _, arg := range []string{"ann", ann} {
		if got, err := resolvePeer(m, arg); err != nil || got != ann {
			t.Errorf("%q resolved to %q, %v", arg, got, err)
		}
	}
	if end := keyEnd(ann, 6); strings.Contains(end, ":") || !strings.HasSuffix(keyBody(ann), end) {
		t.Errorf("the end of the key is %q", end)
	}
	if strings.HasPrefix(Fingerprint(ann), "p256") {
		t.Errorf("the fingerprint shows the prefix: %q", Fingerprint(ann))
	}
}

// A machine speaks for a passkey's user with the chain it sends, as it does for an
// Ed25519 master, and a machine of the shared key a longer chain superseded is
// suspended.
func TestAMachineSpeaksForAPasskeysUserThroughItsChain(t *testing.T) {
	u := newPasskeyUser(t, "ann")
	c1 := u.cert(t, "one", nil, nil)
	laptop := stateKeyFrom("ann/laptop")
	mc := u.certify(t, "one", 1, laptop, "laptop", 1)
	chain := Chain{Shared: c1, Machine: mc}
	if _, err := chain.Verify(u.id(t), laptop.id); err != nil {
		t.Fatalf("the chain does not verify: %v", err)
	}
	s := Resolve(u.id(t), RecordSet{Shared: []SharedKeyCert{c1}, Machines: []MachineCert{mc}})
	if _, err := s.Check(chain, laptop.id); err != nil {
		t.Fatalf("the state refuses the machine: %v", err)
	}
	c2 := u.cert(t, "two", &c1, nil)
	s = Resolve(u.id(t), RecordSet{Shared: []SharedKeyCert{c1, c2}, Machines: []MachineCert{mc}})
	if _, err := s.Check(chain, laptop.id); err == nil || !strings.Contains(err.Error(), "suspended") {
		t.Fatalf("a machine of the superseded key was not suspended: %v", err)
	}
}

// A certificate that disowns a shared key removes from the start every machine that
// key alone certified, and leaves a machine the user's own key certified: a hostile
// key that certified the user's own machine too does not get it removed when the user
// disowns that key (D-314, a user can disown a shared key they did not make, and its
// machines are removed from the start).
func TestDisowningAKeyRemovesOnlyTheMachinesItAloneCertified(t *testing.T) {
	u := newPasskeyUser(t, "ann")
	c1 := u.cert(t, "one", nil, nil)
	hostile := u.cert(t, "hostile", &c1, nil)
	mine, theirs := stateKeyFrom("ann/laptop"), stateKeyFrom("eve/box")
	machines := []MachineCert{
		u.certify(t, "one", 1, mine, "laptop", 1),
		u.certify(t, "hostile", 2, mine, "renamed by a hostile key", 9),
		u.certify(t, "hostile", 2, theirs, "box", 2),
	}
	hh := hostile.Hash()

	plain := u.cert(t, "next", &hostile, nil)
	s := Resolve(u.id(t), RecordSet{Shared: []SharedKeyCert{c1, hostile, plain}, Machines: machines})
	if ms := s.Machines[theirs.id]; ms == nil || ms.Removed || ms.Current {
		t.Fatalf("superseded without disowning, the hostile key's machine is not only suspended: %+v", ms)
	}

	disowning := u.cert(t, "next", &hostile, &hh)
	s = Resolve(u.id(t), RecordSet{Shared: []SharedKeyCert{c1, hostile, disowning}, Machines: machines})
	if !s.Disowned[2] || len(s.Disowned) != 1 {
		t.Fatalf("the disowned versions are %v, want version 2 alone", s.Disowned)
	}
	th := s.Machines[theirs.id]
	if th == nil || !th.Removed || !th.Disowned {
		t.Fatalf("the machine the disowned key alone certified is not removed from the start: %+v", th)
	}
	if th.counts("r", 1) {
		t.Fatal("a turn of the disowned key's machine counts")
	}
	my := s.Machines[mine.id]
	if my == nil || my.Removed || my.Disowned {
		t.Fatalf("the user's own machine, which the hostile key certified too, was removed: %+v", my)
	}
	if my.Cert.Name != "laptop" || my.Cert.SharedVersion != 1 {
		t.Fatalf("the user's machine is named by the disowned key's certificate: %+v", my.Cert)
	}
	if my.Current {
		t.Fatal("the user's machine is current before the user certifies it under the new key")
	}
	if _, err := s.Check(Chain{Shared: hostile, Machine: machines[2]}, theirs.id); err == nil || !strings.Contains(err.Error(), "disowned") {
		t.Fatalf("the disowned key's machine was not refused as disowned: %v", err)
	}
	if standingDisowned.markText() == "" {
		t.Fatal("a disowned machine's turn is shown with no mark")
	}

	// The user's machine certified again under the new key is current, and the disowned
	// key's machine certified under it is restored by nothing.
	again := append(machines, u.certify(t, "next", 3, mine, "laptop", 1), u.certify(t, "next", 3, theirs, "box", 3))
	s = Resolve(u.id(t), RecordSet{Shared: []SharedKeyCert{c1, hostile, disowning}, Machines: again})
	if ms := s.Machines[mine.id]; !ms.Current || ms.Removed {
		t.Fatalf("the user's machine certified under the new key is not current: %+v", ms)
	}
	if ms := s.Machines[theirs.id]; !ms.Removed || !ms.Disowned {
		t.Fatalf("a later certificate restored the disowned key's machine: %+v", ms)
	}
}

// A certificate disowns the key it names and every key after it before itself, so a
// user who finds two keys in a row that they did not make disowns both with one
// certificate, and the machines of the earlier one are removed too (D-314).
func TestDisowningAKeyDisownsEveryKeyAfterIt(t *testing.T) {
	u := newPasskeyUser(t, "ann")
	c1 := u.cert(t, "one", nil, nil)
	h1 := u.cert(t, "hostile-1", &c1, nil)
	h2 := u.cert(t, "hostile-2", &h1, nil)
	first, second := stateKeyFrom("eve/first"), stateKeyFrom("eve/second")
	machines := []MachineCert{
		u.certify(t, "hostile-1", 2, first, "first", 2),
		u.certify(t, "hostile-2", 3, second, "second", 3),
	}
	from := h1.Hash()
	mine := u.cert(t, "mine", &h2, &from)
	s := Resolve(u.id(t), RecordSet{Shared: []SharedKeyCert{c1, h1, h2, mine}, Machines: machines})
	if !s.Disowned[2] || !s.Disowned[3] || s.Disowned[1] || s.Disowned[4] {
		t.Fatalf("disowned %v, want versions 2 and 3", s.Disowned)
	}
	for _, m := range []stateKey{first, second} {
		if ms := s.Machines[m.id]; ms == nil || !ms.Removed || !ms.Disowned {
			t.Errorf("a machine of a disowned key in the run is not removed: %+v", ms)
		}
	}
}
