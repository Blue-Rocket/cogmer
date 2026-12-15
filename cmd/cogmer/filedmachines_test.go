package main

import (
	"strings"
	"testing"
	"time"
)

// Every machine of a passkey user files its own custody record with the domain's copy of chains,
// and a task approved from a browser that remembers none of the user's machines reaches the user's
// computer through that filing; a filing the copy could make up, a custody record the passkey or
// the machine did not sign, names no machine (D-402, every machine's custody record is filed with
// the domain's copy of chains).
func TestATaskApprovedFromABrowserThatRemembersNothingFindsTheUsersComputerInTheCopy(t *testing.T) {
	a := newMachine(t)
	p := newCloudUser(t, a)
	user := a.d.id.User
	dir := newFakeDirectory()
	a.d.directory = dir
	a.d.publishChain()
	filed, err := dir.Lookup(a.d.id.Passkey)
	if err != nil || len(filed) != 1 {
		t.Fatalf("the copy holds %+v, %v", filed, err)
	}
	if got := filed[0].machineKeys(); len(got) != 1 || got[0] != a.d.id.PeerID {
		t.Fatalf("the copy names the machines %v", got)
	}

	// A custody record the machine it names did not sign, and one another passkey signed, name
	// nothing, so that the copy can leave a machine out and cannot add one.
	forged := filed[0]
	planted := stateKeyFrom("a-machine-of-the-copys")
	unsigned := NewCustody(user, planted.id, "planted", 9, CustodyControlled)
	h := unsigned.Hash()
	asserted := p.assert(t, h[:])
	unsigned.Assertion = &asserted
	byOther := *testCustody(t, newSoftPasskey(t), user, planted.priv)
	forged.Machines = []FiledMachine{{Custody: unsigned}, {Custody: byOther}}
	if got := forged.machineKeys(); len(got) != 0 {
		t.Errorf("a filing the copy made up names %v", got)
	}

	// A task whose page remembers no machine reaches the computer the copy names.
	c := pendingTask(t)
	taskLookup = dir.Lookup2
	t.Cleanup(func() {
		taskLookup = func(d *Daemon, credential string) ([]filedChain, error) {
			return newHTTPDirectory(chainsURL(d.domain())).Lookup(credential)
		}
	})
	rec := taskRecord(t, p, c.d.id.PeerID, time.Now().Add(time.Hour), "", "")
	if _, err := c.d.takeTaskRecord(taskSigned{Record: rec, Credential: a.d.id.Passkey}, time.Now()); err != nil {
		t.Fatal(err)
	}
	ms := c.d.loadTask().Machines
	if len(ms) != 1 || ms[0].Machine != a.d.id.PeerID || !strings.HasPrefix(ms[0].Endpoint, schemeRelay+"://") {
		t.Errorf("the task reaches %+v", ms)
	}
}

// Lookup2 is Lookup in the form taskLookup takes.
func (f *fakeDirectory) Lookup2(_ *Daemon, credential string) ([]filedChain, error) {
	return f.Lookup(credential)
}
