package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"testing"
)

// A user whose master key is a passkey, with machines named as the other tests name theirs, so
// that hashes are the same on every run.
type passkeyUser struct {
	name string
	key  *softPasskey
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
	registerTestPasskey(p)
	return &passkeyUser{name: name, key: p}
}

func (u *passkeyUser) id(t testing.TB) string { return u.key.ID(t) }

// custody is the passkey's custody record of the machine m, named name, with serial, signed by m
// as well (D-445, a machine's certificate is the custody record its user's passkey signs).
func (u *passkeyUser) custody(t testing.TB, m stateKey, name string, serial uint64) MachineCustody {
	t.Helper()
	return signedTestCustody(t, u.key, NewCustody(u.id(t), m.id, name, serial, CustodyControlled), m.priv)
}

// chain is m's chain: its custody record under name and the user's stamp.
func (u *passkeyUser) chain(t testing.TB, m stateKey, name string) Chain {
	t.Helper()
	c := u.custody(t, m, name, 1)
	return Chain{Custody: &c, Stamp: testStamp(t, u.id(t))}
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

// A removal notice the passkey signed removes the machine it names, a machine the notice's own
// page runs on included, with no rank against the machine's certificate (D-224, a conflict between
// identity records goes to the higher serial, then to the lowest hash), and none of the machine's
// events counts until a room's cutoff is posted (D-220, a removal is a notice, and each room's
// cutoff is an event the user's machines post).
func TestThePasskeysRemovalOfAMachineTakesEffect(t *testing.T) {
	u := newPasskeyUser(t, "ann")
	m := stateKeyFrom("ann/lost")
	chain := u.chain(t, m, "lost")
	rem := u.remove(t, m.id)
	s := Resolve(u.id(t), RecordSet{
		Custody:  []MachineCustody{*chain.Custody},
		Removals: []Removal{rem},
	})
	if ms := s.Machines[m.id]; ms == nil || !ms.Removed || ms.Retired {
		t.Fatalf("the passkey's removal did not remove the machine: %+v", ms)
	}
	if s.Counts(m.id, m.id, "r", 1) {
		t.Fatal("a removed machine's event counted with no cutoff posted")
	}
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
	unread := rem
	unread.Cutoffs = []SealedCutoff{{Room: "AA", Last: "AA"}}
	for name, r := range map[string]Removal{
		"a notice whose answer changed after signing": changed,
		"a notice signed by another passkey":          byEve,
		"a notice with no assertion":                  unsigned,
		"a notice whose sealed cutoffs do not read":   unread,
	} {
		if err := r.Verify(); err == nil {
			t.Errorf("%s verified", name)
		}
	}
}

// A retirement leaves the events of the key it retires counting until a cutoff following from it
// counts, then counts them up to the highest such cutoff, so that an event the old key signs past
// what any machine of the user's held never counts, refuses the key for a live act, and counts only
// when signed through a restore record (D-397, a first run's records are signed by one
// passkey assertion; D-367, a machine restored from a copy taken while it ran is
// given a new key, and its old key is retired). A removal beside it limits the machine as it would
// alone.
func TestARetirementBoundsTheOldKeyAtTheHighestCutoffAndCountsOnlyThroughARestore(t *testing.T) {
	u := newPasskeyUser(t, "ret")
	m := stateKeyFrom("ret/old")
	chain := u.chain(t, m, "server")
	ret := u.retire(t, m.id)
	rs := RecordSet{Custody: []MachineCustody{*chain.Custody}, Removals: []Removal{ret}}
	s := Resolve(u.id(t), rs)
	if ms := s.Machines[m.id]; ms == nil || !ms.Removed || !ms.Retired || !s.Counts(m.id, m.id, "r", 99) {
		t.Fatalf("a retired key's events do not count before any cutoff of its retirement: %+v", ms)
	}
	if _, err := s.Check(chain, m.id); err == nil {
		t.Fatal("a retired key's live act was accepted")
	}

	// Two of the user's machines post the retirement's cutoffs, one from a copy that holds fewer
	// of the old key's turns. The higher counts, and nothing past it does.
	restored, laptop := stateKeyFrom("ret/new"), stateKeyFrom("ret/laptop")
	rs.Custody = append(rs.Custody, *u.chain(t, restored, "server").Custody, *u.chain(t, laptop, "laptop").Custody)
	s = Resolve(u.id(t), rs)
	retH := ret.Hash()
	s.Cutoffs = []RoomCutoff{
		{Room: "r", Machine: m.id, Notice: retH, Last: 3, Poster: restored.id, PosterSeq: 1},
		{Room: "r", Machine: m.id, Notice: retH, Last: 5, Poster: laptop.id, PosterSeq: 1},
	}
	for seq, want := range map[int64]bool{1: true, 4: true, 5: true, 6: false, 99: false} {
		if got := s.Counts(m.id, m.id, "r", seq); got != want {
			t.Errorf("the retired key's event %d counts: %v, want %v", seq, got, want)
		}
	}
	if !s.PastCutoff(m.id, "r", 99) {
		t.Error("an event the retired key signed past every cutoff is not past its cutoff")
	}
	if !s.Counts(m.id, m.id, "other", 99) {
		t.Error("a cutoff in one room bounds the retired key in another")
	}
	// A cutoff the old key posts for another removed machine counts for nothing while no cutoff of
	// its own retirement counts in the room, and counts within its bound once one does.
	other := stateKeyFrom("ret/other")
	rs.Custody = append(rs.Custody, *u.chain(t, other, "desk").Custody)
	gone := u.remove(t, other.id)
	rs.Removals = append(rs.Removals, gone)
	byOld := RoomCutoff{Room: "q", Machine: other.id, Notice: gone.Hash(), Last: 0, Poster: m.id, PosterSeq: 2}
	s = Resolve(u.id(t), rs)
	s.Cutoffs = []RoomCutoff{byOld}
	if s.keyStanding(other.id, "q", 1) != keyAwaitingCutoff || s.hasCutoff("q", gone.Hash()) {
		t.Error("a cutoff the retired key posted with no bound of its own counted")
	}
	s.Cutoffs = append(s.Cutoffs, RoomCutoff{Room: "q", Machine: m.id, Notice: retH, Last: 3, Poster: laptop.id, PosterSeq: 1})
	if !s.PastCutoff(other.id, "q", 1) || !s.hasCutoff("q", gone.Hash()) {
		t.Error("a cutoff the retired key posted within its bound does not count")
	}
	rs.Removals = rs.Removals[:len(rs.Removals)-1]
	rs.Custody = rs.Custody[:len(rs.Custody)-1]
	s = Resolve(u.id(t), rs)
	s.Cutoffs = []RoomCutoff{
		{Room: "r", Machine: m.id, Notice: retH, Last: 3, Poster: restored.id, PosterSeq: 1},
		{Room: "r", Machine: m.id, Notice: retH, Last: 5, Poster: laptop.id, PosterSeq: 1},
	}

	// A cutoff of the retirement that the old key posts itself counts for nothing.
	s.Cutoffs = append(s.Cutoffs, RoomCutoff{Room: "r", Machine: m.id, Notice: retH, Last: 1000, Poster: m.id, PosterSeq: 2})
	if s.Counts(m.id, m.id, "r", 99) {
		t.Error("the retired key raised its own bound")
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
	next := stateKeyFrom("me/next").id
	for name, r := range map[string]Removal{
		"a retirement naming a next default":      {Scheme: removalScheme, User: u.id(t), Machine: m.id, Retirement: true, NextDefault: next, NextDefaultCounter: 2},
		"a next default that is the removed one":  {Scheme: removalScheme, User: u.id(t), Machine: m.id, NextDefault: m.id, NextDefaultCounter: 2},
		"a next default that is no machine's key": {Scheme: removalScheme, User: u.id(t), Machine: m.id, NextDefault: "laptop", NextDefaultCounter: 2},
		"a next default with no counter":          {Scheme: removalScheme, User: u.id(t), Machine: m.id, NextDefault: next},
		"a counter with no next default":          {Scheme: removalScheme, User: u.id(t), Machine: m.id, NextDefaultCounter: 2},
		"a counter at the bound":                  {Scheme: removalScheme, User: u.id(t), Machine: m.id, NextDefault: next, NextDefaultCounter: maxListCounter},
	} {
		if r.checkShape() == nil {
			t.Errorf("%s has a shape", name)
		}
	}
	if _, err := NewNamedRemoval(u.id(t), m.id, false, nil, next, 2); err != nil {
		t.Errorf("a removal naming another machine as the next default: %v", err)
	}
}

func TestARemovalForAnotherUserIsRefused(t *testing.T) {
	u, v := newPasskeyUser(t, "me"), newPasskeyUser(t, "them")
	m := stateKeyFrom("me/m")
	r := v.remove(t, m.id)
	s := Resolve(u.id(t), RecordSet{
		Custody:  []MachineCustody{u.custody(t, m, "laptop", 1)},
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
		Custody:  []MachineCustody{u.custody(t, m, "laptop", 1)},
		Removals: []Removal{r},
	})
	if _, ok := s.Removals[[32]byte{}]; ok || len(s.Removals) != 0 {
		t.Fatal("a removal under an unknown scheme entered Removals")
	}
	if s.Machines[m.id].Removed {
		t.Fatal("a removal under an unknown scheme took effect")
	}
	wantDiscarded(t, s, [32]byte{}, "removal", "upgrade")
	if !s.Lacks([][32]byte{{}}) {
		t.Fatal("the zero hash reads as a removal this state holds")
	}
}

func TestARemovalArrivingBeforeItsMachinesCustodyRecordWaitsForIt(t *testing.T) {
	u := newPasskeyUser(t, "before")
	m := stateKeyFrom("before/m")
	r := u.remove(t, m.id)
	chain := u.chain(t, m, "laptop")
	rs := RecordSet{Removals: []Removal{r}}

	s := Resolve(u.id(t), rs)
	if _, ok := s.Removals[r.Hash()]; !ok {
		t.Fatal("a valid removal of a machine whose custody record is not held was dropped")
	}
	if _, err := s.Check(chain, m.id); err == nil {
		t.Fatal("the chain of a machine with a removal held was accepted")
	}
	rs.Custody = []MachineCustody{*chain.Custody}
	if s = Resolve(u.id(t), rs); !s.Machines[m.id].Removed {
		t.Fatalf("machine = %+v once its custody record arrived, want removed", s.Machines[m.id])
	}
}

func TestLacksNamesAnUnknownRemoval(t *testing.T) {
	u := newPasskeyUser(t, "lacks")
	m := stateKeyFrom("lacks/m")
	r := u.remove(t, m.id)
	s := Resolve(u.id(t), RecordSet{Removals: []Removal{r}})
	other := u.remove(t, stateKeyFrom("lacks/n").id)
	for _, c := range []struct {
		removals [][32]byte
		want     bool
	}{
		{nil, false},
		{[][32]byte{r.Hash()}, false},
		{[][32]byte{r.Hash(), other.Hash()}, true},
	} {
		if got := s.Lacks(c.removals); got != c.want {
			t.Errorf("Lacks(%d removals) = %v, want %v", len(c.removals), got, c.want)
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
	r21, err := NewRemoval(user, shared, true)
	if err != nil {
		t.Fatal(err)
	}
	named := Removal{Scheme: removalScheme, User: user, Machine: shared, Cutoffs: []SealedCutoff{
		{Room: "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8", Last: "AAECAwQFBgc"}}}
	retire, err := NewRetirement(user, shared)
	if err != nil {
		t.Fatal(err)
	}
	next, err := NewNamedRemoval(user, shared, false, nil, "ed25519:AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8", 7)
	if err != nil {
		t.Fatal(err)
	}
	invite := LinkInvite{Scheme: linkInviteScheme, User: user, Room: "AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8", RoomName: "misty-canyon",
		Invitation: "aW52aXRhdGlvbi12YWx1ZQ", At: 1767000000, Label: "Ben", Theirs: true, FromPage: true, Salt: "c2FsdA"}
	if got, want := invite.shownDigest(), "zwZ_nkO3JW4L1jQ1Sx9AfaT6C3HeGOX5qnif-klXmkE"; got != want {
		t.Errorf("what the signing page shows beside an invitation digests to %s, want %s", got, want)
	}
	invite.Shown = invite.shownDigest()
	for name, got := range map[string][32]byte{"r21": r21.Hash(), "r21named": named.Hash(), "r21retire": retire.Hash(), "r21next": next.Hash(), "l24": invite.Hash()} {
		if want := frozenPasskeyHashes[name]; hex.EncodeToString(got[:]) != want {
			t.Errorf("%s hashes to %x, want %s", name, got, want)
		}
	}
}

var frozenPasskeyHashes = map[string]string{
	"r21":       "c81b3c02009b423da74383806c8ca6c1edff87f64b75a39b4478bd8a1c0cc6a0",
	"r21named":  "c9339cff8970d685ed5ecf60b34b7378f8b41816be799755d498b3813184dd33",
	"r21retire": "c8622254a13cdfa2c9f9217cebc539e062a7eccec3717c69632aba5aeda47905",
	"r21next":   "6a7dd140537b155a1f2db158132eef9ee0d200085d6e1acba125169537865d27",
	"l24":       "e9905d1dc5f3c272a32ad3f0847a3530851c0defeb3ea6a825f1c9b10dfe953b",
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
	room, err := createTestRoom(m, stateKeyFrom("me").id, false)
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

// A machine speaks for a passkey's user with its custody record alone, which the user's passkey
// and the machine both signed, and a removal notice ends it (D-445, a machine's certificate is the
// custody record its user's passkey signs, and a user has no shared key).
func TestAMachineSpeaksForAPasskeysUserThroughItsCustodyRecord(t *testing.T) {
	u := newPasskeyUser(t, "ann")
	laptop := stateKeyFrom("ann/laptop")
	chain := u.chain(t, laptop, "laptop")
	link, err := chain.Verify(u.id(t), laptop.id)
	if err != nil {
		t.Fatalf("the chain does not verify: %v", err)
	}
	if link.Name != "laptop" || link.Kind != KindMachine || link.Serial != 1 || link.Custody == nil {
		t.Fatalf("the link says %+v", link)
	}
	if _, err := Resolve(u.id(t), RecordSet{}).Check(chain, laptop.id); err != nil {
		t.Fatalf("a state that holds none of the user's records refuses the machine: %v", err)
	}
	if _, err := chain.Verify(u.id(t), stateKeyFrom("ann/desk").id); err == nil {
		t.Fatal("the chain verified for a key other than the one its custody record names")
	}
	unsigned := *chain.Custody
	unsigned.Signature = ""
	if _, err := (Chain{Custody: &unsigned}).Verify(u.id(t), laptop.id); err == nil {
		t.Fatal("a custody record the machine did not sign verified")
	}
	if _, err := (Chain{}).Verify(u.id(t), laptop.id); err == nil {
		t.Fatal("a chain with no custody record verified")
	}
}
