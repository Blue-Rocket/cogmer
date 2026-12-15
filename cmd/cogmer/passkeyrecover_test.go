package main

import (
	"encoding/json"
	"errors"
	"sync"
	"testing"
)

// fakeDirectory is the copy of each user's records that cogmer.ai keeps, in memory, which files a
// machine's custody record only when the user's passkey and the machine it names signed it,
// keeping the highest serial of each machine and dropping none a filing leaves out, a hosted
// machine's certificates only when they verify and name that user, keeping the latest of each
// hosted machine, and a stamp only when it stamps the user, keeping one held when a filing has
// none, as the copy does (D-402, every machine's custody record is filed with the domain's copy of
// chains).
type fakeDirectory struct {
	mu    sync.Mutex
	filed map[string][]filedChain // by credential
}

func newFakeDirectory() *fakeDirectory { return &fakeDirectory{filed: map[string][]filedChain{}} }

func (f *fakeDirectory) Publish(user, credential string, hosting []Hosting, stamp *UserStamp, machine *FiledMachine) error {
	if machine == nil || machine.Custody.User != user || machine.Custody.VerifyFor(user, machine.Custody.Machine) != nil {
		return errors.New("the machine's custody record does not verify")
	}
	var hosted []Hosting
	for _, h := range hosting {
		if _, err := h.Verify(user, h.Machine.Machine); err == nil {
			hosted = append(hosted, h)
		}
	}
	if stamp != nil && stamp.VerifyFor(user) != nil {
		stamp = nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, c := range f.filed[credential] {
		if c.User == user {
			f.filed[credential][i].Hosting = withHosted(c.Hosting, hosted)
			if c.Stamp == nil {
				f.filed[credential][i].Stamp = stamp
			}
			f.filed[credential][i].Machines = withFiledMachine(c.Machines, *machine)
			return nil
		}
	}
	f.filed[credential] = append(f.filed[credential], filedChain{User: user, Hosting: hosted, Stamp: stamp, Machines: []FiledMachine{*machine}})
	return nil
}

// withHosted keeps one pair of hosting certificates for each hosted machine, a later filing's
// replacing an earlier one, and drops none that a filing leaves out, since each hosted machine
// files only its own.
func withHosted(have, filed []Hosting) []Hosting {
	out := []Hosting{}
	for _, h := range have {
		kept := true
		for _, n := range filed {
			if n.Machine.Machine == h.Machine.Machine {
				kept = false
			}
		}
		if kept {
			out = append(out, h)
		}
	}
	return append(out, filed...)
}

// withFiledMachine keeps one filing of each machine, a higher serial replacing a lower one.
func withFiledMachine(have []FiledMachine, m FiledMachine) []FiledMachine {
	out := []FiledMachine{}
	for _, h := range have {
		if h.Custody.Machine != m.Custody.Machine {
			out = append(out, h)
			continue
		}
		if h.Custody.Serial > m.Custody.Serial {
			m = h
		}
	}
	return append(out, m)
}

func (f *fakeDirectory) Lookup(credential string) ([]filedChain, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.filed[credential]) == 0 {
		return nil, errors.New("no such passkey")
	}
	return f.filed[credential], nil
}

// A machine whose custody record the user's passkey signed, which none of the user's machines
// answers, goes on as the user's by that record alone: it asks the name colleagues will see again,
// takes the user's other machines and stamp from the domain's copy, puts itself on its own machine
// list and files its own record, and lists none of the machines it found until a machine of the
// user's lists it in turn (D-398, a machine is added with the user's passkey alone; D-222, a machine
// tells every machine it knows of each machine it adds, until each has acknowledged).
func TestAMachineNoneOfTheUsersMachinesAnswersGoesOnByItsCustodyRecordAlone(t *testing.T) {
	dir := newFakeDirectory()
	a, b := newMachine(t), newMachine(t)
	a.d.directory, b.d.directory = dir, dir
	p := newSoftPasskey(t)
	user := makePasskeyUser(t, a, p)
	prevLookup, prevEndpoint := taskLookup, joinEndpoint
	taskLookup = func(_ *Daemon, credential string) ([]filedChain, error) { return dir.Lookup(credential) }
	joinEndpoint = func(*Daemon, string) string { return "" }
	t.Cleanup(func() { taskLookup, joinEndpoint = prevLookup, prevEndpoint })

	var early identityResult
	b.local(t, "/identity/passkey/alone", aloneRequest{DisplayName: "Ann"}, &early)
	if early.Status != "" || b.d.id.HasUser() {
		t.Fatalf("a machine went on alone with nothing signed: %+v", early)
	}
	var start passkeyPage
	b.local(t, "/identity/passkey/create", createRequest{MachineName: "desk"}, &start)
	raw, _ := json.Marshal(start.Templates[0])
	var c MachineCustody
	_ = json.Unmarshal(raw, &c)
	c.User = user
	h := c.Hash()
	as := p.assert(t, h[:])
	var res identityResult
	b.local(t, "/identity/passkey/joined", joinedRequest{
		passkeySigned: passkeySigned{Credential: "Y3JlZA", AuthenticatorData: as.AuthenticatorData, ClientDataJSON: as.ClientDataJSON, Signature: as.Signature},
		Machines:      []string{a.d.id.PeerID}}, &res)
	if res.Status != "unanswered" || b.d.id.HasUser() {
		t.Fatalf("with no machine answering the join gave %+v", res)
	}
	var refused identityResult
	b.local(t, "/identity/passkey/alone", aloneRequest{}, &refused)
	if refused.Error == "" || b.d.id.HasUser() {
		t.Fatalf("a machine went on alone with no name for colleagues: %+v", refused)
	}
	var done identityResult
	b.local(t, "/identity/passkey/alone", aloneRequest{DisplayName: "Ann"}, &done)
	if done.Status != "created" || b.d.id.User != user || b.d.id.UserDisplayName != "Ann" || b.d.id.MachineID != "desk" {
		t.Fatalf("the machine did not go on as the user's: %+v %+v", done, b.d.id)
	}
	if _, err := b.d.id.Chain.Verify(user, b.d.id.PeerID); err != nil || b.d.id.Chain.Stamp == nil {
		t.Fatalf("the machine's chain does not verify or carries no stamp: %v", err)
	}
	if _, ok := b.d.members.countingMachines(user)[a.d.id.PeerID]; !ok {
		t.Error("the machine did not take the user's other machine from the copy")
	}
	if got := b.d.members.listedMachines(b.d.id); len(got) != 1 || !got[b.d.id.PeerID] {
		t.Errorf("the machine lists %v, not itself alone", got)
	}
	if e, _ := b.d.members.MachineEndpoint(a.d.id.PeerID); e == "" {
		t.Error("the machine records nowhere to reach the machine it found")
	}
	if filed, _ := dir.Lookup("Y3JlZA"); len(filed) != 1 || len(filed[0].machineKeys()) != 2 {
		t.Errorf("the copy files %+v", filed)
	}
}
