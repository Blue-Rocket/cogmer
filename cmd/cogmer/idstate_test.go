package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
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

// stateUser is a user named by an Ed25519 key, whose identifier list changes and other records
// that do not need a passkey name.
type stateUser struct {
	name   string
	master stateKey
}

func newStateUser(name string) *stateUser {
	return &stateUser{name: name, master: stateKeyFrom(name + "/master")}
}

func (u *stateUser) id() string { return u.master.id }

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

// renamedAbove is a custody record of m under a name, with serial, whose hash is above h, so that a
// test that needs one record's hash below another's computes which rather than assumes it.
func renamedAbove(t *testing.T, u *passkeyUser, m stateKey, serial uint64, h [32]byte) MachineCustody {
	t.Helper()
	for i := 0; ; i++ {
		c := u.custody(t, m, fmt.Sprintf("name %d", i), serial)
		if hashLess(h, c.Hash()) {
			return c
		}
	}
}

// Of a machine's custody records, the highest serial wins, which a rename takes from the machine's
// counter, whatever the hashes (D-224, a conflict between identity records goes to the higher
// serial, then to the lowest hash).
func TestAMachinesHighestSerialWins(t *testing.T) {
	u := newPasskeyUser(t, "twin")
	m := stateKeyFrom("twin/m")
	old := u.custody(t, m, "old name", 4)
	renamed := renamedAbove(t, u, m, 5, old.Hash())
	for _, order := range [][]MachineCustody{{old, renamed}, {renamed, old}} {
		s := Resolve(u.id(t), RecordSet{Custody: order})
		if got := s.Machines[m.id].Custody; got.Hash() != renamed.Hash() {
			t.Fatalf("machine took %q, want the rename %q", got.Name, renamed.Name)
		}
		wantDiscarded(t, s, old.Hash(), "custody", "superseded")
	}
}

func TestTwoCustodyRecordsForOneMachineWithOneSerialGoToTheLowestHash(t *testing.T) {
	u := newPasskeyUser(t, "twin")
	m := stateKeyFrom("twin/m")
	a := u.custody(t, m, "one name", 4)
	b := u.custody(t, m, "another name", 4)
	win, lose := a, b
	if hashLess(b.Hash(), a.Hash()) {
		win, lose = b, a
	}
	s := Resolve(u.id(t), RecordSet{Custody: []MachineCustody{lose, win}})
	if got := s.Machines[m.id].Custody; got.Hash() != win.Hash() {
		t.Fatalf("machine took %q, want the lower hash %q", got.Name, win.Name)
	}
	wantDiscarded(t, s, lose.Hash(), "custody", "superseded")
}

// A custody record of another user, one the machine did not sign and one another passkey signed are
// discarded, and a record held twice counts once.
func TestCustodyRecordsThatDoNotVerifyAreDiscardedAndDuplicatesCountOnce(t *testing.T) {
	u, v := newPasskeyUser(t, "mine"), newPasskeyUser(t, "theirs")
	m := stateKeyFrom("mine/m")
	mine := u.custody(t, m, "laptop", 1)
	theirs := v.custody(t, m, "theirs", 1)
	unsigned := u.custody(t, m, "unsigned", 2)
	unsigned.Signature = ""
	forged := v.custody(t, m, "forged", 3)
	forged.User = u.id(t)
	s := Resolve(u.id(t), RecordSet{Custody: []MachineCustody{mine, mine, theirs, unsigned, forged}})
	if len(s.Discarded) != 3 {
		t.Fatalf("discarded %+v, want the three records that do not verify", s.Discarded)
	}
	wantDiscarded(t, s, theirs.Hash(), "custody", "another user")
	wantDiscarded(t, s, unsigned.Hash(), "custody", "no signature of the machine")
	if got := s.Machines[m.id].Custody; got.Hash() != mine.Hash() {
		t.Fatal("the user's own record is not the machine's")
	}
}

func TestCheckRefusesARemovedMachineAndTakesOneNotHeardOf(t *testing.T) {
	u := newPasskeyUser(t, "check")
	m, unheard := stateKeyFrom("check/m"), stateKeyFrom("check/unheard")
	chain := u.chain(t, m, "laptop")
	s := Resolve(u.id(t), RecordSet{Custody: []MachineCustody{*chain.Custody}})
	if link, err := s.Check(chain, m.id); err != nil || link.Machine != m.id {
		t.Fatalf("a good chain: %v", err)
	}
	if _, err := s.Check(u.chain(t, unheard, "new"), unheard.id); err != nil {
		t.Fatalf("a chain for a machine not heard of yet: %v", err)
	}
	if _, err := s.Check(chain, unheard.id); err == nil {
		t.Fatal("a chain that does not end at the signer was accepted")
	}
	s = Resolve(u.id(t), RecordSet{Custody: []MachineCustody{*chain.Custody}, Removals: []Removal{u.remove(t, m.id)}})
	if _, err := s.Check(chain, m.id); err == nil || !strings.Contains(err.Error(), "removed") {
		t.Fatalf("a removed machine's chain: %v", err)
	}
}

// An event's chain that carries no custody record is judged with the record held of its signer,
// and waits, counting for nothing, while none is held (D-419, a machine given a new key after a
// restore waits for its user's passkey to sign where it runs).
func TestAnEventChainWithNoCustodyRecordTakesTheOneHeld(t *testing.T) {
	u := newPasskeyUser(t, "held")
	m := stateKeyFrom("held/m")
	bare := Chain{Stamp: testStamp(t, u.id(t))}
	if _, err := Resolve(u.id(t), RecordSet{}).CheckEvent(bare, m.id); !errors.Is(err, errNotCounting) {
		t.Fatalf("an event of a machine no record certifies: %v", err)
	}
	s := Resolve(u.id(t), RecordSet{Custody: []MachineCustody{u.custody(t, m, "desk", 1)}})
	link, err := s.CheckEvent(bare, m.id)
	if err != nil || link.Name != "desk" {
		t.Fatalf("an event whose machine's record is held: %+v, %v", link, err)
	}
	if _, err := s.Check(bare, m.id); err != nil {
		t.Fatalf("a live act whose machine's record is held: %v", err)
	}
}

func TestResolveDoesNotDependOnTheOrderOfRecords(t *testing.T) {
	u := newPasskeyUser(t, "order")
	m1, m2, m3 := stateKeyFrom("order/m1"), stateKeyFrom("order/m2"), stateKeyFrom("order/m3")
	other := newPasskeyUser(t, "order/x")
	rs := RecordSet{
		Custody: []MachineCustody{
			u.custody(t, m1, "m1", 1), u.custody(t, m1, "m1", 4),
			u.custody(t, m2, "m2", 2), u.custody(t, m2, "m2 again", 2),
			u.custody(t, m3, "m3", 3), u.custody(t, m3, "m3 renamed", 6),
			other.custody(t, m3, "theirs", 9),
		},
		Removals: []Removal{u.remove(t, m2.id)},
	}
	want := Resolve(u.id(t), rs)
	if len(want.Discarded) < 4 {
		t.Fatalf("the set does not exercise what it should: %d discarded", len(want.Discarded))
	}
	rng := rand.New(rand.NewSource(1))
	for i := 0; i < 50; i++ {
		var shuffled RecordSet
		shuffled.Custody = append([]MachineCustody{}, rs.Custody...)
		shuffled.Removals = append([]Removal{}, rs.Removals...)
		rng.Shuffle(len(shuffled.Custody), func(i, j int) {
			shuffled.Custody[i], shuffled.Custody[j] = shuffled.Custody[j], shuffled.Custody[i]
		})
		if got := Resolve(u.id(t), shuffled); !reflect.DeepEqual(got, want) {
			t.Fatalf("order %d resolved differently:\n got %+v\nwant %+v", i, got, want)
		}
	}
	if !sort.SliceIsSorted(want.Discarded, func(i, j int) bool {
		return want.Discarded[i].Kind < want.Discarded[j].Kind
	}) {
		t.Fatal("Discarded is not sorted by kind")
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
