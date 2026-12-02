package main

import (
	"strings"
	"testing"
	"time"
)

// Every machine of a passkey user files its own certificate and custody record with the domain's
// copy of chains, and a task approved from a browser that remembers none of the user's machines
// reaches the user's computer through that filing; a filing the copy could make up, a certificate
// no shared key of the chain signed or a custody record the passkey did not sign, names no machine
// (D-402, every machine's certificate and custody record is filed with the domain's copy of
// chains).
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

	// A certificate another shared key signed, and a custody record of another machine, name nothing.
	forged := filed[0]
	other := stateKeyFrom("not-the-users-shared-key")
	cert := CertifyMachine(other.priv, user, a.d.id.Chain.Machine.SharedVersion, stateKeyFrom("a-machine-of-the-copys").pub, KindMachine, "planted", 9)
	cust := *a.d.id.Chain.Custody
	forged.Machines = []FiledMachine{{Certificate: cert, Custody: &cust}, {Certificate: a.d.id.Chain.Machine}}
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
