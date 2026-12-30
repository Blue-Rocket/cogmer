package main

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

// removeWith is the passkey's notice that removes machine, saying whether someone other than the
// user could still use it.
func (u *testUser) removeWith(t *testing.T, machine string, othersCanUse bool) Removal {
	t.Helper()
	r, err := NewRemoval(u.passkey.id(t), machine, othersCanUse)
	if err != nil {
		t.Fatal(err)
	}
	h := r.Hash()
	a := u.passkey.key.assert(t, h[:])
	r.Assertion = &a
	return r
}

// A colleague verified and labeled on a machine the user then removes stays verified and labeled
// on the user's other machines, since the machine whose page signs the removal signs those changes
// again as it applies the removal (D-458, a removed machine's changes to the user's lists are signed
// again), whichever answer the user gave about the machine.
func TestAVerificationOutlivesTheRemovalOfTheMachineThatMadeIt(t *testing.T) {
	for _, othersCanUse := range []bool{true, false} {
		t.Run(fmt.Sprintf("othersCanUse=%v", othersCanUse), func(t *testing.T) {
			u := newTestUser(t)
			desk, laptop, old := u.machine(t, "desk"), u.machine(t, "laptop"), u.machine(t, "old")
			m := listsMachine(t, desk, laptop, old)
			colleague := testUserID(t)
			at := time.Now().UTC().Format(time.RFC3339)
			putChange(t, m, old, entryColleague+colleague+":"+fieldVerified, verifiedFor(t, old.User, colleague, at), 1)
			putChange(t, m, old, entryColleague+colleague+":"+fieldLabel, "my manager", 1)
			if err := m.ApplyUserLists(desk); err != nil {
				t.Fatal(err)
			}
			if !m.IsVerified(colleague) {
				t.Fatal("setup: the verification was not applied")
			}

			// The laptop's page signs the removal and applies it before keeping the notice.
			notice := u.removeWith(t, old.PeerID, othersCanUse)
			if err := m.applyRemoval(laptop, notice); err != nil {
				t.Fatal(err)
			}
			putRemoval(t, m, notice)
			if err := m.ApplyUserLists(desk); err != nil {
				t.Fatal(err)
			}
			if !m.IsVerified(colleague) {
				t.Error("the colleague the removed machine verified is no longer verified")
			}
			if m.Label(colleague) != "my manager" {
				t.Errorf("the label became %q", m.Label(colleague))
			}
		})
	}
}

// A machine the user removes from its own page signs nothing that counts afterwards, so carries
// nothing itself, and another of the user's machines carries its changes when it first applies the
// notice (D-458).
func TestAMachineRemovedFromItsOwnPageHasItsChangesCarriedByAnotherMachine(t *testing.T) {
	u := newTestUser(t)
	desk, old := u.machine(t, "desk"), u.machine(t, "old")
	m := listsMachine(t, desk, old)
	colleague := testUserID(t)
	putChange(t, m, old, entryColleague+colleague+":"+fieldVerified, verifiedFor(t, old.User, colleague, time.Now().UTC().Format(time.RFC3339)), 1)
	if got, err := m.listChangesToCarry(old, old.PeerID); err != nil || len(got) != 0 {
		t.Fatalf("the removed machine would carry its own changes: %+v, %v", got, err)
	}
	putRemoval(t, m, u.removeWith(t, old.PeerID, false))
	if err := m.ApplyUserLists(desk); err != nil {
		t.Fatal(err)
	}
	if !m.IsVerified(colleague) {
		t.Error("the verification of a machine removed from its own page was taken back on the desk")
	}
}

// A change of the removed machine that reaches a machine after it applied the removal is never
// carried, after a restart too, and what it would have applied is never applied (D-458).
func TestAChangeThatArrivesAfterTheRemovalWasAppliedIsNotCarried(t *testing.T) {
	for _, othersCanUse := range []bool{true, false} {
		t.Run(fmt.Sprintf("othersCanUse=%v", othersCanUse), func(t *testing.T) {
			u := newTestUser(t)
			desk, old := u.machine(t, "desk"), u.machine(t, "old")
			m := listsMachine(t, desk, old)
			putRemoval(t, m, u.removeWith(t, old.PeerID, othersCanUse))
			if err := m.ApplyUserLists(desk); err != nil {
				t.Fatal(err)
			}
			late := testUserID(t)
			// A verification counts by the user's passkey's record in it whichever machine carried it
			// (D-498), so a label stands for what a removed machine's late change could decide.
			putChange(t, m, old, entryColleague+late+":"+fieldLabel, "my manager", 1)
			if err := m.ApplyUserLists(desk); err != nil {
				t.Fatal(err)
			}
			if m.Label(late) == "my manager" {
				t.Error("a change that arrived after the removal was applied counts")
			}

			// A restart opens the same membership again and must not carry it either.
			m.Close()
			m2, err := OpenMembership()
			if err != nil {
				t.Fatal(err)
			}
			defer m2.Close()
			if err := m2.ApplyUserLists(desk); err != nil {
				t.Fatal(err)
			}
			if m2.Label(late) == "my manager" {
				t.Error("after a restart, a change that arrived after the removal was applied counts")
			}
		})
	}
}

// Carrying a removed machine's changes leaves each entry it decided alone settled as it was, an
// entry two machines changed at the same counter settled on one of the two values the user gave
// it, and a change the user makes afterwards outranking the carried one. A designation of the
// default is not carried, since the removal and the designated machine settle the default.
func TestCarryingARemovedMachinesChangesLeavesTheListsAsTheyWere(t *testing.T) {
	u := newTestUser(t)
	desk, laptop, old := u.machine(t, "desk"), u.machine(t, "laptop"), u.machine(t, "old")
	m := listsMachine(t, desk, laptop, old)
	var alone, tied []string
	for i := 0; i < 8; i++ {
		entry := entryColleague + testUserID(t) + ":" + fieldLabel
		putChange(t, m, old, entry, fmt.Sprintf("old %d", i), 3)
		alone = append(alone, entry)
		entry = entryColleague + testUserID(t) + ":" + fieldLabel
		putChange(t, m, old, entry, fmt.Sprintf("old %d", i), 3)
		putChange(t, m, desk, entry, fmt.Sprintf("desk %d", i), 3)
		tied = append(tied, entry)
	}
	putChange(t, m, old, entryDefault, desk.PeerID, 5)
	before := m.UserLists(u.id)
	notice := u.removeWith(t, old.PeerID, true)
	if err := m.applyRemoval(laptop, notice); err != nil {
		t.Fatal(err)
	}
	putRemoval(t, m, notice)
	after := m.UserLists(u.id)
	for _, entry := range alone {
		if after[entry].Value != before[entry].Value || after[entry].Counter != before[entry].Counter {
			t.Errorf("%s settled on %+v, was %+v", entry, after[entry], before[entry])
		}
	}
	for i, entry := range tied {
		if v := after[entry].Value; v != fmt.Sprintf(`"old %d"`, i) && v != fmt.Sprintf(`"desk %d"`, i) {
			t.Errorf("%s settled on %s", entry, v)
		}
	}
	if c, ok := after[entryDefault]; ok && c.Signer == laptop.PeerID {
		t.Errorf("the removed machine's designation of the default was carried: %+v", c)
	}
	for _, entry := range append(alone, tied...) {
		if err := m.writeListChange(desk, entry, "chosen later"); err != nil {
			t.Fatal(err)
		}
		if got := m.UserLists(u.id)[entry].Value; got != `"chosen later"` {
			t.Errorf("a later change to %s settled on %s", entry, got)
		}
	}
}

// A change of a removed machine that another machine sends while this machine holds the removal
// but has not applied it, as after a fetch that kept the notice, applies the removal first, so the
// change is not carried (D-458).
func TestAChangeSentWhileARemovalWaitsToBeAppliedIsNotCarried(t *testing.T) {
	u := newTestUser(t)
	desk, old := u.machine(t, "desk"), u.machine(t, "old")
	m := listsMachine(t, desk, old)
	d := &Daemon{id: desk, members: m}
	putRemoval(t, m, u.removeWith(t, old.PeerID, true))

	late := testUserID(t)
	raw, _ := json.Marshal("my manager")
	body, _ := json.Marshal(SignListChange(old.private, old.User, entryColleague+late+":"+fieldLabel, string(raw), 1))
	if _, _, err := d.keepUserRecord(RecordList, u.id, body); err != nil {
		t.Fatal(err)
	}
	if err := m.ApplyUserLists(desk); err != nil {
		t.Fatal(err)
	}
	if m.Label(late) == "my manager" {
		t.Error("a change sent while the removal waited to be applied was carried")
	}
}

// A machine added after a removal receives every record the adder holds, a change of the removed
// machine that reached the adder late included, and carries none of them, since it held nothing
// when the removal was made (D-458).
func TestAMachineAddedAfterARemovalCarriesNothingOfTheRemovedMachine(t *testing.T) {
	u := newTestUser(t)
	added, old := u.machine(t, "added"), u.machine(t, "old")
	m := listsMachine(t, added, old)
	putRemoval(t, m, u.removeWith(t, old.PeerID, true))
	late := testUserID(t)
	putChange(t, m, old, entryColleague+late+":"+fieldLabel, "my manager", 1)
	if err := m.markRemovalsApplied(u.id); err != nil {
		t.Fatal(err)
	}
	if err := m.ApplyUserLists(added); err != nil {
		t.Fatal(err)
	}
	if m.Label(late) == "my manager" {
		t.Error("a machine added after the removal carried a change the removed machine signed")
	}
}
