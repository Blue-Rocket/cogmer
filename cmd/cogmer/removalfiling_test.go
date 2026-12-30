package main

import (
	"encoding/hex"
	"testing"
	"time"
)

// copyRow is whether the notice with hash h is owed to the domain's copy of chains by m, and whether
// the copy has taken it.
func copyRow(t *testing.T, m *machine, h [32]byte) (owed, taken bool) {
	t.Helper()
	var acked *string
	err := m.d.members.db.QueryRow(`SELECT acked_at FROM identity_push WHERE hash = ? AND target = ? AND target_kind = ?`,
		hex.EncodeToString(h[:]), m.d.domain(), pushToCopy).Scan(&acked)
	if err != nil {
		return false, false
	}
	return true, acked != nil
}

// heldRemoval is the notice m holds that removes machine.
func heldRemoval(t *testing.T, m *machine, machine string) Removal {
	t.Helper()
	for _, r := range m.d.members.UserState(m.d.id.User, nil).Removals {
		if r.Machine == machine {
			return r
		}
	}
	t.Fatalf("no notice removes %s", PeerName(machine))
	return Removal{}
}

// filedKeys is the machine keys the copy names for m's user under m's credential.
func filedKeys(t *testing.T, dir *fakeDirectory, m *machine) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	filed, err := dir.Lookup(m.d.id.Passkey)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range filed {
		if f.User != m.d.id.User {
			continue
		}
		for _, k := range f.machineKeys() {
			out[k] = true
		}
	}
	return out
}

// The machine whose page made a removal owes its notice to the domain's copy of chains, sends it
// at each pass while the copy cannot be reached, and stops once the copy has taken it, after which
// the copy names the removed machine in no lookup; a notice the user's passkey did not sign is
// refused by the copy (D-402, every machine's custody record is filed with the domain's copy of
// chains).
func TestTheMachineThatMadeARemovalFilesTheNoticeWithTheDomainsCopyUntilItIsTaken(t *testing.T) {
	a, b, p := twoPasskeyMachines(t)
	keepAddresses(t, a, b)
	dir := newFakeDirectory()
	a.d.directory, b.d.directory = dir, dir
	a.d.publishChain()
	b.d.publishChain()
	if got := filedKeys(t, dir, a); !got[a.d.id.PeerID] || !got[b.d.id.PeerID] {
		t.Fatalf("the copy names %v before the removal", got)
	}

	dir.setDown(true)
	if res := removeOn(t, a, p, b.d.id.PeerID, removeWiped); res.Status != "removed" {
		t.Fatalf("removing the machine: %+v", res)
	}
	a.d.background.Wait()
	notice := heldRemoval(t, a, b.d.id.PeerID)
	if owed, taken := copyRow(t, a, notice.Hash()); !owed || taken {
		t.Fatalf("while the copy cannot be reached the notice is owed %v and taken %v", owed, taken)
	}
	if len(dir.filedRemovals(a.d.id.User)) != 0 || !filedKeys(t, dir, a)[b.d.id.PeerID] {
		t.Fatal("a copy that could not be reached filed the notice")
	}

	dir.setDown(false)
	if err := a.d.members.retryPushesNow(); err != nil {
		t.Fatal(err)
	}
	a.d.pushIdentityRecords(time.Now())
	if _, taken := copyRow(t, a, notice.Hash()); !taken {
		t.Fatal("the copy's answer of success did not acknowledge the notice")
	}
	if got := dir.filedRemovals(a.d.id.User); len(got) != 1 || got[0].Hash() != notice.Hash() {
		t.Fatalf("the copy files %+v", got)
	}
	if got := filedKeys(t, dir, a); got[b.d.id.PeerID] || !got[a.d.id.PeerID] {
		t.Errorf("after the filing the copy names %v", got)
	}
	sent := dir.sent()
	if err := a.d.members.retryPushesNow(); err != nil {
		t.Fatal(err)
	}
	a.d.pushIdentityRecords(time.Now())
	if dir.sent() != sent {
		t.Error("a notice the copy took was sent to it again")
	}

	forged := notice
	forged.Assertion = nil
	if err := dir.Publish(a.d.id.User, a.d.id.Passkey, nil, nil, nil, []Removal{forged}); err == nil {
		t.Error("the copy filed a notice the user's passkey did not sign")
	}
}

// A machine that removed itself keeps its key while the domain's copy of chains has not filed its
// notice, though each of the user's other machines has acknowledged it, and erases it once the copy
// takes the notice (D-252, a removed machine the user holds is asked to erase its key when it next
// answers; D-402, every machine's custody record is filed with the domain's copy of chains).
func TestAMachineThatRemovedItselfKeepsItsKeyUntilTheCopyHasFiledItsNotice(t *testing.T) {
	a, b, p := twoPasskeyMachines(t)
	keepAddresses(t, a, b)
	ended := false
	b.d.afterRetire = func() { ended = true }
	holdKeys(t, b)
	dir := newFakeDirectory()
	b.d.directory = dir
	dir.setDown(true)
	if res := removeOn(t, b, p, b.d.id.PeerID, ""); res.Status != "removed" {
		t.Fatalf("removing itself: %+v", res)
	}
	b.d.background.Wait()
	b.d.pushIdentityRecords(time.Now())
	if !a.d.members.UserState(a.d.id.User, nil).Machines[b.d.id.PeerID].Removed {
		t.Fatal("the user's other machine does not hold the machine removed")
	}
	if b.d.eraseOnceDelivered() || ended || !keysAt(b.d.home)["identity.key"] {
		t.Fatal("the machine erased its key before the copy filed its notice")
	}

	dir.setDown(false)
	if err := b.d.members.retryPushesNow(); err != nil {
		t.Fatal(err)
	}
	b.d.pushIdentityRecords(time.Now())
	if len(dir.filedRemovals(b.d.id.User)) != 1 {
		t.Fatal("the copy did not file the notice once it could be reached")
	}
	if !b.d.eraseOnceDelivered() || !ended {
		t.Fatal("the machine kept its key once the copy filed its notice")
	}
	if held := keysAt(b.d.home); held["identity.key"] || held["identity.json"] {
		t.Errorf("after erasing, the state directory still holds %v", held)
	}
}

// A restored machine files the retirement of its old key with the domain's copy of chains, which
// then names the old key in no lookup (D-402, every machine's custody record is filed with the
// domain's copy of chains; D-367, a machine restored from a copy taken while it ran is given a new
// key).
func TestARetirementIsFiledWithTheCopy(t *testing.T) {
	rm := restoreAfterLoss(t)
	a, b := rm.a, rm.b
	dir := newFakeDirectory()
	a.d.directory, b.d.directory = dir, dir
	a.d.publishChain()
	if !filedKeys(t, dir, a)[rm.old] {
		t.Fatal("the copy does not name the old key before the restore is signed")
	}

	var page passkeyPage
	b.local(t, "/identity/custody", struct{}{}, &page)
	var done identityResult
	b.localSign(t, rm.pk, page.Credential, page, &done)
	if done.Status != "attested" {
		t.Fatalf("signing the restore: %+v", done)
	}
	b.d.background.Wait()
	b.d.pushIdentityRecords(time.Now())
	got := dir.filedRemovals(rm.user)
	if len(got) != 1 || got[0].Machine != rm.old || !got[0].Retires() {
		t.Fatalf("the copy files %+v", got)
	}
	if owed, taken := copyRow(t, b, got[0].Hash()); !owed || !taken {
		t.Errorf("the retirement is owed %v and taken %v", owed, taken)
	}
	if filedKeys(t, dir, a)[rm.old] {
		t.Error("the copy still names the retired key")
	}
}

// A filing the copy has not taken after the week of failed attempts that bounds a record is given
// up, and a machine that removed itself then erases its key (D-268, a record is owed to no removed
// machine and for no more than a week of failed attempts; D-252, a removed machine the user holds is
// asked to erase its key when it next answers).
func TestAFilingIsGivenUpAfterAWeekOfFailedAttempts(t *testing.T) {
	a, b, p := twoPasskeyMachines(t)
	keepAddresses(t, a, b)
	ended := false
	b.d.afterRetire = func() { ended = true }
	holdKeys(t, b)
	dir := newFakeDirectory()
	b.d.directory = dir
	dir.setDown(true)
	if res := removeOn(t, b, p, b.d.id.PeerID, ""); res.Status != "removed" {
		t.Fatalf("removing itself: %+v", res)
	}
	b.d.background.Wait()
	b.d.pushIdentityRecords(time.Now())
	if b.d.eraseOnceDelivered() {
		t.Fatal("the machine erased its key before the copy filed its notice or the week ended")
	}
	h := heldRemoval(t, b, b.d.id.PeerID).Hash()
	if _, err := b.d.members.db.Exec(`UPDATE identity_push SET attempts = ?, next_try = '' WHERE hash = ? AND target_kind = ?`,
		pushAttemptLimit-1, hex.EncodeToString(h[:]), pushToCopy); err != nil {
		t.Fatal(err)
	}
	b.d.pushIdentityRecords(time.Now())
	sent := dir.sent()
	b.d.pushIdentityRecords(time.Now().Add(time.Hour))
	if dir.sent() != sent {
		t.Error("the filing was sent again after the week of failed attempts")
	}
	if !b.d.eraseOnceDelivered() || !ended {
		t.Fatal("the machine kept its key after its filing was given up")
	}
}
