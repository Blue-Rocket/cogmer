package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"fmt"
	"math/rand"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// Keys here come from a name, so each test sees the same keys and the same
// hashes on every run, and which of two records has the lower hash is computed
// rather than assumed.

type stateKey struct {
	priv ed25519.PrivateKey
	pub  ed25519.PublicKey
	id   string
}

func stateKeyFrom(name string) stateKey {
	seed := sha256.Sum256([]byte("idstate-test/" + name))
	priv := ed25519.NewKeyFromSeed(seed[:])
	pub := priv.Public().(ed25519.PublicKey)
	return stateKey{priv, pub, PeerIDFromPublic(pub)}
}

type stateUser struct {
	name   string
	master stateKey
	shared map[uint64]stateKey
}

func newStateUser(name string) *stateUser {
	return &stateUser{name: name, master: stateKeyFrom(name + "/master"), shared: map[uint64]stateKey{}}
}

func (u *stateUser) id() string { return u.master.id }

// sharedKey is the user's shared key of version v, made on first use.
func (u *stateUser) sharedKey(v uint64) stateKey {
	k, ok := u.shared[v]
	if !ok {
		k = stateKeyFrom(fmt.Sprintf("%s/shared/%d", u.name, v))
		u.shared[v] = k
	}
	return k
}

func (u *stateUser) share(v uint64) SharedKeyCert {
	return CertifySharedKey(u.master.priv, v, u.sharedKey(v).pub)
}

func (u *stateUser) certify(v uint64, m stateKey, kind, name string, serial uint64) MachineCert {
	return CertifyMachine(u.sharedKey(v).priv, u.id(), v, m.pub, kind, name, serial)
}

func hashLess(a, b [32]byte) bool { return bytes.Compare(a[:], b[:]) < 0 }

func discardedFor(s *UserState, h [32]byte) (Discarded, bool) {
	for _, d := range s.Discarded {
		if d.Hash == h {
			return d, true
		}
	}
	return Discarded{}, false
}

func wantDiscarded(t *testing.T, s *UserState, h [32]byte, kind, reason string) {
	t.Helper()
	d, ok := discardedFor(s, h)
	if !ok {
		t.Fatalf("%s record %x is not discarded; discarded: %+v", kind, h[:4], s.Discarded)
	}
	if d.Kind != kind || !strings.Contains(d.Reason, reason) {
		t.Fatalf("discarded as %q %q, want %q containing %q", d.Kind, d.Reason, kind, reason)
	}
}

func TestPrevailsOrdersByTheHigherSerialThenTheLowestHash(t *testing.T) {
	lo, hi := [32]byte{1}, [32]byte{2}
	named := []struct {
		what string
		a, b Claim
	}{
		{"the higher serial, whatever the hash", Claim{2, hi}, Claim{1, lo}},
		{"the lower hash at one serial", Claim{1, lo}, Claim{1, hi}},
	}
	for _, n := range named {
		if !Prevails(n.a, n.b) || Prevails(n.b, n.a) {
			t.Errorf("want %s", n.what)
		}
	}
	same := Claim{1, lo}
	if Prevails(same, same) {
		t.Error("a claim prevails over an identical one")
	}
}

func TestTwoSharedKeysForOneVersionGoToTheLowestHash(t *testing.T) {
	u := newStateUser("rival")
	a := u.share(1)
	keyA := u.sharedKey(1)
	keyB := stateKeyFrom("rival/shared/other")
	b := CertifySharedKey(u.master.priv, 1, keyB.pub)

	win, lose, winKey, loseKey := a, b, keyA, keyB
	if hashLess(b.Hash(), a.Hash()) {
		win, lose, winKey, loseKey = b, a, keyB, keyA
	}
	m1, m2 := stateKeyFrom("rival/m1"), stateKeyFrom("rival/m2")
	byWinner := CertifyMachine(winKey.priv, u.id(), 1, m1.pub, KindMachine, "by winner", 1)
	byLoser := CertifyMachine(loseKey.priv, u.id(), 1, m2.pub, KindMachine, "by loser", 2)

	s := Resolve(u.id(), RecordSet{Shared: []SharedKeyCert{lose, win}, Machines: []MachineCert{byLoser, byWinner}})
	if s.SharedKeys[1] != win.SharedKey {
		t.Fatalf("version 1 went to %.24s, want the lower hash %.24s", s.SharedKeys[1], win.SharedKey)
	}
	wantDiscarded(t, s, lose.Hash(), "shared", "D-224")
	if _, ok := s.Machines[m1.id]; !ok {
		t.Error("the machine certified by the winning key is missing")
	}
	if _, ok := s.Machines[m2.id]; ok {
		t.Error("a machine certified by the losing key was kept")
	}
	wantDiscarded(t, s, byLoser.Hash(), "machine", "not signed by the winning shared key")
}

func TestTheCurrentVersionIsTheHighestWithAWinner(t *testing.T) {
	u := newStateUser("versions")
	if s := Resolve(u.id(), RecordSet{}); s.Current != 0 {
		t.Fatalf("Current with no records = %d, want 0", s.Current)
	}
	thief := stateKeyFrom("versions/thief")
	forged := CertifySharedKey(thief.priv, 9, stateKeyFrom("versions/forged").pub)
	forged.User = u.id()
	s := Resolve(u.id(), RecordSet{Shared: []SharedKeyCert{u.share(1), u.share(5), u.share(3), forged}})
	if s.Current != 5 {
		t.Fatalf("Current = %d, want 5", s.Current)
	}
	if len(s.SharedKeys) != 3 {
		t.Fatalf("SharedKeys = %v, want versions 1, 3 and 5", s.SharedKeys)
	}
	wantDiscarded(t, s, forged.Hash(), "shared", "signature does not match")
}

func TestAMachineRecertifiedUnderAHigherVersionTakesThatCert(t *testing.T) {
	u := newStateUser("recert")
	m1, m2 := stateKeyFrom("recert/m1"), stateKeyFrom("recert/m2")
	rs := RecordSet{Shared: []SharedKeyCert{u.share(1), u.share(2)}}
	old := u.certify(1, m1, KindMachine, "laptop", 1)
	rs.Machines = []MachineCert{u.certify(2, m1, KindMachine, "laptop", 3), old, u.certify(1, m2, KindMachine, "desktop", 2)}

	s := Resolve(u.id(), rs)
	if got := s.Machines[m1.id]; got.Cert.SharedVersion != 2 || !got.Current {
		t.Fatalf("recertified machine = %+v, want its version 2 cert and current", got)
	}
	if got := s.Machines[m2.id]; got.Current {
		t.Fatal("a machine left on version 1 is current under version 2")
	}
	wantDiscarded(t, s, old.Hash(), "machine", "superseded")
}

// A rename certifies a machine again under a new serial, so the highest serial
// wins whatever the hashes say. The pair below is chosen so that the renamed
// certificate has the higher hash, which the old rule, the lowest hash alone,
// would have given to the old name.
func TestAMachinesHighestSerialWinsUnderOneVersion(t *testing.T) {
	u := newStateUser("twin")
	m := stateKeyFrom("twin/m")
	old := u.certify(1, m, KindMachine, "old name", 4)
	var renamed MachineCert
	for i := 0; ; i++ {
		renamed = u.certify(1, m, KindMachine, fmt.Sprintf("new name %d", i), 5)
		if hashLess(old.Hash(), renamed.Hash()) {
			break
		}
	}
	for _, order := range [][]MachineCert{{old, renamed}, {renamed, old}} {
		s := Resolve(u.id(), RecordSet{Shared: []SharedKeyCert{u.share(1)}, Machines: order})
		if got := s.Machines[m.id].Cert; got != renamed {
			t.Fatalf("machine took %q, want the rename %q", got.Name, renamed.Name)
		}
		wantDiscarded(t, s, old.Hash(), "machine", "superseded")
	}
}

func TestTwoCertsForOneMachineWithOneSerialGoToTheLowestHash(t *testing.T) {
	u := newStateUser("twin")
	m := stateKeyFrom("twin/m")
	a := u.certify(1, m, KindMachine, "one name", 4)
	b := u.certify(1, m, KindMachine, "another name", 4)
	win, lose := a, b
	if hashLess(b.Hash(), a.Hash()) {
		win, lose = b, a
	}
	s := Resolve(u.id(), RecordSet{Shared: []SharedKeyCert{u.share(1)}, Machines: []MachineCert{lose, win}})
	if got := s.Machines[m.id].Cert; got != win {
		t.Fatalf("machine took %q, want the lower hash %q", got.Name, win.Name)
	}
	wantDiscarded(t, s, lose.Hash(), "machine", "superseded")
}

func TestRecordsForAnotherUserAreDiscardedAndDuplicatesCountOnce(t *testing.T) {
	u, v := newStateUser("mine"), newStateUser("theirs")
	m := stateKeyFrom("mine/m")
	theirShared := v.share(1)
	theirMachine := v.certify(1, m, KindMachine, "theirs", 1)
	mine := u.certify(1, m, KindMachine, "laptop", 1)
	s := Resolve(u.id(), RecordSet{
		Shared:   []SharedKeyCert{u.share(1), u.share(1), theirShared},
		Machines: []MachineCert{mine, mine, theirMachine},
	})
	if len(s.Discarded) != 2 {
		t.Fatalf("discarded %+v, want only the other user's two records", s.Discarded)
	}
	wantDiscarded(t, s, theirShared.Hash(), "shared", "another user")
	wantDiscarded(t, s, theirMachine.Hash(), "machine", "another user")
	if s.Machines[m.id].Cert != mine {
		t.Fatal("the user's own certificate is not the machine's")
	}
}

func TestAMachineCertWithNoSharedKeyOfItsVersionIsDiscarded(t *testing.T) {
	u := newStateUser("early")
	u.share(2)
	m := stateKeyFrom("early/m")
	c := u.certify(2, m, KindMachine, "laptop", 1)
	s := Resolve(u.id(), RecordSet{Machines: []MachineCert{c}})
	wantDiscarded(t, s, c.Hash(), "machine", "no valid shared-key certificate for version 2")
}

func TestListGivesTheMachinesNotRemovedBySerialThenKey(t *testing.T) {
	u := newStateUser("list")
	a, b, c := stateKeyFrom("list/a"), stateKeyFrom("list/b"), stateKeyFrom("list/c")
	ca := u.certify(1, a, KindMachine, "a", 2)
	cb := u.certify(1, b, KindMachine, "b", 1)
	cc := u.certify(1, c, KindMachine, "c", 2)
	s := Resolve(u.id(), RecordSet{
		Shared:   []SharedKeyCert{u.share(1)},
		Machines: []MachineCert{ca, cc, cb},
	})
	want := []MachineCert{cb, ca, cc}
	if a.id > c.id {
		want = []MachineCert{cb, cc, ca}
	}
	if got := s.List(); !reflect.DeepEqual(got, want) {
		var names []string
		for _, g := range got {
			names = append(names, g.Name)
		}
		t.Fatalf("List = %v", names)
	}
}

func TestCheckRefusesWhatTheStateKnowsBetter(t *testing.T) {
	u := newStateUser("check")
	m, unheard := stateKeyFrom("check/m"), stateKeyFrom("check/unheard")
	shared := u.share(1)
	rival := stateKeyFrom("check/shared/rival")
	rivalCert := CertifySharedKey(u.master.priv, 1, rival.pub)
	winner, loser, winKey, loseKey := shared, rivalCert, u.sharedKey(1), rival
	if hashLess(rivalCert.Hash(), shared.Hash()) {
		winner, loser, winKey, loseKey = rivalCert, shared, rival, u.sharedKey(1)
	}
	cm := CertifyMachine(winKey.priv, u.id(), 1, m.pub, KindMachine, "laptop", 1)
	s := Resolve(u.id(), RecordSet{
		Shared:   []SharedKeyCert{shared, rivalCert},
		Machines: []MachineCert{cm},
	})

	if link, err := s.Check(Chain{Shared: winner, Machine: cm}, m.id); err != nil || link.Machine != m.id {
		t.Fatalf("a good chain: %v", err)
	}
	cu := CertifyMachine(winKey.priv, u.id(), 1, unheard.pub, KindMachine, "new", 4)
	if _, err := s.Check(Chain{Shared: winner, Machine: cu}, unheard.id); err != nil {
		t.Fatalf("a chain for a machine not heard of yet: %v", err)
	}
	later := u.share(7)
	cl := u.certify(7, unheard, KindMachine, "new", 4)
	if _, err := s.Check(Chain{Shared: later, Machine: cl}, unheard.id); err != nil {
		t.Fatalf("a chain under a version not held yet: %v", err)
	}
	cx := CertifyMachine(loseKey.priv, u.id(), 1, m.pub, KindMachine, "laptop", 1)
	if _, err := s.Check(Chain{Shared: loser, Machine: cx}, m.id); err == nil || !strings.Contains(err.Error(), "lost") {
		t.Fatalf("a chain whose shared-key certificate lost: %v", err)
	}
	if _, err := s.Check(Chain{Shared: winner, Machine: cm}, unheard.id); err == nil {
		t.Fatal("a chain that does not end at the signer was accepted")
	}
}

func TestResolveDoesNotDependOnTheOrderOfRecords(t *testing.T) {
	u := newStateUser("order")
	m1, m2, m3, cloud := stateKeyFrom("order/m1"), stateKeyFrom("order/m2"), stateKeyFrom("order/m3"), stateKeyFrom("order/cloud")
	rivalKey := stateKeyFrom("order/rival")
	rs := RecordSet{
		Shared: []SharedKeyCert{u.share(1), u.share(2), u.share(1),
			CertifySharedKey(u.master.priv, 2, rivalKey.pub), newStateUser("order/x").share(1)},
		Machines: []MachineCert{
			u.certify(1, m1, KindMachine, "m1", 1), u.certify(2, m1, KindMachine, "m1", 4),
			u.certify(2, m2, KindMachine, "m2", 2), u.certify(2, m2, KindMachine, "m2 again", 2),
			u.certify(1, m3, KindMachine, "m3", 3), u.certify(1, m3, KindMachine, "m3 renamed", 6),
			CertifyMachine(rivalKey.priv, u.id(), 2, cloud.pub, KindMachine, "cloud", 5),
			u.certify(2, cloud, KindMachine, "cloud", 5),
		},
	}

	want := Resolve(u.id(), rs)
	if len(want.Discarded) < 5 {
		t.Fatalf("the set does not exercise what it should: %d discarded", len(want.Discarded))
	}
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 50; i++ {
		var shuffled RecordSet
		shuffled.Shared = append([]SharedKeyCert{}, rs.Shared...)
		shuffled.Machines = append([]MachineCert{}, rs.Machines...)
		shuffled.Removals = append([]Removal{}, rs.Removals...)
		rng.Shuffle(len(shuffled.Shared), func(i, j int) { shuffled.Shared[i], shuffled.Shared[j] = shuffled.Shared[j], shuffled.Shared[i] })
		rng.Shuffle(len(shuffled.Machines), func(i, j int) {
			shuffled.Machines[i], shuffled.Machines[j] = shuffled.Machines[j], shuffled.Machines[i]
		})
		rng.Shuffle(len(shuffled.Removals), func(i, j int) {
			shuffled.Removals[i], shuffled.Removals[j] = shuffled.Removals[j], shuffled.Removals[i]
		})
		if got := Resolve(u.id(), shuffled); !reflect.DeepEqual(got, want) {
			t.Fatalf("order %d resolved differently:\n got %+v\nwant %+v", i, got, want)
		}
	}
	if !sort.SliceIsSorted(want.Discarded, func(i, j int) bool {
		return want.Discarded[i].Kind < want.Discarded[j].Kind
	}) {
		t.Fatal("Discarded is not sorted by kind")
	}
}

func TestAMachineNotUnderTheCurrentKeyIsSuspendedUntilCertifiedAgain(t *testing.T) {
	u := newStateUser("suspend")
	known, unknown := stateKeyFrom("suspend/known"), stateKeyFrom("suspend/unknown")
	rs := RecordSet{
		Shared: []SharedKeyCert{u.share(1), u.share(2)},
		Machines: []MachineCert{
			u.certify(1, known, KindMachine, "laptop", 1), u.certify(2, known, KindMachine, "laptop", 1),
			u.certify(1, unknown, KindMachine, "added by a thief", 2),
		},
	}
	s := Resolve(u.id(), rs)
	if !s.Counts(known.id, known.id, "room-a", 1) {
		t.Fatal("a machine certified under the current key did not count")
	}
	if s.Counts(unknown.id, unknown.id, "room-a", 1) {
		t.Fatal("a machine left under the old key counted, so a machine a thief added would stay in the transcript")
	}
	oldChain := Chain{Shared: u.share(1), Machine: u.certify(1, unknown, KindMachine, "added by a thief", 2)}
	if _, err := s.Check(oldChain, unknown.id); err == nil || !strings.Contains(err.Error(), "suspended") {
		t.Fatalf("a suspended machine's chain was not refused as suspended: %v", err)
	}
	// The known machine presenting its old chain is still current here.
	if _, err := s.Check(Chain{Shared: u.share(1), Machine: u.certify(1, known, KindMachine, "laptop", 1)}, known.id); err != nil {
		t.Fatalf("a machine certified again under the current key was refused for presenting its old chain: %v", err)
	}

	rs.Machines = append(rs.Machines, u.certify(2, unknown, KindMachine, "mine after all", 2))
	s = Resolve(u.id(), rs)
	if !s.Counts(unknown.id, unknown.id, "room-a", 1) {
		t.Fatal("certifying a suspended machine under the current key did not restore it")
	}
}

func TestASuspendedMachinesEventChainPassesCheckEventAndCountsForNothing(t *testing.T) {
	u := newStateUser("eventsusp")
	m := stateKeyFrom("eventsusp/m")
	cert := u.certify(1, m, KindMachine, "laptop", 1)
	s := Resolve(u.id(), RecordSet{Shared: []SharedKeyCert{u.share(1), u.share(2)}, Machines: []MachineCert{cert}})
	chain := Chain{Shared: u.share(1), Machine: cert}
	if _, err := s.CheckEvent(chain, m.id); err != nil {
		t.Fatalf("a suspended machine's event chain was refused: %v", err)
	}
	if s.Counts(m.id, m.id, "room-a", 1) {
		t.Fatal("a suspended machine's event counted")
	}
	if _, err := s.Check(chain, m.id); err == nil {
		t.Fatal("a suspended machine's live act was accepted")
	}
}

func TestAChainWhoseSharedCertificateLostFailsCheckEventAndCheck(t *testing.T) {
	u := newStateUser("eventlost")
	m := stateKeyFrom("eventlost/m")
	a := u.share(1)
	rival := stateKeyFrom("eventlost/shared/rival")
	b := CertifySharedKey(u.master.priv, 1, rival.pub)
	loser, loseKey := b, rival
	if hashLess(b.Hash(), a.Hash()) {
		loser, loseKey = a, u.sharedKey(1)
	}
	s := Resolve(u.id(), RecordSet{Shared: []SharedKeyCert{a, b}})
	chain := Chain{Shared: loser, Machine: CertifyMachine(loseKey.priv, u.id(), 1, m.pub, KindMachine, "laptop", 1)}
	if _, err := s.CheckEvent(chain, m.id); err == nil || !strings.Contains(err.Error(), "lost") {
		t.Errorf("CheckEvent accepted a chain under a losing shared key: %v", err)
	}
	if _, err := s.Check(chain, m.id); err == nil || !strings.Contains(err.Error(), "lost") {
		t.Errorf("Check accepted a chain under a losing shared key: %v", err)
	}
	if _, err := s.CheckEvent(chain, stateKeyFrom("eventlost/other").id); err == nil {
		t.Error("CheckEvent accepted a chain that does not end at the signer")
	}
}

func TestMergeListChangesTakesTheHighestCounterThenTheLowestHash(t *testing.T) {
	u := newStateUser("lists")
	m1, m2 := stateKeyFrom("lists/m1"), stateKeyFrom("lists/m2")
	entry := "colleague:" + stateKeyFrom("lists/ana").id
	low := SignListChange(m1.priv, u.id(), entry, `{"label":"Ana"}`, 3)
	high := SignListChange(m2.priv, u.id(), entry, `{"label":"Ana B"}`, 4)
	got := MergeListChanges(u.id(), []ListChange{high, low})
	if got[entry] != high {
		t.Fatalf("entry settled on counter %d, want the higher counter 4", got[entry].Counter)
	}

	a := SignListChange(m1.priv, u.id(), entry, `{"label":"one"}`, 4)
	b := SignListChange(m2.priv, u.id(), entry, `{"label":"two"}`, 4)
	want := a
	if hashLess(b.Hash(), a.Hash()) {
		want = b
	}
	for _, order := range [][]ListChange{{a, b}, {b, a}} {
		if got := MergeListChanges(u.id(), order)[entry]; got != want {
			t.Fatalf("of two changes with one counter, %q won, want the lower hash %q", got.Value, want.Value)
		}
	}
	// Neither change with counter 4 lost to the other's counter, so the
	// higher-counter change is one of them or the 4 above.
	if got := MergeListChanges(u.id(), []ListChange{a, high, b})[entry]; got.Counter != 4 {
		t.Fatalf("counter %d won among three with counter 4", got.Counter)
	}
}

func TestMergeListChangesIgnoresAnotherUsersAndUnverifiedChanges(t *testing.T) {
	u, v := newStateUser("listsme"), newStateUser("liststhem")
	m := stateKeyFrom("listsme/m")
	entry := "room:abc"
	mine := SignListChange(m.priv, u.id(), entry, `{"name":"mine"}`, 1)
	theirs := SignListChange(m.priv, v.id(), entry, `{"name":"theirs"}`, 9)
	forged := SignListChange(m.priv, u.id(), entry, `{"name":"forged"}`, 8)
	forged.Value = `{"name":"altered"}`
	badSigner := SignListChange(m.priv, u.id(), entry, `{"name":"bad"}`, 7)
	badSigner.Signer = "not a key"
	zero := SignListChange(m.priv, u.id(), entry, `{"name":"zero"}`, 0)
	got := MergeListChanges(u.id(), []ListChange{theirs, forged, badSigner, zero, mine})
	if len(got) != 1 || got[entry] != mine {
		t.Fatalf("merge = %+v, want only the user's own verified change", got)
	}
}

func TestMergeListChangesKeepsEachEntryAndCountsADuplicateOnce(t *testing.T) {
	u := newStateUser("listsdup")
	m := stateKeyFrom("listsdup/m")
	a := SignListChange(m.priv, u.id(), "room:a", `{"name":"a"}`, 2)
	b := SignListChange(m.priv, u.id(), "room:b", `{"name":"b"}`, 1)
	got := MergeListChanges(u.id(), []ListChange{a, b, a, b, a})
	if len(got) != 2 || got["room:a"] != a || got["room:b"] != b {
		t.Fatalf("merge = %+v, want one change for each entry", got)
	}
	if len(MergeListChanges(u.id(), nil)) != 0 {
		t.Fatal("merging nothing gave entries")
	}
}

func TestMergeListChangesDoesNotDependOnTheOrderOfChanges(t *testing.T) {
	u := newStateUser("listsorder")
	ms := []stateKey{stateKeyFrom("listsorder/m1"), stateKeyFrom("listsorder/m2"), stateKeyFrom("listsorder/m3")}
	var changes []ListChange
	for i, entry := range []string{"room:a", "room:b", "colleague:c"} {
		for j, m := range ms {
			for counter := uint64(1); counter <= 3; counter++ {
				changes = append(changes, SignListChange(m.priv, u.id(), entry,
					fmt.Sprintf(`{"v":"%d-%d-%d"}`, i, j, counter), counter))
			}
		}
	}
	changes = append(changes, changes[4], SignListChange(ms[0].priv, newStateUser("x").id(), "room:a", "x", 99))
	want := MergeListChanges(u.id(), changes)
	if len(want) != 3 {
		t.Fatalf("merge gave %d entries, want 3", len(want))
	}
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 50; i++ {
		shuffled := append([]ListChange{}, changes...)
		rng.Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		if got := MergeListChanges(u.id(), shuffled); !reflect.DeepEqual(got, want) {
			t.Fatalf("order %d merged differently:\n got %+v\nwant %+v", i, got, want)
		}
	}
}
